'use strict';

const $ = id => document.getElementById(id);
const legacyKinds = [
  ['board', 'Context', 'No context entries yet'],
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
const palette = ['#75d58d', '#b9afff', '#91baff', '#f9bb80', '#eba8d0', '#bedb8b'];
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
let openMarker;
let eventToastTimer;
const eventToast = node('div', 'event-toast');
eventToast.id = 'timeline-event-toast';
eventToast.setAttribute('role', 'status');
eventToast.setAttribute('aria-live', 'polite');
eventToast.setAttribute('aria-atomic', 'true');
let activityTab = 'turns';
let deliveryTab = 'code';
let messageTab = 'messages';
let laneViews = new Map();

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
  const code = snapshot.code;
  if (code && code.available === true) {
    for (const commit of Array.isArray(code.commits) ? code.commits : []) {
      const time = stamp(commit?.at);
      if (Number.isFinite(time)) end = Math.max(end, time);
    }
    for (const branch of Array.isArray(code.branches) ? code.branches : []) {
      for (const commit of Array.isArray(branch?.commits) ? branch.commits : []) {
        const time = stamp(commit?.at);
        if (Number.isFinite(time)) end = Math.max(end, time);
      }
    }
    for (const edit of Array.isArray(code.liveEdits) ? code.liveEdits : []) {
      const time = stamp(edit?.updatedAt);
      if (Number.isFinite(time)) end = Math.max(end, time);
    }
  }
  return { ...snapshot, start, end, observed, finished, identities, turns, events, usage, testResults };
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

const eventToastDurationMs = 7000;

function fillEventToast(event) {
  eventToast.style.setProperty('--agent', event.slot ? agentColor(event.slot) : '');
  eventToast.replaceChildren(eventEntryMeta(event), eventCodeText(event.text || 'No recorded text.'));
}

function positionEventToast() {
  if (!openMarker || !eventToast.isConnected) return;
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
  eventToast.style.maxWidth = `${Math.max(0, width - 2 * gap)}px`;
  eventToast.style.maxHeight = `${Math.max(0, Math.min(height - 2 * gap, Math.max(above, below, 128)))}px`;
  const box = eventToast.getBoundingClientRect();
  const left = rect.left + (rect.width - box.width) / 2;
  const top = box.height <= below || below >= above ? rect.bottom + gap : rect.top - gap - box.height;
  eventToast.style.left = `${Math.max(x + gap, Math.min(left, x + width - gap - box.width))}px`;
  eventToast.style.top = `${Math.max(y + gap, Math.min(top, y + height - gap - box.height))}px`;
}

function closeEventToast(restoreFocus = true) {
  clearTimeout(eventToastTimer);
  eventToastTimer = null;
  if (!openMarker) return;
  const { button } = openMarker;
  openMarker = null;
  button.setAttribute('aria-expanded', 'false');
  button.removeAttribute('aria-controls');
  if (restoreFocus && eventToast.contains(document.activeElement)) button.focus({ preventScroll: true });
  eventToast.remove();
}

function showEventToast(marker) {
  if (openMarker === marker) {
    closeEventToast();
    return;
  }
  closeEventToast(false);
  openMarker = marker;
  marker.button.setAttribute('aria-expanded', 'true');
  marker.button.setAttribute('aria-controls', eventToast.id);
  fillEventToast(marker.event);
  document.body.append(eventToast);
  positionEventToast();
  clearTimeout(eventToastTimer);
  eventToastTimer = setTimeout(() => closeEventToast(false), eventToastDurationMs);
}

function makeMarker(event) {
  const anchor = node('div', 'event-anchor');
  const button = node('button', 'event-dot');
  button.type = 'button';
  button.setAttribute('aria-label', `${eventTitle(event)} · ${eventActor(event)} · ${eventTime(event)}`);
  button.setAttribute('aria-expanded', 'false');
  button.title = `${eventTitle(event)} · ${eventActor(event)} · ${eventTime(event)}`;
  anchor.append(button);
  const marker = { anchor, button, event };
  button.addEventListener('click', clickEvent => {
    clickEvent.stopPropagation();
    showEventToast(marker);
  });
  return marker;
}

document.addEventListener('click', event => {
  if (openMarker && !openMarker.anchor.contains(event.target) && !eventToast.contains(event.target)) closeEventToast(false);
});
document.addEventListener('keydown', event => {
  if (openMarker && event.key === 'Escape' && !event.defaultPrevented) {
    event.preventDefault();
    closeEventToast();
  }
});
window.addEventListener('resize', positionEventToast);
window.addEventListener('scroll', positionEventToast, { passive: true });
window.visualViewport?.addEventListener('resize', positionEventToast);
window.visualViewport?.addEventListener('scroll', positionEventToast);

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

function workingOnLabel(events, reviewer, retired) {
  if (reviewer && (retired || reviewer.outcome)) return '';
  const text = workingOnText(events, reviewer);
  return `${retired ? 'Worked on' : 'Working on'}: ${text}`;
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
    const workingText = workingOnLabel(lane.events, reviewer, retired);
    const working = workingText ? node('span', 'lane-working', workingText) : null;
    if (working) working.title = working.textContent;
    desc.replaceChildren(title, ...(working ? [working] : []), node('span', 'lane-summary', summary));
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
      marker.event = e;
      marker.anchor.style.left = pct(e.time);
      marker.button.setAttribute('aria-label', `${eventTitle(e)} · ${eventActor(e)} · ${eventTime(e)}`);
      marker.button.title = `${eventTitle(e)} · ${eventActor(e)} · ${eventTime(e)}`;
      if (marker === openMarker) fillEventToast(e);
      return [e.markerKey, marker];
    }));
    syncChildren(markerLayer, [...view.markers.values()].map(marker => marker.anchor));
    return row;
  });
  laneViews = nextViews;
  syncChildren(container, rows.length ? rows : [empty('No agent activity at this point for this selection.')]);
  if (openMarker && !openMarker.button.isConnected) closeEventToast(false);
  if (hadTimelineFocus && document.activeElement !== active) {
    (active.isConnected ? active : $('timeline-title')).focus({ preventScroll: true });
  }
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
  seriesEl.replaceChildren(legend, usageChart(series));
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

function messageRoute(event) {
  const from = event.account || event.slot;
  const to = event.to || event.label?.replace(/^To /, '');
  return from && to ? { from, to, key: JSON.stringify([from, to]) } : null;
}

function messageExchangeData(events, at = Infinity) {
  const messages = [];
  for (const event of events) {
    if (event.kind !== 'message' || !Number.isFinite(event.time) || event.time > at) continue;
    const route = messageRoute(event);
    if (!route) continue;
    messages.push({
      ...route, time: event.time, at: event.at,
      text: event.text || '',
      protocol: event.protocol || (route.to === 'team' ? 'broadcast' : 'a2a'),
    });
  }
  messages.sort((a, b) => a.time - b.time);
  const participants = [...new Set(messages.flatMap(message => [message.from, message.to]))]
    .sort((a, b) => a.localeCompare(b, undefined, { numeric: true }));
  return { messages, participants };
}

function svgNode(tag, attributes = {}, text) {
  const el = document.createElementNS('http://www.w3.org/2000/svg', tag);
  for (const [key, value] of Object.entries(attributes)) el.setAttribute(key, value);
  if (text !== undefined) el.textContent = text;
  return el;
}

function messageZigzag(input) {
  const { messages, participants } = messageExchangeData(input);
  if (!messages.length) return empty('No messages for this selection at this point.');
  const width = 760, left = 96, right = 24, top = 26, bottom = 34, rowHeight = 42;
  const plotWidth = width - left - right;
  const plotHeight = Math.max(1, participants.length) * rowHeight;
  const height = top + plotHeight + bottom;
  const xOfIndex = index => left + (messages.length === 1 ? plotWidth / 2 : index / (messages.length - 1) * plotWidth);
  const yOf = name => top + participants.indexOf(name) * rowHeight + rowHeight / 2;
  const svg = svgNode('svg', {
    class: 'message-zigzag-chart', viewBox: `0 0 ${width} ${height}`, role: 'img',
    'aria-label': `Message exchange: ${messages.length} ${messages.length === 1 ? 'message' : 'messages'} in recorded order between ${participants.length} ${participants.length === 1 ? 'participant' : 'participants'}.`,
  });
  const defs = svgNode('defs', {});
  for (const [id, className] of [['message-zigzag-direct-tip', 'message-zigzag-arrow-direct'], ['message-zigzag-broadcast-tip', 'message-zigzag-arrow-broadcast']]) {
    const marker = svgNode('marker', { id, markerWidth: 10, markerHeight: 10, refX: 9, refY: 5, orient: 'auto', markerUnits: 'userSpaceOnUse' });
    marker.append(svgNode('path', { d: 'M2 2L9 5L2 8Z', class: className }));
    defs.append(marker);
  }
  svg.append(defs);

  const grid = svgNode('g', { class: 'message-zigzag-grid-group', 'aria-hidden': 'true' });
  for (const name of participants) {
    const y = yOf(name);
    grid.append(svgNode('line', { class: 'message-zigzag-grid', x1: left, x2: left + plotWidth, y1: y, y2: y }));
    grid.append(svgNode('text', { class: 'message-zigzag-agent', x: left - 10, y, 'text-anchor': 'end', 'dominant-baseline': 'middle' }, name.length > 12 ? `${name.slice(0, 11)}…` : name));
  }
  const tickCount = messages.length === 1 ? 1 : 4;
  for (let i = 0; i < tickCount; i++) {
    const index = tickCount === 1 ? 0 : Math.round(i / (tickCount - 1) * (messages.length - 1));
    const x = xOfIndex(index);
    grid.append(svgNode('line', { class: 'message-zigzag-grid vertical', x1: x, x2: x, y1: top, y2: top + plotHeight }));
    grid.append(svgNode('text', {
      class: 'message-zigzag-time', x, y: height - 12,
      'text-anchor': tickCount > 1 && i === 0 ? 'start' : tickCount > 1 && i === tickCount - 1 ? 'end' : 'middle',
    }, `#${index + 1}`));
  }
  svg.append(grid);

  const points = messages.map((message, index) => {
    const x = xOfIndex(index);
    const edgeOffset = Math.min(5, Math.max(2, plotWidth / Math.max(18, messages.length * 2)));
    return {
      message, x1: Math.max(left, x - edgeOffset), x2: Math.min(left + plotWidth, x + edgeOffset),
      yFrom: yOf(message.from), yTo: yOf(message.to),
    };
  });
  const links = svgNode('g', { class: 'message-zigzag-links', 'aria-hidden': 'true' });
  for (let i = 1; i < points.length; i++) {
    links.append(svgNode('line', {
      class: 'message-zigzag-link', x1: points[i - 1].x2, y1: points[i - 1].yTo,
      x2: points[i].x1, y2: points[i].yFrom,
    }));
  }
  svg.append(links);

  const layer = svgNode('g', { class: 'message-zigzag-messages' });
  for (const point of points) {
    const message = point.message;
    const team = message.to === 'team';
    const group = svgNode('g', { class: `message-zigzag-message ${team ? 'broadcast' : 'direct'}` });
    group.append(svgNode('title', {}, `${message.from} → ${message.to} · ${clock(message.time)}${message.text ? ` · ${message.text}` : ''}`));
    group.append(svgNode('line', {
      class: 'message-zigzag-edge', x1: point.x1, y1: point.yFrom, x2: point.x2, y2: point.yTo,
      'marker-end': `url(#message-zigzag-${team ? 'broadcast' : 'direct'}-tip)`,
    }));
    group.append(svgNode('circle', { class: 'message-zigzag-node', cx: point.x1, cy: point.yFrom, r: 2.8 }));
    group.append(svgNode('circle', { class: 'message-zigzag-node', cx: point.x2, cy: point.yTo, r: 3.2 }));
    layer.append(group);
  }
  svg.append(layer);

  const wrap = node('div', 'message-zigzag');
  const legend = node('div', 'message-zigzag-legend');
  legend.append(node('span', 'message-zigzag-key direct', 'Direct message'), node('span', 'message-zigzag-key broadcast', 'Team broadcast'));
  wrap.append(legend, svg);
  return wrap;
}

function applyPanelTab(panel) {
  for (const view of panel.tabs) {
    const selected = view.key === panel.active;
    view.button.setAttribute('aria-selected', selected ? 'true' : 'false');
    view.button.tabIndex = selected ? 0 : -1;
    view.body.hidden = !selected;
  }
}

function createTabbedPanel({ key, headingId, eyebrow, ariaLabel, tabs, active, onSelect }) {
  const section = node('section', 'panel merge-code-panel');
  section.setAttribute('aria-labelledby', headingId);
  const head = node('div', 'panel-head');
  const titleBox = node('div');
  const heading = node('p', 'eyebrow', eyebrow);
  heading.id = headingId;
  titleBox.append(heading);
  const tablist = node('div', 'merge-tabs');
  tablist.setAttribute('role', 'tablist');
  tablist.setAttribute('aria-label', ariaLabel);
  const views = [];
  for (const tab of tabs) {
    const button = node('button', 'merge-tab');
    button.type = 'button';
    button.id = tab.tabId;
    button.setAttribute('role', 'tab');
    button.setAttribute('aria-controls', tab.panelId);
    let chip = null;
    if (tab.counted) {
      button.append(document.createTextNode(`${tab.label} `));
      chip = node('span', 'chip', '0');
      button.append(chip);
    } else {
      button.textContent = tab.label;
    }
    const body = node('div', tab.bodyClass || 'merge-tab-panel');
    body.id = tab.panelId;
    body.setAttribute('role', 'tabpanel');
    body.setAttribute('aria-labelledby', tab.tabId);
    views.push({ ...tab, button, chip, body, list: null });
    tablist.append(button);
  }
  head.append(titleBox, tablist);
  section.append(head, ...views.map(view => view.body));
  $('events').append(section);
  const panel = { key, section, heading, tablist, tabs: views, active, onSelect: onSelect || (() => {}), signature: null };
  for (const view of views) {
    view.button.addEventListener('click', () => {
      panel.active = view.key;
      panel.onSelect(view.key);
      render();
    });
  }
  tablist.addEventListener('keydown', event => {
    if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return;
    event.preventDefault();
    const index = Math.max(0, panel.tabs.findIndex(view => view.key === panel.active));
    let next = index;
    if (event.key === 'ArrowRight') next = (index + 1) % panel.tabs.length;
    else if (event.key === 'ArrowLeft') next = (index - 1 + panel.tabs.length) % panel.tabs.length;
    else if (event.key === 'Home') next = 0;
    else next = panel.tabs.length - 1;
    panel.active = panel.tabs[next].key;
    panel.onSelect(panel.active);
    applyPanelTab(panel);
    render();
    panel.tabs[next].button.focus();
  });
  applyPanelTab(panel);
  return panel;
}

function eventCodeText(text) {
  const body = node('p', 'entry-text');
  body.append(node('code', '', text));
  return body;
}

function eventEntryMeta(event) {
  const time = node('time', 'mono', clock(event.time));
  time.dateTime = event.at;
  time.title = event.at;
  if (event.kind === 'message') return messageMeta(event, time);
  const meta = node('div', 'entry-meta');
  meta.append(node('span', 'msg-pill event-type', event.label), node('span', '', eventActor(event)), time);
  return meta;
}

function eventEntry(event) {
  const entry = node('li', 'entry');
  if (event.slot) entry.style.setProperty('--agent', agentColor(event.slot));
  entry.append(eventEntryMeta(event));
  if (event.text) entry.append(eventCodeText(event.text));
  return entry;
}

function renderTabEventList(view, group, noEvents) {
  if (!group.length) {
    view.list = null;
    view.body.replaceChildren(empty(`${noEvents} for this selection at this point.`));
    return;
  }
  const list = node('ol', 'event-list');
  list.tabIndex = 0;
  list.setAttribute('aria-labelledby', view.tabId);
  for (const event of group) list.append(eventEntry(event));
  if (view.list) {
    const scroll = view.list.scrollTop;
    view.list.replaceChildren(...list.childNodes);
    view.list.scrollTop = scroll;
  } else {
    view.body.replaceChildren(list);
    view.list = list;
  }
}

function renderDeliveryPanel(reviews, merges, reviewNoEvents, mergeNoEvents, signature) {
  let panel = panels.get('delivery');
  if (!panel) {
    panel = createTabbedPanel({
      key: 'delivery', headingId: 'heading-delivery', eyebrow: 'DELIVERY', ariaLabel: 'Delivery views',
      active: deliveryTab, onSelect: key => { deliveryTab = key; },
      tabs: [
        { key: 'code', label: 'Code & Git', tabId: 'delivery-tab-code', panelId: 'code-panel', counted: false, bodyClass: 'code-tab-panel' },
        { key: 'reviews', label: 'Reviews', tabId: 'delivery-tab-reviews', panelId: 'delivery-reviews-panel', counted: true, bodyClass: 'merge-tab-panel' },
        { key: 'merges', label: 'Merges', tabId: 'delivery-tab-merges', panelId: 'delivery-merges-panel', counted: true, bodyClass: 'merge-tab-panel' },
      ],
    });
    panels.set('delivery', panel);
  }
  panel.active = deliveryTab;
  applyPanelTab(panel);
  if (panel.signature === signature) return;
  panel.signature = signature;
  const views = new Map(panel.tabs.map(view => [view.key, view]));
  views.get('reviews').chip.textContent = String(reviews.length);
  views.get('merges').chip.textContent = String(merges.length);
  renderTabEventList(views.get('reviews'), reviews, reviewNoEvents);
  renderTabEventList(views.get('merges'), merges, mergeNoEvents);
}

function renderTeamPanel(recruitments, noEvents, signature) {
  let panel = panels.get('team');
  if (!panel) {
    const section = node('section', 'panel merge-code-panel');
    section.setAttribute('aria-labelledby', 'heading-team');
    const head = node('div', 'panel-head');
    const titleBox = node('div');
    const heading = node('p', 'eyebrow');
    heading.id = 'heading-team';
    titleBox.append(heading);
    head.append(titleBox);
    const body = node('div', 'merge-tab-panel');
    section.append(head, body);
    $('events').append(section);
    panel = { signature: null, section, heading, body, list: null };
    panels.set('team', panel);
  }
  if (panel.signature === signature) return;
  panel.signature = signature;
  panel.heading.replaceChildren(document.createTextNode('TEAM / RECRUITMENT'), node('span', 'chip', String(recruitments.length)));
  if (!recruitments.length) {
    panel.list = null;
    panel.body.replaceChildren(empty(`${noEvents} for this selection at this point.`));
    return;
  }
  const list = node('ol', 'event-list');
  list.tabIndex = 0;
  list.setAttribute('aria-labelledby', 'heading-team');
  for (const event of recruitments) list.append(eventEntry(event));
  if (panel.list) {
    const scroll = panel.list.scrollTop;
    panel.list.replaceChildren(...list.childNodes);
    panel.list.scrollTop = scroll;
  } else {
    panel.body.replaceChildren(list);
    panel.list = list;
  }
}

function renderMessagePanel(group, noEvents, signature) {
  let panel = panels.get('message');
  if (!panel) {
    panel = createTabbedPanel({
      key: 'message', headingId: 'heading-message', eyebrow: 'MESSAGES', ariaLabel: 'Message views',
      active: messageTab, onSelect: key => { messageTab = key; },
      tabs: [
        { key: 'messages', label: 'Messages', tabId: 'message-tab-messages', panelId: 'message-messages-panel', counted: true, bodyClass: 'merge-tab-panel' },
        { key: 'diagram', label: 'Diagram', tabId: 'message-tab-diagram', panelId: 'message-diagram-panel', counted: false, bodyClass: 'merge-tab-panel' },
      ],
    });
    panels.set('message', panel);
  }
  panel.active = messageTab;
  applyPanelTab(panel);
  if (panel.signature === signature) return;
  panel.signature = signature;
  const views = new Map(panel.tabs.map(view => [view.key, view]));
  const listView = views.get('messages');
  const diagramView = views.get('diagram');
  listView.chip.textContent = String(group.length);
  if (!group.length) {
    panel.list = null;
    listView.body.replaceChildren(empty(`${noEvents} for this selection at this point.`));
    diagramView.body.replaceChildren(empty(`${noEvents} for this selection at this point.`));
    return;
  }
  const list = node('ol', 'event-list');
  list.tabIndex = 0;
  list.setAttribute('aria-labelledby', 'message-tab-messages');
  for (const event of group) list.append(eventEntry(event));
  if (panel.list) {
    const scroll = panel.list.scrollTop;
    panel.list.replaceChildren(...list.childNodes);
    panel.list.scrollTop = scroll;
  } else {
    listView.body.replaceChildren(list);
    panel.list = list;
  }
  diagramView.body.replaceChildren(messageZigzag([...group].reverse()));
}

function renderEvents(events) {
  const kinds = eventKinds();
  const groups = new Map(kinds.map(([kind]) => [kind, events.filter(e => e.kind === kind).reverse()]));
  const meta = new Map(kinds.map(([kind, title, noEvents]) => [kind, { title, noEvents }]));
  let deliveryRendered = false;
  let teamRendered = false;
  for (const [kind, title, noEvents] of kinds) {
    if (kind === 'review' || kind === 'merge') {
      if (!deliveryRendered) {
        deliveryRendered = true;
        const reviews = groups.get('review') || [];
        const merges = groups.get('merge') || [];
        renderDeliveryPanel(reviews, merges, noEvents, meta.get('merge')?.noEvents || 'No merge events yet', JSON.stringify([reviews, merges]));
      }
      continue;
    }
    if (kind === 'recruit' || kind === 'reviewer') {
      if (!teamRendered) {
        teamRendered = true;
        const recruitments = groups.get('recruit') || [];
        renderTeamPanel(recruitments, meta.get('recruit')?.noEvents || 'No recruitment activity yet', JSON.stringify(recruitments));
      }
      continue;
    }
    const group = groups.get(kind) || [];
    const signature = JSON.stringify(kind === 'message' ? [group, group.map(e => e.acks.map(a => [a.deliveredAt <= position, a.ackedAt <= position]))] : group);
    if (kind === 'message') {
      renderMessagePanel(group, noEvents, signature);
      continue;
    }
    let panel = panels.get(kind);
    if (panel?.signature === signature) continue;
    if (!panel) {
      const section = node('section', 'panel');
      const heading = node('p', 'eyebrow', title.toUpperCase());
      heading.id = `heading-${kind}`;
      section.setAttribute('aria-labelledby', heading.id);
      section.append(heading);
      $('events').append(section);
      panel = { section, heading, diagram: null, list: null };
      panels.set(kind, panel);
    }
    panel.signature = signature;
    panel.heading.replaceChildren(document.createTextNode(title.toUpperCase()), node('span', 'chip', group.length));
    if (!group.length) {
      panel.diagram = null;
      panel.list = null;
      panel.section.replaceChildren(panel.heading, empty(`${noEvents} for this selection at this point.`));
      continue;
    }
    const list = node('ol', 'event-list');
    list.tabIndex = 0;
    list.setAttribute('aria-labelledby', panel.heading.id);
    for (const event of group) list.append(eventEntry(event));
    if (panel.list) {
      const scroll = panel.list.scrollTop;
      panel.list.replaceChildren(...list.childNodes);
      panel.list.scrollTop = scroll;
    } else {
      panel.section.replaceChildren(panel.heading, ...(panel.diagram ? [panel.diagram] : []), list);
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
      diff: partial ? '' : (typeof branch.diff === 'string' ? branch.diff : ''),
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
  const allCommits = Array.isArray(code.commits)
    ? code.commits.filter(commit => commit && typeof commit === 'object') : [];
  const commits = codeVisibleCommits(allCommits, position);
  const allVisible = allCommits.length === 0 || commits.length === allCommits.length;
  const files = Array.isArray(code.files) ? code.files.filter(file => file && typeof file === 'object') : [];
  const liveEdits = (Array.isArray(code.liveEdits) ? code.liveEdits : [])
    .filter(edit => edit && typeof edit === 'object' && codeTime(edit.updatedAt) <= position);
  return {
    available: true,
    truncated: Boolean(code.truncated),
    liveTruncated: Boolean(code.liveTruncated),
    base: typeof code.base === 'string' ? code.base : '',
    head: typeof code.head === 'string' ? code.head : '',
    branch: typeof code.branch === 'string' ? code.branch : '',
    diff: allVisible && typeof code.diff === 'string' ? code.diff : '',
    files: allVisible ? files : [],
    filesOmitted: !allVisible,
    partial: !allVisible,
    liveEdits,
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

function codeDiffPre(diff) {
  const pre = node('pre', 'code-diff');
  const lines = codeDiffLines(diff);
  lines.forEach((line, index) => {
    pre.append(node('span', `diff-line ${line.cls}`, line.text));
    if (index < lines.length - 1) pre.append(document.createTextNode('\n'));
  });
  return pre;
}

function codeBranchList(branches) {
  const list = node('ul', 'code-branch-list');
  for (const branch of branches) {
    const item = node('li', 'code-branch');
    const head = node('div', 'code-branch-head');
    if (branch.main) head.append(node('strong', '', 'Team branch'));
    else head.append(node('strong', 'mono', typeof branch.name === 'string' ? branch.name : 'branch'));
    if (branch.head) head.append(node('span', 'muted mono', codeShortSha(branch.head)));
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
    if (branch.diff) {
      const details = node('details', 'code-branch-diff');
      if (!branch.merged) details.open = true;
      details.append(node('summary', '', 'Diff'), codeDiffPre(branch.diff));
      item.append(details);
    }
    list.append(item);
  }
  if (!branches.length) list.append(node('li', 'empty', 'No committed branches recorded.'));
  return list;
}

function liveEditTree(edits) {
  const root = { folders: new Map(), files: [] };
  for (const edit of edits) {
    const parts = edit.path.split('/');
    const name = parts.pop();
    let folder = root;
    for (const part of parts) {
      if (!folder.folders.has(part)) folder.folders.set(part, { folders: new Map(), files: [] });
      folder = folder.folders.get(part);
    }
    folder.files.push({ name, edit });
  }
  return root;
}

const codePanelState = new WeakMap();

function codeDisclosure(state, previous, key, className, summary, initiallyOpen = false) {
  const details = node('details', className);
  details.append(summary);
  const before = previous?.disclosures.get(key);
  details.open = before ? before.open : initiallyOpen;
  if (before && before.firstElementChild === document.activeElement) state.focus = summary;
  state.disclosures.set(key, details);
  return details;
}

function renderLiveEditTree(tree, state, previous, pulse, prefix = '') {
  const list = node('ul', 'live-file-tree');
  for (const [part, child] of [...tree.folders].sort(([a], [b]) => a.localeCompare(b))) {
    let folder = child;
    let label = part;
    while (!folder.files.length && folder.folders.size === 1) {
      const [[next, subfolder]] = folder.folders;
      label += `/${next}`;
      folder = subfolder;
    }
    const path = `${prefix}${label}/`;
    const item = node('li');
    const summary = node('summary', 'live-folder mono', `${label}/`);
    const details = codeDisclosure(state, previous, `dir:${path}`, 'live-folder-disclosure', summary, true);
    details.append(renderLiveEditTree(folder, state, previous, pulse, path));
    item.append(details);
    list.append(item);
  }
  for (const { name, edit } of [...tree.files].sort((a, b) => a.name.localeCompare(b.name))) {
    const item = node('li');
    const before = previous?.edits.get(edit.path);
    if (pulse && (!before || codeTime(edit.updatedAt) > codeTime(before.updatedAt) ||
      edit.diff !== before.diff || edit.status !== before.status || edit.binary !== before.binary ||
      edit.additions !== before.additions || edit.deletions !== before.deletions)) {
      item.className = 'live-file-changed';
    }
    const summary = node('summary', 'live-file-row');
    const line = node('span', 'live-file-label');
    const status = node('span', 'live-file-status code-file-status mono', edit.status || '·');
    status.dataset.status = edit.status || '';
    status.title = codeStatusLabel(edit.status);
    status.setAttribute('aria-label', status.title);
    const filename = node('span', 'code-path mono', name);
    filename.title = edit.path;
    line.append(status, filename);
    summary.append(line);
    const details = codeDisclosure(state, previous, `file:${edit.path}`, 'live-file', summary);
    const info = node('div', 'live-file-info muted mono');
    const counts = [];
    if (Number.isFinite(edit.additions)) counts.push(`+${edit.additions}`);
    if (Number.isFinite(edit.deletions)) counts.push(`-${edit.deletions}`);
    if (counts.length) info.append(node('span', '', counts.join(' ')));
    const updated = codeTime(edit.updatedAt);
    if (Number.isFinite(updated)) {
      const time = node('time', '', clock(updated));
      time.dateTime = iso(updated);
      info.append(time);
    }
    details.append(info);
    if (edit.diff) {
      const loadDiff = () => {
        if (!details.open) return;
        details.append(codeDiffPre(edit.diff));
        details.removeEventListener('toggle', loadDiff);
      };
      details.addEventListener('toggle', loadDiff);
      if (details.open) loadDiff();
    } else {
      details.append(node('p', 'empty', edit.binary ? 'Binary file' : 'Diff not available'));
    }
    item.append(details);
    list.append(item);
  }
  return list;
}

function renderCode(code, position, finished) {
  const panel = $('code-panel');
  if (!panel) return;
  const scroll = panel.scrollTop || 0;
  const view = codeAt(code, position, finished);
  const previous = codePanelState.get(panel);
  const signature = JSON.stringify(view);
  const pulse = follow && previous?.follow && previous.available && position >= previous.position;
  if (previous?.signature === signature) {
    previous.follow = follow;
    previous.position = position;
    return;
  }
  const edits = (view?.liveEdits || []).filter(edit => typeof edit.path === 'string' && edit.path);
  const state = { signature, position, follow, available: view?.available, edits: new Map(edits.map(edit => [edit.path, edit])), disclosures: new Map() };
  codePanelState.set(panel, state);
  if (!view) {
    panel.replaceChildren(node('p', 'muted hint', 'Code and Git details are hidden. Restart without --no-show-code to inspect committed files, branches and live code changes in real time.'));
    panel.scrollTop = scroll;
    return;
  }
  if (view.available === false) {
    panel.replaceChildren(node('p', 'muted hint', view.reason || 'Committed code is unavailable for this run.'));
    panel.scrollTop = scroll;
    return;
  }
  const liveSection = node('div', 'live-edits-section');
  const heading = node('div', 'live-edits-heading');
  heading.append(node('h3', '', 'Live changes'), node('span', 'chip', edits.length));
  if (view.liveTruncated) {
    const partial = node('span', 'chip muted', 'Partial');
    partial.title = 'Some files or diffs were omitted';
    heading.append(partial);
  }
  liveSection.append(heading);
  if (edits.length) liveSection.append(renderLiveEditTree(liveEditTree(edits), state, previous, pulse));
  else liveSection.append(node('p', 'empty', 'No live changes at this point.'));

  const children = [];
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
  if (view.branches.length) {
    const section = node('div', 'code-section');
    section.append(node('h3', '', 'Branches'), codeBranchList(view.branches));
    children.push(section);
  }
  const commitList = node('ul', 'code-commit-list');
  for (const commit of view.commits) commitList.append(codeCommitRow(commit, true));
  if (!view.commits.length) commitList.append(node('li', 'empty', 'No committed changes at this point.'));
  const commitsSection = node('div', 'code-section');
  commitsSection.append(node('h3', '', 'Committed changes on team branch'), commitList);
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
    if (view.diff) diffSection.append(codeDiffPre(view.diff));
    else diffSection.append(node('p', 'empty', 'No committed diff recorded.'));
    children.push(diffSection);
  }
  const gitSummary = node('summary', 'git-disclosure-label', 'Git details');
  const git = codeDisclosure(state, previous, 'git', 'git-disclosure', gitSummary);
  git.append(...children);
  panel.replaceChildren(liveSection, git);
  state.focus?.focus({ preventScroll: true });
  panel.scrollTop = scroll;
}

function sandboxBadge(sandbox, blockedAttempts) {
  if (!sandbox || sandbox.mode !== 'docker') return null;
  const network = typeof sandbox.network === 'string' && sandbox.network ? sandbox.network : 'unknown';
  const boundary = sandbox.boundaryVerified === true;
  const networkVerified = boundary && sandbox.networkVerified === true;
  const state = boundary && networkVerified ? 'verified' : 'warn';
  const suffix = state === 'verified' ? 'verified' : boundary ? 'no egress boundary' : 'unverified';
  const details = [];
  if (sandbox.image) details.push(`image ${sandbox.image}`);
  if (sandbox.dockerDesktop) {
    details.push(`Docker Desktop ${sandbox.dockerDesktop}${sandbox.dockerDesktopVerified === true ? ' (verified)' : ' (unverified)'}`);
  }
  if (sandbox.lockProtocol) details.push(`locks ${sandbox.lockProtocol}`);
  if (Number.isFinite(blockedAttempts) && blockedAttempts > 0) {
    details.push(`${blockedAttempts} blocked network ${blockedAttempts === 1 ? 'attempt' : 'attempts'}`);
  }
  return { label: `Sandbox · Docker · ${network} · ${suffix}`, state, detail: details.join(' · ') };
}

function renderSandboxBadge(run) {
  const el = $('sandbox-badge');
  const badge = sandboxBadge(run.sandbox, run.sandboxBlockedAttempts);
  el.hidden = !badge;
  if (!badge) {
    el.textContent = '';
    el.title = '';
    el.removeAttribute('aria-label');
    delete el.dataset.state;
    return;
  }
  el.dataset.state = badge.state;
  el.textContent = badge.label;
  el.title = badge.detail;
  el.setAttribute('aria-label', badge.detail ? `${badge.label} · ${badge.detail}` : badge.label);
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

function applyActivityTab() {
  const turns = activityTab === 'turns';
  $('activity-tab-turns').setAttribute('aria-selected', turns ? 'true' : 'false');
  $('activity-tab-usage').setAttribute('aria-selected', turns ? 'false' : 'true');
  $('activity-tab-turns').tabIndex = turns ? 0 : -1;
  $('activity-tab-usage').tabIndex = turns ? -1 : 0;
  $('activity-view-turns').hidden = !turns;
  $('activity-view-usage').hidden = turns;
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
  renderSandboxBadge(run);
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
  applyActivityTab();
  renderLanes(identities, turns, events);
  renderUsage(usage, turns, identities);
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
$('activity-tab-turns').addEventListener('click', () => { activityTab = 'turns'; render(); });
$('activity-tab-usage').addEventListener('click', () => { activityTab = 'usage'; render(); });
const activityTabKeydown = event => {
  if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return;
  event.preventDefault();
  activityTab = (event.key === 'ArrowLeft' || event.key === 'Home') ? 'turns' : 'usage';
  render();
  $(activityTab === 'turns' ? 'activity-tab-turns' : 'activity-tab-usage').focus();
};
$('activity-tab-turns').addEventListener('keydown', activityTabKeydown);
$('activity-tab-usage').addEventListener('keydown', activityTabKeydown);
$('focus').addEventListener('change', render);

function notice(text, isError) {
  const el = $('notice');
  if (el.textContent !== text) el.textContent = text;
  el.dataset.error = isError;
  el.hidden = !text;
}

const refreshMs = 750;
let streamConnected = false;
let streamSource;
let polling = false;
let pollTimer;

function applySnapshot(snapshot) {
  run = prepare(snapshot);
  if (follow) position = run.end;
  else position = Math.max(run.start, Math.min(run.end, position));
  refreshChoices();
  render();
  $('dashboard').hidden = false;
  notice('', false);
}

function applyObserved(observedAt) {
  if (!run) return;
  const observed = stamp(String(observedAt).trim());
  if (!Number.isFinite(observed) || observed <= run.observed) return;
  run.observedAt = String(observedAt).trim();
  run.observed = observed;
  if (Number.isFinite(run.finished) || observed <= run.end) return;
  run.end = observed;
  if (follow) position = run.end;
  render();
}

function clearPollTimer() {
  if (!pollTimer) return;
  clearTimeout(pollTimer);
  pollTimer = null;
}

function markStreamConnected() {
  streamConnected = true;
  clearPollTimer();
}

async function poll() {
  if (streamConnected || polling) return;
  clearPollTimer();
  polling = true;
  try {
    const response = await fetch('/api/run', { cache: 'no-store', signal: AbortSignal.timeout(6000) });
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    applySnapshot(await response.json());
  } catch {
    notice(run ? 'Refresh failed. Showing the last loaded data; retrying…' : 'Could not load the run snapshot. Retrying…', true);
  } finally {
    polling = false;
    if (!streamConnected) pollTimer = setTimeout(poll, refreshMs);
  }
}

function connectStream() {
  if (typeof EventSource !== 'function') {
    poll();
    return;
  }
  try {
    streamSource = new EventSource('/api/events');
  } catch {
    poll();
    return;
  }
  streamSource.addEventListener('open', markStreamConnected);
  streamSource.addEventListener('snapshot', event => {
    markStreamConnected();
    try {
      applySnapshot(JSON.parse(event.data));
    } catch {
      notice('Could not read the live snapshot. Retrying…', true);
    }
  });
  streamSource.addEventListener('observed', event => {
    markStreamConnected();
    applyObserved(event.data);
  });
  streamSource.addEventListener('failed', () => {
    notice(run ? 'Refresh failed. Showing the last loaded data; retrying…' : 'Could not load the run snapshot. Retrying…', true);
  });
  streamSource.addEventListener('error', () => {
    const interrupted = streamConnected;
    streamConnected = false;
    if (interrupted) notice(run ? 'Live stream interrupted. Showing the last loaded data; reconnecting…' : 'Could not connect to the live stream. Retrying…', true);
    poll();
  });
}

connectStream();
