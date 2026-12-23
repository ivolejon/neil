# Handoff

Team Runner is a local, harness-agnostic prototype for ordinary coding tasks. It uses Node.js and Git only. Each role runs a configurable non-interactive CLI command in its own temporary checkout: implementation and test planning run in parallel, then a separate reviewer receives the patch and notes. No automatic push, merge, or patch application.

## Resume on another computer

Install Node.js 20+ and Git on macOS or Linux. Copy `team-runner.bundle` to the new computer, then run:

```sh
mkdir -p ~/development
cd ~/development
git clone /path/to/team-runner.bundle team-runner
cd team-runner
npm test
```

The bundle contains Git history, not CLI installations, provider credentials, source repos, or temporary run artifacts. Install and authenticate your chosen agent CLIs separately. Read `README.md` for the adapter contract and `team.pi.example.json` for an example. Checkouts aren't a security sandbox.

## Verified and next step

The local tests use fake CLIs and cover stdin and argument prompts, isolated checkouts, patch handoff, worker timeout, and a consistent `PWD` in each role checkout.

A live pilot ran on a disposable repo with one observable change and one edge case (trim surrounding whitespace, keep empty and whitespace-only input empty):

- Solo Pi (`opencode-go/deepseek-v4.1-flash`) took 28.9 s, fixed the function correctly, added two regression tests, and passed every acceptance case.
- Team run with the same Pi implementer took 102.8 s. OpenCode planned tests (`claude-haiku-5-5`) and reviewed (`glm-5.3`) with read-only tools. The implementation was equally correct and passed every acceptance case, but the implementer added no regression tests; the reviewer caught that gap and recommended adding the planned cases.

Findings from the pilot:

- `team.pi.example.json` used `--no-mcp`, which Pi 0.99.2 rejects. Removed.
- OpenCode resolves its project root from `PWD` instead of the process cwd, so role commands that inherit a stale `PWD` see the wrong workspace. The runner now sets `PWD` to the role checkout.
- OpenCode's read-only reviewer needs explicit `external_directory` access to the run directory to read `implementation.patch` and the notes; the planner should deny external directories.
- OpenRouter credentials hit a workspace budget cap during setup, so the OpenCode adapter was configured as a custom `opencode-go` provider. Non-interactive text output didn't expose model cost; only wall time was recorded.

Next, repeat the pilot with a subtle behavioral edge case to measure whether independent review catches a missed behavior, not only missing tests. Keep the runner simple until another task shows what is missing.
