# Bassino self-organization plan

Status: implemented for the worker model (phases 1 and 2, including peer review).

## Goal

Replace Bassino's three fixed roles (`implement`, `test-plan`, `review`) with a
team of equal workers that self-organize around a shared board, messages and
identities. The runner only provides infrastructure: it starts workers, delivers
unread context, records lifecycle events and publishes the final patch. It does
not assign work or review results.

Constraints kept from Bassino:

- Node.js 20+ and Git only, no Docker, no external services.
- Harness-agnostic adapters: a command array that receives a prompt through
  `{prompt}` or stdin and works in its own checkout.
- The source repository is never modified. A run produces
  `implementation.patch`; nothing is pushed to an external remote.

## What Agensh does

The relevant part of Agensh is not a role system. It is an infrastructure layer
that lets equal agents coordinate through a small set of durable primitives.

- **Equal workers, no assigned roles.** Every worker gets the same role prompt:
  read the goal, read the board and repository, claim work, build it, verify it,
  merge it, publish a summary, repeat. Specialization appears from claims and
  optional skills: an independent `tester` skill, `peer_review` for guarded
  paths, `ci_gate` for keeping `main` green, `backlog_sync`, or
  `adaptive_n_agent` which stops a worker whose `CLAIM` repeats another claim.
  There is no central planner or orchestrator assigning tasks.
- **Identities are slots with generations.** A worker slot (`worker1..N`) keeps
  its name across replacements. Each session runs under an account/generation.
  `ONBOARD` and `RETIRE` are board notes. A retiring worker gets a replacement
  generation with a fresh session and the full recent board, unless the run is
  near its end or the slot was terminated by `adaptive_n_agent`.
- **Shared context board.** An append-only log of short typed notes:
  `FACT`, `OBSERVED`, `FAIL`, `CLAIM`, `PATCH_SUMMARY`, `SUGGESTION`, plus
  lifecycle notes `ONBOARD` and `RETIRE`. Notes have text caps (100 chars,
  300 for `PATCH_SUMMARY` and `SUGGESTION`), optional `detail` text behind
  unfoldable labels (`G12`), `delegation_id` to group related notes, and claim
  expiry. `PATCH_SUMMARY` and `SUGGESTION` require concrete `evidence=`.
  Duplicate notes fold; a `FAIL` invalidates the author's matching candidate.
  Workers get unread notes at turn start and can read, grep with boolean
  expressions (`&`, `|`, parentheses) and unfold details across history.
- **Messages.** Direct messages and team messages are durable events. Delivery
  is queued per identity; the router delivers at turn boundaries or mid-turn
  through a notice shim. Group traffic waits for a turn boundary. Failed
  deliveries are retried and acknowledged.
- **Self-organization loop.** A worker reads the goal, issues/claims, board and
  `main`; picks unclaimed work; publishes a `CLAIM`; implements on a branch;
  runs checks; pushes a PR and merges when checks pass; publishes a
  `PATCH_SUMMARY`; goes back to step one. It publishes `FAIL` as soon as a
  hypothesis is disproved, `FACT`/`OBSERVED` for durable findings and
  `SUGGESTION` for improvements in another worker's area. It retires only after
  finishing or explicitly handing over work. Durable knowledge lives on the
  board, in messages and in the repository, never only in a session.

Agensh puts this behind ACP sessions, a FastAPI/MySQL board, Mattermost and a
Gitea-based backlog. Bassino keeps the same concepts with flat files and local
Git.

## Bassino model

### Run layout

```text
<runDir>/
  run.json
  shared/
    identities.jsonl
    board.jsonl
    messages.jsonl
    cursors/<slot>.json
    locks/
    team.git/                 bare team repository, main branch
  workers/<slot>/checkout/    per-slot clone of team.git
  turns/<slot>/<generation>-<n>/
    prompt.md
    stdout.txt
    stderr.txt
    turn.json
  implementation.patch        diff base..main at the end
```

`shared/team.git` starts with `main` at the captured base commit. Workers clone
it into their own directory. They may push branches and merge to local `main`;
the source repository stays untouched. At the end the runner writes
`git diff --binary --full-index <base>..<main>` as `implementation.patch` and
leaves the team repository for inspection.

### Identities

`shared/identities.jsonl` is append-only and holds one record per generation:

```json
{"slot":"worker1","account":"worker1-g1","generation":1,"status":"active","createdAt":"..."}
```

- `slot` is stable for the team position and is what cursors and messages use.
- `account` is the generation identity carried by board notes and commits.
- `status` moves from `active` to `retired`; the runner appends
  `ONBOARD`/`RETIRE` notes on transitions.
- Identity is project attribution and delivery routing, not a security
  boundary. The runner provides no hostile-agent isolation.

### Board

`shared/board.jsonl`, one JSON object per line:

```json
{
  "seq": 12,
  "label": "G12",
  "type": "CLAIM",
  "slot": "worker1",
  "account": "worker1-g1",
  "text": "CLAIM parser: token stream",
  "detail": "optional longer text",
  "delegationId": "parser",
  "createdAt": "2026-12-23T10:00:00Z",
  "expiresAt": "2026-12-23T11:00:00Z"
}
```

All writes go through a file lock so `seq` and `label` stay unique across
parallel workers. Rules for version 1:

- Types: `FACT`, `OBSERVED`, `FAIL`, `CLAIM`, `PATCH_SUMMARY`, `SUGGESTION`,
  plus lifecycle `ONBOARD`, `RETIRE`.
- Caps: `FACT`/`OBSERVED`/`FAIL`/`CLAIM` 100 chars; `PATCH_SUMMARY` and
  `SUGGESTION` 300 chars. `detail` up to 1 MiB.
- `PATCH_SUMMARY` must contain `files=`, `idea=` and `evidence=`;
  `SUGGESTION` must contain `change=` and `evidence=`. Placeholder evidence
  (`tbd`, `pending`, `unverified`) is rejected.
- `CLAIM` gets a default TTL (one hour, configurable). Expired claims stay in
  history but disappear from live reads and snapshots.
- Notes from the same author with the same `delegationId`: a later
  `PATCH_SUMMARY` replaces the earlier one in live views; a matching `FAIL`
  invalidates the author's latest candidate summary.
- Identical text folds in the live view, for example `text (x2)`.
- `board read` renders the newest 2000 live entries. `board grep` searches the
  entire retained history with `&`, `|`, `()` boolean terms and an optional
  type filter, limited to the newest 500 matches with a true total.
- `board unfold G12,G34` returns stored details.

Unread delivery uses a cursor per slot recorded in `shared/cursors/<slot>.json`.
The runner advances the cursor after the notes are included in a turn prompt.

### Messages

`shared/messages.jsonl`:

```json
{"seq": 5, "id": "M5", "from": "worker1", "to": "worker2", "text": "...", "createdAt": "..."}
```

`to` is a slot name or `team`. The runner includes unread direct and team
messages in the next turn prompt and advances the cursor. Version 1 delivers at
turn boundaries only; mid-turn notices need a persistent session or harness
hook and wait until a later phase. A worker can also read its unread inbox with
the CLI during a turn.

### CLI for workers

Workers receive `bassino` on `PATH` plus `BASSINO_RUN`, `BASSINO_SLOT` and
`BASSINO_ACCOUNT` in the environment. The runner adds a tiny bin directory
ahead of `PATH` and sets `PWD` to the checkout.

```text
bassino board read
bassino board write <TYPE> <text> [--detail <file>] [--delegation <id>]
bassino board grep <expr> [--types FACT|FAIL|...] [--limit <n>]
bassino board unfold <G12,G34>
bassino msg send <slot|team> <text>
bassino msg inbox
bassino claim <text> [--delegation <id>]
bassino retire [--reason <text>]
bassino review request <branch> [--note <text>]
bassino review list
bassino review show <id>
bassino review approve <id> [--note <text>]
bassino review changes <id> --note <text>
bassino merge <branch>
```

`claim` is sugar for a `CLAIM` note with a TTL. `retire` writes `RETIRE` and
marks the generation retired. `review request` records the current remote head
of a branch and notifies the team; another worker can approve or request
changes against that head. `merge` takes a merge lock, checks that the current
branch head has a peer approval (when `peerReview` is enabled), fetches the
branch and `main`, merges the branch onto current `main` in an integration
checkout, runs the configured check command if any, and advances `main` only
when the check passes. On conflict or failure it returns the output so the
worker can fix it.

All coding harnesses Bassino targets have a shell and file tools, so the CLI is
the interface. Bassino does not use MCP.

### Runner config

The new config removes `roles`:

```json
{
  "workers": 4,
  "maxAgents": 8,
  "agent": ["pi", "--print", "--no-session", "--no-approve", "--no-extensions", "--no-skills", "--", "{prompt}"],
  "timeoutSeconds": 300,
  "maxTurnsPerSlot": 4,
  "runTimeoutSeconds": 3600,
  "wakeStaggerSeconds": 0,
  "checks": "npm test",
  "claimTtlSeconds": 3600,
  "peerReview": true
}
```

- `workers`: number of slots.
- `agent`: adapter command for all workers. The same prompt/stdin contract and
  timeout behavior as today. Per-worker agent overrides can be added later; one
  command is enough to prove the model.
- `maxAgents`: total generation cap including replacement generations;
  defaults to `workers * maxTurnsPerSlot` and must be at least `workers`.
- `maxTurnsPerSlot`, `runTimeoutSeconds`: bounds for a self-organizing run.
- `wakeStaggerSeconds`: optional stagger between the first wakes.
- `checks`: command `bassino merge` runs before advancing `main`; optional, but
  a worker must run the repository's own tests before merging anyway.
- `claimTtlSeconds`: claim expiry.
- `peerReview`: require an approval from another worker at the current branch
  head before `bassino merge` advances `main`; defaults to true.

### Runner loop

1. Initialize `shared/`, identities (`worker1..N`), the team repository and one
   checkout per slot. Publish `ONBOARD` for each slot.
2. Wake workers with an optional stagger. Each turn is a fresh non-interactive
   adapter invocation. Its prompt contains:
   - the goal from the task file,
   - its slot and generation identity,
   - unread board entries and unread messages since its cursor,
   - the current `main` head and its checkout path,
   - the worker role prompt and work cycle.
3. After a turn, save stdout/stderr/prompt and a `turn.json` summary, and
   advance cursors for what was delivered.
4. If the worker published `RETIRE`, mark the generation retired. Start a
   replacement generation for the same slot when the run budget remains, the
   `maxAgents` generation cap has not been reached, and other slots are still
   active or live claims or review requests remain; otherwise close the slot.
5. Wake a slot again while it has turns left and the run has budget. Stop when
   all slots are retired and no live claims remain, or when the turn/time bounds
   are reached.
6. Write `implementation.patch` from the team `main` and finish. `run.json`
   records configured `workers`, `maxAgents`, `workersUsed`,
   `workerGenerations`, `turns`, `turnsBySlot` and `generationsBySlot`. There is no fixed review role: peer
   approval is part of every worker's loop and is enforced by `bassino merge`;
   independent testers become an optional skill later.

### Worker prompt and work cycle

The built-in worker prompt is role-neutral and modeled on Agensh's worker
prompt and project work cycle:

1. Read the goal, board, inbox, `main` and repository. Pick unclaimed work. If
   the area you want has no claim and no task, create one and claim it with a
   `CLAIM` that names the area or files.
2. Check active claims, messages and `FAIL` notes before starting so you do not
   duplicate another worker.
3. Implement on a branch from the latest `main`. Run the repository's tests.
4. Publish `OBSERVED`, `FACT` and `FAIL` as soon as they are established. Use
   `delegation_id` consistently for one unit of work.
5. Commit, push the branch and request review with
   `bassino review request <branch> --note ...`. Review peers' open requests with
   `bassino review approve` or `bassino review changes`; then run
   `bassino merge <branch>` when another worker has approved the current head.
   Resolve conflicts or failing checks and request review again.
6. Publish `PATCH_SUMMARY` (`files= | idea= | evidence=`), then go back to step
   1. Publish `SUGGESTION` (`change= | evidence=`) for work in another worker's
   claimed area. Retire only after finishing or explicitly handing over work.

Local session memory is ephemeral. Durable decisions must be in the repository,
the board or messages, because a replacement generation starts with only the
board snapshot and current `main`.

### What disappears

- `roles.implement`, `roles.test-plan`, `roles.review` and the three
  role-specific prompts.
- The fixed patch-to-review handoff. Workers now merge inside the local team
  repository; the runner still never touches the source repository.
- The 3-role example config; it becomes a worker config.

### Later skills on the same primitives

After the base loop works, Agensh-style skills can be added as optional runner
behaviors driven by board/message events:

- **tester**: independent test-writing agents with their own checkouts, publishing
  test suites and reporting `main` results to workers.
- **adaptive N**: check a new `CLAIM` against existing claims and retire a slot
  whose claim largely duplicates one, without replacement.
- **backlog**: explicit task records if claim text alone is too weak; claim
  sync and completion state.
- **watchdogs, deadline, token budget**: idle/silent worker nudges, phase
  reminders and spend limits.

## Implementation phases

### Phase 1: shared state primitives (implemented)

- `lib/` modules for locked JSONL append, identities, board (write, read view,
  grep, unfold, claim expiry, delegation replacement, validation), messages and
  per-slot cursors.
- `bassino` CLI and runner-side helper to expose it on `PATH`.
- Tests with parallel fake processes: unique labels under contention, invalid
  notes rejected, claim expiry, unread cursors, message delivery, grep/unfold,
  identity lifecycle.

### Phase 2: worker loop and local Git integration (implemented, including peer review)

- Replace `roles` with the worker config, initialize `shared/team.git`, slot
  clones, identities and turn directories.
- Run parallel workers with fresh prompts per turn, board/message snapshots,
  `ONBOARD`/`RETIRE`, replacement generations and turn/time bounds.
- Implement `bassino merge` with lock, check command and local `main` update.
- Write the role-neutral worker prompt.
- Tests with fake adapters: two workers claim distinct files, publish notes,
  merge both changes into `main`, final patch contains both and the source repo
  is untouched; one worker publishes `FAIL` and another sees it in its next
  snapshot; a retiring worker gets a replacement generation with the board
  snapshot; timeouts and adapter errors are reported; messages deliver at turn
  boundary.
- Update README, HANDOFF and the example config for the new model.

### Phase 3: pilot, dogfooding and optional skills

- Run a real pilot with 2-4 Pi workers on a disposable repo and compare with a
  solo worker.
- Add optional `tester`, `peer_review` and `adaptive_n_agent` equivalents only
  after the pilot shows which coordination gap matters.
- Consider mid-turn notices only if turn-boundary delivery loses useful work.
- Dogfooding test: use Bassino on a disposable clone of itself to rewrite the
  project in Go, with the current JS tests as the behavioral spec.

## Decisions taken

1. The old fixed-role mode is replaced wholly; it remains only in Git history.
2. All workers share one `agent` command in the first version; per-slot
   overrides can be added later.
3. Peer review is required before merge (`peerReview: true` by default), and
   `bassino merge` runs configured `checks` before advancing local `main`. The
   source repository remains untouched.
4. Board notes and messages are delivered at turn boundaries in this version;
   mid-turn delivery needs a harness session or hook layer.
