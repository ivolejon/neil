#!/usr/bin/env node
import { open, readFile, mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { spawn } from 'node:child_process';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  ensureSharedLayout,
  getIdentity,
  hasOpenWork,
  hasUnread,
  onboardGeneration,
  renderBoardEntries,
  renderMessages,
  runPaths,
  snapshotForSlot,
  writeCursor,
} from './lib/store.mjs';
import { git, gitEnv, shellQuote } from './lib/util.mjs';

const usage = 'Usage: node run.mjs <repo> <task.md> <bassino.json>\nRuns on macOS and Linux.';
const cliPath = fileURLToPath(new URL('./bin/bassino.mjs', import.meta.url));

function parseConfig(text) {
  const config = JSON.parse(text);
  if (config?.roles !== undefined) {
    throw new Error('roles is no longer supported; use workers and agent');
  }
  const workers = config?.workers;
  if (!Number.isInteger(workers) || workers < 1 || workers > 256) {
    throw new Error('workers must be an integer from 1 to 256');
  }
  const argv = config?.agent;
  if (!Array.isArray(argv) || !argv.length || !argv.every(arg => typeof arg === 'string' && !arg.includes('\0')) || !argv[0] || argv[0] === '{prompt}') {
    throw new Error('agent must be a command and arguments as a JSON array');
  }
  const timeoutSeconds = config?.timeoutSeconds ?? 300;
  if (!Number.isInteger(timeoutSeconds) || timeoutSeconds < 1 || timeoutSeconds > 86400) {
    throw new Error('timeoutSeconds must be an integer from 1 to 86400');
  }
  const maxTurnsPerSlot = config?.maxTurnsPerSlot ?? 4;
  if (!Number.isInteger(maxTurnsPerSlot) || maxTurnsPerSlot < 1 || maxTurnsPerSlot > 1000) {
    throw new Error('maxTurnsPerSlot must be an integer from 1 to 1000');
  }
  const runTimeoutSeconds = config?.runTimeoutSeconds ?? 3600;
  if (!Number.isInteger(runTimeoutSeconds) || runTimeoutSeconds < 1 || runTimeoutSeconds > 86400) {
    throw new Error('runTimeoutSeconds must be an integer from 1 to 86400');
  }
  const wakeStaggerSeconds = config?.wakeStaggerSeconds ?? 0;
  if (typeof wakeStaggerSeconds !== 'number' || !Number.isFinite(wakeStaggerSeconds) || wakeStaggerSeconds < 0 || wakeStaggerSeconds > 86400) {
    throw new Error('wakeStaggerSeconds must be a number from 0 to 86400');
  }
  const claimTtlSeconds = config?.claimTtlSeconds ?? 3600;
  if (!Number.isInteger(claimTtlSeconds) || claimTtlSeconds < 1 || claimTtlSeconds > 86400) {
    throw new Error('claimTtlSeconds must be an integer from 1 to 86400');
  }
  const maxAgents = config?.maxAgents ?? workers * maxTurnsPerSlot;
  if (!Number.isInteger(maxAgents) || maxAgents < workers || maxAgents > 10000) {
    throw new Error('maxAgents must be an integer from workers to 10000');
  }
  const checks = config?.checks ?? '';
  if (typeof checks !== 'string' || checks.includes('\0')) {
    throw new Error('checks must be a string');
  }
  const peerReview = config?.peerReview ?? true;
  if (typeof peerReview !== 'boolean') {
    throw new Error('peerReview must be a boolean');
  }
  return {
    agent: argv,
    workers,
    maxAgents,
    timeoutMs: timeoutSeconds * 1000,
    maxTurnsPerSlot,
    runTimeoutMs: runTimeoutSeconds * 1000,
    wakeStaggerMs: wakeStaggerSeconds * 1000,
    claimTtlSeconds,
    checks,
    peerReview,
  };
}

async function setupTeamRepo(runDir, repo, base) {
  const teamGit = runPaths(runDir).teamGit;
  await git(runDir, 'init', '--bare', '--quiet', teamGit);
  await git(teamGit, 'symbolic-ref', 'HEAD', 'refs/heads/main');
  await git(teamGit, 'fetch', '--quiet', '--no-tags', '--no-write-fetch-head', repo, `${base}:refs/heads/main`);
  return teamGit;
}

async function createWorkerCheckout(runDir, teamGit, slot, account) {
  const cwd = join(runDir, 'workers', slot, 'checkout');
  await rm(cwd, { recursive: true, force: true });
  await mkdir(join(runDir, 'workers', slot), { recursive: true });
  await git(runDir, 'clone', '--quiet', teamGit, cwd);
  await git(cwd, 'config', 'user.name', account);
  await git(cwd, 'config', 'user.email', `${account}@bassino.local`);
  await git(cwd, 'config', 'commit.gpgsign', 'false');
  return cwd;
}

async function writeBassinoCli(runDir) {
  const binDir = runPaths(runDir).bin;
  await mkdir(binDir, { recursive: true });
  const wrapper = join(binDir, 'bassino');
  const script = `#!/bin/sh\nexec ${shellQuote(process.execPath)} ${shellQuote(cliPath)} "$@"\n`;
  await writeFile(wrapper, script, { mode: 0o755 });
  return binDir;
}

function workerPrompt({
  task,
  runDir,
  slot,
  account,
  generation,
  workers,
  boardText,
  messagesText,
  cwd,
  mainHead,
  checks,
  fresh,
}) {
  const boardTitle = fresh ? 'Shared context board (recent)' : 'Shared context board (unread since your last turn)';
  const checksText = checks ? `the configured check (${checks})` : 'the repository tests (no automatic check is configured)';
  return [
    `You are ${account}, worker slot ${slot} (generation ${generation}) in a team of ${workers} equal workers.`,
    'You have no assigned role. Claim work, do it, verify it, coordinate with peers through the shared board and messages, and merge work into the local team main.',
    '',
    '## Goal',
    '',
    task.trim(),
    '',
    `## ${boardTitle}`,
    '',
    boardText,
    '',
    '## Messages (unread)',
    '',
    messagesText,
    '',
    '## Workspace',
    '',
    `- Run directory: ${runDir}`,
    `- Your checkout: ${cwd}. Its origin is the local team repository; main is at ${mainHead}.`,
    "- The 'bassino' CLI is on PATH with BASSINO_RUN, BASSINO_SLOT and BASSINO_ACCOUNT set for you.",
    '- Do not push to any external remote or change external systems. Only the local team repository and your checkout are part of this run.',
    '',
    '## How to work',
    '',
    "1. Read the board, your messages and the repository. Pick unclaimed work; if the area you want has no claim, create one with 'bassino claim \"CLAIM <area>\" --delegation <id>'.",
    '2. Check active claims, messages and FAIL notes before starting so you do not duplicate another worker.',
    "3. If another worker has an open review request, review it: 'bassino review list', fetch the branch with git, inspect the diff, run relevant tests, then 'bassino review approve <id> --note \"...\"' or 'bassino review changes <id> --note \"...\"'.",
    '4. Implement on a branch from the latest main:',
    '   git fetch origin main',
    '   git checkout -b <slot>/<topic> origin/main',
    '   ... edit, run the repository tests ...',
    '   git add -A && git commit -m "..."',
    '   git push origin <slot>/<topic>',
    "5. Publish durable findings as you establish them: 'bassino board write OBSERVED|FACT|FAIL \"text\" --delegation <id>'. Use FAIL the moment a hypothesis is disproved. Keep one delegation id for one unit of work.",
    "6. Ask for peer review: 'bassino review request <branch> --note \"...\"'. A branch merges only after another worker approves its current head. If you push new commits, request review again.",
    `7. Merge when approved: 'bassino merge <branch>'. This runs ${checksText} and advances local main only when the check passes. Resolve conflicts or failures and request review again.`,
    "8. Publish 'bassino board write PATCH_SUMMARY \"files=A | idea=B | evidence=C\" --delegation <id>' after a merge, then continue with the next piece or retire.",
    "9. Retire only after finishing or explicitly handing over work: 'bassino retire --reason \"...\"'. Durable knowledge must be in the repository, the board or messages; a replacement generation starts from the board and main, not from your session.",
    '',
    'Board notes: FACT/OBSERVED/FAIL/CLAIM (max 100 chars), PATCH_SUMMARY/SUGGESTION (max 300 chars; PATCH_SUMMARY needs files= | idea= | evidence=; SUGGESTION needs change= | evidence=). Use bassino board read, bassino board grep "a&b|c", bassino board unfold G1,G2.',
    'Messages: bassino msg send <slot|team> "text", bassino msg inbox.',
    '',
    'Do not end your turn while you can still advance your claimed work. End it when you retire or when you are blocked on a peer; unread board notes and messages wake you in a later turn.',
  ].join('\n');
}

async function runAdapter({ label, argv, cwd, env, prompt, timeoutMs, signal, logDir }) {
  const promptPath = join(logDir, 'prompt.md');
  const stdoutPath = join(logDir, 'stdout.txt');
  const stderrPath = join(logDir, 'stderr.txt');
  await writeFile(promptPath, prompt, { mode: 0o600 });
  const handles = [];
  try {
    for (const [file, mode] of [[promptPath, 'r'], [stdoutPath, 'w'], [stderrPath, 'w']]) {
      handles.push(await open(file, mode, 0o600));
    }
    if (signal.aborted) throw new Error(`${label}: ${signal.reason instanceof Error ? signal.reason.message : 'interrupted'}`);
    const takesArg = argv.includes('{prompt}');
    const [command, ...args] = argv.map(arg => arg === '{prompt}' ? prompt : arg);
    await new Promise((resolvePromise, reject) => {
      const child = spawn(command, args, {
        cwd,
        env,
        detached: true,
        stdio: [takesArg ? 'ignore' : handles[0].fd, handles[1].fd, handles[2].fd],
      });
      let reason;
      function stop(message) {
        reason ??= message;
        if (!child.pid) return;
        try {
          process.kill(-child.pid, 'SIGKILL');
        } catch (error) {
          if (error.code !== 'ESRCH') reason ??= error.message;
        }
      }
      const interrupt = () => stop(signal.reason instanceof Error ? signal.reason.message : 'interrupted');
      const timer = setTimeout(() => stop('timed out'), timeoutMs);
      signal.addEventListener('abort', interrupt, { once: true });
      child.once('error', error => { reason ??= error.message; });
      child.once('close', (code, exitSignal) => {
        stop();
        clearTimeout(timer);
        signal.removeEventListener('abort', interrupt);
        if (reason || code !== 0) {
          reject(new Error(`${label}: ${reason ?? `exited with ${exitSignal ?? code}`} (see ${stderrPath})`));
        } else {
          resolvePromise();
        }
      });
    });
  } finally {
    await Promise.all(handles.map(handle => handle.close()));
  }
}

function abortableDelay(ms, signal) {
  return new Promise((resolvePromise, reject) => {
    if (signal.aborted) {
      reject(new Error(signal.reason instanceof Error ? signal.reason.message : 'interrupted'));
      return;
    }
    const timer = setTimeout(() => {
      signal.removeEventListener('abort', onAbort);
      resolvePromise();
    }, ms);
    const onAbort = () => {
      clearTimeout(timer);
      reject(new Error(signal.reason instanceof Error ? signal.reason.message : 'interrupted'));
    };
    signal.addEventListener('abort', onAbort, { once: true });
  });
}

async function run([repoArg, taskPath, configPath], outerSignal) {
  const config = parseConfig(await readFile(configPath, 'utf8'));
  const task = await readFile(taskPath, 'utf8');
  if (!task.trim()) throw new Error('Task file must not be empty');
  const { stdout: root } = await git(resolve(repoArg), 'rev-parse', '--show-toplevel');
  const repo = root.replace(/\n$/, '');
  const { stdout: head } = await git(repo, 'rev-parse', '--verify', 'HEAD^{commit}');
  const base = head.trim();
  const runDir = await mkdtemp(join(tmpdir(), 'bassino-'));
  console.log(`Run directory: ${runDir}\nBase commit: ${base}`);

  await ensureSharedLayout(runDir);
  const runFile = join(runDir, 'run.json');
  await writeFile(runFile, `${JSON.stringify({
    repo,
    base,
    workers: config.workers,
    maxAgents: config.maxAgents,
    peerReview: config.peerReview,
    checks: config.checks,
    claimTtlSeconds: config.claimTtlSeconds,
  }, null, 2)}\n`);

  const teamGit = await setupTeamRepo(runDir, repo, base);
  const binDir = await writeBassinoCli(runDir);
  const slots = Array.from({ length: config.workers }, (_, index) => `worker${index + 1}`);
  const states = new Map();
  for (const slot of slots) {
    const account = await onboardGeneration(runDir, slot, 1);
    const cwd = await createWorkerCheckout(runDir, teamGit, slot, account);
    states.set(slot, {
      slot,
      account,
      generation: 1,
      cwd,
      retired: false,
      turnsUsed: 0,
      forceWake: true,
      fresh: true,
    });
  }

  const controller = new AbortController();
  const forwardAbort = () => controller.abort(outerSignal.reason instanceof Error ? outerSignal.reason : new Error('interrupted'));
  if (outerSignal.aborted) forwardAbort();
  else outerSignal.addEventListener('abort', forwardAbort, { once: true });
  const runTimer = setTimeout(() => controller.abort(new Error('run timed out')), config.runTimeoutMs);
  runTimer.unref?.();

  let totalTurns = 0;

  async function executeTurn(state) {
    const turnNumber = state.turnsUsed + 1;
    const turnDir = join(runDir, 'turns', state.slot, `g${state.generation}-t${turnNumber}`);
    await mkdir(turnDir, { recursive: true });
    const wasFresh = state.fresh;
    const snapshot = await snapshotForSlot(runDir, state.slot, state.account, { fresh: wasFresh });
    await writeCursor(runDir, state.slot, snapshot.nextCursor);
    state.fresh = false;
    const { stdout: mainOutput } = await git(teamGit, 'rev-parse', 'refs/heads/main');
    const mainHead = mainOutput.trim();
    const prompt = workerPrompt({
      task,
      runDir,
      slot: state.slot,
      account: state.account,
      generation: state.generation,
      workers: config.workers,
      boardText: renderBoardEntries(snapshot.board),
      messagesText: renderMessages(snapshot.messages),
      cwd: state.cwd,
      mainHead,
      checks: config.checks,
      fresh: wasFresh,
    });
    const env = {
      ...gitEnv,
      PWD: state.cwd,
      BASSINO_RUN: runDir,
      BASSINO_SLOT: state.slot,
      BASSINO_ACCOUNT: state.account,
      PATH: `${binDir}:${gitEnv.PATH ?? ''}`,
    };
    const startedAt = new Date();
    let failure = null;
    try {
      console.log(`Starting ${state.slot} (${state.account}) turn ${turnNumber}`);
      await runAdapter({
        label: state.slot,
        argv: config.agent,
        cwd: state.cwd,
        env,
        prompt,
        timeoutMs: config.timeoutMs,
        signal: controller.signal,
        logDir: turnDir,
      });
    } catch (error) {
      failure = error;
      throw error;
    } finally {
      state.turnsUsed = turnNumber;
      totalTurns += 1;
      await writeFile(join(turnDir, 'turn.json'), `${JSON.stringify({
        slot: state.slot,
        account: state.account,
        generation: state.generation,
        turn: turnNumber,
        status: failure ? 'failed' : 'completed',
        error: failure ? failure.message : null,
        startedAt: startedAt.toISOString(),
        durationMs: Date.now() - startedAt.getTime(),
        mainHead,
      }, null, 2)}\n`, { mode: 0o600 });
    }
    const identity = await getIdentity(runDir, state.slot);
    state.retired = Boolean(identity && identity.account === state.account && identity.status === 'retired');
    console.log(`Finished ${state.slot} (${state.account}) turn ${turnNumber}`);
  }

  try {
    while (true) {
      if (controller.signal.aborted) {
        throw new Error(controller.signal.reason instanceof Error ? controller.signal.reason.message : 'interrupted');
      }
      const runnable = [];
      for (const slot of slots) {
        const state = states.get(slot);
        if (state.retired || state.turnsUsed >= config.maxTurnsPerSlot) continue;
        if (state.forceWake || await hasUnread(runDir, slot, state.account)) runnable.push(state);
      }
      if (!runnable.length) break;
      const results = await Promise.allSettled(runnable.map((state, index) => {
        const delay = config.wakeStaggerMs > 0 ? index * config.wakeStaggerMs : 0;
        if (!delay) return executeTurn(state);
        return abortableDelay(delay, controller.signal).then(() => executeTurn(state));
      }));
      const failures = results.filter(result => result.status === 'rejected').map(result => result.reason);
      if (failures.length) {
        throw new Error(failures.map(error => error?.message ?? String(error)).join('\n'));
      }
      for (const state of runnable) state.forceWake = false;

      const anyActive = slots.some(slot => !states.get(slot).retired);
      const openWork = await hasOpenWork(runDir);
      if (anyActive || openWork) {
        for (const slot of slots) {
          const state = states.get(slot);
          if (!state.retired || state.turnsUsed >= config.maxTurnsPerSlot) continue;
          const generationsSoFar = slots.reduce((sum, name) => sum + states.get(name).generation, 0);
          if (generationsSoFar >= config.maxAgents) {
            console.log(`maxAgents ${config.maxAgents} reached; skipping replacement for ${slot}`);
            continue;
          }
          const generation = state.generation + 1;
          const account = await onboardGeneration(runDir, slot, generation);
          state.cwd = await createWorkerCheckout(runDir, teamGit, slot, account);
          state.account = account;
          state.generation = generation;
          state.retired = false;
          state.forceWake = true;
          state.fresh = true;
        }
      }
    }
  } finally {
    clearTimeout(runTimer);
    outerSignal.removeEventListener('abort', forwardAbort);
  }

  const { stdout: finalMainOutput } = await git(teamGit, 'rev-parse', 'refs/heads/main');
  const finalMain = finalMainOutput.trim();
  const patch = join(runDir, 'implementation.patch');
  await git(teamGit, 'diff', '--binary', '--full-index', '--no-ext-diff', '--no-textconv', `--output=${patch}`, base, 'refs/heads/main', '--');
  const turnsBySlot = Object.fromEntries(slots.map(slot => [slot, states.get(slot).turnsUsed]));
  const generationsBySlot = Object.fromEntries(slots.map(slot => [slot, states.get(slot).generation]));
  const workersUsed = slots.filter(slot => states.get(slot).turnsUsed > 0).length;
  const workerGenerations = slots.reduce((sum, slot) => sum + states.get(slot).generation, 0);
  const record = JSON.parse(await readFile(runFile, 'utf8'));
  record.main = finalMain;
  record.turns = totalTurns;
  record.workersUsed = workersUsed;
  record.workerGenerations = workerGenerations;
  record.turnsBySlot = turnsBySlot;
  record.generationsBySlot = generationsBySlot;
  record.finishedAt = new Date().toISOString();
  await writeFile(runFile, `${JSON.stringify(record, null, 2)}\n`);
  console.log(`Main: ${finalMain}\nWorkers: ${workersUsed} used of ${config.workers} configured, ${workerGenerations} generations\nTurns: ${totalTurns}\nPatch: ${patch}`);
}

const args = process.argv.slice(2);
if (args.length === 1 && args[0] === '--help') {
  console.log(usage);
} else if (args.length !== 3 || process.platform === 'win32') {
  console.error(usage);
  process.exitCode = 2;
} else {
  const controller = new AbortController();
  const interrupt = () => controller.abort(new Error('interrupted'));
  process.on('SIGINT', interrupt);
  process.on('SIGTERM', interrupt);
  try {
    await run(args, controller.signal);
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  } finally {
    process.off('SIGINT', interrupt);
    process.off('SIGTERM', interrupt);
  }
}
