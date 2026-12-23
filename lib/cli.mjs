import { execFile } from 'node:child_process';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { join, resolve } from 'node:path';
import { promisify } from 'node:util';
import {
  appendMessage,
  appendNote,
  boardGrep,
  boardRead,
  checkMergeApproval,
  getIdentity,
  getReviewRequest,
  loadRunConfig,
  messageVisibleTo,
  readCursor,
  readMessages,
  readReviewEvents,
  recordMerge,
  renderBoardEntries,
  renderMessages,
  requestReview,
  retireGeneration,
  reviewList,
  reviewShow,
  runPaths,
  submitReview,
  unfoldNotes,
} from './store.mjs';
import { errorText, git, gitEnv, withLock } from './util.mjs';

const execFileAsync = promisify(execFile);

export function usageText() {
  return [
    'Usage: bassino <command> [options]',
    '',
    'Board:',
    '  bassino board read',
    '  bassino board write <TYPE> <text> [--detail <file>] [--delegation <id>]',
    '  bassino board grep [words] [--types TYPE|TYPE] [--limit <n>]',
    '  bassino board unfold <G1,G2>',
    '',
    'Messages:',
    '  bassino msg send <slot|team> <text>',
    '  bassino msg inbox',
    '',
    'Work and lifecycle:',
    '  bassino claim <text> [--delegation <id>]',
    '  bassino retire [--reason <text>]',
    '',
    'Peer review and merge:',
    '  bassino review request <branch> [--note <text>]',
    '  bassino review list',
    '  bassino review show <id>',
    '  bassino review approve <id> [--note <text>]',
    '  bassino review changes <id> --note <text>',
    '  bassino merge <branch>',
  ].join('\n');
}

function parseOptions(args, valueFlags = []) {
  const positional = [];
  const flags = {};
  for (let index = 0; index < args.length; index += 1) {
    const arg = args[index];
    if (arg.startsWith('--')) {
      const name = arg.slice(2);
      if (!valueFlags.includes(name)) throw new Error(`unknown option --${name}`);
      if (index + 1 >= args.length) throw new Error(`--${name} requires a value`);
      flags[name] = args[index + 1];
      index += 1;
    } else {
      positional.push(arg);
    }
  }
  return { positional, flags };
}

async function requireEnvironment(env) {
  const runDir = env.BASSINO_RUN;
  const slot = env.BASSINO_SLOT;
  const account = env.BASSINO_ACCOUNT;
  if (!runDir || !slot || !account) {
    throw new Error('BASSINO_RUN, BASSINO_SLOT and BASSINO_ACCOUNT must be set');
  }
  return { runDir, slot, account };
}

async function assertActive(runDir, slot, account) {
  const identity = await getIdentity(runDir, slot);
  if (!identity) throw new Error(`no identity for ${slot}`);
  if (identity.account !== account) throw new Error(`identity ${account} is no longer active for ${slot}`);
  if (identity.status === 'retired') throw new Error(`identity ${account} has retired`);
}

function splitLabels(values) {
  return values.flatMap(value => String(value).split(',')).map(value => value.trim()).filter(Boolean);
}

async function remoteHeads(cwd) {
  let output;
  try {
    ({ stdout: output } = await git(cwd, 'ls-remote', '--heads', 'origin'));
  } catch (error) {
    throw new Error(`cannot read remote branches: ${errorText(error)}`);
  }
  const heads = new Map();
  for (const line of output.split('\n')) {
    const [sha, ref] = line.trim().split('\t');
    if (sha && ref && ref.startsWith('refs/heads/')) heads.set(ref.slice('refs/heads/'.length), sha);
  }
  return heads;
}

async function remoteHead(cwd, branch) {
  const heads = await remoteHeads(cwd);
  const head = heads.get(branch);
  if (!head) throw new Error(`branch ${branch} not found on origin; push it first`);
  return head;
}

function formatReviewList(items) {
  if (!items.length) return '(no open review requests)';
  return items.map(({ request, approvers, changes }) => {
    const status = approvers.length ? 'approved' : 'pending';
    const approvals = approvers.length ? approvers.map(item => item.account).join(',') : '-';
    const note = request.note ? ` note=${JSON.stringify(request.note)}` : '';
    return `${request.id} branch=${request.branch} head=${request.head} author=${request.authorAccount} status=${status} approvals=${approvals} changes=${changes.length}${note}`;
  }).join('\n');
}

function formatReviewShow(info) {
  const { request, approvers, changes, reviews, merged } = info;
  const lines = [
    `request ${request.id} branch=${request.branch} head=${request.head} author=${request.authorAccount}`,
    `note: ${request.note || '(none)'}`,
    `approvers: ${approvers.length ? approvers.map(item => `${item.account}${item.note ? ` (${item.note})` : ''}`).join(', ') : '-'}`,
    `changes requested: ${changes.length ? changes.map(item => `${item.account} (${item.note})`).join(', ') : '-'}`,
  ];
  for (const review of reviews) {
    lines.push(`review ${review.reviewerAccount} ${review.decision} head=${review.head}${review.note ? ` note=${JSON.stringify(review.note)}` : ''}`);
  }
  lines.push(merged ? `merged commit=${merged.commit}` : 'not merged');
  return lines.join('\n');
}

async function mergeBranch({ runDir, slot, account, cwd, branch, config }) {
  if (!branch || branch.startsWith('-')) throw new Error('branch name is required');
  const head = await remoteHead(cwd, branch);
  return withLock(runDir, 'merge', async () => {
    const currentHead = await remoteHead(cwd, branch);
    if (currentHead !== head) throw new Error(`branch ${branch} moved while waiting for the merge lock; retry`);
    let request = null;
    if (config.peerReview !== false) {
      const events = await readReviewEvents(runDir);
      const approval = checkMergeApproval(events, branch, currentHead);
      if (!approval.ok) throw new Error(approval.reason);
      request = approval.request;
    }
    const temporary = await mkdtemp(join(runDir, 'merge-'));
    try {
      await git(runDir, 'clone', '--quiet', runPaths(runDir).teamGit, temporary);
      await git(temporary, 'config', 'user.name', account);
      await git(temporary, 'config', 'user.email', `${account}@bassino.local`);
      await git(temporary, 'config', 'commit.gpgsign', 'false');
      await git(temporary, 'fetch', '--quiet', 'origin', `refs/heads/${branch}:refs/remotes/origin/${branch}`);
      try {
        await git(temporary, 'merge', '--no-edit', `refs/remotes/origin/${branch}`);
      } catch (error) {
        throw new Error(`merge conflict for ${branch}: ${errorText(error).slice(-2000)}`);
      }
      let checkOutput = '';
      const checks = typeof config.checks === 'string' ? config.checks.trim() : '';
      if (checks) {
        try {
          const result = await execFileAsync('/bin/sh', ['-c', checks], {
            cwd: temporary,
            env: gitEnv,
            maxBuffer: 16 * 1024 * 1024,
            timeout: 300000,
          });
          checkOutput = String(result.stdout || '').trim();
        } catch (error) {
          throw new Error(`checks failed for ${branch}: ${errorText(error).slice(-2000)}`);
        }
      }
      const { stdout: mergedHead } = await git(temporary, 'rev-parse', 'HEAD');
      const commit = mergedHead.trim();
      try {
        await git(temporary, 'push', '--quiet', 'origin', 'HEAD:refs/heads/main');
      } catch (error) {
        throw new Error(`could not advance main for ${branch}: ${errorText(error).slice(-2000)}`);
      }
      if (request) {
        await recordMerge(runDir, { requestId: request.id, branch, head: currentHead, commit, slot, account });
      }
      return `merged ${branch} (${commit}) into main${checkOutput ? `\n${checkOutput}` : ''}`;
    } finally {
      await rm(temporary, { recursive: true, force: true });
    }
  }, { timeoutMs: 120000, staleMs: 3600000 });
}

export async function main(argv, env = process.env, cwd = process.cwd()) {
  const [command, ...rest] = argv;
  if (!command || command === '--help' || command === '-h') return usageText();
  const { runDir, slot, account } = await requireEnvironment(env);
  const config = await loadRunConfig(runDir);

  if (command === 'board') {
    const [subcommand, ...args] = rest;
    if (subcommand === 'read') return boardRead(runDir);
    if (subcommand === 'write') {
      await assertActive(runDir, slot, account);
      const { positional, flags } = parseOptions(args, ['detail', 'delegation']);
      if (positional.length !== 2) throw new Error('board write requires <TYPE> <text> (quote the text)');
      let detail;
      if (flags.detail) detail = await readFile(resolve(cwd, flags.detail), 'utf8');
      const note = await appendNote(runDir, {
        type: positional[0],
        text: positional[1],
        detail,
        delegationId: flags.delegation,
        slot,
        account,
      });
      return `admitted ${note.label}`;
    }
    if (subcommand === 'grep') {
      const { positional, flags } = parseOptions(args, ['types', 'limit']);
      const words = positional.join(' ');
      const result = await boardGrep(runDir, words, flags.types, flags.limit);
      if (!result.total) {
        return `no match${words ? ` for [${words}]` : ''} in the full board history (0 of 0).`;
      }
      const suffix = result.truncated
        ? `showing ${result.returned} of ${result.total} matches - narrow the terms`
        : `${result.total} match${result.total === 1 ? '' : 'es'} (complete).`;
      return `${result.rendered}\n\n${suffix}`;
    }
    if (subcommand === 'unfold') {
      const { positional } = parseOptions(args);
      const labels = splitLabels(positional);
      if (!labels.length) throw new Error('board unfold requires at least one label');
      const { results, unknown, dropped } = await unfoldNotes(runDir, labels);
      const blocks = results.map(entry =>
        `[${entry.label} ${entry.slot}/${entry.type}] ${entry.text}\n${entry.detail ?? '(no detail)'}`);
      if (unknown.length) blocks.push(`unknown labels: ${unknown.join(', ')}`);
      if (dropped) blocks.push(`dropped ${dropped} labels over the cap`);
      return blocks.join('\n\n') || '(nothing unfolded)';
    }
    throw new Error(`unknown board command: ${subcommand ?? '(none)'}`);
  }

  if (command === 'msg') {
    const [subcommand, ...args] = rest;
    if (subcommand === 'send') {
      await assertActive(runDir, slot, account);
      const { positional } = parseOptions(args);
      if (positional.length !== 2) throw new Error('msg send requires <slot|team> <text> (quote the text)');
      const message = await appendMessage(runDir, {
        fromSlot: slot,
        fromAccount: account,
        to: positional[0],
        text: positional[1],
      });
      return `sent ${message.id}`;
    }
    if (subcommand === 'inbox') {
      const cursor = await readCursor(runDir, slot);
      const messages = (await readMessages(runDir)).filter(message =>
        message.seq > cursor.messageSeq && messageVisibleTo(message, slot, account));
      return messages.length ? renderMessages(messages) : '(no unread messages)';
    }
    throw new Error(`unknown msg command: ${subcommand ?? '(none)'}`);
  }

  if (command === 'claim') {
    await assertActive(runDir, slot, account);
    const { positional, flags } = parseOptions(rest, ['delegation']);
    if (positional.length !== 1) throw new Error('claim requires <text> (quote the text)');
    const note = await appendNote(runDir, {
      type: 'CLAIM',
      text: positional[0],
      delegationId: flags.delegation,
      slot,
      account,
    });
    return `claimed ${note.label} (expires ${note.expiresAt})`;
  }

  if (command === 'retire') {
    const { flags } = parseOptions(rest, ['reason']);
    const result = await retireGeneration(runDir, { slot, account, reason: flags.reason });
    return result.already ? `${account} is already retired` : `retired ${account}`;
  }

  if (command === 'review') {
    const [subcommand, ...args] = rest;
    if (subcommand === 'request') {
      await assertActive(runDir, slot, account);
      const { positional, flags } = parseOptions(args, ['note']);
      if (positional.length !== 1) throw new Error('review request requires <branch> [--note <text>]');
      const branch = positional[0];
      const head = await remoteHead(cwd, branch);
      const request = await requestReview(runDir, { branch, head, slot, account, note: flags.note ?? '' });
      await appendMessage(runDir, {
        fromSlot: slot,
        fromAccount: account,
        to: 'team',
        text: `Review requested: ${request.id} ${branch} at ${head.slice(0, 12)}${request.note ? ` - ${request.note}` : ''}`,
      });
      return `requested ${request.id} ${branch} at ${head}`;
    }
    if (subcommand === 'list') {
      return formatReviewList(await reviewList(runDir));
    }
    if (subcommand === 'show') {
      const { positional } = parseOptions(args);
      if (positional.length !== 1) throw new Error('review show requires <id>');
      return formatReviewShow(await reviewShow(runDir, positional[0]));
    }
    if (subcommand === 'approve' || subcommand === 'changes') {
      await assertActive(runDir, slot, account);
      const { positional, flags } = parseOptions(args, ['note']);
      if (positional.length !== 1) throw new Error(`review ${subcommand} requires <id>`);
      const requestId = positional[0];
      const request = await getReviewRequest(runDir, requestId);
      if (!request) throw new Error(`unknown review request ${requestId}`);
      const head = await remoteHead(cwd, request.branch);
      if (head !== request.head) {
        throw new Error(`branch ${request.branch} head changed since ${requestId}; request a new review`);
      }
      const decision = subcommand === 'approve' ? 'approve' : 'changes';
      await submitReview(runDir, { requestId, decision, slot, account, note: flags.note ?? '' });
      const prefix = decision === 'approve' ? 'Review approved' : 'Changes requested';
      await appendMessage(runDir, {
        fromSlot: slot,
        fromAccount: account,
        to: request.authorSlot,
        text: `${prefix} for ${requestId} (${request.branch}): ${flags.note || (decision === 'approve' ? 'approved' : '')}`,
      });
      return decision === 'approve' ? `approved ${requestId}` : `changes requested ${requestId}`;
    }
    throw new Error(`unknown review command: ${subcommand ?? '(none)'}`);
  }

  if (command === 'merge') {
    await assertActive(runDir, slot, account);
    const { positional } = parseOptions(rest);
    if (positional.length !== 1) throw new Error('merge requires <branch>');
    return mergeBranch({ runDir, slot, account, cwd, branch: positional[0], config });
  }

  throw new Error(`unknown command: ${command}`);
}
