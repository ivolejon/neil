// Managed by `neil install pi`. Local changes may be overwritten on update.
import { spawn, type ChildProcess } from 'node:child_process';
import { closeSync, constants, existsSync, fstatSync, lstatSync, mkdtempSync, openSync, readSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { isAbsolute, join, resolve } from 'node:path';
import { stripVTControlCharacters } from 'node:util';
import type { ExtensionAPI, ExtensionContext } from '@earendil-works/pi-coding-agent';

const usage = 'Usage: /neil [--config <config.json>] [--repo <repo>] <prompt> · /neil status · /neil run <repo> <task.md> <config.json>';

// Split quoted paths without a shell or command/variable expansion.
function argumentsOf(input: string): string[] {
  const args: string[] = [];
  let word = '';
  let quote = '';
  let started = false;
  for (let i = 0; i < input.length; i++) {
    const ch = input[i];
    if (ch === '\\' && quote !== "'") {
      if (++i === input.length) throw new Error('Unfinished escape in path');
      word += input[i];
    } else if (quote) {
      if (ch === quote) quote = '';
      else word += ch;
    } else if (ch === '"' || ch === "'") {
      quote = ch;
    } else if (/\s/.test(ch)) {
      if (started) args.push(word);
      word = '';
      started = false;
      continue;
    } else {
      word += ch;
    }
    started = true;
  }
  if (quote) throw new Error('Unclosed quote in path');
  if (started) args.push(word);
  return args;
}

const display = (text: string) => stripVTControlCharacters(text).replace(/[\x00-\x1f\x7f-\x9f]/g, ' ');

function runDirectory(log: string): string | undefined {
  const fd = openSync(log, 'r');
  try {
    // Neil prints this at the start; do not read unbounded logs into Pi.
    const head = Buffer.alloc(64 * 1024);
    const size = readSync(fd, head, 0, head.length, 0);
    const dir = /^Run directory: ([^\r\n]+)\r?\n/.exec(head.toString('utf8', 0, size))?.[1];
    return dir && isAbsolute(dir) ? dir : undefined;
  } finally {
    closeSync(fd);
  }
}

type Artifacts = { branch?: string; patch?: string; pullRequest?: string };

type Job = Artifacts & {
  log: string;
  result?: string;
  failed?: boolean;
  dir?: string;
  url?: string;
  poll?: ReturnType<typeof setInterval>;
  dashboard?: ChildProcess;
};

function resultArtifacts(dir: string | undefined, failed: boolean): Artifacts {
  if (!dir) return {};
  try {
    // The final artifact record is separate from the log (which can include agent text).
    const fd = openSync(join(dir, 'run.json'), constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK);
    let run: Record<string, unknown> | null;
    try {
      const info = fstatSync(fd);
      if (!info.isFile() || info.size > 1024 * 1024) return {};
      const data = Buffer.alloc(info.size);
      for (let offset = 0; offset < data.length;) {
        const n = readSync(fd, data, offset, data.length - offset, offset);
        if (n === 0) return {};
        offset += n;
      }
      run = JSON.parse(data.toString('utf8'));
    } finally {
      closeSync(fd);
    }
    if (run?.status !== 'completed' && run?.status !== 'failed') return {};
    const completed = !failed && run.status === 'completed';
    const branch = completed && typeof run.resultBranch === 'string' ? run.resultBranch : undefined;
    const pullRequest = completed && typeof run.pullRequestUrl === 'string' && /^https?:\/\//.test(run.pullRequestUrl)
      ? run.pullRequestUrl : undefined;
    if (typeof run.patchPath === 'string' && isAbsolute(run.patchPath)) return { branch, patch: run.patchPath, pullRequest };
    // Old Neil versions always used this fixed filename. Never follow a link,
    // and don't guess when the record has either of the new artifact fields.
    if (!Object.hasOwn(run, 'outputVersion') && !Object.hasOwn(run, 'resultBranch') && !Object.hasOwn(run, 'patchPath')) {
      const legacy = join(dir, 'implementation.patch');
      if (lstatSync(legacy).isFile()) return { patch: legacy, pullRequest };
    }
    return { branch, pullRequest };
  } catch {
    // Early failures, missing legacy patches, and unreadable metadata are all possible.
    return {};
  }
}

function parsePromptOptions(input: string, cwd: string): { prompt: string; repo: string; config?: string } | undefined {
  let rest = input.trim();
  let repo = cwd;
  let config: string | undefined;
  for (;;) {
    const match = /^(--config|--repo)(?:=|\s+)(?:"([^"]*)"|'([^']*)'|(\S+))\s+([\s\S]*)$/.exec(rest);
    if (!match) break;
    const value = match[2] ?? match[3] ?? match[4] ?? '';
    if (!value) return undefined;
    if (match[1] === '--repo') repo = isAbsolute(value) ? value : resolve(cwd, value);
    else config = isAbsolute(value) ? value : resolve(cwd, value);
    rest = match[5].trim();
  }
  return rest ? { prompt: rest, repo, config } : undefined;
}

function defaultConfig(cwd: string): string | undefined {
  const fromEnv = process.env.NEIL_CONFIG;
  if (fromEnv) return isAbsolute(fromEnv) ? fromEnv : resolve(cwd, fromEnv);
  for (const name of ['neil.json', '.neil.json', 'neil.pi.json', 'neil.pi.example.json']) {
    const path = join(cwd, name);
    if (existsSync(path)) return path;
  }
  return undefined;
}

export default function (pi: ExtensionAPI) {
  let current: Job | undefined;
  let closed = false;
  const attached = (job: Job) => !closed && current === job;
  const details = (job: Job) => [job.url && `Dashboard: ${job.url}`, job.branch && `Branch: ${job.branch}`,
    job.pullRequest && `PR: ${job.pullRequest}`, job.patch && `Patch: ${job.patch}`, `Log: ${job.log}`].filter(Boolean).join(' · ');

  function detach(job: Job | undefined) {
    if (!job) return;
    clearInterval(job.poll);
    job.dashboard?.kill();
  }

  function startDashboard(job: Job, bin: string, ctx: ExtensionContext) {
    if (!job.dir) return;
    const child = spawn(bin, ['dashboard', job.dir], { cwd: ctx.cwd, stdio: ['ignore', 'pipe', 'ignore'] });
    job.dashboard = child;
    let output = '';
    let reportedFailure = false;
    const unavailable = () => {
      if (!attached(job) || reportedFailure) return;
      reportedFailure = true;
      job.url = undefined;
      ctx.ui.notify(display(`Neil dashboard unavailable. Run neil dashboard "${job.dir}" to reopen it.`), 'warning');
    };
    child.once('error', unavailable);
    child.once('close', unavailable);
    child.stdout.setEncoding('utf8');
    child.stdout.on('data', (chunk: string) => {
      if (!attached(job) || job.url) return;
      output = (output + chunk).slice(-4096);
      // Only display the numeric loopback URL printed by Neil.
      const url = /^(http:\/\/127\.0\.0\.1:[0-9]+\/)\r?\n/m.exec(output)?.[1];
      if (!url) return;
      job.url = url;
      ctx.ui.notify(`Neil dashboard: ${url}`, 'info');
    });
  }

  function discover(job: Job, bin: string, ctx: ExtensionContext) {
    if (!attached(job) || job.dir) return;
    try {
      job.dir = runDirectory(job.log);
    } catch {
      return;
    }
    if (!job.dir) return;
    clearInterval(job.poll);
    startDashboard(job, bin, ctx);
  }

  pi.registerCommand('neil', {
    description: 'Run Neil in the background and receive status notifications',
    handler: async (input, ctx) => {
      if (!ctx.hasUI) throw new Error('The Neil command needs Pi interactive mode or a client that displays RPC notifications.');
      const trimmed = input.trim();
      if (!trimmed || trimmed === '--help' || trimmed === '-h') {
        ctx.ui.notify(usage, 'info');
        return;
      }
      if (trimmed === 'status') {
        ctx.ui.notify(current ? display(`${current.result ?? 'Neil running'} · ${details(current)}`) : 'No Neil run in this Pi session.', current?.failed ? 'error' : 'info');
        return;
      }
      let args: string[];
      let promptOptions: { prompt: string; repo: string; config?: string } | undefined;
      if (trimmed === 'run' || trimmed.startsWith('run ')) {
        try {
          args = argumentsOf(trimmed);
        } catch (error) {
          ctx.ui.notify(`${(error as Error).message}. ${usage}`, 'warning');
          return;
        }
        if (args.length !== 4 || args.some(arg => !arg || arg.includes('\0'))) {
          ctx.ui.notify(usage, 'info');
          return;
        }
      } else {
        promptOptions = parsePromptOptions(trimmed, ctx.cwd);
        if (!promptOptions) {
          ctx.ui.notify(usage, 'info');
          return;
        }
        args = ['run', promptOptions.repo, '', ''];
      }
      if (current && !current.result) {
        ctx.ui.notify('Neil is already running in this session. Use /neil status.', 'warning');
        return;
      }
      const local = join(ctx.cwd, 'neil');
      const override = process.env.NEIL_BIN;
      const bin = override ? (override.includes('/') ? resolve(ctx.cwd, override) : override) : existsSync(local) ? local : 'neil';
      const env = { ...process.env };
      if (ctx.model?.provider && ctx.model?.id) {
        env.PI_PROVIDER = ctx.model.provider;
        env.PI_MODEL = ctx.model.id;
      }
      if (ctx.thinkingLevel) env.PI_REASONING_LEVEL = ctx.thinkingLevel;
      let job: Job;
      let child: ChildProcess;
      try {
        const workDir = mkdtempSync(join(tmpdir(), 'neil-pi-'));
        job = { log: join(workDir, 'run.log') };
        if (promptOptions) {
          const taskPath = join(workDir, 'task.md');
          writeFileSync(taskPath, promptOptions.prompt + '\n', { mode: 0o600 });
          let configPath = promptOptions.config ?? defaultConfig(promptOptions.repo);
          if (!configPath) {
            configPath = join(workDir, 'config.json');
            writeFileSync(configPath, JSON.stringify({
              agent: ['pi', '--print', '--no-session', '--no-approve', '--no-extensions', '--no-skills', '--', '{prompt}'],
              peerReview: true,
            }, null, 2) + '\n', { mode: 0o600 });
          }
          args = ['run', promptOptions.repo, taskPath, configPath];
        }
        const fd = openSync(job.log, 'wx', 0o600);
        try {
          child = spawn(bin, args, { cwd: ctx.cwd, detached: true, stdio: ['ignore', fd, fd], env });
        } finally {
          closeSync(fd);
        }
      } catch (error) {
        ctx.ui.notify(display(`Could not start Neil: ${(error as Error).message}`), 'error');
        return;
      }
      const previous = current;
      current = job;
      detach(previous);
      child.unref(); // Neil keeps writing the private log if Pi reloads or exits.
      const finish = (result: string, failed: boolean) => {
        if (!attached(job) || job.result) return;
        discover(job, bin, ctx);
        clearInterval(job.poll);
        job.result = result;
        job.failed = failed;
        Object.assign(job, resultArtifacts(job.dir, failed));
        ctx.ui.setStatus('neil', display(result));
        ctx.ui.notify(display(`${result} · ${details(job)}`), failed ? 'error' : 'info');
      };
      child.once('spawn', () => {
        if (!attached(job)) return;
        ctx.ui.setStatus('neil', 'Neil running');
        ctx.ui.notify(display(`Neil started in the background · Log: ${job.log}`), 'info');
        discover(job, bin, ctx);
        if (!job.dir) {
          job.poll = setInterval(() => discover(job, bin, ctx), 350);
          job.poll.unref();
        }
      });
      child.once('error', error => finish(`Could not start Neil: ${error.message}. Install neil on PATH or set NEIL_BIN.`, true));
      child.once('close', (code, signal) => finish(code === 0 ? 'Neil completed' : `Neil failed (${signal ?? `exit ${code}`})`, code !== 0));
    },
  });

  pi.on('session_shutdown', () => {
    closed = true;
    detach(current);
    current = undefined;
  });
}
