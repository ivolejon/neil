import assert from 'node:assert/strict';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import {
  appendMessage,
  appendNote,
  boardGrep,
  boardRead,
  checkMergeApproval,
  ensureSharedLayout,
  hasUnread,
  liveBoardView,
  parseBooleanExpression,
  readReviewEvents,
  recordMerge,
  renderBoardEntries,
  requestReview,
  reviewList,
  runPaths,
  snapshotForSlot,
  submitReview,
  unfoldNotes,
  writeCursor,
} from './lib/store.mjs';

async function runDirFixture(t) {
  const runDir = await mkdtemp(join(tmpdir(), 'bassino-store-'));
  t.after(() => rm(runDir, { recursive: true, force: true }));
  await ensureSharedLayout(runDir);
  await writeFile(join(runDir, 'run.json'), `${JSON.stringify({ claimTtlSeconds: 3600, peerReview: true })}\n`);
  return runDir;
}

test('board validation, claim expiry, delegation replacement and folding', async t => {
  const runDir = await runDirFixture(t);
  const first = await appendNote(runDir, { type: 'FACT', text: 'parser accepts input', slot: 'worker1', account: 'worker1-g1' });
  assert.equal(first.label, 'G1');
  await assert.rejects(
    appendNote(runDir, { type: 'FACT', text: 'x'.repeat(101), slot: 'worker1', account: 'worker1-g1' }),
    /at most 100 characters/,
  );
  await assert.rejects(
    appendNote(runDir, { type: 'FACT', text: 'two\nlines', slot: 'worker1', account: 'worker1-g1' }),
    /single line/,
  );
  await assert.rejects(
    appendNote(runDir, { type: 'PATCH_SUMMARY', text: 'files=a | idea=b | evidence=tbd', slot: 'worker1', account: 'worker1-g1' }),
    /concrete evidence/,
  );
  await assert.rejects(
    appendNote(runDir, { type: 'PATCH_SUMMARY', text: 'files=a | evidence=test passes', slot: 'worker1', account: 'worker1-g1' }),
    /files=, idea= and evidence=/,
  );
  await appendNote(runDir, { type: 'PATCH_SUMMARY', text: 'files=a | idea=first | evidence=test passes', delegationId: 'work', slot: 'worker1', account: 'worker1-g1' });
  await appendNote(runDir, { type: 'PATCH_SUMMARY', text: 'files=a | idea=second | evidence=test passes', delegationId: 'work', slot: 'worker1', account: 'worker1-g1' });
  const failNote = await appendNote(runDir, { type: 'FAIL', text: 'hypothesis broken', detail: 'long detail', delegationId: 'work', slot: 'worker1', account: 'worker1-g1' });
  await appendNote(runDir, { type: 'FACT', text: 'parser accepts input', slot: 'worker2', account: 'worker2-g1' });
  await appendNote(runDir, { type: 'CLAIM', text: 'old claim', slot: 'worker1', account: 'worker1-g1', expiresAt: new Date(Date.now() - 60_000).toISOString() });

  const entries = (await readFile(runPaths(runDir).board, 'utf8')).trim().split('\n').map(JSON.parse);
  const live = liveBoardView(entries);
  const rendered = renderBoardEntries(live);
  assert.doesNotMatch(rendered, /idea=first/);
  assert.doesNotMatch(rendered, /idea=second/);
  assert.match(rendered, /hypothesis broken/);
  assert.doesNotMatch(rendered, /old claim/);
  assert.match(rendered, /\(x2\)/);
  assert.match(rendered, /\[unfoldable\]/);

  const unfolded = await unfoldNotes(runDir, [failNote.label, 'G99']);
  assert.equal(unfolded.results[0].detail, 'long detail');
  assert.deepEqual(unfolded.unknown, ['G99']);
  assert.match(await boardRead(runDir), /hypothesis broken/);
});

test('board grep supports boolean expressions and searches history', async t => {
  const runDir = await runDirFixture(t);
  await appendNote(runDir, { type: 'OBSERVED', text: 'parser crash on input', slot: 'worker1', account: 'worker1-g1' });
  await appendNote(runDir, { type: 'FAIL', text: 'lexer crash was wrong', slot: 'worker1', account: 'worker1-g1' });
  await appendNote(runDir, { type: 'FACT', text: 'null pointer in xref mode', slot: 'worker2', account: 'worker2-g1' });
  await appendNote(runDir, { type: 'CLAIM', text: 'old parser crash claim', slot: 'worker1', account: 'worker1-g1', expiresAt: new Date(Date.now() - 60_000).toISOString() });

  const or = await boardGrep(runDir, 'parser|lexer', '', 500);
  assert.equal(or.total, 3);
  const and = await boardGrep(runDir, '(parser|lexer)&crash', '', 500);
  assert.equal(and.total, 3);
  const phrase = await boardGrep(runDir, 'null pointer&xref mode', '', 500);
  assert.equal(phrase.total, 1);
  const typed = await boardGrep(runDir, '', 'FAIL', 500);
  assert.equal(typed.total, 1);
  assert.equal((await boardGrep(runDir, 'parser crash', '', 1)).returned, 1);
  assert.ok(parseBooleanExpression('a&(b|c)'));
  assert.throws(() => parseBooleanExpression('a&'), /invalid grep expression/);
});

test('parallel board appends keep unique sequence numbers', async t => {
  const runDir = await runDirFixture(t);
  await Promise.all(Array.from({ length: 30 }, (_, index) =>
    appendNote(runDir, { type: 'FACT', text: `note ${index}`, slot: 'worker1', account: 'worker1-g1' })));
  const entries = (await readFile(runPaths(runDir).board, 'utf8')).trim().split('\n').map(JSON.parse);
  assert.equal(entries.length, 30);
  assert.deepEqual(entries.map(entry => entry.seq).sort((a, b) => a - b), Array.from({ length: 30 }, (_, i) => i + 1));
  assert.equal(new Set(entries.map(entry => entry.label)).size, 30);
});

test('snapshots deliver unread board and messages and advance cursors', async t => {
  const runDir = await runDirFixture(t);
  await appendNote(runDir, { type: 'FACT', text: 'from worker1', slot: 'worker1', account: 'worker1-g1' });
  await appendNote(runDir, { type: 'FACT', text: 'from worker2', slot: 'worker2', account: 'worker2-g1' });
  await appendMessage(runDir, { fromSlot: 'worker1', fromAccount: 'worker1-g1', to: 'worker2', text: 'direct hello' });
  await appendMessage(runDir, { fromSlot: 'worker1', fromAccount: 'worker1-g1', to: 'team', text: 'team hello' });
  await appendMessage(runDir, { fromSlot: 'worker2', fromAccount: 'worker2-g1', to: 'team', text: 'own hello' });

  assert.equal(await hasUnread(runDir, 'worker2', 'worker2-g1'), true);
  const snapshot = await snapshotForSlot(runDir, 'worker2', 'worker2-g1');
  assert.match(renderBoardEntries(snapshot.board), /from worker1/);
  assert.doesNotMatch(renderBoardEntries(snapshot.board), /from worker2/);
  assert.match(snapshot.messages.map(message => message.text).join('\n'), /direct hello/);
  assert.match(snapshot.messages.map(message => message.text).join('\n'), /team hello/);
  assert.doesNotMatch(snapshot.messages.map(message => message.text).join('\n'), /own hello/);
  await writeCursor(runDir, 'worker2', snapshot.nextCursor);
  assert.equal(await hasUnread(runDir, 'worker2', 'worker2-g1'), false);
  const empty = await snapshotForSlot(runDir, 'worker2', 'worker2-g1');
  assert.equal(empty.board.length, 0);
  assert.equal(empty.messages.length, 0);

  await appendNote(runDir, { type: 'FAIL', text: 'new failure', slot: 'worker1', account: 'worker1-g1' });
  assert.equal(await hasUnread(runDir, 'worker2', 'worker2-g1'), true);
  const freshSnapshot = await snapshotForSlot(runDir, 'worker2', 'worker2-g1', { fresh: true });
  assert.ok(freshSnapshot.board.length >= 2);
});

test('merge approval requires another worker and current head', async t => {
  const runDir = await runDirFixture(t);
  const request = await requestReview(runDir, { branch: 'worker1/a', head: 'abc123', slot: 'worker1', account: 'worker1-g1', note: 'review me' });
  assert.equal(request.id, 'R1');
  assert.equal(checkMergeApproval(await readReviewEvents(runDir), 'worker1/a', 'abc123').ok, false);
  await assert.rejects(
    submitReview(runDir, { requestId: 'R1', decision: 'approve', slot: 'worker1', account: 'worker1-g1', note: '' }),
    /cannot review your own branch/,
  );
  await submitReview(runDir, { requestId: 'R1', decision: 'approve', slot: 'worker2', account: 'worker2-g1', note: 'looks good' });
  assert.equal(checkMergeApproval(await readReviewEvents(runDir), 'worker1/a', 'abc123').ok, true);
  assert.equal(checkMergeApproval(await readReviewEvents(runDir), 'worker1/a', 'def456').ok, false);
  await submitReview(runDir, { requestId: 'R1', decision: 'changes', slot: 'worker2', account: 'worker2-g1', note: 'fix it' });
  assert.equal(checkMergeApproval(await readReviewEvents(runDir), 'worker1/a', 'abc123').ok, false);
  assert.equal((await reviewList(runDir))[0].approved, false);
  await submitReview(runDir, { requestId: 'R1', decision: 'approve', slot: 'worker2', account: 'worker2-g1', note: 'fixed' });
  await recordMerge(runDir, { requestId: 'R1', branch: 'worker1/a', head: 'abc123', commit: 'merge123', slot: 'worker1', account: 'worker1-g1' });
  assert.equal((await reviewList(runDir)).length, 0);
  assert.match(checkMergeApproval(await readReviewEvents(runDir), 'worker1/a', 'abc123').reason, /already merged/);
});
