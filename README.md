# neil

Neil runs a team of coding agents against a local Git repository. Workers use separate checkouts, coordinate through a shared board and messages, and review each other's branches. Neil integrates approved changes into a temporary local team repository and exports a patch. It does not modify or push the source checkout.

## Build and run

Requires Go 1.23 or newer and Git on macOS or Linux. The Go code and tests do not require Node.js.

```sh
go build -o neil ./cmd/neil
./neil --help
./neil run /path/to/repo /path/to/task.md neil.pi.example.json
```

The target repository needs at least one commit. Neil starts from its committed `HEAD`; it does not copy uncommitted changes. Write the task and acceptance criteria in `task.md`. The example config uses Pi, which must be installed and authenticated separately. You can substitute any trusted non-interactive adapter: `agent` is a command array, and Neil passes the worker prompt as an exact `{prompt}` argument or over stdin.

## Workers and results

Each worker gets `neil` on `PATH` and the environment variables `NEIL_RUN`, `NEIL_SLOT`, and `NEIL_ACCOUNT`. Workers use `neil board`, `neil msg`, `neil claim`, `neil review`, `neil merge`, and `neil retire` to coordinate. By default, merges require another worker's approval of the current branch head. Configured checks must also pass before the local team branch advances.

The printed run directory holds `run.json`, shared board and review logs, per-turn prompts and diagnostics, and `implementation.patch`. If a worker turn fails or times out, Neil still attempts to export the changes already merged into team `main` and save the final worker counts in `run.json`. The command exits nonzero and `run.json` reports `status: "failed"` and the error. The patch can be empty or incomplete; it never includes unmerged branches. Inspect it and verify it with `git apply --check` from a checkout at the recorded base commit before applying it.

Separate checkouts are not a security sandbox. Adapters run as your user, and prompts and logs can contain repository contents. Use trusted adapters and only send code to providers you are authorized to use.

## Verify

```sh
go build ./...
go vet ./...
go test ./...
go test -race ./...
```
