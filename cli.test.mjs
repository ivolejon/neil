import assert from 'node:assert/strict';
import { mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { main } from './lib/cli.mjs';
import { ensureSharedLayout, onboardGeneration } from './lib/store.mjs';

async function workerFixture(t) {
  const dir = await mkdtemp(join(tmpdir(), 'bassino-cli-'));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const runDir = join(dir, 'run');
  await ensureSharedLayout(runDir);
  await writeFile(join(runDir, 'run.json'), `${JSON.stringify({ claimTtlSeconds: 3600, peerReview: true })}\n`);
  const accounts = {
    worker1: await onboardGeneration(runDir, 'worker1', 1),
    worker2: await onboardGeneration(runDir, 'worker2', 1),
  };
  const envFor = slot => ({
    BASSINO_RUN: runDir,
    BASSINO_SLOT: slot,
    BASSINO_ACCOUNT: accounts[slot],
  });
  return { dir, runDir, accounts, envFor };
}

test('CLI board and message commands work end to end', async t => {
  const { dir, envFor } = await workerFixture(t);
  await writeFile(join(dir, 'detail.txt'), 'full detail text\n');
  const admitted = await main(
    ['board', 'write', 'PATCH_SUMMARY', 'files=a | idea=test | evidence=node --test passes', '--detail', 'detail.txt', '--delegation', 'work', '--note'],
    envFor('worker1'),
    dir,
  ).catch(error => error);
  assert.match(admitted.message, /unknown option --note/);

  const note = await main(
    ['board', 'write', 'PATCH_SUMMARY', 'files=a | idea=test | evidence=node --test passes', '--detail', 'detail.txt', '--delegation', 'work'],
    envFor('worker1'),
    dir,
  );
  const label = note.match(/G\d+/)[0];
  assert.match(await main(['board', 'read'], envFor('worker2'), dir), /files=a \| idea=test/);
  assert.match(await main(['board', 'grep', 'files=a&idea=test'], envFor('worker2'), dir), /1 match/);
  assert.match(await main(['board', 'unfold', label], envFor('worker2'), dir), /full detail text/);

  assert.match(await main(['msg', 'send', 'worker2', 'please check'], envFor('worker1'), dir), /^sent M\d+/);
  assert.match(await main(['msg', 'inbox'], envFor('worker2'), dir), /please check/);
  assert.equal(await main(['msg', 'inbox'], envFor('worker1'), dir), '(no unread messages)');

  const claimed = await main(['claim', 'parser work', '--delegation', 'parser'], envFor('worker1'), dir);
  assert.match(claimed, /^claimed G\d+/);
  assert.match(claimed, /expires/);
  assert.match(await main(['retire', '--reason', 'done'], envFor('worker1'), dir), /^retired worker1-g1/);
  await assert.rejects(main(['board', 'write', 'FACT', 'after retire'], envFor('worker1'), dir), /has retired/);
  assert.match(await main(['review', 'list'], envFor('worker2'), dir), /no open review requests/);
});
