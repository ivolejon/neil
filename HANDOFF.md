# Handoff

Bassino is a local, harness-agnostic prototype for self-organizing coding agents. It uses Node.js and Git only. A team of equal workers claims work on a shared board, coordinates through messages and identities, reviews each other's branches, and merges into a local team repository. The runner only starts turns, delivers unread context and publishes the final patch. No automatic push, merge or patch application touches the source repository.

## Resume on another computer

Install Node.js 20+ and Git on macOS or Linux. Copy `bassino.bundle` to the new computer, then run:

```sh
mkdir -p ~/development
cd ~/development
git clone /path/to/bassino.bundle Bassino
cd Bassino
npm test
```

The bundle contains Git history, not CLI installations, provider credentials, source repos, or temporary run artifacts. Install and authenticate your chosen agent CLIs separately. Read `README.md` for the worker model, config and adapter contract, and `bassino.pi.example.json` for an example. Checkouts aren't a security sandbox.

## Verified and next step

The local tests use fake CLIs and cover the worker model end to end:

- Two workers claim, review and merge distinct files into the local team `main`; the final patch contains both changes and the source repository stays untouched.
- `bassino merge` rejects a branch without peer approval and a branch whose configured checks fail.
- A retiring worker gets a replacement generation in the same slot with the recent board.
- Turn timeout keeps diagnostics; the old `roles` config is rejected.
- Board validation, claim expiry, delegation replacement, folding, boolean grep, unfold, parallel append locking, message cursors, snapshots and identity lifecycle are covered directly.

The fixed-role live pilot from before the redesign is still useful as a harness reference:

- Solo Pi (`opencode-go/deepseek-v4.1-flash`) took 28.9 s and passed the acceptance cases.
- A mixed-harness team run with Pi and OpenCode took 102.8 s. The reviewer caught that the implementer added no regression tests.
- `bassino.pi.example.json` no longer uses a removed Pi flag. The runner sets `PWD` to each worker checkout because OpenCode resolves its project root from `PWD`.
- OpenCode read-only agents need explicit `external_directory` access to the run artifacts; OpenRouter credentials hit a workspace budget cap, so the pilot used the `opencode-go` provider through a custom provider entry.
- Non-interactive text output didn't expose model cost; only wall time was recorded.

Decisions taken for the worker model:

- The old three-role mode is removed; it remains only in Git history.
- All workers share one `agent` command in the first version.
- Peer review is required before merge (`peerReview: true` by default); `bassino merge` also runs configured `checks`.
- Board notes and messages are delivered at turn boundaries in this version. Mid-turn delivery waits for a harness session or hook layer.
- `jobctl` is not used by Bassino or by its test workflow.

The JS baseline is frozen: 14 tests pass and cover the worker model, CLI, peer review, merge checks, replacement generations, maxAgents, timeouts, board, messages, snapshots and identities. A live pilot with real models has not been run yet.

## Rewrite on another computer

The Go rewrite is planned to run on a different computer and produces a new Go project named `neil` (module `github.com/ivolejon/neil`, binary and CLI `neil`, worker env `NEIL_RUN`, `NEIL_SLOT`, `NEIL_ACCOUNT`). Prepare that machine with Git, Go 1.23+ and the chosen agent CLI installed and authenticated. A paste-ready session prompt is in `docs/handoff-prompt.md`.

1. Transfer this repository either by cloning the private GitHub repo (`https://github.com/ivolejon/bassino`) or by copying `/root/development/bassino.bundle` and running `git clone /path/to/bassino.bundle Bassino`.
2. Run `cd Bassino && npm test` on the new computer to confirm the JS baseline.
3. Make a disposable clone of Bassino for the rewrite run so the source checkout stays untouched:

   ```sh
   git clone Bassino /tmp/bassino-go-rewrite
   ```

4. From the Bassino checkout, run the JS runner against that disposable clone, using the rewrite task and example config:

   ```sh
   node run.mjs /tmp/bassino-go-rewrite docs/go-rewrite-task.md bassino.go-rewrite.example.json
   ```

   `docs/go-rewrite-task.md` is the task spec. It asks for a Go implementation alongside the untouched JS reference, matching CLI and on-disk behavior, with no Node runtime requirement in Go tests. `bassino.go-rewrite.example.json` sets `checks` to `go test ./...` and gives the run a larger turn and wall-clock budget.

5. Inspect the printed run directory, especially `implementation.patch`, `shared/board.jsonl`, `shared/reviews.jsonl`, turn logs and the worker metrics in `run.json` (`workers`, `maxAgents`, `workersUsed`, `workerGenerations`, `turns`, `turnsBySlot`, `generationsBySlot`). Report how many workers were configured, the agent cap and how many were actually used. Apply the patch to a checkout at the reported base, then run `go build ./...`, `go vet ./...`, `go test ./...` and `go test -race ./...` before replacing the JS tree.

Other next steps after the rewrite:

1. Run a live pilot of the worker model with 2-4 Pi workers on a disposable repo, including a task with a subtle behavioral edge case. Compare wall time, board notes, review findings, merges and final patch with a solo worker.
2. Keep the CLI and file-based board as the messaging layer. Bassino does not use MCP. A2A is only a later option if workers ever run remotely, and ACP only if persistent harness sessions or mid-turn notices become necessary.
