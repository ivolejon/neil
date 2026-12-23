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
- `bassino.pi.example.json` no longer uses the removed `--no-mcp` flag. The runner sets `PWD` to each worker checkout because OpenCode resolves its project root from `PWD`.
- OpenCode read-only agents need explicit `external_directory` access to the run artifacts; OpenRouter credentials hit a workspace budget cap, so the pilot used the `opencode-go` provider through a custom provider entry.
- Non-interactive text output didn't expose model cost; only wall time was recorded.

Decisions taken for the worker model:

- The old three-role mode is removed; it remains only in Git history.
- All workers share one `agent` command in the first version.
- Peer review is required before merge (`peerReview: true` by default); `bassino merge` also runs configured `checks`.
- Board notes and messages are delivered at turn boundaries in this version. Mid-turn delivery waits for a harness session or hook layer.
- `jobctl` is not used by Bassino or by its test workflow.

Next steps:

1. Run a live pilot of the worker model with 2-4 Pi workers on a disposable repo, including a task with a subtle behavioral edge case. Compare wall time, board notes, review findings, merges and final patch with a solo worker.
2. Dogfooding test: point the worker model at a disposable clone of Bassino itself and ask it to rewrite the project in Go as a bounded task. Keep the JS implementation and its tests as the behavioral spec, install the Go toolchain first, and inspect the resulting patch before replacing the JS tree.
3. Revisit standards-based messaging after the worker loop is stable. MCP over stdio fits the board/message tools and has an official Go SDK (`github.com/modelcontextprotocol/go-sdk`); A2A is the longer-term agent-to-agent standard (`github.com/a2aproject/a2a-go`) if workers ever run remotely; ACP could later provide persistent harness sessions for mid-turn notices.
