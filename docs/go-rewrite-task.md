# Task: port Bassino from Node.js to Go as the `neil` project

Port the current JavaScript implementation of Bassino to Go in this repository
checkout. The new Go project is named `neil`. The existing JavaScript
implementation and tests are the behavioral spec. Add the Go implementation alongside them; do not delete or modify the
existing JS files (`run.mjs`, `lib/`, `bin/`, `*.test.mjs`), `README.md`,
`HANDOFF.md`, `docs/`, `package.json`, `bassino.pi.example.json` or
`bassino.go-rewrite.example.json` during this pass. We will reconcile and
remove the JS tree after reviewing the Go patch.

## Constraints

- Go 1.23 or newer, Git, macOS and Linux. No Docker, server, database server or
  Node.js runtime requirement for the Go code or its tests.
- Do not use MCP. Bassino has no MCP server or MCP client.
- Do not use `jobctl`.
- Keep the source repository untouched. All team work happens in the local bare
  team repository created under the run directory. The final result is
  `implementation.patch` from the base commit to local team `main`.
- Keep the existing on-disk run layout so behavior is directly comparable:
  `run.json`, `shared/identities.jsonl`, `shared/board.jsonl`,
  `shared/messages.jsonl`, `shared/reviews.jsonl`, `shared/cursors/`,
  `shared/locks/`, `shared/team.git/`, `workers/<slot>/checkout/`,
  `turns/<slot>/g<generation>-t<turn>/` and `implementation.patch`.
- Standard library only unless a dependency is clearly necessary. Keep the
  single-binary goal: one `neil` binary is both the runner and the worker CLI.

## Project identity

- Go module: `github.com/ivolejon/neil` at the repository root (`go.mod`).
- Binary and CLI: `neil`, built from `./cmd/neil` with `go build ./...` or
  `go build -o neil ./cmd/neil`.
- Worker environment variables: `NEIL_RUN`, `NEIL_SLOT` and `NEIL_ACCOUNT`.
- Add `neil.pi.example.json` with the same fields as
  `bassino.pi.example.json`.
- The Go code lives in `cmd/neil` and `internal/...`; the existing JS files
  stay where they are.

## Command surface

The Go binary must support:

```text
neil run <repo> <task.md> <config.json>
neil board read
neil board write <TYPE> <text> [--detail <file>] [--delegation <id>]
neil board grep [words] [--types TYPE|TYPE] [--limit <n>]
neil board unfold <G1,G2>
neil msg send <slot|team> <text>
neil msg inbox
neil claim <text> [--delegation <id>]
neil retire [--reason <text>]
neil review request <branch> [--note <text>]
neil review list
neil review show <id>
neil review approve <id> [--note <text>]
neil review changes <id> --note <text>
neil merge <branch>
neil --help
```

Worker commands read `NEIL_RUN`, `NEIL_SLOT` and `NEIL_ACCOUNT` from the
environment. The runner sets those variables, sets `PWD` to the worker
checkout, strips inherited `GIT_*` variables and makes `neil` available on the
worker `PATH` (the same binary is fine, for example through a symlink or PATH
entry).

## Behavior to port

Match the JS implementation, including:

- Config validation: `workers`, `maxAgents`, `agent`, `timeoutSeconds`,
  `maxTurnsPerSlot`, `runTimeoutSeconds`, `wakeStaggerSeconds`,
  `claimTtlSeconds`, `checks`, `peerReview`. `maxAgents` defaults to
  `workers * maxTurnsPerSlot` and must be at least `workers`. Reject the old
  `roles` shape with a clear message. `peerReview` defaults to true.
- Adapter contract: prompt through an exact `{prompt}` argument or stdin with
  EOF, commands run directly without shell expansion, stdout/stderr logs per
  turn, timeout kills the worker process group, nonzero exit fails the run.
- Identities: slots `worker1..N`, generations, `ONBOARD`/`RETIRE` board notes,
  retired status, replacement generation in the same slot with a clean clone
  and recent board snapshot when other work remains and turns are available.
- Board: all note types, text caps, `detail` up to 1 MiB, validation of
  `PATCH_SUMMARY` and `SUGGESTION` fields and concrete `evidence=`, claim TTL
  and expiry, delegation replacement, matching `FAIL` invalidates the author's
  latest candidate summary, identical-text folding, live recent window of 2000,
  boolean grep with `&`, `|`, `()` and a 500-match cap, and `unfold`.
- Messages and cursors: direct and team messages, own messages excluded,
  unread delivered at turn start, cursor advancement, `msg inbox` without
  touching the cursor.
- Peer review: request binds a branch head; another account must approve that
  exact head; a later change request withdraws that reviewer's approval; a
  changed branch head makes the old request stale; `merge` refuses without a
  current approval when `peerReview` is true, and refuses an already merged
  request.
- Merge: merge lock, clean integration clone, merge branch into current local
  `main`, run `checks` through `/bin/sh -c` if configured, advance local `main`
  only when the check passes, record the merge event, clean up the temporary
  checkout, and report conflicts or check failures.
- Run loop: initial round, unread-context wakeups, optional wake stagger,
  replacement generations capped by `maxAgents`, bounded turns and wall-clock
  timeout, `implementation.patch` at the end. Retired slots are not replaced
  once the total generation count reaches `maxAgents`.
- Worker usage metrics in `run.json`: configured `workers`, `maxAgents`,
  `workersUsed` (slots that ran at least one turn), `workerGenerations` (total
  generations onboarded), `turns`, `turnsBySlot` and `generationsBySlot`.
- Locking and atomic writes for JSONL state and cursors.

## Go tests

Port all 12 current JS test cases to `go test ./...` with fake adapters. The Go
tests must not require Node.js. Use a Go test helper process or shell scripts
as fake workers. Cover at least:

1. Two workers claim, review and merge distinct files; final patch has both and
   the source repo is untouched.
2. Merge without peer approval fails, and failing `checks` blocks merge.
3. A retiring worker gets a replacement generation with the board snapshot.
4. A single worker merges when `peerReview` is false.
5. Timeout keeps diagnostics and makes no source change.
6. Old `roles` config is rejected.
7. Board validation, claim expiry, delegation replacement and folding.
8. Boolean grep, types filter and unfolding.
9. Parallel board appends keep unique labels.
10. Snapshots, cursors, unread detection and messages.
11. Review approval rules, withdrawal and stale heads.
12. Worker CLI board, message, claim and retire commands end to end.
13. Worker usage metrics: configured workers, `maxAgents`, `workersUsed`,
    `workerGenerations`, `turns`, `turnsBySlot` and `generationsBySlot`.
14. `maxAgents` caps replacement generations, and `maxAgents` below `workers`
    is rejected.

## Acceptance

- `go build ./...` passes.
- `go test ./...` passes.
- `go vet ./...` passes.
- `go test -race ./...` passes if the platform supports it.
- The repository still contains the untouched JS reference implementation and
  docs.
- Add a short `docs/go-implementation.md` only if a design choice needs
  explanation; otherwise code and tests are enough.
