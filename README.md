# Team Runner

A small local runner for coding agents. No Docker, server, dependencies or harness SDK. Requires Node.js 20+ and Git on macOS or Linux.

## Run

Put a goal and acceptance criteria in a Markdown file. The target repository must have at least one commit. Example using Pi (installed and authenticated separately):

```sh
node run.mjs /path/to/target-repo /path/to/task.md team.pi.example.json
```

1. The runner captures `HEAD` and checks it out in three separate temporary repositories. Uncommitted and untracked source files aren't copied. The checkouts are shallow and have no configured remote.
2. `implement` makes the change while `test-plan` independently proposes checks from the same baseline.
3. `review` sees the baseline, the generated patch, and both workers' notes. A worker failure or timeout prevents review.

The printed run directory contains the checkouts, role prompts, stdout and stderr, `implementation.patch`, and `review.stdout.txt`. The runner doesn't push, merge, or apply the patch to the source repo. After reading the review **and inspecting the patch**, apply it yourself if appropriate (for example, `git apply --check /path/to/implementation.patch` from a checkout at the reported base). Temporary artifacts are retained for inspection; remove them when done.

## Use another harness

`team.json` contains a `roles` object with `implement`, `test-plan`, and `review` command arrays, and optional `timeoutSeconds` (per invocation, default 300). Each role can use a different harness or model. Commands run directly, without shell expansion, in the role checkout, with `PWD` set to that checkout. Use a command on `PATH` or an absolute path for a wrapper.

- An exact `{prompt}` argument is replaced by the full prompt. Otherwise the prompt is sent on standard input, with EOF immediately after it.
- Use non-interactive CLI mode. Return final notes on stdout, diagnostics on stderr, and a nonzero exit status if the run fails. A wrapper can translate the harness's interface into this contract.
- Configure the test planner and reviewer with read-only tools if the harness supports it. The reviewer's harness needs to be able to read the sibling artifact files named in its prompt. The example planner and reviewer don't execute tests; the implementer may run tests and the reviewer can assess the evidence.

## Trust model

Separate repositories prevent accidental editing in a shared checkout; they are **not a security sandbox**. Adapters run as your user, inherit your environment (except `GIT_*` variables), and can access files and the network subject to their own permissions. Only run trusted adapters against repos you are authorized to send to their configured model providers. Don't run with production credentials or against untrusted code. Pin the permissions you want in your adapter, and don't turn on any auto-push behavior. Prompts and logs can contain source code or sensitive information; don't share the run directory blindly.

## Pilot

A live pilot has been run once; see `HANDOFF.md` for results and next steps. To run another one:

1. Make a disposable Git repo with a small function and an existing test command. Write a task with one observable change and one edge case, such as trimming surrounding whitespace while preserving empty input.
2. Run the same task from the same commit once with a single coding agent and once with the team runner. For the team run, use a second real harness for `test-plan` or `review` to verify that the adapters interoperate. Use the same implementer harness and model in both runs.
3. Run the same acceptance tests on both patches. Note the wall time, any review findings that changed your decision, and model cost if available. Keep the runner simple until the pilot shows what is missing.

The local runner tests use fake adapters. A mixed-harness pilot with real model providers ran on a disposable repo; see `HANDOFF.md`.

## Test without API calls

```sh
npm test
```

Tests use fake adapters, covering both input modes, isolated checkouts, consistent `PWD`, patch handoff and worker timeout. No API credentials or installation step needed.
