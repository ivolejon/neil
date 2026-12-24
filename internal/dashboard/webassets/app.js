'use strict';

const $ = id => document.getElementById(id);
const legacyKinds = [
  ['board', 'Board & claims', 'No board entries yet'],
  ['message', 'Messages', 'No messages yet'],
  ['review', 'Reviews', 'No review activity yet'],
  ['merge', 'Merges', 'No merge events yet'],
];
const recruitmentKind = ['recruit', 'Recruitment', 'No recruitment activity yet'];
const reviewerKind = ['reviewer', 'Dedicated reviewers', 'No dedicated reviewer activity yet'];
const skillKind = ['skill', 'Skill & hooks', 'No skill or hook activity yet'];
const actionKind = ['action', 'Watchdog & hook actions', 'No watchdog or hook actions yet'];
const eventKinds = (current = run) => {
  const events = current?.events || [];
  return [
    ...(current.initialAgents ? [...legacyKinds, recruitmentKind] : legacyKinds),
    ...((current.reviewers || []).length ? [reviewerKind] : []),
    ...(events.some(event => event.kind === 'skill') ? [skillKind] : []),
    ...(events.some(event => event.kind === 'action') ? [actionKind] : []),
  ];
};
const palette = ['#7bdcc9', '#b9afff', '#91baff', '#f9bb80', '#eba8d0', '#bedb8b'];
const stamp = Date.parse;
const iso = ms => new Date(ms).toISOString();
const clock = ms => `${iso(ms).slice(11, 23)} UTC`;
const elapsed = ms => {
  const s = Math.floor(ms / 1000);
  return `${Math.floor(s / 3600)}:${String(Math.floor(s / 60) % 60).padStart(2, '0')}:${String(s % 60).padStart(2, '0')}`;
};
const identityKey = (slot, account) => `${slot}\n${account}`;
const empty = text => node('p', 'empty', text);

let run;
let position = 0;
let follow = true;
let playing = false;
let lastFrame = 0;
let animation;
const panels = new Map();
let laneViews = new Map();
let openMarker;
const eventPopover = node('div', 'event-popover');
eventPopover.id = 'timeline-event';
eventPopover.tabIndex = 0;
eventPopover.setAttribute('role', 'region');
eventPopover.setAttribute('aria-labelledby', 'timeline-event-title');

function node(tag, className = '', text) {
  const el = document.createElement(tag);
  if (className) el.className = className;
  if (text !== undefined) el.textContent = text;
  return el;
}

function reviewerOutcomeText(reviewer) {
  if (!reviewer) return '';
  if (reviewer.outcome === 'submitted') {
    if (reviewer.decision === 'approve') return 'Approved';
    if (reviewer.decision === 'changes') return 'Changes requested';
    return 'Submitted';
  }
  if (reviewer.outcome === 'skipped') return `Skipped (${reviewer.reason || 'unavailable'})`;
  return 'Outcome not recorded';
}

function agentColor(slot) {
  const number = /^(?:worker|agent-)(\d+)$/.exec(slot);
  if (number) return palette[(Number(number[1]) - 1 + palette.length) % palette.length];
  const hash = [...slot].reduce((n, c) => (n * 31 + c.codePointAt(0)) >>> 0, 0);
  return palette[hash % palette.length];
}

function inFocus(record) {
  const key = $('focus').value;
  return !key || key === record.slot || key === identityKey(record.slot, record.account);
}

function prepare(snapshot) {
  // Use only snapshot times: the newest selectable point never comes from this browser's wall clock.
  const start = stamp(snapshot.startedAt);
  const observed = stamp(snapshot.observedAt);
  const finished = stamp(snapshot.finishedAt);
  if (!Number.isFinite(start) || !Number.isFinite(observed)) throw new Error('Invalid snapshot timestamps');
  const identities = snapshot.identities.map(i => ({ ...i, at: stamp(i.createdAt), retired: stamp(i.retiredAt) }));
  const turns = snapshot.turns.map(t => ({ ...t, at: stamp(t.startedAt), end: stamp(t.startedAt) + t.durationMs }));
  const testResults = (snapshot.testResults || []).map(r => ({
    ...r, slot: r.agent, account: r.agent, time: stamp(r.at),
  }));
  // Missing numeric fields stay undefined (unknown); reported zero stays zero.
  const usage = (snapshot.usage || []).map(u => ({ ...u, time: stamp(u.at) }));
  // Log positions can shift as new events arrive. Distinguish even identical
  // timestamps within a lane, without depending on the replay/filter selection.
  const occurrences = new Map();
  const events = snapshot.events.map(e => {
    const record = JSON.stringify([e.at, e.slot, e.account, e.kind, e.label]);
    const occurrence = occurrences.get(record) || 0;
    occurrences.set(record, occurrence + 1);
    const acks = Array.isArray(e.acks) ? e.acks.map(a => ({
      ...a,
      deliveredAt: a.deliveredAt ? stamp(a.deliveredAt) : NaN,
      ackedAt: a.ackedAt ? stamp(a.ackedAt) : NaN,
    })) : [];
    return { ...e, acks, time: stamp(e.at), markerKey: `${record}:${occurrence}` };
  });
  let end = Math.max(start, Number.isFinite(finished) ? finished : observed);
  for (const i of identities) {
    if (Number.isFinite(i.at)) end = Math.max(end, i.at);
    if (Number.isFinite(i.retired)) end = Math.max(end, i.retired);
  }
  for (const t of turns) {
    const boundary = t.status === 'running' ? t.at : t.end;
    if (Number.isFinite(boundary)) end = Math.max(end, boundary);
  }
  for (const e of events) if (Number.isFinite(e.time)) end = Math.max(end, e.time);
  for (const u of usage) if (Number.isFinite(u.time)) end = Math.max(end, u.time);
  for (const r of testResults) if (Number.isFinite(r.time)) end = Math.max(end, r.time);
  return { ...snapshot, start, end, finished, identities, turns, events, usage, testResults };
}

function skillNameOf(identity) {
  return typeof identity?.skillName === 'string' ? identity.skillName.trim() : '';
}

function skillLabel(identity) {
  const name = skillNameOf(identity);
  return name ? `Skill · ${name}` : '';
}

function teamCounts(identities, turns, at) {
  const seen = new Set();
  const retired = new Set();
  const skill = new Set();
  for (const i of identities) {
    const key = identityKey(i.slot, i.account);
    if (skillNameOf(i)) skill.add(key);
    if (i.at > at || !Number.isFinite(i.at)) continue;
    if (skill.has(key)) continue;
    seen.add(key);
    if (i.retired <= at) retired.add(key);
  }
  // Older runs can have turn records without the corresponding identity log.
  for (const t of turns) {
    if (t.at > at) continue;
    const key = identityKey(t.slot, t.account);
    if (!skill.has(key)) seen.add(key);
  }
  return { active: seen.size - retired.size, total: seen.size };
}

function refreshChoices() {
  const choices = new Map([['', 'All agents']]);
  const numericOrder = (a, b) => a.localeCompare(b, undefined, { numeric: true });
  if (run.initialAgents) {
    const ids = new Set([...run.identities, ...run.turns].map(record => record.account));
    for (const u of run.usage || []) if (u.agent) ids.add(u.agent);
    for (const id of [...ids].sort(numericOrder)) choices.set(id, id);
  } else {
    const slots = new Set(Array.from({ length: run.workers }, (_, i) => `worker${i + 1}`));
    const accounts = new Map();
    for (const { slot, account, generation } of [...run.identities, ...run.turns, ...run.events]) {
      if (!slot) continue;
      slots.add(slot);
      if (!account || account === slot) continue;
      if (!accounts.has(slot)) accounts.set(slot, new Map());
      const group = accounts.get(slot);
      if (!group.has(account)) group.set(account, generation);
    }
    for (const slot of [...slots].sort(numericOrder)) {
      choices.set(slot, `${slot} · all generations`);
      for (const [account, generation] of accounts.get(slot) || []) {
        choices.set(identityKey(slot, account), generation ? `${account} · generation ${generation}` : account);
      }
    }
  }
  $('focus-label').textContent = run.initialAgents ? 'Focus agent' : 'Focus agent / slot';
  const focus = $('focus');
  if (focus.options.length === choices.size && [...focus.options].every(o => choices.get(o.value) === o.textContent)) return;
  const current = focus.value;
  focus.replaceChildren(...Array.from(choices, ([key, label]) => {
    const option = node('option', '', label);
    option.value = key;
    return option;
  }));
  focus.value = choices.has(current) ? current : '';
}

function turnState(turn) {
  if (turn.status === 'running' || position < turn.end) return ['open', 'Open'];
  if (turn.status === 'failed') return ['failed', 'Failed'];
  if (turn.status === 'completed') return ['complete', 'Completed'];
  return ['unknown', 'Unknown state'];
}

const eventActor = e => e.account || e.slot || 'Run';
const eventTitle = e => `${e.kind} · ${e.label}`;
const eventTime = e => `${iso(e.time).slice(0, 10)} ${clock(e.time)}`;

function positionEventPopover() {
  if (!openMarker) return;
  const rect = openMarker.button.getBoundingClientRect();
  const viewport = window.visualViewport;
  const root = document.documentElement;
  const x = viewport?.offsetLeft || 0;
  const y = viewport?.offsetTop || 0;
  const width = Math.min(viewport?.width ?? root.clientWidth, root.clientWidth);
  const height = Math.min(viewport?.height ?? root.clientHeight, root.clientHeight);
  const gap = 8;
  const below = y + height - rect.bottom - 2 * gap;
  const above = rect.top - y - 2 * gap;
  eventPopover.style.maxWidth = `${Math.max(0, width - 2 * gap)}px`;
  eventPopover.style.maxHeight = `${Math.max(0, Math.min(height - 2 * gap, Math.max(above, below, 128)))}px`;
  const box = eventPopover.getBoundingClientRect();
  const left = rect.left + (rect.width - box.width) / 2;
  const top = box.height <= below || below >= above ? rect.bottom + gap : rect.top - gap - box.height;
  eventPopover.style.left = `${Math.max(x + gap, Math.min(left, x + width - gap - box.width))}px`;
  eventPopover.style.top = `${Math.max(y + gap, Math.min(top, y + height - gap - box.height))}px`;
}

function fillEventPopover(event) {
  const title = node('strong', '', eventTitle(event));
  title.id = 'timeline-event-title';
  const time = node('time', 'mono', eventTime(event));
  time.dateTime = event.at;
  const meta = node('div', 'entry-meta');
  meta.append(node('span', '', eventActor(event)), time);
  eventPopover.replaceChildren(title, meta, node('p', 'entry-text', event.text || 'No recorded text.'));
}

function closeEventPopover(restoreFocus = true) {
  if (!openMarker) return;
  const { button } = openMarker;
  openMarker = null;
  button.setAttribute('aria-expanded', 'false');
  button.removeAttribute('aria-controls');
  if (restoreFocus && eventPopover.contains(document.activeElement)) button.focus({ preventScroll: true });
  eventPopover.remove();
}

function makeMarker(event) {
  const anchor = node('div', 'event-anchor');
  const button = node('button', 'event-dot');
  button.type = 'button';
  button.setAttribute('aria-label', `${eventTitle(event)} · ${eventActor(event)} · ${eventTime(event)}`);
  button.setAttribute('aria-expanded', 'false');
  anchor.append(button);
  const marker = { anchor, button, event };
  button.addEventListener('click', () => {
    if (openMarker === marker) {
      closeEventPopover();
      return;
    }
    closeEventPopover(false);
    openMarker = marker;
    button.setAttribute('aria-expanded', 'true');
    button.setAttribute('aria-controls', eventPopover.id);
    fillEventPopover(marker.event);
    anchor.append(eventPopover);
    eventPopover.scrollTop = 0;
    positionEventPopover();
  });
  return marker;
}

document.addEventListener('click', event => {
  if (openMarker && !openMarker.anchor.contains(event.target)) closeEventPopover();
});
document.addEventListener('keydown', event => {
  if (openMarker && event.key === 'Escape' && !event.defaultPrevented) {
    event.preventDefault();
    closeEventPopover();
  }
});
window.addEventListener('resize', positionEventPopover);
window.addEventListener('scroll', positionEventPopover, { passive: true });
window.visualViewport?.addEventListener('resize', positionEventPopover);
window.visualViewport?.addEventListener('scroll', positionEventPopover);

// Keep existing children in place on polling and replay, including the native
// button between keydown and keyup. Only insert, remove or move changed nodes.
function syncChildren(parent, children) {
  const keep = new Set(children);
  for (const child of [...parent.children]) if (!keep.has(child)) child.remove();
  let next = parent.firstChild;
  for (const child of children) {
    if (child === next) next = next.nextSibling;
    else if (child.parentNode === parent && parent.moveBefore) parent.moveBefore(child, next);
    else parent.insertBefore(child, next);
  }
}

function workingOnText(events, reviewer) {
  let claim = '';
  let claimTime = -Infinity;
  for (const event of events) {
    if (event.kind !== 'board' || event.label !== 'CLAIM' || !event.text) continue;
    const time = Number.isFinite(event.time) ? event.time : -Infinity;
    if (time >= claimTime) {
      claimTime = time;
      claim = event.text.replace(/^CLAIM(?:\s+|:\s*)/i, '').trim();
    }
  }
  if (claim) {
    const chars = Array.from(claim);
    return chars.length > 120 ? `${chars.slice(0, 119).join('')}…` : claim;
  }
  if (reviewer) return `Reviewing ${reviewer.requestId}`;
  return 'no claim recorded';
}

function makeLane(slot) {
  const row = node('div', 'lane');
  row.style.setProperty('--agent', agentColor(slot));
  const desc = node('div');
  const graph = node('div');
  const track = node('div', 'track');
  const decoration = node('div', 'track-decoration');
  decoration.setAttribute('aria-hidden', 'true');
  const markerLayer = node('div');
  const list = node('ol', 'turn-list');
  track.append(decoration, markerLayer);
  graph.append(track, list);
  row.append(desc, graph);
  return { row, desc, decoration, markerLayer, list, markers: new Map() };
}

function renderLanes(identities, turns, events) {
  const lanes = new Map();
  const reviewerByAgent = new Map((run.reviewers || []).map(reviewer => [reviewer.agent, reviewer]));
  const include = (slot, account) => {
    const key = identityKey(slot, account);
    if (!lanes.has(key)) lanes.set(key, { slot, account, turns: [], events: [] });
    return lanes.get(key);
  };
  identities.forEach(i => { include(i.slot, i.account).identity = i; });
  turns.forEach(t => include(t.slot, t.account).turns.push(t));
  events.forEach(e => {
    if (!e.slot) return;
    const lane = lanes.get(identityKey(e.slot, e.account));
    if (lane) lane.events.push(e);
  });
  if (!run.initialAgents) {
    const slots = new Set([...lanes.values()].map(lane => lane.slot));
    for (let i = 1; i <= run.workers; i++) {
      const slot = `worker${i}`;
      if (!slots.has(slot) && (!$('focus').value || $('focus').value === slot)) include(slot, '');
    }
  }
  const pct = time => `${Math.min(100, Math.max(0, 100 * (time - run.start) / (run.end - run.start || 1)))}%`;
  const container = $('lanes');
  const active = document.activeElement;
  const hadTimelineFocus = container.contains(active);
  const nextViews = new Map();
  const rows = [...lanes.values()].sort((a, b) => a.slot.localeCompare(b.slot, undefined, { numeric: true }) ||
    (a.identity?.generation || 0) - (b.identity?.generation || 0) || a.account.localeCompare(b.account)).map(lane => {
    const { slot, account, identity } = lane;
    const key = identityKey(slot, account);
    const view = laneViews.get(key) || makeLane(slot);
    nextViews.set(key, view);
    const { row, desc, decoration, markerLayer, list, markers } = view;
    const title = node('h3', 'lane-title');
    const label = account && account !== slot ? `${slot} / ${account}` : slot;
    title.append(node('span', 'agent-mark'), node('span', '', label));
    if (!run.initialAgents && identity?.generation) title.append(node('span', 'chip', `G${identity.generation}`));
    const skill = skillLabel(identity);
    if (skill) title.append(node('span', 'chip skill-chip', skill));
    const reviewer = reviewerByAgent.get(account);
    const failed = lane.turns.filter(t => turnState(t)[0] === 'failed').length;
    const open = lane.turns.filter(t => turnState(t)[0] === 'open').length;
    const retired = identity?.retired <= position;
    const summaryParts = !account ? ['Waiting for first record'] : [
      `${lane.turns.length} ${lane.turns.length === 1 ? 'turn' : 'turns'}`,
      retired ? 'Retired' : '', open ? `${open} open` : '', failed ? `${failed} failed` : '',
    ].filter(Boolean);
    if (reviewer) summaryParts.push(`Reviewer ${reviewer.requestId}: ${reviewerOutcomeText(reviewer)}`);
    const summary = summaryParts.join(' · ');
    const working = node('span', 'lane-working', `Working on: ${workingOnText(lane.events, reviewer)}`);
    working.title = working.textContent;
    desc.replaceChildren(title, working, node('span', 'lane-summary', summary));
    const bars = [];
    const entries = [];
    list.setAttribute('aria-label', `${label} turn intervals`);
    lane.turns.forEach(t => {
      const [style, word] = turnState(t);
      const end = style === 'open' ? position : t.end;
      const interval = node('span', `interval ${style}`);
      interval.style.left = pct(t.at);
      interval.style.width = `calc(${pct(end)} - ${pct(t.at)})`;
      interval.title = `Turn ${t.turn} · ${word} · ${clock(t.at)} → ${clock(end)}`;
      bars.push(interval);
      const entry = node('li', '', `#${t.turn} ${word} · ${clock(t.at)} → ${clock(end)}`);
      entry.dataset.state = style;
      entries.push(entry);
    });
    const cursor = node('span', 'cursor');
    cursor.style.left = pct(position);
    decoration.replaceChildren(...bars, cursor);
    list.replaceChildren(...entries);
    list.hidden = !entries.length;
    view.markers = new Map(lane.events.map(e => {
      const marker = markers.get(e.markerKey) || makeMarker(e);
      if (marker === openMarker && marker.event.text !== e.text) fillEventPopover(e);
      marker.event = e;
      marker.anchor.style.left = pct(e.time);
      return [e.markerKey, marker];
    }));
    syncChildren(markerLayer, [...view.markers.values()].map(marker => marker.anchor));
    return row;
  });
  laneViews = nextViews;
  syncChildren(container, rows.length ? rows : [empty('No agent activity at this point for this selection.')]);
  if (openMarker && !openMarker.button.isConnected) closeEventPopover(false);
  if (hadTimelineFocus && document.activeElement !== active) {
    (active.isConnected ? active : $('timeline-title')).focus({ preventScroll: true });
  }
  positionEventPopover();
}

function testResultStatusText(status) {
  return ({ passed: 'Passed', failed: 'Failed', error: 'Error', skipped: 'Skipped' })[status] || 'Unknown';
}

function testResultsUpTo(results, at) {
  return results.filter(r => Number.isFinite(r.time) && r.time <= at)
    .sort((a, b) => a.time - b.time || String(a.id || '').localeCompare(String(b.id || '')));
}

function testResultSummary(results) {
  const counts = { total: results.length, passed: 0, failed: 0, error: 0, skipped: 0 };
  for (const result of results) if (Object.hasOwn(counts, result.status) && result.status !== 'total') counts[result.status]++;
  const state = !counts.total ? 'unknown' : (counts.failed || counts.error ? 'failed' : 'passed');
  const parts = [`${counts.total} ${counts.total === 1 ? 'result' : 'results'}`];
  if (counts.failed) parts.push(`${counts.failed} failed`);
  if (counts.error) parts.push(`${counts.error} error`);
  if (counts.passed) parts.push(`${counts.passed} passed`);
  if (counts.skipped) parts.push(`${counts.skipped} skipped`);
  return { ...counts, state, text: counts.total ? parts.join(' · ') : 'No results yet' };
}

function renderTestResults(results, position) {
  const list = $('test-results');
  const status = $('test-results-status');
  const shown = testResultsUpTo(results, position);
  const summary = testResultSummary(shown);
  status.textContent = summary.text;
  status.dataset.state = summary.state;
  if (!shown.length) {
    list.replaceChildren(node('li', 'empty', 'No specialist test results at this point for this selection.'));
    return;
  }
  list.replaceChildren(...shown.map(result => {
    const item = node('li', 'test-result');
    item.dataset.status = result.status;
    item.style.setProperty('--agent', agentColor(result.agent));
    const headline = node('div', 'test-result-head');
    const badge = node('span', 'chip test-status', testResultStatusText(result.status));
    badge.dataset.state = result.status;
    headline.append(node('strong', '', result.suite), badge);
    const meta = node('div', 'entry-meta');
    const parts = [result.agent];
    if (result.role) parts.push(result.role);
    if (result.skill) parts.push(`skill ${result.skill}`);
    if (result.head) parts.push(result.head.slice(0, 12));
    if (result.id) parts.push(result.id);
    for (const part of parts) if (part) meta.append(node('span', '', part));
    const time = node('time', 'mono', clock(result.time));
    time.dateTime = result.at;
    meta.append(time);
    item.append(headline, meta);
    if (result.summary) item.append(node('p', 'entry-text', result.summary));
    if (result.artifact) item.append(node('p', 'muted test-result-artifact', `Artifact metadata: ${result.artifact}`));
    return item;
  }));
}

function usageRecordTotal(record) {
  if (record.totalTokens !== undefined && record.totalTokens !== null) return record.totalTokens;
  const parts = [record.inputTokens, record.outputTokens, record.cacheReadTokens, record.cacheWriteTokens]
    .filter(value => value !== undefined && value !== null);
  return parts.length ? parts.reduce((sum, value) => sum + value, 0) : undefined;
}

function summarizeUsage(records) {
  const summary = {
    records: 0, totalTokens: 0, costUsd: 0,
    knownTokenRecords: 0, unknownTokenRecords: 0,
    knownCostRecords: 0, unknownCostRecords: 0,
  };
  for (const record of records) {
    summary.records++;
    const total = usageRecordTotal(record);
    if (total === undefined) summary.unknownTokenRecords++;
    else { summary.totalTokens += total; summary.knownTokenRecords++; }
    if (record.costUsd === undefined || record.costUsd === null) summary.unknownCostRecords++;
    else { summary.costUsd += record.costUsd; summary.knownCostRecords++; }
  }
  return summary;
}

function usageAgentName(record) {
  return record.account || record.slot || record.agent || '';
}

function summarizeUsageCoverage(records, turns = []) {
  const summary = summarizeUsage(records);
  summary.turns = turns.length;
  const knownByTurn = new Map();
  for (const r of records) {
    if (!Number.isInteger(r.turn)) continue;
    const key = `${usageAgentName(r)}\n${r.turn}`;
    const coverage = knownByTurn.get(key) || { tokens: false, cost: false };
    if (usageRecordTotal(r) !== undefined) coverage.tokens = true;
    if (r.costUsd !== undefined && r.costUsd !== null) coverage.cost = true;
    knownByTurn.set(key, coverage);
  }
  summary.unknownTokenTurns = 0;
  summary.unknownCostTurns = 0;
  for (const t of turns) {
    const coverage = knownByTurn.get(`${usageAgentName(t)}\n${t.turn}`);
    if (!coverage?.tokens) summary.unknownTokenTurns++;
    if (!coverage?.cost) summary.unknownCostTurns++;
  }
  return summary;
}

function usageBreakdown(records, turns = [], identities = []) {
  const buckets = new Map();
  const bucket = agent => {
    if (!agent) return null;
    if (!buckets.has(agent)) buckets.set(agent, { agent, records: [], turns: [], sources: new Set(), models: new Set() });
    return buckets.get(agent);
  };
  for (const i of identities) bucket(usageAgentName(i));
  for (const t of turns) bucket(usageAgentName(t))?.turns.push(t);
  for (const r of records) {
    const b = bucket(r.agent);
    if (!b) continue;
    b.records.push(r);
    b.sources.add(r.source || 'unknown');
    b.models.add(r.model || 'unknown');
  }
  return [...buckets.values()].sort((a, b) => a.agent.localeCompare(b.agent, undefined, { numeric: true })).map(b => {
    const summary = summarizeUsageCoverage(b.records, b.turns);
    return {
      ...summary, agent: b.agent,
      sources: [...b.sources].sort(), models: [...b.models].sort(),
    };
  });
}

function usageMetricState(summary, metric) {
  const known = metric === 'tokens' ? summary.knownTokenRecords : summary.knownCostRecords;
  const unknown = metric === 'tokens'
    ? summary.unknownTokenRecords + (summary.unknownTokenTurns || 0)
    : summary.unknownCostRecords + (summary.unknownCostTurns || 0);
  if (known > 0 && unknown === 0) return 'known';
  if (known > 0) return 'partial';
  return 'unknown';
}

const formatCount = value => Number(value).toLocaleString('en-US');
const formatUsageUsd = value => {
  const number = Number(value);
  const digits = number === 0 || Math.abs(number) >= 0.01 ? 2 : 4;
  return `$${number.toFixed(digits)}`;
};

function formatUsageTokens(summary) {
  const state = usageMetricState(summary, 'tokens');
  if (state === 'unknown') return 'unknown';
  const value = formatCount(summary.totalTokens);
  return state === 'partial' ? `${value} + unknown` : value;
}

function formatUsageCost(summary) {
  const state = usageMetricState(summary, 'cost');
  if (state === 'unknown') return 'unknown';
  const value = formatUsageUsd(summary.costUsd);
  return state === 'partial' ? `${value} + unknown` : value;
}

function usageCoverageNote(summary, metric) {
  const state = usageMetricState(summary, metric);
  if (state === 'known') return 'complete';
  const unknownRecords = metric === 'tokens' ? summary.unknownTokenRecords : summary.unknownCostRecords;
  const unknownTurns = metric === 'tokens' ? (summary.unknownTokenTurns || 0) : (summary.unknownCostTurns || 0);
  const parts = [];
  if (unknownRecords) parts.push(`${unknownRecords} unknown ${unknownRecords === 1 ? 'record' : 'records'}`);
  if (unknownTurns) parts.push(`${unknownTurns} unknown ${unknownTurns === 1 ? 'turn' : 'turns'}`);
  return parts.length ? parts.join(', ') : 'unknown';
}

// Cumulative known usage over time. Unknown turns and records stay explicit
// at each point instead of being counted as zero. `at` is the replay cutoff;
// live mode passes no cutoff (Infinity) so freshly recorded rows appear.
function usageSeries(records, turns = [], at = Infinity) {
  const visibleRecords = records.filter(r => Number.isFinite(r.time) && r.time <= at);
  const visibleTurns = turns.filter(t => Number.isFinite(t.at) && t.at <= at);
  const times = new Map();
  for (const r of visibleRecords) times.set(r.time, r.at);
  for (const t of visibleTurns) times.set(t.at, t.startedAt || iso(t.at));
  const sorted = [...visibleRecords].sort((a, b) => a.time - b.time);
  const series = [];
  for (const time of [...times.keys()].sort((a, b) => a - b)) {
    const upToRecords = sorted.filter(r => r.time <= time);
    const upToTurns = visibleTurns.filter(t => t.at <= time);
    series.push({
      time, at: times.get(time),
      summary: summarizeUsageCoverage(upToRecords, upToTurns),
    });
  }
  return series;
}

function formatCompactTokens(value) {
  const number = Number(value);
  if (number >= 1e9) return `${(number / 1e9).toFixed(1)}B`;
  if (number >= 1e6) return `${(number / 1e6).toFixed(1)}M`;
  if (number >= 1e3) return `${(number / 1e3).toFixed(1)}k`;
  return formatCount(Math.round(number));
}

function usageChartBounds(series) {
  let maxTokens = 0;
  let maxCost = 0;
  for (const point of series) {
    maxTokens = Math.max(maxTokens, point.summary.totalTokens);
    maxCost = Math.max(maxCost, point.summary.costUsd);
  }
  return { maxTokens, maxCost };
}

function usageGapPoints(series) {
  const gaps = [];
  let previous = null;
  for (const point of series) {
    const unknown = point.summary.unknownTokenRecords + point.summary.unknownCostRecords +
      point.summary.unknownTokenTurns + point.summary.unknownCostTurns;
    const priorUnknown = previous
      ? previous.summary.unknownTokenRecords + previous.summary.unknownCostRecords +
        previous.summary.unknownTokenTurns + previous.summary.unknownCostTurns
      : 0;
    if (unknown > priorUnknown) gaps.push(point);
    previous = point;
  }
  return gaps;
}

function usageChart(series) {
  const width = 640, height = 260, left = 58, right = 58, top = 18, bottom = 36;
  const plotWidth = width - left - right;
  const plotHeight = height - top - bottom;
  const minTime = series[0].time;
  const maxTime = series[series.length - 1].time;
  const span = Math.max(1, maxTime - minTime);
  const xOf = time => left + (maxTime === minTime ? plotWidth / 2 : (time - minTime) / span * plotWidth);
  const yOf = (value, max) => top + plotHeight - (max > 0 ? value / max * plotHeight : 0);
  const { maxTokens, maxCost } = usageChartBounds(series);
  const svg = svgNode('svg', {
    class: 'usage-chart', viewBox: `0 0 ${width} ${height}`, role: 'img',
    'aria-label': `Cumulative usage over time: ${series.length} points. Latest: ${formatUsageTokens(series[series.length - 1].summary)} tokens, ${formatUsageCost(series[series.length - 1].summary)}.`,
  });

  const grid = svgNode('g', { class: 'usage-chart-grid', 'aria-hidden': 'true' });
  for (let i = 0; i <= 4; i++) {
    const fraction = 1 - i / 4;
    const y = top + plotHeight * (1 - fraction);
    grid.append(svgNode('line', { class: 'usage-gridline', x1: left, x2: left + plotWidth, y1: y, y2: y }));
    grid.append(svgNode('text', { class: 'usage-axis tokens', x: left - 8, y, 'text-anchor': 'end' }, formatCompactTokens(maxTokens * fraction)));
    grid.append(svgNode('text', { class: 'usage-axis cost', x: left + plotWidth + 8, y, 'text-anchor': 'start' }, formatUsageUsd(maxCost * fraction)));
  }
  const xTickCount = maxTime === minTime ? 1 : 4;
  for (let i = 0; i < xTickCount; i++) {
    const fraction = xTickCount === 1 ? 0.5 : i / (xTickCount - 1);
    const time = minTime + span * fraction;
    const x = left + plotWidth * fraction;
    grid.append(svgNode('line', { class: 'usage-gridline vertical', x1: x, x2: x, y1: top, y2: top + plotHeight }));
    grid.append(svgNode('text', { class: 'usage-axis time', x, y: height - 12, 'text-anchor': i === 0 && xTickCount > 1 ? 'start' : i === xTickCount - 1 && xTickCount > 1 ? 'end' : 'middle' }, iso(time).slice(11, 19)));
  }
  svg.append(grid);

  const pathFor = (metric, max) => {
    const known = metric === 'tokens' ? 'knownTokenRecords' : 'knownCostRecords';
    const value = metric === 'tokens' ? 'totalTokens' : 'costUsd';
    const points = series.filter(point => point.summary[known] > 0);
    if (!points.length) return '';
    return points.map((point, index) => `${index ? 'L' : 'M'}${xOf(point.time).toFixed(1)},${yOf(point.summary[value], max).toFixed(1)}`).join(' ');
  };
  const tokenPath = pathFor('tokens', maxTokens);
  const costPath = pathFor('cost', maxCost);
  if (tokenPath) svg.append(svgNode('path', { class: 'usage-line tokens', d: tokenPath }));
  if (costPath) svg.append(svgNode('path', { class: 'usage-line cost', d: costPath }));

  const latest = series[series.length - 1];
  if (tokenPath) {
    const dot = svgNode('circle', { class: 'usage-latest tokens', cx: xOf(latest.time), cy: yOf(latest.summary.totalTokens, maxTokens), r: 3 });
    dot.append(svgNode('title', {}, `Tokens at ${clock(latest.time)}: ${formatUsageTokens(latest.summary)}`));
    svg.append(dot);
  }
  if (costPath) {
    const dot = svgNode('circle', { class: 'usage-latest cost', cx: xOf(latest.time), cy: yOf(latest.summary.costUsd, maxCost), r: 3 });
    dot.append(svgNode('title', {}, `Cost at ${clock(latest.time)}: ${formatUsageCost(latest.summary)}`));
    svg.append(dot);
  }
  for (const gap of usageGapPoints(series)) {
    const marker = svgNode('circle', { class: 'usage-gap', cx: xOf(gap.time), cy: top + plotHeight + 8, r: 3 });
    marker.append(svgNode('title', {}, `Unknown usage or turn coverage recorded by ${clock(gap.time)}`));
    svg.append(marker);
  }
  return svg;
}

function inUsageFocus(record) {
  const key = $('focus').value;
  const name = usageAgentName(record);
  return !key || key === record.agent || key === name || key === identityKey(record.slot || name, name);
}

function renderUsage(records, turns, identities) {
  const overall = summarizeUsageCoverage(records, turns);
  const agents = usageBreakdown(records, turns, identities);
  const tokenState = usageMetricState(overall, 'tokens');
  const costState = usageMetricState(overall, 'cost');
  const coverage = $('usage-coverage');
  coverage.dataset.state = tokenState === 'known' && costState === 'known' ? 'known' : tokenState === 'unknown' && costState === 'unknown' ? 'unknown' : 'partial';
  coverage.textContent = coverage.dataset.state === 'known' ? 'Usage complete'
    : coverage.dataset.state === 'partial' ? 'Partial usage' : 'Usage unknown';

  const cards = [
    [formatUsageTokens(overall), `Tokens · ${usageCoverageNote(overall, 'tokens')}`, tokenState],
    [formatUsageCost(overall), `Cost · ${usageCoverageNote(overall, 'cost')}`, costState],
    [formatCount(overall.turns), `Turns recorded${overall.records ? ` · ${overall.records} usage ${overall.records === 1 ? 'record' : 'records'}` : ' · no usage recorded'}`, overall.turns ? 'known' : 'unknown'],
  ];
  $('usage-summary').replaceChildren(...cards.map(([value, label, state]) => {
    const card = node('div', 'usage-card');
    card.dataset.state = state;
    const strong = node('strong', 'mono', value);
    strong.dataset.state = state;
    card.append(strong, node('span', '', label));
    return card;
  }));

  const agentList = $('usage-agents');
  if (!agents.length) {
    agentList.replaceChildren(empty('No agents recorded for this selection at this point.'));
  } else {
    const rows = agents.map(a => {
      const row = node('div', 'usage-agent');
      row.style.setProperty('--agent', agentColor(a.agent));
      const tokenStateForAgent = usageMetricState(a, 'tokens');
      const costStateForAgent = usageMetricState(a, 'cost');
      const state = tokenStateForAgent === 'known' && costStateForAgent === 'known' ? 'known'
        : tokenStateForAgent === 'unknown' && costStateForAgent === 'unknown' ? 'unknown' : 'partial';
      row.dataset.state = state;
      const name = node('div', 'usage-agent-name');
      const detail = [`${a.turns} ${a.turns === 1 ? 'turn' : 'turns'}`];
      if (a.models.length) detail.push(a.models.join(', '));
      if (a.sources.length) detail.push(a.sources.join(', '));
      name.append(node('span', 'agent-mark'), node('strong', '', a.agent), node('span', 'muted', detail.join(' · ')));
      const tokens = node('span', 'usage-value mono', formatUsageTokens(a));
      tokens.dataset.state = tokenStateForAgent;
      tokens.title = `Tokens · ${usageCoverageNote(a, 'tokens')}`;
      const cost = node('span', 'usage-value mono', formatUsageCost(a));
      cost.dataset.state = costStateForAgent;
      cost.title = `Cost · ${usageCoverageNote(a, 'cost')}`;
      const chip = node('span', 'chip usage-chip', state === 'known' ? 'complete' : state === 'partial' ? 'partial unknown' : 'unknown');
      chip.dataset.state = state;
      row.append(name, tokens, cost, chip);
      return row;
    });
    agentList.replaceChildren(...rows);
  }

  const series = usageSeries(records, turns);
  const seriesEl = $('usage-series');
  if (!series.length) {
    seriesEl.replaceChildren(empty('No usage recorded for this selection at this point; usage is unknown.'));
    return;
  }
  const legend = node('div', 'usage-chart-legend');
  legend.append(node('span', 'usage-key tokens', 'Tokens (left)'), node('span', 'usage-key cost', 'Cost (right)'), node('span', 'usage-key gap', 'Coverage gap'));
  const caption = node('p', 'usage-chart-caption', 'Cumulative reported usage at the selected time. Each new record adds to the lines; the chart updates live while a turn is running and is cut off at replay time. Unknown records or turns are excluded from known totals and marked below the axis.');
  seriesEl.replaceChildren(legend, usageChart(series), caption);
}

function ackSummary(event, at) {
  const acks = event.acks || [];
  const acked = acks.filter(a => Number.isFinite(a.ackedAt) && a.ackedAt <= at);
  const delivered = acks.filter(a => Number.isFinite(a.deliveredAt) && a.deliveredAt <= at);
  const protocol = event.protocol || (event.to === 'team' ? 'broadcast' : 'a2a');
  if (protocol === 'broadcast') {
    return {
      state: acks.length === 0 ? 'none' : acked.length === acks.length ? 'acked' : acked.length ? 'partial' : 'pending',
      text: acks.length ? `Ack ${acked.length}/${acks.length}` : 'No recipients',
    };
  }
  const recipientName = event.to || (event.label || '').replace(/^To /, '');
  const ack = acked.find(a => a.account === recipientName);
  if (ack) return { state: 'acked', text: 'Acked' };
  const delivery = delivered.find(a => a.account === recipientName);
  if (delivery || delivered.length) return { state: 'delivered', text: 'Delivered' };
  return { state: 'pending', text: 'Pending' };
}

function messageMeta(event, time) {
  const meta = node('div', 'entry-meta message-meta');
  const route = node('span', 'message-route');
  const sender = node('span', 'message-agent');
  sender.append(node('span', 'agent-mark'), node('span', '', event.account || event.slot || 'Run'));
  const recipientName = event.to || event.label.replace(/^To /, '');
  route.append(sender, node('span', 'message-arrow', '→'), node('span', 'message-agent message-recipient', recipientName));
  const protocol = event.protocol || (recipientName === 'team' ? 'broadcast' : 'a2a');
  const protocolPill = node('span', 'msg-pill protocol', protocol);
  protocolPill.dataset.protocol = protocol;
  protocolPill.title = protocol === 'broadcast' ? 'Team broadcast message' : 'Direct agent-to-agent message';
  const acks = event.acks || [];
  const ack = ackSummary(event, position);
  const ackPill = node('span', 'msg-pill ack-pill');
  ackPill.dataset.ack = ack.state;
  ackPill.textContent = ack.text;
  const statusLines = acks.map(a => {
    if (Number.isFinite(a.ackedAt) && a.ackedAt <= position) return `${a.account}: acknowledged at ${clock(a.ackedAt)}`;
    if (Number.isFinite(a.deliveredAt) && a.deliveredAt <= position) return `${a.account}: delivered at ${clock(a.deliveredAt)}, not acknowledged`;
    return `${a.account}: not delivered at this point`;
  });
  ackPill.title = 'Acked means the recipient explicitly ran neil msg ack; Delivered means included in the recipient\'s next recorded turn.' + (statusLines.length ? ` · ${statusLines.join(' · ')}` : '');
  if (event.messageId) meta.title = `${event.messageId} · ${event.at}`;
  meta.append(route, protocolPill, ackPill, time);
  return meta;
}

const messageWindowMs = 60_000;
let messageSelection;
let messageMapSignature;
const messageRouteViews = new Map();
const seenMessages = new Set();

function messageRoute(event) {
  const from = event.account || event.slot;
  const to = event.to || event.label?.replace(/^To /, '');
  return from && to ? { from, to, key: JSON.stringify([from, to]) } : null;
}

function groupMessageRoutes(events, at) {
  const routes = new Map();
  for (const event of events) {
    if (event.kind !== 'message' || !(event.time <= at && event.time > at - messageWindowMs)) continue;
    const route = messageRoute(event);
    if (!route) continue;
    const existing = routes.get(route.key);
    if (existing) { existing.count++; existing.latest = Math.max(existing.latest, event.time); }
    else routes.set(route.key, { ...route, count: 1, latest: event.time });
  }
  return [...routes.values()].sort((a, b) => b.latest - a.latest || a.key.localeCompare(b.key));
}

function newMessageRoutes(events, seen, animate) {
  const routes = new Set();
  for (const event of events) {
    if (event.kind !== 'message') continue;
    const key = event.messageId || event.markerKey;
    if (!key || seen.has(key)) continue;
    seen.add(key);
    const route = messageRoute(event);
    if (animate && route) routes.add(route.key);
  }
  return routes;
}

function svgNode(tag, attributes = {}, text) {
  const el = document.createElementNS('http://www.w3.org/2000/svg', tag);
  for (const [key, value] of Object.entries(attributes)) el.setAttribute(key, value);
  if (text !== undefined) el.textContent = text;
  return el;
}

function mapButton(key, label, selection, className) {
  const el = svgNode('g', { class: className, role: 'button', tabindex: 0, 'aria-label': label, 'data-map-key': key });
  el.append(svgNode('title', {}, label));
  const activate = () => {
    messageSelection = messageSelection?.key === key ? undefined : { ...selection, key };
    render();
  };
  el.addEventListener('click', activate);
  el.addEventListener('keydown', event => {
    if (event.key !== 'Enter' && event.key !== ' ') return;
    event.preventDefault();
    activate();
  });
  return el;
}

function routeCurve(a, b) {
  if (a === b) {
    const bend = a.y < 180 ? 1 : -1;
    return { path: `M${a.x - 19},${a.y + bend * 32} c-63,${bend * 78} 101,${bend * 78} 38,0`, x: a.x, y: a.y + bend * 89 };
  }
  const distance = Math.hypot(b.x - a.x, b.y - a.y);
  const x = (b.x - a.x) / distance, y = (b.y - a.y) / distance;
  const start = { x: a.x + x * 40, y: a.y + y * 40 };
  const end = { x: b.x - x * 43, y: b.y - y * 43 };
  const midX = (start.x + end.x) / 2, midY = (start.y + end.y) / 2;
  const bend = Math.min(42, distance / 4);
  return { path: `M${start.x},${start.y} Q${midX + y * bend},${midY - x * bend} ${end.x},${end.y}`,
    x: midX + y * bend / 2, y: midY - x * bend / 2 };
}

function renderMessageMap(events) {
  const allRoutes = groupMessageRoutes(events, position);
  const routes = allRoutes.slice(0, 18);
  const agents = [...new Set(routes.flatMap(r => [r.from, r.to]))].filter(a => a !== 'team');
  agents.sort((a, b) => a.localeCompare(b, undefined, { numeric: true }));
  const signature = JSON.stringify(routes.map(({ key, count }) => [key, count]).sort());
  const svg = $('message-map');
  svg.toggleAttribute('hidden', !routes.length);
  const status = !routes.length ? 'No recent messages at this point.' : allRoutes.length > routes.length
    ? `Showing ${routes.length} of ${allRoutes.length} recent routes. The message list includes all routes.` : '';
  if ($('message-map-status').textContent !== status) $('message-map-status').textContent = status;
  if (messageMapSignature !== signature) {
    messageMapSignature = signature;
    const focused = svg.contains(document.activeElement) ? document.activeElement.dataset.mapKey : null;
    const positions = new Map(agents.map((agent, index) => {
      const angle = 2 * Math.PI * index / agents.length - Math.PI / 2;
      return [agent, { x: 380 + 300 * Math.cos(angle), y: 180 + 126 * Math.sin(angle) }];
    }));
    if (routes.some(r => r.from === 'team' || r.to === 'team')) positions.set('team', { x: 380, y: 180 });
    messageRouteViews.clear();
    for (const route of routes) {
      const label = `${route.from} → ${route.to}`;
      const team = route.to === 'team';
      const curve = routeCurve(positions.get(route.from), positions.get(route.to));
      const group = mapButton(route.key, `${label}: ${route.count} ${route.count === 1 ? 'message' : 'messages'}`, { route: route.key, label }, 'map-route');
      group.dataset.team = team;
      group.append(svgNode('path', { class: 'map-hit', d: curve.path }),
        svgNode('path', { class: 'map-line', d: curve.path, 'marker-end': `url(#message-${team ? 'team' : 'direct'}-tip)` }),
        svgNode('circle', { class: 'map-count', cx: curve.x, cy: curve.y, r: 12 }),
        svgNode('text', { x: curve.x, y: curve.y }, route.count));
      messageRouteViews.set(route.key, { group, path: curve.path });
    }
    $('message-map-routes').replaceChildren(...Array.from(messageRouteViews.values(), view => view.group));
    $('message-map-agents').replaceChildren(...Array.from(positions, ([agent, { x, y }]) => {
      const group = mapButton(`agent:${agent}`, `Filter messages involving ${agent}`, { agent, label: agent }, 'map-agent');
      group.append(svgNode('circle', { cx: x, cy: y, r: 38 }),
        svgNode('text', { x, y }, agent.length > 10 ? `${agent.slice(0, 9)}…` : agent));
      return group;
    }));
    if (focused) [...svg.querySelectorAll('[data-map-key]')].find(el => el.dataset.mapKey === focused)?.focus();
  }
  for (const el of svg.querySelectorAll('[data-map-key]')) el.setAttribute('aria-pressed', el.dataset.mapKey === messageSelection?.key);
  $('message-map-clear').disabled = !messageSelection;
  $('message-map-filter').textContent = messageSelection ? `Message list filtered to ${messageSelection.label}.` : '';
}

function animateMessageRoutes(keys) {
  for (const key of keys) {
    const view = messageRouteViews.get(key);
    if (!view) continue;
    view.group.querySelector('.map-pulse')?.remove();
    const pulse = svgNode('path', { class: 'map-pulse', d: view.path, pathLength: 100, 'aria-hidden': true });
    view.group.insertBefore(pulse, view.group.querySelector('.map-count'));
    setTimeout(() => pulse.remove(), 480);
  }
}

function inMessageSelection(event) {
  if (!messageSelection) return true;
  const route = messageRoute(event);
  return route && (messageSelection.route === route.key || messageSelection.agent === route.from || messageSelection.agent === route.to);
}

function renderEvents(events) {
  for (const [kind, title, noEvents] of eventKinds()) {
    const group = events.filter(e => e.kind === kind && (kind !== 'message' || inMessageSelection(e))).reverse();
    const signature = JSON.stringify(kind === 'message' ? [group, group.map(e => e.acks.map(a => [a.deliveredAt <= position, a.ackedAt <= position]))] : group);
    let panel = panels.get(kind);
    if (panel?.signature === signature) continue;
    if (!panel) {
      const section = node('section', 'panel');
      const heading = node('h3', '', title);
      heading.id = `heading-${kind}`;
      section.setAttribute('aria-labelledby', heading.id);
      const note = kind === 'message' ? node('p', 'muted panel-note', 'Sender → recipient. a2a is direct, broadcast is to the team. Ack means explicitly acknowledged with neil msg ack; Delivered means included in the recipient\'s next recorded turn; Pending means not delivered yet at this point.') : null;
      section.append(heading);
      if (note) section.append(note);
      $('events').append(section);
      panel = { section, heading, note };
      panels.set(kind, panel);
    }
    panel.signature = signature;
    panel.heading.replaceChildren(document.createTextNode(title), node('span', 'chip', group.length));
    if (!group.length) {
      panel.section.replaceChildren(panel.heading, ...(panel.note ? [panel.note] : []), empty(`${noEvents} for this selection at this point.`));
      panel.list = null;
      continue;
    }
    const list = node('ol', 'event-list');
    list.tabIndex = 0;
    list.setAttribute('aria-labelledby', panel.heading.id);
    for (const event of group) {
      const entry = node('li', 'entry');
      if (event.slot) entry.style.setProperty('--agent', agentColor(event.slot));
      const time = node('time', 'mono', clock(event.time));
      time.dateTime = event.at;
      time.title = event.at;
      let meta;
      if (event.kind === 'message') meta = messageMeta(event, time);
      else {
        meta = node('div', 'entry-meta');
        meta.append(node('strong', '', event.label), node('span', '', event.account || event.slot || 'Run'), time);
      }
      entry.append(meta);
      if (event.text) entry.append(node('p', 'entry-text', event.text));
      list.append(entry);
    }
    if (panel.list) {
      const scroll = panel.list.scrollTop;
      // Preserve keyboard focus when a new record updates a scrollable panel.
      panel.list.replaceChildren(...list.childNodes);
      panel.list.scrollTop = scroll;
    } else {
      panel.section.replaceChildren(panel.heading, ...(panel.note ? [panel.note] : []), list);
      panel.list = list;
    }
  }
}

function codeTime(value) {
  return typeof value === 'number' ? value : stamp(value);
}

// Pure replay helpers for the opt-in snapshot.code projection. They only
// inspect the snapshot; no repository or working-tree file is read here.
function codeVisibleCommits(commits, at) {
  if (!Array.isArray(commits)) return [];
  return commits.filter(commit => {
    const time = codeTime(commit?.at);
    return Number.isFinite(time) && time <= at;
  });
}

function codeVisibleBranches(branches, at) {
  if (!Array.isArray(branches)) return [];
  const visibleBranches = [];
  for (const branch of branches) {
    if (!branch || typeof branch !== 'object') continue;
    const allCommits = Array.isArray(branch.commits) ? branch.commits : [];
    const commits = codeVisibleCommits(allCommits, at);
    if (allCommits.length && !commits.length) continue;
    const partial = commits.length < allCommits.length;
    const authors = new Set(commits.map(commit => commit.author).filter(Boolean));
    const contributors = Array.isArray(branch.contributors)
      ? (partial && authors.size ? branch.contributors.filter(name => authors.has(name)) : branch.contributors)
      : [];
    visibleBranches.push({
      ...branch,
      commits,
      partial,
      files: partial ? [] : (Array.isArray(branch.files) ? branch.files : []),
      contributors,
    });
  }
  return visibleBranches;
}

function codeContributorsFor(contributors, commits, allCommits) {
  const list = Array.isArray(contributors) ? contributors.filter(item => item && typeof item === 'object') : [];
  if (!Array.isArray(allCommits) || allCommits.length === commits.length) return list;
  const authors = new Set(commits.map(commit => commit.author).filter(Boolean));
  const paths = new Set(commits.flatMap(commit => Array.isArray(commit.files) ? commit.files.map(file => file.path) : []));
  return list.filter(item => authors.has(item.name)).map(item => ({
    ...item,
    files: Array.isArray(item.files) ? item.files.filter(path => paths.has(path)) : [],
  }));
}

function codeAt(code, position, finished) {
  if (!code || typeof code !== 'object') return null;
  if (code.available !== true) {
    return { available: false, reason: typeof code.reason === 'string' ? code.reason : '' };
  }
  if (Number.isFinite(finished) && position < finished) {
    return { available: true, cutoff: true, truncated: Boolean(code.truncated) };
  }
  const allCommits = Array.isArray(code.commits)
    ? code.commits.filter(commit => commit && typeof commit === 'object') : [];
  const commits = codeVisibleCommits(allCommits, position);
  const allVisible = allCommits.length === 0 || commits.length === allCommits.length;
  const files = Array.isArray(code.files) ? code.files.filter(file => file && typeof file === 'object') : [];
  return {
    available: true,
    cutoff: false,
    truncated: Boolean(code.truncated),
    base: typeof code.base === 'string' ? code.base : '',
    head: typeof code.head === 'string' ? code.head : '',
    branch: typeof code.branch === 'string' ? code.branch : '',
    diff: allVisible && typeof code.diff === 'string' ? code.diff : '',
    files: allVisible ? files : [],
    filesOmitted: !allVisible,
    partial: !allVisible,
    commits,
    contributors: codeContributorsFor(code.contributors, commits, allCommits),
    branches: codeVisibleBranches(code.branches, position),
  };
}

function codeShortSha(sha) {
  return typeof sha === 'string' ? sha.slice(0, 12) : '';
}

function codeStatusLabel(status) {
  return ({ A: 'Added', M: 'Modified', D: 'Deleted' })[status] || (status || 'Changed');
}

function codeDiffLines(diff) {
  if (typeof diff !== 'string' || !diff) return [];
  return diff.split('\n').map(line => {
    let cls = 'diff-context';
    if (line.startsWith('diff --git') || line.startsWith('index ') ||
      line.startsWith('--- ') || line.startsWith('+++ ')) cls = 'diff-meta';
    else if (line.startsWith('@@')) cls = 'diff-hunk';
    else if (line.startsWith('+')) cls = 'diff-add';
    else if (line.startsWith('-')) cls = 'diff-del';
    return { text: line, cls };
  });
}

function codeFileList(files) {
  const list = node('ul', 'code-files');
  const usable = Array.isArray(files) ? files.filter(file => file && typeof file === 'object') : [];
  if (!usable.length) {
    list.append(node('li', 'empty', 'No committed files.'));
    return list;
  }
  for (const file of usable) {
    const item = node('li', 'code-file');
    const status = typeof file.status === 'string' ? file.status : '';
    const badge = node('span', 'chip code-file-status', codeStatusLabel(status));
    badge.dataset.status = status;
    item.append(badge, node('span', 'code-path mono', typeof file.path === 'string' ? file.path : ''));
    const counts = [];
    if (Number.isFinite(file.additions)) counts.push(`+${file.additions}`);
    if (Number.isFinite(file.deletions)) counts.push(`-${file.deletions}`);
    if (file.binary) counts.push('binary');
    if (counts.length) item.append(node('span', 'code-counts muted mono', counts.join(' ')));
    list.append(item);
  }
  return list;
}

function codeCommitRow(commit, includeFiles = true) {
  const item = node('li', 'code-commit');
  const head = node('div', 'code-commit-head');
  head.append(node('span', 'code-sha mono', codeShortSha(commit.sha)));
  head.append(node('strong', '', typeof commit.subject === 'string' ? commit.subject : ''));
  if (commit.merge) head.append(node('span', 'chip code-merge', 'Merge'));
  const meta = node('div', 'entry-meta');
  if (commit.author) meta.append(node('span', '', String(commit.author)));
  const time = codeTime(commit.at);
  if (Number.isFinite(time)) {
    const stampEl = node('time', 'mono', clock(time));
    stampEl.dateTime = iso(time);
    meta.append(stampEl);
  }
  item.append(head, meta);
  if (includeFiles && Array.isArray(commit.files) && commit.files.length) item.append(codeFileList(commit.files));
  return item;
}

function codeBranchList(branches) {
  const list = node('ul', 'code-branch-list');
  for (const branch of branches) {
    const item = node('li', 'code-branch');
    const head = node('div', 'code-branch-head');
    head.append(node('strong', 'mono', typeof branch.name === 'string' ? branch.name : 'branch'));
    if (branch.head) head.append(node('span', 'muted mono', codeShortSha(branch.head)));
    if (branch.main) head.append(node('span', 'chip', 'Main'));
    if (branch.merged) head.append(node('span', 'chip', 'Merged'));
    if (branch.partial) head.append(node('span', 'chip', 'Partial at selected time'));
    item.append(head);
    if (branch.contributors?.length) {
      item.append(node('p', 'muted code-branch-meta', `Contributors: ${branch.contributors.join(', ')}`));
    }
    if (branch.commits?.length) {
      const commits = node('ul', 'code-commit-list');
      for (const commit of branch.commits) commits.append(codeCommitRow(commit, false));
      item.append(commits);
    }
    if (branch.files?.length) item.append(codeFileList(branch.files));
    list.append(item);
  }
  if (!branches.length) list.append(node('li', 'empty', 'No committed branches recorded.'));
  return list;
}

function renderCode(code, position, finished) {
  const panel = $('code-panel');
  if (!panel) return;
  const view = codeAt(code, position, finished);
  if (!view) {
    panel.hidden = true;
    panel.replaceChildren();
    return;
  }
  panel.hidden = false;
  const head = node('div', 'panel-head');
  const titleBox = node('div');
  const heading = node('h2', '', 'Code & Git review');
  heading.id = 'code-title';
  titleBox.append(node('p', 'eyebrow', '07 / CODE & GIT · OPT-IN'), heading);
  const chip = node('span', 'chip', view.available === false ? 'Unavailable'
    : view.cutoff ? 'Cut off' : view.truncated ? 'Read-only · truncated' : 'Read-only');
  head.append(titleBox, chip);
  if (view.available === false) {
    panel.replaceChildren(head, node('p', 'muted hint', view.reason || 'Committed code is unavailable for this run.'));
    return;
  }
  if (view.cutoff) {
    panel.replaceChildren(head, node('p', 'muted hint', 'Committed code stays hidden until the replay reaches the recorded finish.'));
    return;
  }
  const children = [head];
  const summary = node('div', 'code-summary');
  const addSummary = (label, value, title) => {
    const item = node('span', 'code-summary-item');
    const strong = node('strong', '', value);
    if (title) strong.title = title;
    item.append(node('span', 'muted', label), strong);
    summary.append(item);
  };
  addSummary('Result branch', view.branch || 'none recorded');
  addSummary('Base', view.base ? codeShortSha(view.base) : 'unknown', view.base);
  addSummary('Head', view.head ? codeShortSha(view.head) : 'unknown', view.head);
  if (view.truncated) summary.append(node('span', 'chip', 'Truncated response'));
  children.push(summary);
  if (view.partial) {
    children.push(node('p', 'muted hint', 'Showing commits up to the selected time. The aggregate diff and file list appear once every committed change is included.'));
  }
  children.push(node('p', 'muted hint', 'Read-only view of committed objects from the run base and team main. No working-tree files, prompts, stdout, stderr, symlinks or uncommitted files are read.'));
  if (view.branches.length) {
    const section = node('div', 'code-section');
    section.append(node('h3', '', 'Branches'), codeBranchList(view.branches));
    children.push(section);
  }
  const commitList = node('ul', 'code-commit-list');
  for (const commit of view.commits) commitList.append(codeCommitRow(commit, true));
  if (!view.commits.length) commitList.append(node('li', 'empty', 'No committed changes at this point.'));
  const commitsSection = node('div', 'code-section');
  commitsSection.append(node('h3', '', 'Committed changes'), commitList);
  children.push(commitsSection);
  if (view.contributors.length) {
    const contributors = node('ul', 'code-contributors');
    for (const contributor of view.contributors) {
      const item = node('li', 'code-contributor');
      const count = Number.isFinite(contributor.commits) ? contributor.commits : 0;
      item.append(node('strong', '', typeof contributor.name === 'string' ? contributor.name : ''),
        node('span', 'muted', ` · ${count} ${count === 1 ? 'commit' : 'commits'}`));
      const files = Array.isArray(contributor.files) ? contributor.files.filter(path => typeof path === 'string') : [];
      if (files.length) item.append(node('span', 'code-contributor-files mono', files.join(', ')));
      contributors.append(item);
    }
    const section = node('div', 'code-section');
    section.append(node('h3', '', 'Contributors'), contributors);
    children.push(section);
  }
  if (!view.filesOmitted) {
    const filesSection = node('div', 'code-section');
    filesSection.append(node('h3', '', 'Files changed'), codeFileList(view.files));
    children.push(filesSection);
    const diffSection = node('div', 'code-section');
    diffSection.append(node('h3', '', 'Unified diff'));
    if (view.diff) {
      const pre = node('pre', 'code-diff');
      const lines = codeDiffLines(view.diff);
      lines.forEach((line, index) => {
        pre.append(node('span', `diff-line ${line.cls}`, line.text));
        if (index < lines.length - 1) pre.append(document.createTextNode('\n'));
      });
      diffSection.append(pre);
    } else {
      diffSection.append(node('p', 'empty', 'No committed diff recorded.'));
    }
    children.push(diffSection);
  }
  panel.replaceChildren(...children);
}

function runStatusText(run, position) {
  if (position < run.finished) return 'Before recorded finish';
  switch (run.status) {
    case 'running': return 'Run marked running';
    case 'failed': return 'Run failed';
    case 'completed': {
      const parts = ['Run completed'];
      if (run.resultBranch) parts.push(`Branch: ${run.resultBranch}`);
      if (run.pullRequestUrl) parts.push(`PR: ${run.pullRequestUrl}`);
      return parts.join(' · ');
    }
    default: return 'Run state unknown';
  }
}

function render() {
  const { start, end, finished } = run;
  $('run-name').textContent = run.name || 'Agent activity';
  const limitLabel = run.agentLimitMode === 'concurrent' ? 'concurrent agent limit' : 'lifetime agent budget';
  const team = run.initialAgents
    ? `${run.initialAgents} initial · ${run.maxAgents} ${limitLabel}`
    : `${run.workers} configured ${run.workers === 1 ? 'slot' : 'slots'}`;
  $('run-meta').textContent = `Local run · read-only · ${team}${run.base ? ` · base ${run.base.slice(0, 12)}` : ''}`;
  $('run-meta').title = run.base || '';
  const status = $('run-status');
  status.dataset.state = position < finished ? 'historical' : run.status;
  status.textContent = runStatusText(run, position);
  $('mode').textContent = follow ? 'Following latest' : playing ? 'Playing replay' : 'Replay paused';
  $('play').textContent = playing ? 'Pause replay' : 'Play replay';
  $('play').disabled = end === start;
  $('scrub').max = end - start;
  $('scrub').disabled = end === start;
  $('scrub').value = Math.floor(position - start);
  $('scrub').setAttribute('aria-valuetext', `${elapsed(position - start)} elapsed, ${clock(position)}`);
  $('start-time').textContent = `START ${clock(start)}`;
  $('end-time').textContent = `LATEST ${clock(end)}`;
  $('selected-time').dateTime = iso(position);
  $('selected-time').textContent = `${elapsed(position - start)} elapsed · ${iso(position).slice(0, 10)} ${clock(position)}`;
  const identities = run.identities.filter(i => i.at <= position && inFocus(i));
  const turns = run.turns.filter(t => t.at <= position && inFocus(t));
  const events = run.events.filter(e => e.time <= position && inFocus(e));
  const received = $('focus').value ? run.events.filter(e => e.kind === 'message' && e.time <= position &&
    !inFocus(e) && messageRoute(e)?.to === $('focus').value) : [];
  const coordination = received.length ? [...events, ...received].sort((a, b) => a.time - b.time) : events;
  const usage = run.usage.filter(u => Number.isFinite(u.time) && u.time <= position && inUsageFocus(u));
  const testResults = run.testResults.filter(r => r.time <= position && inFocus(r));
  const { active, total } = teamCounts(run.identities, run.turns, position);
  const metrics = [['Team active at selected time', active], ['Team total by selected time', total], ['Turns started', turns.length],
    ['Failed turns', turns.filter(t => turnState(t)[0] === 'failed').length],
    ['Test results', testResults.length],
    ...eventKinds().map(([kind, title]) => [title, events.filter(e => e.kind === kind).length])];
  $('metrics').replaceChildren(...metrics.map(([label, count]) => {
    const card = node('div', 'metric');
    card.append(node('strong', '', count), node('span', '', label));
    return card;
  }));
  renderLanes(identities, turns, events);
  renderTestResults(testResults, position);
  renderUsage(usage, turns, identities);
  renderMessageMap(coordination);
  renderEvents(coordination);
  renderCode(run.code, position, finished);
}

function frame(now) {
  if (!playing) return;
  if (lastFrame && now - lastFrame < 100) {
    animation = requestAnimationFrame(frame);
    return;
  }
  if (lastFrame) position = Math.min(run.end, position + (now - lastFrame) * Number($('speed').value));
  lastFrame = now;
  if (position === run.end) playing = false;
  render();
  if (playing) animation = requestAnimationFrame(frame);
}

function pause() {
  playing = false;
  cancelAnimationFrame(animation);
}

function seek(offset) {
  follow = false;
  pause();
  position = Math.max(run.start, Math.min(run.end, run.start + offset));
  render();
}

$('play').addEventListener('click', () => {
  follow = false;
  if (playing) pause();
  else {
    playing = true;
    if (position === run.end) position = run.start;
    lastFrame = 0;
    animation = requestAnimationFrame(frame);
  }
  render();
});
$('latest').addEventListener('click', () => {
  follow = true;
  pause();
  position = run.end;
  render();
});
$('scrub').addEventListener('input', () => seek(Number($('scrub').value)));
$('scrub').addEventListener('keydown', event => {
  const increments = { ArrowRight: 1, ArrowUp: 1, ArrowLeft: -1, ArrowDown: -1, PageUp: 10, PageDown: -10 };
  if (event.key === 'Home' || event.key === 'End') {
    event.preventDefault();
    seek(event.key === 'Home' ? 0 : run.end - run.start);
  } else if (increments[event.key]) {
    event.preventDefault();
    const step = Math.max(1, Math.round((run.end - run.start) / 100));
    seek(position - run.start + step * increments[event.key]);
  }
});
$('focus').addEventListener('change', () => { messageSelection = undefined; render(); });
$('message-map-clear').addEventListener('click', () => { messageSelection = undefined; render(); });

function notice(text, isError) {
  const el = $('notice');
  if (el.textContent !== text) el.textContent = text;
  el.dataset.error = isError;
  el.hidden = !text;
}

async function poll() {
  try {
    const response = await fetch('/api/run', { cache: 'no-store', signal: AbortSignal.timeout(6000) });
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    const next = prepare(await response.json());
    const pulses = newMessageRoutes(next.events, seenMessages, Boolean(run && follow));
    run = next;
    if (follow) position = run.end;
    else position = Math.max(run.start, Math.min(run.end, position));
    refreshChoices();
    render();
    $('dashboard').hidden = false;
    if (follow) animateMessageRoutes(pulses);
    notice('', false);
  } catch {
    notice(run ? 'Refresh failed. Showing the last loaded data; retrying…' : 'Could not load the run snapshot. Retrying…', true);
  } finally {
    setTimeout(poll, 1500);
  }
}

poll();
