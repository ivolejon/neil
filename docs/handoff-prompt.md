# Handover prompt for the Go rewrite computer

Paste this into a fresh agent session on the other computer after cloning Bassino.

```text
You are taking over the Bassino project on a new computer. The repository is at
<path-to-Bassino>.

First read HANDOFF.md, README.md, docs/self-organization.md and
docs/go-rewrite-task.md.

Context:
- The new Go project must be named `neil`: Go module `github.com/ivolejon/neil`,
  binary and CLI `neil`, and worker environment variables `NEIL_RUN`,
  `NEIL_SLOT` and `NEIL_ACCOUNT`.
- The current JavaScript implementation and its 12 tests are the frozen
  behavioral baseline. Do not edit or delete the JS files, README.md,
  HANDOFF.md, docs/ or the example configs during the rewrite run.
- The Go rewrite is to be performed on this computer using Bassino itself.
- Do not use MCP and do not use jobctl.
- The source checkout must stay untouched; Bassino works in a disposable clone
  and produces implementation.patch.

Do this:
1. In the Bassino checkout, run npm test and confirm all 12 tests pass.
2. Confirm Go 1.23 or newer is installed. Make a disposable clone:
   git clone <path-to-Bassino> /tmp/bassino-go-rewrite
3. From the Bassino checkout, run:
   node run.mjs /tmp/bassino-go-rewrite docs/go-rewrite-task.md bassino.go-rewrite.example.json
4. Inspect the printed run directory: run.json, shared/board.jsonl,
   shared/reviews.jsonl, turns/ and implementation.patch. Record the worker
   metrics from run.json: configured workers, maxAgents, workersUsed,
   workerGenerations, turns, turnsBySlot and generationsBySlot.
5. Apply implementation.patch to a clean checkout at the reported base commit
   and run:
   go build ./...
   go vet ./...
   go test ./...
   go test -race ./...
6. Report the commands, run directory, how many workers were configured and
   actually used (workers, maxAgents, workersUsed, workerGenerations, turns,
   turnsBySlot, generationsBySlot), matches between the Go result and the JS
   behavior, any failing tests or review findings, and whether the patch was
   accepted. Do not push or replace the JS tree until the patch is verified.
```
