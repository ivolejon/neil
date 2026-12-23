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
