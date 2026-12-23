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
  const dir = await mkdtemp(join(tmpdir(), 'runner-test-'));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const repo = join(dir, 'source repo');
  await mkdir(repo);
  const git = (...args) => exec('git', ['-c', 'core.hooksPath=/dev/null', ...args], { cwd: repo });
  await git('init', '-q');
  await writeFile(join(repo, 'greeting.txt'), 'hello\n');
  await git('add', '.');
  await git('-c', 'user.name=Test', '-c', 'user.email=test@example.invalid', '-c', 'commit.gpgsign=false', 'commit', '-qm', 'baseline');
  await writeFile(join(repo, 'greeting.txt'), 'uncommitted source edit\n');
  await writeFile(join(dir, 'task.md'), 'Change the greeting.\n');
  const run = async (roles, timeoutSeconds = 10) => {
    await writeFile(join(dir, 'team.json'), JSON.stringify({ roles, timeoutSeconds }));
    return exec(process.execPath, [runner, repo, join(dir, 'task.md'), join(dir, 'team.json')], {
      env: { ...process.env, TMPDIR: dir },
    });
  };
  const artifacts = async () => {
    const name = (await readdir(dir)).find(name => name.startsWith('team-runner-'));
    assert.ok(name);
    return join(dir, name);
  };
  return { repo, run, artifacts };
}

test('runs mixed CLI adapters from the same commit and hands a patch to review', async t => {
  const { repo, run, artifacts } = await fixture(t);
  await run({
    implement: node(`
      const fs = require('node:fs');
      if (!fs.readFileSync(0, 'utf8').includes('Change the greeting.')) process.exit(1);
      if (fs.readFileSync('greeting.txt', 'utf8') !== 'hello\\n') process.exit(2);
      if (fs.realpathSync(process.env.PWD) !== fs.realpathSync(process.cwd())) process.exit(3);
      fs.writeFileSync('greeting.txt', 'hej\\n');
      fs.writeFileSync('new.txt', 'new file\\n');
      console.log('implemented');
    `),
    'test-plan': [...node(`
      const fs = require('node:fs');
      if (!process.argv[1].includes('Change the greeting.')) process.exit(1);
      if (fs.readFileSync('greeting.txt', 'utf8') !== 'hello\\n') process.exit(2);
      if (fs.realpathSync(process.env.PWD) !== fs.realpathSync(process.cwd())) process.exit(3);
      console.log('assert greeting');
    `), '{prompt}'],
    review: node(`
      const fs = require('node:fs');
      const path = require('node:path');
      if (fs.realpathSync(process.env.PWD) !== fs.realpathSync(process.cwd())) process.exit(3);
      const prompt = fs.readFileSync(0, 'utf8');
      const read = name => fs.readFileSync(path.join('..', name), 'utf8');
      if (!prompt.includes('implementation.patch') || !read('implementation.patch').includes('+hej')) process.exit(1);
      if (!read('test-plan.stdout.txt').includes('assert greeting')) process.exit(2);
      console.log('reviewed');
    `),
  });
  const dir = await artifacts();
  assert.match(await readFile(join(dir, 'implementation.patch'), 'utf8'), /\+new file/);
  assert.equal(await readFile(join(dir, 'review.stdout.txt'), 'utf8'), 'reviewed\n');
  assert.equal(await readFile(join(repo, 'greeting.txt'), 'utf8'), 'uncommitted source edit\n');
});

test('times out a worker, keeps diagnostics and skips review', async t => {
  const { run, artifacts } = await fixture(t);
  await assert.rejects(run({
    implement: node(`console.error('started'); setInterval(() => {}, 100);`),
    'test-plan': node(''),
    review: node('throw Error("review should not run")'),
  }, 1), /implement: timed out/);
  const dir = await artifacts();
  assert.equal(await readFile(join(dir, 'implement.stderr.txt'), 'utf8'), 'started\n');
  await assert.rejects(readFile(join(dir, 'review.stdout.txt')), { code: 'ENOENT' });
});
