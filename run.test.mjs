import { execFile } from 'node:child_process';
import assert from 'node:assert/strict';
import { mkdtemp, mkdir, readFile, readdir, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

const exec = promisify(execFile);
const runner = fileURLToPath(new URL('./run.mjs', import.meta.url));
const node = code => [process.execPath, '-e', code];

async function fixture(t) {
  const dir = await mkdtemp(join(tmpdir(), 'bassino-test-'));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const repo = join(dir, 'source repo');
  await mkdir(repo);
  const git = (...args) => exec('git', ['-c', 'core.hooksPath=/dev/null', ...args], { cwd: repo });
  await git('init', '-q');
  await writeFile(join(repo, 'greeting.txt'), 'hello\n');
  await writeFile(join(repo, 'package.json'), `${JSON.stringify({
    name: 'fixture',
    private: true,
    type: 'module',
    scripts: { test: 'node --test' },
  }, null, 2)}\n`);
  await writeFile(join(repo, 'greeting.test.mjs'), [
    "import test from 'node:test';",
    "import assert from 'node:assert/strict';",
    "import { readFileSync } from 'node:fs';",
    "test('greeting', () => assert.equal(readFileSync('greeting.txt', 'utf8'), 'hello\\n'));",
    '',
  ].join('\n'));
  await git('add', '.');
  await git('-c', 'user.name=Test', '-c', 'user.email=test@example.invalid', '-c', 'commit.gpgsign=false', 'commit', '-qm', 'baseline');
  await writeFile(join(repo, 'greeting.txt'), 'uncommitted source edit\n');
  const task = join(dir, 'task.md');
  await writeFile(task, 'Add two small files through the team and merge them.\n');
  const config = join(dir, 'bassino.json');
  const run = async (value, extraEnv = {}) => {
    await writeFile(config, `${JSON.stringify({
      workers: 2,
      agent: node('console.log("noop")'),
      timeoutSeconds: 10,
      maxTurnsPerSlot: 4,
      runTimeoutSeconds: 60,
      wakeStaggerSeconds: 0,
      claimTtlSeconds: 3600,
      checks: 'node --test',
      peerReview: true,
      ...value,
    }, null, 2)}\n`);
    return exec(process.execPath, [runner, repo, task, config], {
      env: { ...process.env, TMPDIR: dir, ...extraEnv },
      maxBuffer: 16 * 1024 * 1024,
    });
  };
  const artifacts = async () => {
    const names = await readdir(dir);
    const name = names.find(entry => entry.startsWith('bassino-'));
    assert.ok(name, 'run directory exists');
    return join(dir, name);
  };
  return { dir, repo, run, artifacts };
}

test('two workers claim, review, merge and produce a combined patch', async t => {
  const { repo, run, artifacts } = await fixture(t);
  const worker = `
    const fs = require('node:fs');
    const { execFileSync } = require('node:child_process');
    const slot = process.env.BASSINO_SLOT;
    const bassino = (...args) => execFileSync('bassino', args, { encoding: 'utf8' });
    const git = (...args) => execFileSync('git', args, { encoding: 'utf8' });
    const branch = slot + '/work';
    const file = slot + '.txt';
    let boardBefore = '';
    try { boardBefore = bassino('board', 'read'); } catch {}
    if (boardBefore.includes('PATCH_SUMMARY] files=' + file)) {
      bassino('retire', '--reason', file + ' already merged');
      console.log(slot + ' already recorded');
      process.exit(0);
    }
    let branchExists = true;
    try { git('rev-parse', '--verify', 'refs/heads/' + branch); } catch { branchExists = false; }
    if (!branchExists) {
      bassino('claim', slot + ': add ' + file, '--delegation', slot);
      git('fetch', 'origin', 'main');
      git('checkout', '-b', branch, 'origin/main');
      fs.writeFileSync(file, slot + '\\n');
      git('add', '-A');
      git('commit', '-m', slot + ': add ' + file);
      git('push', 'origin', branch);
      bassino('review', 'request', branch, '--note', 'please review ' + file);
    }
    let list = '';
    try { list = bassino('review', 'list'); } catch {}
    const other = slot === 'worker1' ? 'worker2' : 'worker1';
    const pending = list.split('\\n').find(line => line.includes('branch=' + other + '/work') && line.includes('status=pending'));
    if (pending) {
      const id = pending.split(' ')[0];
      bassino('review', 'approve', id, '--note', 'reviewed ' + file);
    }
    let board = bassino('board', 'read');
    const alreadyMerged = board.includes('PATCH_SUMMARY] files=' + file);
    let merged = alreadyMerged;
    if (!merged) {
      try {
        bassino('merge', branch);
        merged = true;
      } catch (error) {
        console.error('merge pending: ' + (error.stderr || error.message));
      }
    }
    if (merged) {
      if (!alreadyMerged) {
        bassino('board', 'write', 'PATCH_SUMMARY', 'files=' + file + ' | idea=add ' + file + ' | evidence=node --test passes', '--delegation', slot);
      }
      bassino('retire', '--reason', file + ' merged');
    }
    console.log(slot + ' merged=' + merged);
  `;
  await run({ workers: 2, agent: node(worker), maxTurnsPerSlot: 4, peerReview: true, wakeStaggerSeconds: 0.01 });
  const runDir = await artifacts();
  const patch = await readFile(join(runDir, 'implementation.patch'), 'utf8');
  assert.match(patch, /\+worker1/);
  assert.match(patch, /\+worker2/);
  assert.match(patch, /worker1\.txt/);
  assert.match(patch, /worker2\.txt/);
  const board = await readFile(join(runDir, 'shared', 'board.jsonl'), 'utf8');
  assert.match(board, /"type":"ONBOARD"/);
  assert.match(board, /"type":"CLAIM"/);
  assert.match(board, /"type":"PATCH_SUMMARY"/);
  assert.match(board, /"type":"RETIRE"/);
  const meta = JSON.parse(await readFile(join(runDir, 'run.json'), 'utf8'));
  assert.ok(meta.turns >= 2);
  assert.ok(meta.main);
  assert.equal(await readFile(join(repo, 'greeting.txt'), 'utf8'), 'uncommitted source edit\n');
});

test('merge requires a peer approval and passing checks', async t => {
  const { repo, run, artifacts } = await fixture(t);
  const worker = `
    const fs = require('node:fs');
    const { execFileSync } = require('node:child_process');
    const slot = process.env.BASSINO_SLOT;
    const runDir = process.env.BASSINO_RUN;
    const bassino = (...args) => execFileSync('bassino', args, { encoding: 'utf8' });
    const git = (...args) => execFileSync('git', args, { encoding: 'utf8' });
    const report = runDir + '/report.txt';
    if (slot === 'worker2') {
      const list = bassino('review', 'list');
      const pending = list.split('\\n').find(line => line.includes('branch=w1') && line.includes('status=pending'));
      if (pending) bassino('review', 'approve', pending.split(' ')[0], '--note', 'looks fine');
      console.log('worker2 checked review list');
      process.exit(0);
    }
    let branchExists = true;
    try { git('rev-parse', '--verify', 'refs/heads/w1'); } catch { branchExists = false; }
    if (!branchExists) {
      git('fetch', 'origin', 'main');
      git('checkout', '-b', 'w1', 'origin/main');
      fs.writeFileSync('w1.txt', 'w1\\n');
      git('add', '-A');
      git('commit', '-m', 'w1');
      git('push', 'origin', 'w1');
      try {
        bassino('merge', 'w1');
        fs.appendFileSync(report, 'unexpected merge before review\\n');
      } catch (error) {
        fs.appendFileSync(report, 'no-review: ' + (error.stderr || error.message) + '\\n');
      }
      bassino('review', 'request', 'w1', '--note', 'please review');
    } else {
      try {
        bassino('merge', 'w1');
        fs.appendFileSync(report, 'unexpected merge with failing checks\\n');
      } catch (error) {
        fs.appendFileSync(report, 'checks: ' + (error.stderr || error.message) + '\\n');
      }
      bassino('retire', '--reason', 'test complete');
    }
  `;
  await run({
    workers: 2,
    agent: node(worker),
    maxTurnsPerSlot: 2,
    peerReview: true,
    checks: 'node -e "process.exit(1)"',
  });
  const runDir = await artifacts();
  const report = await readFile(join(runDir, 'report.txt'), 'utf8');
  assert.match(report, /no-review:/);
  assert.match(report, /review request|approval/i);
  assert.match(report, /checks:/);
  assert.match(report, /checks failed/i);
  assert.equal((await readFile(join(runDir, 'implementation.patch'), 'utf8')).trim(), '');
  assert.equal(await readFile(join(repo, 'greeting.txt'), 'utf8'), 'uncommitted source edit\n');
});

test('a retiring worker gets a replacement generation with the board snapshot', async t => {
  const { run, artifacts } = await fixture(t);
  const worker = `
    const { execFileSync } = require('node:child_process');
    const slot = process.env.BASSINO_SLOT;
    const account = process.env.BASSINO_ACCOUNT;
    const bassino = (...args) => execFileSync('bassino', args, { encoding: 'utf8' });
    if (slot === 'worker1') {
      if (account.endsWith('-g1')) {
        bassino('retire', '--reason', 'hand over to replacement');
      } else {
        bassino('board', 'write', 'FACT', 'replacement ' + account + ' ran', '--delegation', 'handover');
        bassino('retire', '--reason', 'replacement done');
      }
      process.exit(0);
    }
    const board = bassino('board', 'read');
    if (!board.includes('FACT] worker2 alive')) {
      bassino('board', 'write', 'FACT', 'worker2 alive', '--delegation', 'worker2');
    } else {
      bassino('retire', '--reason', 'worker2 done');
    }
  `;
  await run({
    workers: 2,
    agent: node(worker),
    maxTurnsPerSlot: 2,
    peerReview: false,
    checks: '',
  });
  const runDir = await artifacts();
  const identities = await readFile(join(runDir, 'shared', 'identities.jsonl'), 'utf8');
  assert.match(identities, /"account":"worker1-g1"[^\n]*"status":"active"/);
  assert.match(identities, /"account":"worker1-g1"[^\n]*"status":"retired"/);
  assert.match(identities, /"account":"worker1-g2"/);
  const board = await readFile(join(runDir, 'shared', 'board.jsonl'), 'utf8');
  assert.match(board, /replacement worker1-g2 ran/);
  assert.match(board, /"type":"RETIRE"/);
  const meta = JSON.parse(await readFile(join(runDir, 'run.json'), 'utf8'));
  assert.equal(meta.workersUsed, 2);
  assert.ok(meta.workerGenerations >= 3);
  assert.ok(meta.turnsBySlot.worker1 >= 2);
  assert.ok(meta.turnsBySlot.worker2 >= 1);
  assert.ok(meta.generationsBySlot.worker1 >= 2);
});

test('a single worker merges without peer review when peerReview is disabled', async t => {
  const { repo, run, artifacts } = await fixture(t);
  const worker = `
    const fs = require('node:fs');
    const { execFileSync } = require('node:child_process');
    const bassino = (...args) => execFileSync('bassino', args, { encoding: 'utf8' });
    const git = (...args) => execFileSync('git', args, { encoding: 'utf8' });
    git('fetch', 'origin', 'main');
    git('checkout', '-b', 'single/work', 'origin/main');
    fs.writeFileSync('single.txt', 'single\\n');
    git('add', '-A');
    git('commit', '-m', 'single: add single.txt');
    git('push', 'origin', 'single/work');
    bassino('merge', 'single/work');
    bassino('board', 'write', 'PATCH_SUMMARY', 'files=single.txt | idea=add single | evidence=node --test passes', '--delegation', 'single');
    bassino('retire', '--reason', 'single merged');
    console.log('single merged');
  `;
  await run({
    workers: 1,
    agent: node(worker),
    maxTurnsPerSlot: 1,
    peerReview: false,
    checks: 'node --test',
    wakeStaggerSeconds: 0.01,
  });
  const runDir = await artifacts();
  const patch = await readFile(join(runDir, 'implementation.patch'), 'utf8');
  assert.match(patch, /\+single/);
  assert.match(patch, /single\.txt/);
  const meta = JSON.parse(await readFile(join(runDir, 'run.json'), 'utf8'));
  assert.equal(meta.workersUsed, 1);
  assert.equal(meta.workerGenerations, 1);
  assert.deepEqual(meta.turnsBySlot, { worker1: 1 });
  assert.deepEqual(meta.generationsBySlot, { worker1: 1 });
  assert.equal(await readFile(join(repo, 'greeting.txt'), 'utf8'), 'uncommitted source edit\n');
});

test('times out a worker, keeps diagnostics and leaves the source repo alone', async t => {
  const { repo, run, artifacts } = await fixture(t);
  await assert.rejects(
    run({
      workers: 1,
      agent: node(`console.error('started'); setInterval(() => {}, 100);`),
      timeoutSeconds: 1,
      maxTurnsPerSlot: 1,
      peerReview: false,
      checks: '',
    }),
    /worker1: timed out/,
  );
  const runDir = await artifacts();
  assert.equal(await readFile(join(runDir, 'turns', 'worker1', 'g1-t1', 'stderr.txt'), 'utf8'), 'started\n');
  assert.equal(await readFile(join(repo, 'greeting.txt'), 'utf8'), 'uncommitted source edit\n');
});

test('maxAgents caps replacement generations', async t => {
  const { run, artifacts } = await fixture(t);
  const worker = `
    const { execFileSync } = require('node:child_process');
    const slot = process.env.BASSINO_SLOT;
    const bassino = (...args) => execFileSync('bassino', args, { encoding: 'utf8' });
    if (slot === 'worker1') {
      bassino('retire', '--reason', 'handover');
      process.exit(0);
    }
    const board = bassino('board', 'read');
    if (!board.includes('FACT] worker2 alive')) {
      bassino('board', 'write', 'FACT', 'worker2 alive');
    } else {
      bassino('retire', '--reason', 'done');
    }
  `;
  await run({
    workers: 2,
    agent: node(worker),
    maxTurnsPerSlot: 2,
    maxAgents: 2,
    peerReview: false,
    checks: '',
  });
  const runDir = await artifacts();
  const identities = await readFile(join(runDir, 'shared', 'identities.jsonl'), 'utf8');
  assert.doesNotMatch(identities, /worker1-g2/);
  const meta = JSON.parse(await readFile(join(runDir, 'run.json'), 'utf8'));
  assert.equal(meta.maxAgents, 2);
  assert.equal(meta.workersUsed, 2);
  assert.equal(meta.workerGenerations, 2);
});

test('rejects the old roles config', async t => {
  const { run } = await fixture(t);
  await assert.rejects(run({ roles: { implement: ['node', '-e', ''] } }), /roles is no longer supported/);
});

test('rejects maxAgents below workers', async t => {
  const { run } = await fixture(t);
  await assert.rejects(run({ workers: 2, maxAgents: 1 }), /maxAgents must be an integer from workers/);
});
