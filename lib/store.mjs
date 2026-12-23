import { appendFile, mkdir, readFile } from 'node:fs/promises';
import { dirname, join } from 'node:path';
import { withLock, writeFileAtomic } from './util.mjs';

export const NOTE_TYPES = ['FACT', 'OBSERVED', 'FAIL', 'CLAIM', 'PATCH_SUMMARY', 'SUGGESTION'];
export const LIFECYCLE_TYPES = ['ONBOARD', 'RETIRE'];
export const ALL_TYPES = [...NOTE_TYPES, ...LIFECYCLE_TYPES];

const CAPS = {
  FACT: 100,
  OBSERVED: 100,
  FAIL: 100,
  CLAIM: 100,
  PATCH_SUMMARY: 300,
  SUGGESTION: 300,
  ONBOARD: 200,
  RETIRE: 200,
};

const PLACEHOLDER_EVIDENCE = /^(tbd|todo|pending|unverified|n\/a|none|unknown)[.!]*$/i;

export function runPaths(runDir) {
  const shared = join(runDir, 'shared');
  return {
    shared,
    identities: join(shared, 'identities.jsonl'),
    board: join(shared, 'board.jsonl'),
    messages: join(shared, 'messages.jsonl'),
    reviews: join(shared, 'reviews.jsonl'),
    cursors: join(shared, 'cursors'),
    locks: join(shared, 'locks'),
    bin: join(shared, 'bin'),
    teamGit: join(shared, 'team.git'),
  };
}

export async function ensureSharedLayout(runDir) {
  const paths = runPaths(runDir);
  await mkdir(paths.shared, { recursive: true });
  await mkdir(paths.cursors, { recursive: true });
  await mkdir(paths.locks, { recursive: true });
  await mkdir(paths.bin, { recursive: true });
  return paths;
}

export async function loadRunConfig(runDir) {
  try {
    return JSON.parse(await readFile(join(runDir, 'run.json'), 'utf8'));
  } catch (error) {
    if (error.code === 'ENOENT') return {};
    throw error;
  }
}

export async function readJsonl(file) {
  let text;
  try {
    text = await readFile(file, 'utf8');
  } catch (error) {
    if (error.code === 'ENOENT') return [];
    throw error;
  }
  const records = [];
  for (const [index, line] of text.split('\n').entries()) {
    if (!line.trim()) continue;
    try {
      records.push(JSON.parse(line));
    } catch {
      throw new Error(`invalid JSON on line ${index + 1} of ${file}`);
    }
  }
  return records;
}

async function appendJsonl(file, record) {
  await mkdir(dirname(file), { recursive: true });
  await appendFile(file, `${JSON.stringify(record)}\n`, { mode: 0o600 });
}

function fieldValue(text, name) {
  const match = text.match(new RegExp(`(?:^|\\|)\\s*${name}=([^|]*)`, 'i'));
  return match ? match[1].trim() : null;
}

function hasConcreteEvidence(value) {
  return Boolean(value && value.trim() && !PLACEHOLDER_EVIDENCE.test(value.trim()));
}

export function validateGist(type, text) {
  if (!ALL_TYPES.includes(type)) return `unknown note type ${type}`;
  if (typeof text !== 'string') return 'text must be a string';
  const trimmed = text.trim();
  if (!trimmed) return 'text must not be empty';
  if (/[\r\n]/.test(trimmed)) return 'text must be a single line';
  if (trimmed.includes('\0')) return 'text must not contain NUL';
  const cap = CAPS[type];
  if (trimmed.length > cap) return `${type} text must be at most ${cap} characters`;
  if (type === 'PATCH_SUMMARY') {
    if (!fieldValue(trimmed, 'files')) return 'PATCH_SUMMARY requires files=, idea= and evidence=';
    if (!fieldValue(trimmed, 'idea')) return 'PATCH_SUMMARY requires files=, idea= and evidence=';
    if (!hasConcreteEvidence(fieldValue(trimmed, 'evidence'))) return 'PATCH_SUMMARY requires concrete evidence=';
  }
  if (type === 'SUGGESTION') {
    if (!fieldValue(trimmed, 'change')) return 'SUGGESTION requires change= and evidence=';
    if (!hasConcreteEvidence(fieldValue(trimmed, 'evidence'))) return 'SUGGESTION requires concrete evidence=';
  }
  return null;
}

export async function appendNote(runDir, input) {
  const type = String(input.type ?? '').toUpperCase();
  const text = String(input.text ?? '').trim();
  const problem = validateGist(type, text);
  if (problem) throw new Error(`invalid ${type || 'note'}: ${problem}`);
  if (input.detail !== undefined && input.detail !== null) {
    if (typeof input.detail !== 'string') throw new Error('detail must be a string');
    if (Buffer.byteLength(input.detail, 'utf8') > 1024 * 1024) throw new Error('detail is larger than 1 MiB');
  }
  if (input.delegationId !== undefined && input.delegationId !== null) {
    if (typeof input.delegationId !== 'string' || input.delegationId.length > 100) {
      throw new Error('delegationId must be a string of at most 100 characters');
    }
  }
  return withLock(runDir, 'board', async () => {
    const paths = runPaths(runDir);
    const entries = await readJsonl(paths.board);
    const seq = entries.length ? entries[entries.length - 1].seq + 1 : 1;
    let expiresAt = input.expiresAt ?? null;
    if (type === 'CLAIM' && !expiresAt) {
      const config = await loadRunConfig(runDir);
      const ttl = Number.isInteger(config.claimTtlSeconds) ? config.claimTtlSeconds : 3600;
      expiresAt = new Date(Date.now() + ttl * 1000).toISOString();
    }
    const note = {
      seq,
      label: `G${seq}`,
      type,
      slot: input.slot,
      account: input.account,
      text,
      ...(input.detail ? { detail: input.detail } : {}),
      ...(input.delegationId ? { delegationId: input.delegationId } : {}),
      ...(expiresAt ? { expiresAt } : {}),
      createdAt: input.createdAt ?? new Date().toISOString(),
    };
    await appendJsonl(paths.board, note);
    return note;
  });
}

export function computeLiveBoard(entries, nowMs = Date.now()) {
  const kept = [];
  const summaryIndex = new Map();

  for (const entry of entries) {
    if (entry.type === 'CLAIM' && entry.expiresAt && Date.parse(entry.expiresAt) <= nowMs) continue;
    if (entry.type === 'PATCH_SUMMARY' && entry.delegationId) {
      const key = `${entry.account}\u0000${entry.delegationId}`;
      if (summaryIndex.has(key)) kept[summaryIndex.get(key)] = null;
      summaryIndex.set(key, kept.length);
      kept.push(entry);
      continue;
    }
    if (entry.type === 'FAIL' && entry.delegationId) {
      const key = `${entry.account}\u0000${entry.delegationId}`;
      if (summaryIndex.has(key)) {
        const index = summaryIndex.get(key);
        if (kept[index]) {
          kept[index] = null;
          summaryIndex.delete(key);
        }
      }
      kept.push(entry);
      continue;
    }
    kept.push(entry);
  }

  const folded = [];
  const seen = new Map();
  for (const entry of kept.filter(Boolean)) {
    if (entry.type === 'ONBOARD' || entry.type === 'RETIRE') {
      folded.push({ ...entry, foldCount: 1 });
      continue;
    }
    const key = `${entry.type}\u0000${entry.text}`;
    if (seen.has(key)) {
      folded[seen.get(key)].foldCount += 1;
    } else {
      seen.set(key, folded.length);
      folded.push({ ...entry, foldCount: 1 });
    }
  }
  return folded;
}

export function liveBoardView(entries, nowMs = Date.now()) {
  const live = computeLiveBoard(entries, nowMs);
  return live.length > 2000 ? live.slice(-2000) : live;
}

export function renderBoardEntries(entries, { showFold = true } = {}) {
  if (!entries.length) return '(no notes)';
  return entries.map(entry => {
    const fold = showFold && entry.foldCount > 1 ? ` (x${entry.foldCount})` : '';
    const unfold = entry.detail ? ' [unfoldable]' : '';
    return `[${entry.label} ${entry.slot}/${entry.type}] ${entry.text}${fold}${unfold}`;
  }).join('\n');
}

export async function boardRead(runDir) {
  const entries = await readJsonl(runPaths(runDir).board);
  return renderBoardEntries(liveBoardView(entries));
}

export function parseBooleanExpression(expression) {
  const text = String(expression ?? '');
  const tokens = [];
  let index = 0;
  while (index < text.length) {
    const ch = text[index];
    if (ch === '(' || ch === ')' || ch === '&' || ch === '|') {
      tokens.push({ type: ch });
      index += 1;
      continue;
    }
    let term = '';
    while (index < text.length) {
      const current = text[index];
      if (current === '\\' && index + 1 < text.length) {
        term += text[index + 1];
        index += 2;
        continue;
      }
      if (current === '&' || current === '|' || current === '(' || current === ')') break;
      term += current;
      index += 1;
    }
    term = term.trim();
    if (!term) throw new Error(`invalid grep expression near character ${index}`);
    tokens.push({ type: 'term', value: term.toLowerCase() });
  }
  if (!tokens.length) return null;

  let cursor = 0;
  function parseOr() {
    let left = parseAnd();
    while (tokens[cursor]?.type === '|') {
      cursor += 1;
      left = { op: 'or', left, right: parseAnd() };
    }
    return left;
  }
  function parseAnd() {
    let left = parseFactor();
    while (tokens[cursor]?.type === '&') {
      cursor += 1;
      left = { op: 'and', left, right: parseFactor() };
    }
    return left;
  }
  function parseFactor() {
    const token = tokens[cursor];
    if (!token) throw new Error('invalid grep expression: unexpected end');
    if (token.type === '(') {
      cursor += 1;
      const node = parseOr();
      if (tokens[cursor]?.type !== ')') throw new Error('invalid grep expression: missing )');
      cursor += 1;
      return node;
    }
    if (token.type === 'term') {
      cursor += 1;
      return { op: 'term', value: token.value };
    }
    throw new Error(`invalid grep expression near "${token.type}"`);
  }

  const ast = parseOr();
  if (cursor !== tokens.length) throw new Error(`invalid grep expression near "${tokens[cursor].type}"`);
  return ast;
}

export function matchesExpression(ast, value) {
  if (!ast) return true;
  const lower = String(value).toLowerCase();
  function evaluate(node) {
    if (node.op === 'term') return lower.includes(node.value);
    if (node.op === 'and') return evaluate(node.left) && evaluate(node.right);
    return evaluate(node.left) || evaluate(node.right);
  }
  return evaluate(ast);
}

export async function boardGrep(runDir, words = '', typesText = '', limit = 500) {
  const ast = parseBooleanExpression(words);
  const types = String(typesText ?? '').split('|').map(value => value.trim().toUpperCase()).filter(Boolean);
  if (!ast && !types.length) throw new Error('provide words and/or types');
  const entries = await readJsonl(runPaths(runDir).board);
  const matches = entries.filter(entry =>
    (!types.length || types.includes(entry.type)) && matchesExpression(ast, entry.text));
  const bounded = Math.min(Math.max(1, Number(limit) || 500), 500);
  const newest = matches.slice(-bounded).reverse();
  return {
    total: matches.length,
    returned: newest.length,
    truncated: matches.length > newest.length,
    rendered: newest.length ? renderBoardEntries(newest, { showFold: false }) : '',
    words,
  };
}

export async function unfoldNotes(runDir, labels) {
  const entries = await readJsonl(runPaths(runDir).board);
  const byLabel = new Map(entries.map(entry => [entry.label, entry]));
  const results = [];
  const unknown = [];
  for (const raw of labels.slice(0, 100)) {
    const label = String(raw).trim().toUpperCase();
    if (!label) continue;
    const entry = byLabel.get(label);
    if (!entry) unknown.push(label);
    else results.push(entry);
  }
  return { results, unknown, dropped: Math.max(0, labels.length - 100) };
}

export async function readCursor(runDir, slot) {
  const file = join(runPaths(runDir).cursors, `${slot}.json`);
  try {
    return { boardSeq: 0, messageSeq: 0, ...JSON.parse(await readFile(file, 'utf8')) };
  } catch (error) {
    if (error.code === 'ENOENT') return { boardSeq: 0, messageSeq: 0 };
    throw error;
  }
}

export async function writeCursor(runDir, slot, cursor) {
  const file = join(runPaths(runDir).cursors, `${slot}.json`);
  await writeFileAtomic(file, `${JSON.stringify({
    boardSeq: cursor.boardSeq ?? 0,
    messageSeq: cursor.messageSeq ?? 0,
  })}\n`);
}

export function messageVisibleTo(message, slot, account) {
  return (message.to === slot || message.to === 'team') && message.fromAccount !== account;
}

export async function readMessages(runDir) {
  return readJsonl(runPaths(runDir).messages);
}

export async function appendMessage(runDir, { fromSlot, fromAccount, to, text }) {
  if (typeof text !== 'string' || !text.trim()) throw new Error('message text must not be empty');
  if (text.length > 4000) throw new Error('message text must be at most 4000 characters');
  if (text.includes('\0')) throw new Error('message text must not contain NUL');
  if (typeof to !== 'string' || !to) throw new Error('message recipient is required');
  return withLock(runDir, 'messages', async () => {
    const paths = runPaths(runDir);
    const entries = await readJsonl(paths.messages);
    const seq = entries.length ? entries[entries.length - 1].seq + 1 : 1;
    const message = {
      seq,
      id: `M${seq}`,
      from: fromSlot,
      fromAccount,
      to,
      text: text.trim(),
      createdAt: new Date().toISOString(),
    };
    await appendJsonl(paths.messages, message);
    return message;
  });
}

export function renderMessages(messages) {
  if (!messages.length) return '(no messages)';
  return messages.map(message => {
    const body = message.text.split('\n').join('\n    ');
    return `[${message.id} ${message.from} -> ${message.to}] ${body}`;
  }).join('\n');
}

export async function snapshotForSlot(runDir, slot, account, { fresh = false, nowMs = Date.now() } = {}) {
  const cursor = await readCursor(runDir, slot);
  const paths = runPaths(runDir);
  const boardEntries = await readJsonl(paths.board);
  const maxBoardSeq = boardEntries.length ? boardEntries[boardEntries.length - 1].seq : 0;
  const board = liveBoardView(boardEntries, nowMs)
    .filter(entry => (fresh || entry.seq > cursor.boardSeq) && entry.account !== account);
  const rawMessages = await readMessages(runDir);
  const maxMessageSeq = rawMessages.length ? rawMessages[rawMessages.length - 1].seq : 0;
  const messages = rawMessages.filter(message =>
    message.seq > cursor.messageSeq && messageVisibleTo(message, slot, account));
  return {
    board,
    messages,
    nextCursor: { boardSeq: maxBoardSeq, messageSeq: maxMessageSeq },
  };
}

export async function hasUnread(runDir, slot, account) {
  const cursor = await readCursor(runDir, slot);
  const paths = runPaths(runDir);
  const now = Date.now();
  const boardEntries = await readJsonl(paths.board);
  const hasBoard = boardEntries.some(entry =>
    entry.seq > cursor.boardSeq
    && entry.account !== account
    && !(entry.type === 'CLAIM' && entry.expiresAt && Date.parse(entry.expiresAt) <= now));
  if (hasBoard) return true;
  const messages = await readMessages(runDir);
  return messages.some(message =>
    message.seq > cursor.messageSeq && messageVisibleTo(message, slot, account));
}

export async function readIdentities(runDir) {
  return readJsonl(runPaths(runDir).identities);
}

export function latestIdentityRecords(records) {
  const bySlot = new Map();
  for (const record of records) {
    const current = bySlot.get(record.slot);
    if (!current
      || record.generation > current.generation
      || (record.generation === current.generation && record.account === current.account)) {
      bySlot.set(record.slot, record);
    }
  }
  return bySlot;
}

export async function getIdentity(runDir, slot) {
  const records = await readIdentities(runDir);
  return latestIdentityRecords(records).get(slot) ?? null;
}

export async function onboardGeneration(runDir, slot, generation) {
  return withLock(runDir, 'lifecycle', async () => {
    const account = `${slot}-g${generation}`;
    const paths = runPaths(runDir);
    await appendJsonl(paths.identities, {
      slot,
      account,
      generation,
      status: 'active',
      createdAt: new Date().toISOString(),
    });
    await appendNote(runDir, {
      type: 'ONBOARD',
      slot,
      account,
      text: `${account} is onboard.`,
    });
    return account;
  });
}

export async function retireGeneration(runDir, { slot, account, reason }) {
  return withLock(runDir, 'lifecycle', async () => {
    const current = await getIdentity(runDir, slot);
    if (!current || current.account !== account) {
      throw new Error(`identity ${account} is not the current identity for ${slot}`);
    }
    if (current.status === 'retired') return { already: true, note: null };
    const paths = runPaths(runDir);
    await appendJsonl(paths.identities, {
      ...current,
      status: 'retired',
      retiredAt: new Date().toISOString(),
    });
    const note = await appendNote(runDir, {
      type: 'RETIRE',
      slot,
      account,
      text: `${account} is retiring.`,
      ...(reason ? { detail: reason } : {}),
    });
    return { already: false, note };
  });
}

export async function readReviewEvents(runDir) {
  return readJsonl(runPaths(runDir).reviews);
}

async function appendReviewEvent(runDir, makeEvent) {
  return withLock(runDir, 'reviews', async () => {
    const paths = runPaths(runDir);
    const events = await readJsonl(paths.reviews);
    const seq = events.length ? events[events.length - 1].seq + 1 : 1;
    const event = await makeEvent(events, seq);
    await appendJsonl(paths.reviews, event);
    return event;
  });
}

export async function requestReview(runDir, { branch, head, slot, account, note = '' }) {
  if (!branch || !head) throw new Error('branch and head are required');
  return appendReviewEvent(runDir, (events, seq) => {
    const requestCount = events.filter(event => event.kind === 'request').length;
    return {
      seq,
      kind: 'request',
      id: `R${requestCount + 1}`,
      branch,
      head,
      authorSlot: slot,
      authorAccount: account,
      note: note.trim(),
      createdAt: new Date().toISOString(),
    };
  });
}

export async function getReviewRequest(runDir, requestId) {
  const events = await readReviewEvents(runDir);
  return events.find(event => event.kind === 'request' && event.id === requestId) ?? null;
}

export async function submitReview(runDir, { requestId, decision, slot, account, note = '' }) {
  if (!['approve', 'changes'].includes(decision)) throw new Error('decision must be approve or changes');
  if (decision === 'changes' && !note.trim()) throw new Error('requesting changes requires --note');
  return appendReviewEvent(runDir, (events, seq) => {
    const request = events.find(event => event.kind === 'request' && event.id === requestId);
    if (!request) throw new Error(`unknown review request ${requestId}`);
    if (events.some(event => event.kind === 'merged' && event.requestId === requestId)) {
      throw new Error(`review request ${requestId} is already merged`);
    }
    if (request.authorAccount === account) throw new Error('cannot review your own branch');
    return {
      seq,
      kind: 'review',
      requestId,
      branch: request.branch,
      head: request.head,
      reviewerSlot: slot,
      reviewerAccount: account,
      decision,
      note: note.trim(),
      createdAt: new Date().toISOString(),
    };
  });
}

export function summarizeRequest(events, request) {
  const reviews = events.filter(event =>
    event.kind === 'review' && event.requestId === request.id && event.head === request.head);
  const latestByReviewer = new Map();
  for (const review of reviews) latestByReviewer.set(review.reviewerAccount, review);
  const approvers = [];
  const changes = [];
  for (const review of latestByReviewer.values()) {
    if (review.reviewerAccount === request.authorAccount) continue;
    if (review.decision === 'approve') {
      approvers.push({ slot: review.reviewerSlot, account: review.reviewerAccount, note: review.note });
    } else {
      changes.push({ slot: review.reviewerSlot, account: review.reviewerAccount, note: review.note });
    }
  }
  return { reviews, approvers, changes, approved: approvers.length > 0 };
}

export function openRequests(events) {
  const latestByBranch = new Map();
  for (const event of events) {
    if (event.kind === 'request') latestByBranch.set(event.branch, event);
  }
  const open = [];
  for (const request of latestByBranch.values()) {
    if (events.some(event => event.kind === 'merged' && event.requestId === request.id)) continue;
    open.push(request);
  }
  return open;
}

export async function reviewList(runDir) {
  const events = await readReviewEvents(runDir);
  return openRequests(events).map(request => ({
    request,
    ...summarizeRequest(events, request),
  }));
}

export async function reviewShow(runDir, requestId) {
  const events = await readReviewEvents(runDir);
  const request = events.find(event => event.kind === 'request' && event.id === requestId);
  if (!request) throw new Error(`unknown review request ${requestId}`);
  return {
    request,
    ...summarizeRequest(events, request),
    merged: events.find(event => event.kind === 'merged' && event.requestId === requestId) ?? null,
  };
}

export function checkMergeApproval(events, branch, head) {
  const request = events.filter(event => event.kind === 'request' && event.branch === branch).at(-1);
  if (!request) {
    return { ok: false, reason: `no review request for branch ${branch}; run bassino review request ${branch}` };
  }
  if (request.head !== head) {
    return { ok: false, reason: `branch head changed since review request ${request.id}; request a new review` };
  }
  if (events.some(event => event.kind === 'merged' && event.requestId === request.id)) {
    return { ok: false, reason: `review request ${request.id} is already merged` };
  }
  const summary = summarizeRequest(events, request);
  if (!summary.approved) {
    return { ok: false, reason: `review request ${request.id} needs an approval from another worker` };
  }
  return { ok: true, request, approvers: summary.approvers };
}

export async function recordMerge(runDir, { requestId, branch, head, commit, slot, account }) {
  return appendReviewEvent(runDir, (events, seq) => ({
    seq,
    kind: 'merged',
    requestId,
    branch,
    head,
    commit,
    mergedBySlot: slot,
    mergedByAccount: account,
    createdAt: new Date().toISOString(),
  }));
}

export async function hasOpenWork(runDir) {
  const paths = runPaths(runDir);
  const board = await readJsonl(paths.board);
  const now = Date.now();
  if (board.some(entry => entry.type === 'CLAIM' && (!entry.expiresAt || Date.parse(entry.expiresAt) > now))) return true;
  const events = await readReviewEvents(runDir);
  return openRequests(events).length > 0;
}
