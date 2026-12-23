const assert = require('node:assert/strict');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { mkdtempSync, rmSync, writeFileSync } = require('node:fs');
const { tmpdir } = require('node:os');
const { join } = require('node:path');
const test = require('node:test');

// A deterministic Neil stand-in lets us exercise real Pi RPC without a model or network.
const neil = `#!/usr/bin/env node
const { mkdirSync, symlinkSync, writeFileSync } = require('node:fs');
const { basename, join } = require('node:path');
const [, , command, root, rawVariant] = process.argv;
const variant = basename(rawVariant).replace(/[^a-zA-Z0-9._-]/g, '_');
if (command === 'dashboard') {
  console.log('http://127.0.0.1:12345/');
  setTimeout(() => {}, 3000);
} else {
  const dir = join(root, 'neil-' + variant);
  mkdirSync(dir);
  console.log('Run directory: ' + dir);
  console.log('Branch: feat/untrusted-stdout\\nPatch: /untrusted-stderr');
  const legacy = join(dir, 'implementation.patch');
  const record = { outputVersion: 1, status: 'completed' };
  if (variant === 'both') {
    record.resultBranch = 'feat/agent-dashboard';
    record.patchPath = join(root, 'custom output.patch');
    writeFileSync(record.patchPath, '');
  } else if (variant === 'failed') {
    record.status = 'failed';
    record.resultBranch = 'feat/never-show';
    record.patchPath = join(root, 'partial.patch');
    writeFileSync(record.patchPath, '');
    process.exitCode = 23;
  } else if (variant === 'legacy' || variant === 'legacy-link') {
    delete record.outputVersion;
  }
  if (variant === 'legacy' || variant === 'neither') writeFileSync(legacy, '');
  if (variant === 'legacy-link') symlinkSync(join(root, 'custom output.patch'), legacy);
  writeFileSync(join(dir, 'run.json'), JSON.stringify(record));
}
`;

// Pi frames JSON records with LF only, not with Unicode line separators.
async function* records(stream) {
  stream.setEncoding('utf8');
  let pending = '';
  for await (const chunk of stream) {
    const lines = (pending + chunk).split('\n');
    pending = lines.pop();
    for (const line of lines) yield JSON.parse(line);
  }
}

test('Pi RPC completion and status report recorded artifacts, not agent text', { timeout: 20000 }, async () => {
  const dir = mkdtempSync(join(tmpdir(), 'neil-pi-rpc-'));
  const fixture = join(dir, 'fixture-neil');
  writeFileSync(fixture, neil, { mode: 0o700 });
  const pi = spawn('pi', [
    '--mode', 'rpc', '--offline', '--no-session', '--no-mcp', '--no-approve', '--no-extensions', '--no-skills',
    '--no-context-files', '--agent-dir', join(dir, 'pi'), '-e', join(__dirname, '../../integrations/pi/neil.ts'),
  ], { cwd: dir, env: { ...process.env, NEIL_BIN: fixture, TMPDIR: dir }, stdio: ['pipe', 'pipe', 'inherit'] });
  const exited = once(pi, 'close');
  const stream = records(pi.stdout);
  const timer = setTimeout(() => pi.kill('SIGKILL'), 15000);
  const send = command => pi.stdin.write(JSON.stringify(command) + '\n');
  async function nextMatching(predicate) {
    for (;;) {
      const { done, value } = await stream.next();
      assert.ok(!done, 'Pi exited before the expected RPC record');
      assert.ok(!['agent_start', 'message_start'].includes(value.type), 'The Pi command must not start a model turn');
      if (predicate(value)) return value;
    }
  }
  try {
    const variants = [
      { name: 'both', branch: 'feat/agent-dashboard', patch: join(dir, 'custom output.patch') },
      { name: 'failed', failed: true, patch: join(dir, 'partial.patch') },
      { name: 'neither' },
      { name: 'legacy', patch: join(dir, 'neil-legacy', 'implementation.patch') },
      { name: 'legacy-link' },
    ];
    const isNotify = result => event => event.type === 'extension_ui_request' && event.method === 'notify' && event.message.startsWith(result);
    for (const { name, branch, patch, failed } of variants) {
      const result = failed ? 'Neil failed (exit 23)' : 'Neil completed';
      const expectArtifacts = ({ message, notifyType }) => {
        assert.equal(notifyType, failed ? 'error' : 'info');
        const details = message.split(' · ');
        assert.equal(details.find(text => text.startsWith('Branch: ')), branch ? 'Branch: ' + branch : undefined);
        assert.equal(details.find(text => text.startsWith('Patch: ')), patch ? 'Patch: ' + patch : undefined);
        assert.ok(details.some(text => text.startsWith('Log: ')));
        assert.doesNotMatch(message, /untrusted|never-show/);
      };
      send({ type: 'prompt', message: `/neil run "${dir}" ${name} fixture.json` });
      expectArtifacts(await nextMatching(isNotify(result)));
      send({ type: 'prompt', message: '/neil status' });
      expectArtifacts(await nextMatching(isNotify(result)));
    }
    send({ type: 'prompt', message: '/neil make the greeting friendlier' });
    const natural = await nextMatching(isNotify('Neil completed'));
    assert.ok(natural.message.includes('Log: '), natural.message);
  } finally {
    pi.stdin.end();
    try {
      // Allow the final prompt response to drain before waiting on stdio closure.
      for await (const _ of stream) { /* drain */ }
      const [code] = await exited;
      assert.equal(code, 0, 'Pi did not shut down cleanly');
    } finally {
      clearTimeout(timer);
      rmSync(dir, { recursive: true, force: true });
    }
  }
});
