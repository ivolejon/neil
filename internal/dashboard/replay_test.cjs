const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { join } = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

// Load the production replay script without polling a server or needing a DOM package.
const noop = () => {};
const element = { addEventListener: noop, setAttribute: noop };
const context = vm.createContext({
  document: { createElement: () => ({ ...element }), getElementById: () => element, addEventListener: noop },
  window: { addEventListener: noop },
  AbortSignal,
  fetch: () => new Promise(noop),
});
vm.runInContext(readFileSync(join(__dirname, 'webassets/app.js'), 'utf8'), context);

const time = ms => new Date(Date.UTC(2026, 1, 1, 10) + ms).toISOString();
function replay(identities, turns) {
  context.snapshot = {
    startedAt: time(0), observedAt: time(50), finishedAt: time(40),
    identities, turns, events: [],
    agentsUsed: 4, maxAgents: 3,
  };
  return vm.runInContext(`
    (({ identities, turns }) => at => teamCounts(identities, turns, Date.parse(at)))(prepare(snapshot))
  `, context);
}
const identity = (slot, account, created, retired) => ({
  slot, account, createdAt: time(created), retiredAt: retired === undefined ? undefined : time(retired),
});
const turn = (slot, account, started) => ({ slot, account, startedAt: time(started), durationMs: 1 });

test('agent palette excludes the reserved UI accent', () => {
  const colors = vm.runInContext('palette', context);
  assert.ok(colors.every(color => color.toLowerCase() !== '#7bdcc9'));
});

test('team counts include idle agents, honor retirement, and can exceed the cap in total', () => {
  const counts = replay([
    identity('agent-1', 'agent-1', 0),
    identity('agent-2', 'agent-2', 0, 20),
    identity('agent-3', 'agent-3', 10),
    identity('agent-4', 'agent-4', 21),
  ], [turn('agent-1', 'agent-1', 1), turn('agent-1', 'agent-1', 5), turn('agent-4', 'agent-4', 25)]);
  for (const [at, active, total] of [[0, 2, 2], [19, 3, 3], [20, 2, 3], [21, 3, 4], [40, 3, 4]]) {
    assert.deepEqual({ ...counts(time(at)) }, { active, total }, `at ${at}ms`);
  }
});

test('specialist skill agents stay out of team active and total counts', () => {
  const skill = (slot, account, created, retired, skillName = 'tester') => ({
    ...identity(slot, account, created, retired), skillName,
  });
  const counts = replay([
    identity('agent-1', 'agent-1', 0),
    identity('agent-2', 'agent-2', 0, 20),
    skill('agent-3', 'agent-3', 2),
    skill('agent-4', 'agent-4', 3, 10),
    { ...identity('agent-5', 'agent-5', 4), skillName: '  ' },
  ], [
    turn('agent-1', 'agent-1', 1),
    turn('agent-3', 'agent-3', 5),
    turn('agent-4', 'agent-4', 6),
    turn('agent-5', 'agent-5', 7),
  ]);
  for (const [at, active, total] of [[0, 2, 2], [2, 2, 2], [4, 3, 3], [5, 3, 3], [10, 3, 3], [20, 2, 3], [40, 2, 3]]) {
    assert.deepEqual({ ...counts(time(at)) }, { active, total }, `at ${at}ms`);
  }
});

test('skill identities remain visible with a read-only skill label', () => {
  const label = vm.runInContext('skillLabel', context);
  assert.equal(label({ slot: 'agent-3', account: 'agent-3', skillName: 'tester' }), 'Skill · tester');
  assert.equal(label({ slot: 'agent-1', account: 'agent-1' }), '');
  assert.equal(label({ slot: 'agent-2', account: 'agent-2', skillName: '   ' }), '');
  assert.equal(label(undefined), '');
  context.snapshot = {
    startedAt: time(0), observedAt: time(10), finishedAt: time(10),
    identities: [{ slot: 'agent-3', account: 'agent-3', skillName: 'tester', createdAt: time(0) }],
    turns: [], events: [],
  };
  const prepared = vm.runInContext('prepare(snapshot)', context);
  assert.equal(prepared.identities[0].skillName, 'tester');
});

test('legacy generations stay distinct and turn-only accounts count once', () => {
  const counts = replay([
    identity('worker1', 'worker1-g1', 0, 10),
    identity('worker1', 'worker1-g2', 10),
  ], [turn('worker1', 'worker1-g1', 1), turn('worker2', 'worker2-g1', 12), turn('worker2', 'worker2-g1', 14)]);
  assert.deepEqual({ ...counts(time(9)) }, { active: 1, total: 1 });
  assert.deepEqual({ ...counts(time(10)) }, { active: 1, total: 2 });
  assert.deepEqual({ ...counts(time(15)) }, { active: 2, total: 3 });
});

test('a result branch is shown only in the completed replay state', () => {
  const statusText = vm.runInContext('runStatusText', context);
  const run = { finished: 40, status: 'completed', resultBranch: 'feat/agent-dashboard' };
  assert.equal(statusText(run, 39), 'Before recorded finish');
  assert.equal(statusText(run, 40), 'Run completed · Branch: feat/agent-dashboard');
  assert.equal(statusText({ ...run, pullRequestUrl: 'https://github.com/example/repo/pull/1' }, 40), 'Run completed · Branch: feat/agent-dashboard · PR: https://github.com/example/repo/pull/1');
  assert.equal(statusText({ ...run, status: 'failed' }, 40), 'Run failed');
  assert.equal(statusText({ ...run, resultBranch: undefined }, 40), 'Run completed');
});

test('sandbox badge reports verified, bridge and unverified sandboxes', () => {
  const sandboxBadge = vm.runInContext('sandboxBadge', context);
  assert.equal(sandboxBadge(undefined, 0), null);
  assert.equal(sandboxBadge({ mode: 'off' }, 0), null);
  const verified = sandboxBadge({
    mode: 'docker', image: 'ghcr.io/me/dev:tag', network: 'none',
    boundaryVerified: true, networkVerified: true,
    dockerDesktop: 'Docker Desktop 4.93.0 (240920)', dockerDesktopVerified: true, lockProtocol: 'directory-v1',
  }, 2);
  assert.equal(verified.label, 'Sandbox · Docker · none · verified');
  assert.equal(verified.state, 'verified');
  assert.match(verified.detail, /image ghcr\.io\/me\/dev:tag/);
  assert.match(verified.detail, /Docker Desktop 4\.93\.0 \(240920\) \(verified\)/);
  assert.match(verified.detail, /locks directory-v1/);
  assert.match(verified.detail, /2 blocked network attempts/);
  const bridge = sandboxBadge({ mode: 'docker', image: 'img', network: 'bridge', boundaryVerified: true, networkVerified: false }, 0);
  assert.equal(bridge.label, 'Sandbox · Docker · bridge · no egress boundary');
  assert.equal(bridge.state, 'warn');
  const unverified = sandboxBadge({
    mode: 'docker', image: 'img', network: 'allowlist',
    boundaryVerified: false, networkVerified: false,
    dockerDesktop: 'Docker Desktop 4.94.0 (1)', dockerDesktopVerified: false,
  }, 1);
  assert.equal(unverified.label, 'Sandbox · Docker · allowlist · unverified');
  assert.equal(unverified.state, 'warn');
  assert.match(unverified.detail, /\(unverified\)/);
  assert.match(unverified.detail, /1 blocked network attempt$/);
});

test('message pills distinguish pending, delivered and explicitly acked receipts', () => {
  const summary = (event, position) => ({ ...vm.runInContext('ackSummary', context)(event, position) });
  const later = Date.UTC(2026, 1, 1, 10, 0, 5);
  const direct = {
    protocol: 'a2a', to: 'agent-2',
    acks: [{ account: 'agent-2', deliveredAt: later }],
  };
  assert.deepEqual(summary(direct, later - 1), { state: 'pending', text: 'Pending' });
  assert.deepEqual(summary(direct, later), { state: 'delivered', text: 'Delivered' });
  assert.deepEqual(summary({ ...direct, acks: [{ account: 'agent-2', deliveredAt: later, ackedAt: later + 1000 }] }, later), { state: 'delivered', text: 'Delivered' });
  assert.deepEqual(summary({ ...direct, acks: [{ account: 'agent-2', deliveredAt: later, ackedAt: later + 1000 }] }, later + 1000), { state: 'acked', text: 'Acked' });
  assert.deepEqual(summary({ ...direct, acks: [{ account: 'agent-2' }] }, later), { state: 'pending', text: 'Pending' });
  const team = {
    protocol: 'broadcast', to: 'team',
    acks: [{ account: 'agent-1', deliveredAt: later, ackedAt: later }, { account: 'agent-2', deliveredAt: later }],
  };
  assert.deepEqual(summary(team, later), { state: 'partial', text: 'Ack 1/2' });
  assert.deepEqual(summary({ ...team, acks: [{ account: 'agent-1', deliveredAt: later, ackedAt: later }, { account: 'agent-2', deliveredAt: later, ackedAt: later }] }, later), { state: 'acked', text: 'Ack 2/2' });
  assert.deepEqual(summary({ ...team, acks: [{ account: 'agent-1', deliveredAt: later }, { account: 'agent-2' }] }, later), { state: 'pending', text: 'Ack 0/2' });
  assert.deepEqual(summary({ ...team, acks: [] }, later), { state: 'none', text: 'No recipients' });
});

test('message exchange data orders messages and participants for the zigzag diagram', () => {
  const data = vm.runInContext('messageExchangeData', context);
  const msg = (ms, from, to, extra = {}) => ({ kind: 'message', time: ms, at: time(ms), account: from, to, ...extra });
  const events = [
    msg(40, 'agent-2', 'team', { text: 'Broadcast' }),
    msg(10, 'agent-1', 'agent-2', { text: 'First' }),
    msg(30, 'agent-1', 'agent-2', { text: 'Second' }),
    { kind: 'board', time: 5, account: 'agent-1', text: 'ignore' },
    msg(90, 'agent-1', 'agent-2', { text: 'Future' }),
  ];
  const beforeFuture = data(events, 50);
  assert.deepEqual(Array.from(beforeFuture.messages, m => [m.from, m.to, m.time, m.text]), [
    ['agent-1', 'agent-2', 10, 'First'],
    ['agent-1', 'agent-2', 30, 'Second'],
    ['agent-2', 'team', 40, 'Broadcast'],
  ]);
  assert.deepEqual(Array.from(beforeFuture.participants), ['agent-1', 'agent-2', 'team']);
  assert.equal(beforeFuture.messages[2].protocol, 'broadcast');
  const afterFuture = data(events);
  assert.equal(afterFuture.messages.length, 4);
  assert.deepEqual(Array.from(afterFuture.messages, m => m.text), ['First', 'Second', 'Broadcast', 'Future']);
});

test('prepare extends the replay range with committed code timestamps', () => {
  context.snapshot = {
    startedAt: time(0), observedAt: time(10),
    identities: [], turns: [], events: [],
    code: { available: true, commits: [{ at: time(15) }], branches: [{ commits: [{ at: time(20) }] }] },
  };
  const prepared = vm.runInContext('prepare(snapshot)', context);
  assert.equal(prepared.end, Date.parse(time(20)));
});

test('usage summaries keep unknown separate from reported zero', () => {
  const summarize = vm.runInContext('summarizeUsageCoverage', context);
  const formatTokens = vm.runInContext('formatUsageTokens', context);
  const formatCost = vm.runInContext('formatUsageCost', context);
  const state = vm.runInContext('usageMetricState', context);
  const at = Date.UTC(2026, 1, 1, 10, 0, 1);
  const unknown = { at: time(1), agent: 'agent-1', turn: 1, source: 'unknown' };
  const zero = { at: time(2), agent: 'agent-1', turn: 2, model: 'm', totalTokens: 0, costUsd: 0, source: 'usage-file' };
  const components = { at: time(3), agent: 'agent-2', turn: 1, inputTokens: 100, outputTokens: 20, costUsd: 0.5, source: 'pi-json' };

  const missing = summarize([unknown], [{ account: 'agent-1', turn: 1 }]);
  assert.deepEqual({ ...missing }, {
    records: 1, totalTokens: 0, costUsd: 0,
    knownTokenRecords: 0, unknownTokenRecords: 1, knownCostRecords: 0, unknownCostRecords: 1,
    turns: 1, unknownTokenTurns: 1, unknownCostTurns: 1,
  });
  assert.equal(state(missing, 'tokens'), 'unknown');
  assert.equal(formatTokens(missing), 'unknown');
  assert.equal(formatCost(missing), 'unknown');

  const knownZero = summarize([zero], [{ account: 'agent-1', turn: 2 }]);
  assert.deepEqual({ ...knownZero }, {
    records: 1, totalTokens: 0, costUsd: 0,
    knownTokenRecords: 1, unknownTokenRecords: 0, knownCostRecords: 1, unknownCostRecords: 0,
    turns: 1, unknownTokenTurns: 0, unknownCostTurns: 0,
  });
  assert.equal(state(knownZero, 'tokens'), 'known');
  assert.equal(formatTokens(knownZero), '0');
  assert.equal(formatCost(knownZero), '$0.00');

  const mixed = summarize([components, unknown], [{ account: 'agent-1', turn: 1 }, { account: 'agent-2', turn: 1 }]);
  assert.equal(mixed.totalTokens, 120);
  assert.equal(mixed.costUsd, 0.5);
  assert.equal(mixed.knownTokenRecords, 1);
  assert.equal(mixed.unknownTokenRecords, 1);
  assert.equal(mixed.unknownTokenTurns, 1);
  assert.equal(state(mixed, 'tokens'), 'partial');
  assert.equal(formatTokens(mixed), '120 + unknown');
  assert.equal(formatCost(mixed), '$0.50 + unknown');
  assert.ok(Number.isFinite(at));
});

test('usage breakdown reports known and unknown usage per agent', () => {
  const breakdown = vm.runInContext('usageBreakdown', context);
  const state = vm.runInContext('usageMetricState', context);
  const formatTokens = vm.runInContext('formatUsageTokens', context);
  const records = [
    { time: Date.parse(time(1)), at: time(1), agent: 'agent-1', turn: 1, source: 'unknown' },
    { time: Date.parse(time(2)), at: time(2), agent: 'agent-2', turn: 1, model: 'm', totalTokens: 240, costUsd: 0, source: 'usage-file' },
  ];
  const turns = [
    { account: 'agent-1', turn: 1, at: Date.parse(time(1)) },
    { account: 'agent-2', turn: 1, at: Date.parse(time(2)) },
  ];
  const identities = [{ slot: 'agent-1', account: 'agent-1' }, { slot: 'agent-2', account: 'agent-2' }, { slot: 'agent-3', account: 'agent-3' }];
  const agents = breakdown(records, turns, identities);
  assert.deepEqual([...agents].map(a => a.agent), ['agent-1', 'agent-2', 'agent-3']);
  const [a1, a2, a3] = agents;
  assert.equal(a1.unknownTokenTurns, 1);
  assert.equal(a1.knownTokenRecords, 0);
  assert.equal(state(a1, 'tokens'), 'unknown');
  assert.equal(formatTokens(a1), 'unknown');
  assert.equal(a2.totalTokens, 240);
  assert.equal(a2.knownTokenRecords, 1);
  assert.equal(a2.unknownTokenTurns, 0);
  assert.equal(state(a2, 'tokens'), 'known');
  assert.equal(state(a2, 'cost'), 'known');
  assert.equal(a3.records, 0);
  assert.equal(a3.turns, 0);
  assert.equal(state(a3, 'tokens'), 'unknown');
  assert.equal(formatTokens(a3), 'unknown');
});

test('usage series accumulates known usage over time and marks unknown coverage', () => {
  const series = vm.runInContext('usageSeries', context);
  const formatTokens = vm.runInContext('formatUsageTokens', context);
  const fmt = ms => new Date(Date.parse(time(ms)));
  const records = [
    { time: Date.parse(time(10)), at: time(10), agent: 'agent-1', turn: 1, source: 'unknown' },
    { time: Date.parse(time(20)), at: time(20), agent: 'agent-2', turn: 2, totalTokens: 100, costUsd: 1, source: 'usage-file' },
  ];
  const turns = [
    { account: 'agent-1', turn: 1, at: Date.parse(time(0)) },
    { account: 'agent-2', turn: 2, at: Date.parse(time(15)) },
    { account: 'agent-2', turn: 3, at: Date.parse(time(30)) },
  ];
  const points = series(records, turns);
  assert.deepEqual([...points].map(p => p.time), [0, 10, 15, 20, 30].map(ms => Date.parse(time(ms))));
  assert.equal(points[0].summary.unknownTokenTurns, 1);
  assert.equal(points[1].summary.unknownTokenRecords, 1);
  assert.equal(points[1].summary.unknownTokenTurns, 1);
  assert.equal(points[2].summary.unknownTokenTurns, 2);
  assert.equal(points[3].summary.totalTokens, 100);
  assert.equal(points[3].summary.costUsd, 1);
  assert.equal(points[3].summary.knownTokenRecords, 1);
  assert.equal(points[3].summary.unknownTokenTurns, 1);
  assert.equal(formatTokens(points[3].summary), '100 + unknown');
  assert.equal(points[4].summary.totalTokens, 100);
  assert.equal(points[4].summary.unknownTokenTurns, 2);
  assert.equal(points[4].summary.unknownCostTurns, 2);
  assert.ok(fmt(20));
});

test('usage series updates live and replay excludes usage after the cutoff', () => {
  const series = vm.runInContext('usageSeries', context);
  const record = (ms, totalTokens, costUsd) => ({
    time: Date.parse(time(ms)), at: time(ms), agent: 'agent-1', turn: 1,
    totalTokens, costUsd, source: 'pi-json',
  });
  const first = record(2, 100, 0.5);
  const second = record(12, 250, 1.25);
  const live = series([first, second], [], Date.parse(time(20)));
  assert.deepEqual(Array.from(live, p => p.summary.totalTokens), [100, 350]);
  assert.deepEqual(Array.from(live, p => p.summary.costUsd), [0.5, 1.75]);
  const replay = series([first, second], [], Date.parse(time(5)));
  assert.equal(replay.length, 1);
  assert.equal(replay[0].summary.totalTokens, 100);
  assert.equal(replay[0].summary.costUsd, 0.5);
  const beforeFirst = series([first, second], [], Date.parse(time(1)));
  assert.equal(beforeFirst.length, 0);
});

test('usage chart bounds and gap markers stay derived from visible series', () => {
  const series = vm.runInContext('usageSeries', context);
  const bounds = vm.runInContext('usageChartBounds', context);
  const gaps = vm.runInContext('usageGapPoints', context);
  const records = [
    { time: Date.parse(time(1)), at: time(1), agent: 'agent-1', turn: 1, source: 'unknown' },
    { time: Date.parse(time(2)), at: time(2), agent: 'agent-1', turn: 1, totalTokens: 100, costUsd: 0.5, source: 'pi-json' },
  ];
  const points = series(records, []);
  assert.deepEqual({ ...bounds(points) }, { maxTokens: 100, maxCost: 0.5 });
  assert.deepEqual(Array.from(gaps(points), p => p.time), [Date.parse(time(1))]);
  assert.deepEqual({ ...bounds(series(records, [], Date.parse(time(1)))) }, { maxTokens: 0, maxCost: 0 });
});

test('prepare preserves absent usage as unknown and includes usage times in the replay', () => {
  context.snapshot = {
    startedAt: time(0), observedAt: time(10), finishedAt: time(10),
    identities: [], turns: [], events: [],
    usage: [
      { at: time(5), agent: 'agent-1', turn: 1, source: 'unknown' },
      { at: time(12), agent: 'agent-1', turn: 2, totalTokens: 0, costUsd: 0, source: 'usage-file' },
    ],
  };
  const prepared = vm.runInContext('prepare(snapshot)', context);
  assert.equal(prepared.end, Date.parse(time(12)));
  assert.equal(prepared.usage.length, 2);
  assert.equal(prepared.usage[0].totalTokens, undefined);
  assert.equal(prepared.usage[0].costUsd, undefined);
  assert.equal(prepared.usage[1].totalTokens, 0);
  assert.equal(prepared.usage[1].costUsd, 0);
});

test('replay accumulates Pi events in the same model and turn before turn completion', () => {
  const prepare = vm.runInContext('prepare', context);
  const series = vm.runInContext('usageSeries', context);
  const snapshot = {
    startedAt: time(0), observedAt: time(8),
    identities: [], events: [],
    turns: [{ account: 'agent-1', turn: 1, startedAt: time(1), status: 'running' }],
    usage: [
      { at: time(3), agent: 'agent-1', turn: 1, model: 'p/m', totalTokens: 10, costUsd: 0.125, source: 'pi-json' },
      { at: time(7), agent: 'agent-1', turn: 1, model: 'p/m', totalTokens: 20, costUsd: 0.25, source: 'pi-json' },
    ],
  };
  const live = prepare(snapshot);
  assert.equal(live.turns[0].status, 'running');
  const points = series(live.usage, live.turns);
  assert.deepEqual(Array.from(points, ({ time }) => time), [1, 3, 7].map(s => Date.parse(time(s))));
  assert.equal(points[0].summary.unknownTokenTurns, 1);
  assert.equal(points[0].summary.unknownCostTurns, 1);
  assert.equal(points[1].summary.totalTokens, 10);
  assert.equal(points[1].summary.costUsd, 0.125);
  assert.equal(points[2].summary.records, 2);
  assert.equal(points[2].summary.totalTokens, 30);
  assert.equal(points[2].summary.costUsd, 0.375);
});

test('dedicated reviewer outcomes label submitted, skipped and unrecorded states', () => {
  const outcome = vm.runInContext('reviewerOutcomeText', context);
  assert.equal(outcome({ outcome: 'submitted', decision: 'approve' }), 'Approved');
  assert.equal(outcome({ outcome: 'submitted', decision: 'changes' }), 'Changes requested');
  assert.equal(outcome({ outcome: 'submitted' }), 'Submitted');
  assert.equal(outcome({ outcome: 'skipped', reason: 'resolved' }), 'Skipped (resolved)');
  assert.equal(outcome({ outcome: 'skipped', reason: 'superseded' }), 'Skipped (superseded)');
  assert.equal(outcome({ outcome: 'skipped', reason: 'unavailable' }), 'Skipped (unavailable)');
  assert.equal(outcome({ outcome: 'skipped' }), 'Skipped (unavailable)');
  assert.equal(outcome({}), 'Outcome not recorded');
  assert.equal(outcome(undefined), '');
});

test('agent lanes show the latest claim as Working on with reviewer fallback', () => {
  const working = vm.runInContext('workingOnText', context);
  const label = vm.runInContext('workingOnLabel', context);
  const events = [
    { kind: 'board', label: 'CLAIM', time: 100, text: 'CLAIM first task' },
    { kind: 'board', label: 'FACT', time: 200, text: 'FACT ignore me' },
    { kind: 'board', label: 'CLAIM', time: 300, text: 'handle parser errors' },
  ];
  assert.equal(working(events, undefined), 'handle parser errors');
  assert.equal(working([], { requestId: 'R1' }), 'Reviewing R1');
  assert.equal(working([], undefined), 'no claim recorded');
  assert.equal(working([{ kind: 'board', label: 'CLAIM', time: 1, text: 'CLAIM ' + 'x'.repeat(130) }], undefined).length, 120);
  assert.equal(label(events, undefined, false), 'Working on: handle parser errors');
  assert.equal(label(events, undefined, true), 'Worked on: handle parser errors');
  assert.equal(label([], { requestId: 'R1', outcome: 'skipped', reason: 'resolved' }, true), '');
  assert.equal(label([], { requestId: 'R1' }, false), 'Working on: Reviewing R1');
});

test('reviewer event kind appears only when reviewer metadata is present', () => {
  const kinds = vm.runInContext('eventKinds', context);
  const names = run => kinds(run).map(([kind]) => kind);
  assert.ok(!names({ initialAgents: 1 }).includes('reviewer'));
  assert.ok(names({ initialAgents: 1, reviewers: [{ agent: 'agent-3' }] }).includes('reviewer'));
  assert.ok(!names({ initialAgents: 1, reviewers: [] }).includes('reviewer'));
  // Legacy worker runs keep their original event groups even if extra fields exist.
  assert.deepEqual([...names({ workers: 1 })], ['board', 'message', 'review', 'merge']);
});

test('test results project metadata, bound replay time and summarize status', () => {
  context.snapshot = {
    startedAt: time(0), observedAt: time(10), finishedAt: time(10),
    identities: [], turns: [], events: [],
    testResults: [
      { id: 'T1', at: time(2), agent: 'agent-3', skill: 'tester', role: 'tester', suite: 'unit', status: 'passed', summary: '12 passed', artifact: 'reports/unit.txt', head: 'abc123' },
      { id: 'T2', at: time(8), agent: 'agent-3', skill: 'tester', role: 'judge', suite: 'judge', status: 'failed', summary: 'regression' },
      { id: 'T3', at: time(9), agent: 'agent-3', skill: 'tester', role: 'tester', suite: 'lint', status: 'skipped' },
    ],
  };
  const prepared = vm.runInContext('prepare(snapshot)', context);
  assert.equal(prepared.end, Date.parse(time(10)));
  assert.equal(prepared.testResults.length, 3);
  assert.equal(prepared.testResults[0].time, Date.parse(time(2)));
  assert.equal(prepared.testResults[0].slot, 'agent-3');
  const upTo = vm.runInContext('testResultsUpTo', context);
  assert.deepEqual(Array.from(upTo(prepared.testResults, Date.parse(time(5))), r => r.id), ['T1']);
  assert.deepEqual(Array.from(upTo(prepared.testResults, Date.parse(time(9))), r => r.id), ['T1', 'T2', 'T3']);
  const summary = vm.runInContext('testResultSummary', context);
  assert.deepEqual({ ...summary(upTo(prepared.testResults, Date.parse(time(5)))) }, {
    total: 1, passed: 1, failed: 0, error: 0, skipped: 0, state: 'passed', text: '1 result · 1 passed',
  });
  assert.deepEqual({ ...summary(prepared.testResults) }, {
    total: 3, passed: 1, failed: 1, error: 0, skipped: 1, state: 'failed', text: '3 results · 1 failed · 1 passed · 1 skipped',
  });
  const statusText = vm.runInContext('testResultStatusText', context);
  assert.equal(statusText('passed'), 'Passed');
  assert.equal(statusText('failed'), 'Failed');
  assert.equal(statusText('error'), 'Error');
  assert.equal(statusText('skipped'), 'Skipped');
  assert.equal(statusText('weird'), 'Unknown');
  assert.deepEqual({ ...summary([]) }, {
    total: 0, passed: 0, failed: 0, error: 0, skipped: 0, state: 'unknown', text: 'No results yet',
  });
  // Legacy snapshots without testResults stay valid.
  context.snapshot = { startedAt: time(0), observedAt: time(5), finishedAt: time(5), identities: [], turns: [], events: [] };
  const legacy = vm.runInContext('prepare(snapshot)', context);
  assert.deepEqual(Array.from(legacy.testResults), []);
});

test('skill and action event kinds appear only when present without changing legacy groups', () => {
  const kinds = vm.runInContext('eventKinds', context);
  const names = run => Array.from(kinds(run), ([kind]) => kind);
  assert.deepEqual(names({ workers: 1 }), ['board', 'message', 'review', 'merge']);
  assert.deepEqual(names({ workers: 1, events: [] }), ['board', 'message', 'review', 'merge']);
  assert.deepEqual(names({ workers: 1, events: [{ kind: 'skill' }, { kind: 'action' }] }), ['board', 'message', 'review', 'merge', 'skill', 'action']);
  assert.deepEqual(names({ initialAgents: 1, events: [{ kind: 'skill' }] }), ['board', 'message', 'review', 'merge', 'recruit', 'skill']);
  assert.ok(!names({ initialAgents: 1, events: [{ kind: 'skill' }] }).includes('action'));
  context.snapshot = {
    startedAt: time(0), observedAt: time(10), finishedAt: time(10), initialAgents: 1, identities: [], turns: [],
    events: [
      { at: time(2), slot: 'skill:watchdog', account: 'skill:watchdog', kind: 'skill', label: 'Skill finished', text: 'tester' },
      { at: time(3), slot: 'agent-1', account: 'agent-1', kind: 'action', label: 'Action applied', text: 'retire agent-2' },
    ],
  };
  const prepared = vm.runInContext('prepare(snapshot)', context);
  assert.deepEqual(Array.from(prepared.events, e => e.kind), ['skill', 'action']);
  assert.deepEqual(names(prepared), ['board', 'message', 'review', 'merge', 'recruit', 'skill', 'action']);
});

test('show-code flag off exposes no code projection or repository content', () => {
  context.snapshot = {
    startedAt: time(0), observedAt: time(10), finishedAt: time(10),
    identities: [], turns: [], events: [],
  };
  const prepared = vm.runInContext('prepare(snapshot)', context);
  assert.equal(Object.hasOwn(prepared, 'code'), false);
  const codeAt = vm.runInContext('codeAt', context);
  assert.equal(codeAt(prepared.code, Date.parse(time(10)), prepared.finished), null);
  const json = JSON.stringify(prepared);
  assert.ok(!json.includes('"code"'));
  assert.ok(!json.includes('"diff"'));
  const source = readFileSync(join(__dirname, 'webassets/app.js'), 'utf8');
  assert.ok(!source.includes('innerHTML'));
});

test('unavailable code projection shows only the safe reason', () => {
  const codeAt = vm.runInContext('codeAt', context);
  const view = codeAt({
    available: false, reason: 'No team repository was recorded.',
    diff: 'DIFF_SECRET', files: [{ path: 'SECRET_PATH' }], branches: [{ name: 'SECRET_BRANCH' }], commits: [{ subject: 'SECRET_COMMIT' }],
  }, 10, 10);
  assert.deepEqual({ ...view }, { available: false, reason: 'No team repository was recorded.' });
  assert.ok(!JSON.stringify(view).includes('SECRET'));
  assert.equal(codeAt({ available: false }, 10, 10).reason, '');
});

test('code helpers filter commits, branches, contributors and aggregate diff by replay time', () => {
  const codeAt = vm.runInContext('codeAt', context);
  const visibleCommits = vm.runInContext('codeVisibleCommits', context);
  const visibleBranches = vm.runInContext('codeVisibleBranches', context);
  const code = {
    available: true, reason: '', base: 'b'.repeat(40), head: 'h'.repeat(40), branch: 'feat/demo',
    diff: 'diff --git a/one.txt b/one.txt\n+DIFF_FUTURE\n-DIFF_OLD',
    files: [
      { path: 'one.txt', status: 'M', additions: 1, deletions: 1, binary: false },
      { path: 'two.txt', status: 'A', additions: 2, deletions: 0, binary: false },
    ],
    commits: [
      { sha: '1'.repeat(40), subject: 'first change', author: 'agent-1', at: time(2), merge: false,
        files: [{ path: 'one.txt', status: 'M', additions: 1, deletions: 1 }] },
      { sha: '2'.repeat(40), subject: 'second change', author: 'agent-2', at: time(6), merge: true,
        files: [{ path: 'two.txt', status: 'A', additions: 2, deletions: 0 }] },
      { sha: '3'.repeat(40), subject: 'future change', author: 'agent-3', at: time(12), merge: false,
        files: [{ path: 'three.txt', status: 'A', additions: 3, deletions: 0 }] },
    ],
    contributors: [
      { name: 'agent-1', commits: 1, files: ['one.txt'] },
      { name: 'agent-2', commits: 1, files: ['two.txt'] },
      { name: 'agent-3', commits: 1, files: ['three.txt'] },
    ],
    branches: [
      { name: 'main', head: '2'.repeat(40), main: true, merged: true,
        commits: [
          { sha: '1'.repeat(40), subject: 'first change', author: 'agent-1', at: time(2), merge: false },
          { sha: '2'.repeat(40), subject: 'second change', author: 'agent-2', at: time(6), merge: true },
        ],
        files: [{ path: 'one.txt', status: 'M', additions: 1, deletions: 1 }, { path: 'two.txt', status: 'A', additions: 2, deletions: 0 }],
        contributors: ['agent-1', 'agent-2'] },
      { name: 'agent-3/topic', head: '3'.repeat(40), main: false, merged: false,
        commits: [{ sha: '3'.repeat(40), subject: 'future change', author: 'agent-3', at: time(12), merge: false }],
        files: [{ path: 'three.txt', status: 'A', additions: 3, deletions: 0 }],
        contributors: ['agent-3'] },
    ],
    truncated: false,
  };
  const at = ms => Date.parse(time(ms));
  assert.deepEqual(Array.from(visibleCommits(code.commits, at(5)), c => c.sha), ['1'.repeat(40)]);
  assert.deepEqual(Array.from(visibleBranches(code.branches, at(5)), b => b.name), ['main']);
  const partialBranch = visibleBranches(code.branches, at(5))[0];
  assert.equal(partialBranch.partial, true);
  assert.deepEqual(Array.from(partialBranch.commits, c => c.sha), ['1'.repeat(40)]);
  assert.equal(partialBranch.files.length, 0);
  assert.deepEqual(Array.from(partialBranch.contributors), ['agent-1']);

  const early = codeAt(code, at(5), at(5));
  assert.equal(early.partial, true);
  assert.equal(early.filesOmitted, true);
  assert.equal(early.diff, '');
  assert.equal(early.files.length, 0);
  assert.deepEqual(Array.from(early.commits, c => c.sha), ['1'.repeat(40)]);
  assert.deepEqual(Array.from(early.contributors, c => c.name), ['agent-1']);
  assert.ok(!JSON.stringify(early).includes('DIFF_FUTURE'));
  assert.ok(!JSON.stringify(early).includes('future change'));

  const full = codeAt(code, at(12), at(12));
  assert.equal(full.partial, false);
  assert.equal(full.filesOmitted, false);
  assert.equal(full.commits.length, 3);
  assert.equal(full.files.length, 2);
  assert.ok(full.diff.includes('DIFF_FUTURE'));
  assert.deepEqual(Array.from(full.contributors, c => c.name), ['agent-1', 'agent-2', 'agent-3']);
  assert.deepEqual(Array.from(full.branches, b => b.name), ['main', 'agent-3/topic']);
});

test('code view shows live commits before finish and cuts off future commit times', () => {
  const codeAt = vm.runInContext('codeAt', context);
  const at = ms => Date.parse(time(ms));
  const code = {
    available: true, base: 'b', head: 'h', branch: 'feat/x', diff: 'diff --git a/x b/x\n+CODE_SECRET',
    files: [{ path: 'x', status: 'M', additions: 1, deletions: 0 }],
    commits: [
      { sha: 'a'.repeat(40), subject: 'early commit', author: 'agent-1', at: time(2), merge: false,
        files: [{ path: 'x', status: 'M', additions: 1, deletions: 0 }] },
      { sha: 'b'.repeat(40), subject: 'later commit', author: 'agent-2', at: time(12), merge: false,
        files: [{ path: 'y', status: 'A', additions: 1, deletions: 0 }] },
    ],
    contributors: [{ name: 'agent-1', commits: 1, files: ['x'] }, { name: 'agent-2', commits: 1, files: ['y'] }],
    branches: [
      { name: 'main', head: 'b'.repeat(40), main: true, merged: true,
        commits: [
          { sha: 'a'.repeat(40), subject: 'early commit', author: 'agent-1', at: time(2), merge: false },
          { sha: 'b'.repeat(40), subject: 'later commit', author: 'agent-2', at: time(12), merge: false },
        ],
        files: [{ path: 'x', status: 'M', additions: 1, deletions: 0 }, { path: 'y', status: 'A', additions: 1, deletions: 0 }],
        contributors: ['agent-1', 'agent-2'] },
      { name: 'feat/live', head: 'c'.repeat(40), main: false, merged: false,
        commits: [{ sha: 'c'.repeat(40), subject: 'live branch change', author: 'agent-3', at: time(3), merge: false }],
        files: [{ path: 'live.txt', status: 'A', additions: 2, deletions: 0 }],
        diff: 'diff --git a/live.txt b/live.txt\n+LIVE_BRANCH_CODE',
        contributors: ['agent-3'] },
    ],
  };
  const before = codeAt(code, at(9), at(10));
  assert.equal(before.partial, true);
  assert.equal(before.diff, '');
  assert.equal(before.files.length, 0);
  assert.ok(!JSON.stringify(before).includes('CODE_SECRET'));
  assert.ok(!JSON.stringify(before).includes('later commit'));
  const liveBranch = before.branches.find(branch => branch.name === 'feat/live');
  assert.ok(liveBranch);
  assert.equal(liveBranch.diff, 'diff --git a/live.txt b/live.txt\n+LIVE_BRANCH_CODE');
  assert.equal(liveBranch.files[0].path, 'live.txt');
  assert.equal(liveBranch.partial, false);
  const cut = codeAt(code, at(10), at(10));
  assert.equal(cut.partial, true);
  assert.equal(cut.diff, '');
  assert.equal(cut.files.length, 0);
  assert.deepEqual(Array.from(cut.commits, c => c.subject), ['early commit']);
  assert.deepEqual(Array.from(cut.contributors, c => c.name), ['agent-1']);
  assert.ok(!JSON.stringify(cut).includes('CODE_SECRET'));
  assert.ok(!JSON.stringify(cut).includes('later commit'));
  assert.ok(!JSON.stringify(cut).includes('"y"'));
  const empty = codeAt({
    available: true, diff: 'diff --git a/empty b/empty\n+DIFF_OK',
    files: [{ path: 'empty', status: 'A', additions: 0, deletions: 0 }], commits: [],
  }, at(10), at(10));
  assert.equal(empty.partial, false);
  assert.equal(empty.diff, 'diff --git a/empty b/empty\n+DIFF_OK');
  assert.equal(empty.files.length, 1);
});

function createRenderContext() {
  const makeElement = tag => ({
    tagName: String(tag).toUpperCase(), className: '', id: '', hidden: false,
    dataset: {}, style: { setProperty: noop }, children: [], textContent: '',
    attributes: new Map(), listeners: new Map(),
    append(...children) {
      for (const child of children) {
        this.children.push(child);
        if (child && typeof child === 'object') child.parentNode = this;
      }
    },
    replaceChildren(...children) { this.children = []; this.append(...children); },
    setAttribute(name, value) { this.attributes.set(name, String(value)); },
    removeAttribute(name) { this.attributes.delete(name); },
    addEventListener(name, callback) { this.listeners.set(name, callback); },
    removeEventListener(name) { this.listeners.delete(name); },
    toggleAttribute: noop, contains: () => false,
  });
  const byId = new Map();
  const document = {
    createElement: makeElement,
    createElementNS: (_ns, tag) => makeElement(tag),
    createTextNode: text => ({ nodeType: 3, textContent: String(text), children: [] }),
    getElementById(id) {
      if (!byId.has(id)) { const el = makeElement('div'); el.id = id; byId.set(id, el); }
      return byId.get(id);
    },
    addEventListener: noop, activeElement: null,
    documentElement: { clientWidth: 1000, clientHeight: 800 }, querySelectorAll: () => [],
  };
  const renderContext = vm.createContext({
    document, window: { addEventListener: noop }, AbortSignal,
    fetch: () => new Promise(noop),
  });
  vm.runInContext(readFileSync(join(__dirname, 'webassets/app.js'), 'utf8'), renderContext);
  return { document, renderContext };
}

test('Recorded event types use pills and event text renders literally as code', () => {
  const { renderContext } = createRenderContext();
  const eventEntry = vm.runInContext('eventEntry', renderContext);
  const event = { at: time(0), time: Date.parse(time(0)), text: '<em>Fix imports</em>\nThen test them' };
  const claim = eventEntry({ ...event, kind: 'board', label: 'CLAIM' });
  const update = eventEntry({ ...event, kind: 'board', label: 'SET' });
  const review = eventEntry({ ...event, kind: 'review', label: 'Approved' });
  const message = eventEntry({ ...event, kind: 'message', label: 'To team', to: 'team' });

  for (const [entry, label] of [[claim, 'CLAIM'], [update, 'SET'], [review, 'Approved']]) {
    const [pill] = entry.children[0].children;
    assert.equal(pill.className, 'msg-pill event-type');
    assert.equal(pill.textContent, label);
  }
  assert.equal(message.children[0].children[1].className, 'msg-pill protocol');
  for (const entry of [claim, update, review, message]) {
    const [code] = entry.children[1].children;
    assert.equal(code.tagName, 'CODE');
    assert.equal(code.textContent, event.text);
  }
});

test('timeline popover shares Messages markup and follows replay acknowledgements', () => {
  const { renderContext } = createRenderContext();
  const { eventEntry, fillEventToast, eventToast } = vm.runInContext('({ eventEntry, fillEventToast, eventToast })', renderContext);
  const message = {
    kind: 'message', slot: 'agent-1', account: 'agent-1', to: 'team', label: 'To team',
    at: time(0), time: Date.parse(time(0)), text: 'Ready for review.\n<literal>',
    acks: [{ account: 'agent-2', ackedAt: Date.parse(time(5)) }],
  };
  const shape = el => [el.tagName, el.className, el.textContent, el.children.map(shape)];
  for (const [ms, expected] of [[4, 'Ack 0/1'], [5, 'Ack 1/1']]) {
    vm.runInContext(`position = ${Date.parse(time(ms))}`, renderContext);
    fillEventToast(message);
    const [meta, body] = eventToast.children;
    assert.deepEqual(eventToast.children.map(shape), eventEntry(message).children.map(shape));
    assert.equal(meta.children[2].textContent, expected);
    assert.equal(body.children[0].tagName, 'CODE');
  }
  fillEventToast({ ...message, kind: 'board', label: 'CLAIM', text: '' });
  assert.equal(eventToast.children[0].children[0].className, 'msg-pill event-type');
  assert.equal(eventToast.children[1].children[0].textContent, 'No recorded text.');
});

test('live tree groups paths, opens diffs on demand, and only pulses changes while following', () => {
  const { document, renderContext } = createRenderContext();
  const renderCode = vm.runInContext('renderCode', renderContext);
  const panel = document.getElementById('code-panel');
  const state = vm.runInContext('panel => codePanelState.get(panel)', renderContext);
  const file = (path, ms, diff) => ({ path, updatedAt: time(ms), status: 'M', diff });
  const a = file('src/lib/a.rs', 5, '+fn first() {}');
  const b = file('src/lib/b.rs', 5, '+fn second() {}');
  const snapshot = edits => ({ available: true, liveEdits: edits });
  const render = (edits, ms) => renderCode(snapshot(edits), Date.parse(time(ms)), NaN);
  const get = key => state(panel).disclosures.get(key);
  render([a, b], 10);
  const aDetails = get(`file:${a.path}`);
  assert.equal(get('dir:src/lib/').children[0].textContent, 'src/lib/');
  assert.equal(aDetails.open, false);
  assert.equal(aDetails.parentNode.className, '');
  aDetails.open = true;
  aDetails.listeners.get('toggle')();
  assert.equal(aDetails.children.at(-1).tagName, 'PRE');
  assert.equal(aDetails.children.at(-1).children[0].textContent, a.diff);
  render([a, b], 11);
  assert.equal(get(`file:${a.path}`), aDetails);

  const changed = file(a.path, 12, '+fn changed() {}');
  get('dir:src/lib/').open = false;
  render([changed, b], 12);
  assert.equal(get('dir:src/lib/').open, false);
  assert.equal(get(`file:${a.path}`).open, true);
  assert.equal(get(`file:${a.path}`).parentNode.className, 'live-file-changed');
  assert.equal(get(`file:${b.path}`).parentNode.className, '');
  assert.equal(get(`file:${a.path}`).children.at(-1).children[0].textContent, changed.diff);

  vm.runInContext('follow = false', renderContext);
  render([changed, b], 6);
  assert.equal(get(`file:${a.path}`), undefined);
  vm.runInContext('follow = true', renderContext);
  render([changed, b], 12);
  assert.equal(get(`file:${a.path}`).parentNode.className, '');
});

test('renderCode hides the panel with flag off and renders safe DOM-only code details', () => {
  const { document, renderContext } = createRenderContext();
  const renderCode = vm.runInContext('renderCode', renderContext);
  const panel = document.getElementById('code-panel');
  assert.ok(panel);
  const textOf = value => {
    if (value == null) return '';
    if (value.nodeType === 3) return value.textContent;
    return [value.textContent || '', ...(value.children || []).map(textOf)].filter(Boolean).join('\n');
  };
  const findTag = (el, tag) => {
    if (el.tagName === tag) return el;
    for (const child of el.children || []) {
      const found = findTag(child, tag);
      if (found) return found;
    }
    return null;
  };

  renderCode(undefined, 100, 100);
  assert.equal(panel.hidden, false);
  assert.ok(textOf(panel).includes('--no-show-code'));

  renderCode({
    available: false, reason: 'No team repository recorded.',
    diff: 'CODE_SECRET', files: [{ path: 'SECRET_PATH' }],
  }, 100, 100);
  assert.equal(panel.hidden, false);
  const unavailable = textOf(panel);
  assert.ok(unavailable.includes('No team repository recorded.'));
  assert.ok(!unavailable.includes('CODE_SECRET'));
  assert.ok(!unavailable.includes('SECRET_PATH'));

  const code = {
    available: true, base: 'b'.repeat(40), head: 'h'.repeat(40), branch: 'feat/demo', truncated: true,
    diff: 'diff --git a/one.txt b/one.txt\n@@ -1 +1 @@\n-old\n+DIFF_SECRET',
    files: [{ path: 'one.txt', status: 'M', additions: 1, deletions: 1, binary: false }],
    commits: [{ sha: 'c'.repeat(40), subject: 'COMMIT_SECRET', author: 'agent-1', at: time(5), merge: true,
      files: [{ path: 'one.txt', status: 'M', additions: 1, deletions: 1 }] }],
    contributors: [{ name: 'agent-1', commits: 1, files: ['one.txt'] }],
    liveEdits: [{ path: 'live.go', status: 'M', additions: 2, deletions: 1, updatedAt: time(5),
      diff: 'diff --git a/live.go b/live.go\n-OLD_LIVE\n+DIFF_SECRET' }],
    branches: [{ name: 'main', head: 'c'.repeat(40), main: true, merged: true,
      commits: [{ sha: 'c'.repeat(40), subject: 'COMMIT_SECRET', author: 'agent-1', at: time(5), merge: true }],
      files: [{ path: 'one.txt', status: 'M', additions: 1, deletions: 1 }], contributors: ['agent-1'] }],
  };
  renderCode(code, Date.parse(time(5)), Date.parse(time(10)));
  const liveText = textOf(panel);
  for (const expected of ['DIFF_SECRET', 'COMMIT_SECRET', 'Live changes', 'live.go']) assert.ok(liveText.includes(expected), `live code panel missing ${expected}`);
  assert.ok(!liveText.includes('OLD_LIVE')); // Live diffs are lazy and closed by default.
  assert.equal(panel.children[1].open, false); // Git details start collapsed.

  renderCode(code, Date.parse(time(10)), Date.parse(time(10)));
  const fullText = textOf(panel);
  for (const expected of ['feat/demo', 'bbbbbbbbbbbb', 'hhhhhhhhhhhh', 'Team branch', 'Merged', 'Committed changes on team branch',
    'COMMIT_SECRET', 'agent-1', 'one.txt', 'Modified', '+1 -1', 'DIFF_SECRET', 'Truncated response', 'Live changes', 'live.go']) {
    assert.ok(fullText.includes(expected), `rendered code panel missing ${expected}`);
  }
  const pre = findTag(panel, 'PRE');
  assert.ok(pre);
  assert.ok(pre.children.some(child => child.nodeType === 3 && child.textContent === '\n'));
  assert.ok(pre.children.some(child => child.className?.includes('diff-add')));
  assert.ok(pre.children.some(child => child.className?.includes('diff-del')));
});

