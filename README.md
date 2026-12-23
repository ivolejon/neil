# Bassino

A local, harness-agnostic prototype for self-organizing coding agents. No Docker, server, dependencies or harness SDK. Requires Node.js 20+ and Git on macOS or Linux.

## How it works

Bassino replaces the old fixed roles with a team of equal workers. Workers read the goal, claim work on a shared board, implement it on branches, review each other's work, merge into a local team repository, and publish findings. The runner only provides infrastructure: identities, the board, messages, turn scheduling, peer review and the final patch.

1. The runner captures `HEAD` and creates a local bare team repository at that commit. The source repository is not modified and uncommitted source files are not copied.
2. Each worker slot (`worker1..workerN`) gets an identity, its own clone of the team repository and a turn log.
3. Each turn is a fresh non-interactive invocation of the configured agent command. Its prompt contains the goal, its identity, unread board notes, unread messages and the current local `main`.
4. Workers coordinate through the `bassino` CLI on their `PATH`:
   - `bassino board write|read|grep|unfold` for shared context notes: `FACT`, `OBSERVED`, `FAIL`, `CLAIM`, `PATCH_SUMMARY`, `SUGGESTION`.
   - `bassino msg send|inbox` for direct and team messages.
   - `bassino claim` and `bassino retire` for work claims and session lifecycle.
   - `bassino review request|list|show|approve|changes` for peer review.
   - `bassino merge` for peer-approved integration into the local team `main`.
5. A worker can retire and be replaced by a new generation in the same slot. The replacement starts with the recent board and no old session memory.
6. When the turn budget or time limit is reached, the runner writes `implementation.patch` from the local team `main`. Nothing is pushed, merged or applied to the source repository.

## Run

Write a goal and acceptance criteria in a Markdown file. The target repository must have at least one commit. Example using Pi for all workers (installed and authenticated separately):

```sh
node run.mjs /path/to/target-repo /path/to/task.md bassino.pi.example.json
```

The printed run directory contains:

- `run.json`: source repo, base commit, final main, configured `workers`, `maxAgents`, `workersUsed`, `workerGenerations`, `turns`, `turnsBySlot` and `generationsBySlot`.
- `shared/`: `identities.jsonl`, `board.jsonl`, `messages.jsonl`, `reviews.jsonl`, per-slot cursors, locks, the `bassino` CLI wrapper and `team.git`.
- `workers/<slot>/checkout/`: each worker's clone of the local team repository.
- `turns/<slot>/<generation>-<turn>/`: prompt, stdout, stderr and turn metadata.
- `implementation.patch`: final diff from the base commit to local team `main`.

After reading the board and review records and inspecting the patch, apply it yourself if appropriate (for example, `git apply --check /path/to/implementation.patch` from a checkout at the reported base). Temporary artifacts are retained for inspection; remove them when done.

## Config

`bassino.json` contains one shared agent command and the team settings:

```json
{
  "workers": 4,
  "maxAgents": 8,
  "agent": ["pi", "--print", "--no-session", "--no-approve", "--no-extensions", "--no-skills", "--", "{prompt}"],
  "timeoutSeconds": 300,
  "maxTurnsPerSlot": 4,
  "runTimeoutSeconds": 3600,
  "wakeStaggerSeconds": 0,
  "claimTtlSeconds": 3600,
  "checks": "npm test",
  "peerReview": true
}
```

- `agent`: the adapter command used by every worker. An exact `{prompt}` argument is replaced by the full prompt. Otherwise the prompt is sent on standard input, with EOF immediately after it. Commands run directly, without shell expansion, in the worker checkout, with `PWD` set to that checkout.
- `workers`: number of slots. Each slot keeps its name across replacement generations.
- `maxAgents`: maximum total agent generations, initial slots plus replacement generations. Defaults to `workers * maxTurnsPerSlot` and must be at least `workers`. Once the cap is reached, retired slots are not replaced.
- `timeoutSeconds`: per-turn timeout.
- `maxTurnsPerSlot`: total turns a slot may run across generations. This bounds the run.
- `runTimeoutSeconds`: wall-clock limit for the whole run.
- `wakeStaggerSeconds`: optional delay between worker starts in a round.
- `claimTtlSeconds`: default lifetime of a `CLAIM` note.
- `checks`: shell command run by `bassino merge` in a clean integration checkout before local `main` advances. Leave it empty to skip the check.
- `peerReview`: when true, `bassino merge` requires an approval from another worker at the current branch head. Defaults to true. Set it to false only for a single-worker run or an experiment.

The agent must be a non-interactive CLI mode returning final notes on stdout, diagnostics on stderr and a nonzero exit status on failure. Each worker needs shell and file tools to use the `bassino` CLI and Git. A wrapper can translate a harness's interface into this contract.

## Shared state rules

- Board note types: `FACT`, `OBSERVED`, `FAIL`, `CLAIM`, `PATCH_SUMMARY`, `SUGGESTION`, plus lifecycle `ONBOARD` and `RETIRE`.
- Text caps: 100 characters for `FACT`/`OBSERVED`/`FAIL`/`CLAIM`, 300 for `PATCH_SUMMARY`/`SUGGESTION`. Full text can be stored in `detail` behind `G<n>` labels and expanded with `board unfold`.
- `PATCH_SUMMARY` requires `files=`, `idea=` and `evidence=`. `SUGGESTION` requires `change=` and `evidence=`. Placeholder evidence such as `tbd` or `unverified` is rejected.
- Expired claims stay in history but disappear from live reads. A later `PATCH_SUMMARY` from the same author and delegation replaces the earlier one; a matching `FAIL` invalidates the author's latest candidate.
- `board grep` searches the complete retained history with `&`, `|` and parentheses. Board and messages are delivered at turn boundaries in this version.

## Trust model

Separate worker clones and a local team repository prevent accidental edits in a shared checkout; they are **not a security sandbox**. Adapters run as your user, inherit your environment (except `GIT_*` variables), and can access files and the network subject to their own permissions. Only run trusted adapters against repos you are authorized to send to their configured model providers. Don't run with production credentials or against untrusted code. Pin the permissions you want in your adapter, and don't turn on any auto-push behavior. Prompts and logs can contain source code or sensitive information; don't share the run directory blindly.

## Pilot

The earlier fixed-role pilot is recorded in `HANDOFF.md`. The next step is a live pilot of the worker model, followed by a dogfooding test where Bassino rewrites itself. See `docs/self-organization.md` for the design and `HANDOFF.md` for current status.

## Test without API calls

```sh
npm test
```

Tests use fake adapters and cover multi-worker claiming, peer review, merge checks, replacement generations, timeouts, board validation and folding, boolean grep, parallel appends, snapshots, messages and identities. No API credentials or installation step needed.
