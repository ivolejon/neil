<img src="docs/logo.svg" alt="Neil logo" width="240">

# neil

**Neil lets a team of coding agents organize its own work and delivers the result as a local Git branch.**

You provide a Git repository and a task. Agents share the same goal, choose what to tackle, and review each other's changes. Neil starts their turns, enforces the merge rules, and publishes what landed for you to review.

[Quickstart](#quickstart) · [How it works](#how-it-works) · [Configuration](#configuration) · [Agent commands](#agent-commands) · [Run results](#inspect-the-result) · [Dashboard](#activity-dashboard) · [Advanced reference](docs/advanced.md)

## How it works

**Agents decide what to do. Neil decides when to wake them and what can merge.**

- Neil starts with **one agent** by default (`initialAgents: 1`). For a large task, agents can publish independent work items and recruit more agents with `neil recruit`, or you can start with more agents through `initialAgents`.
- Each agent gets its own checkout cloned from a local bare team repository. Agents work on branches and push them back to the team repository.
- Agents coordinate through a shared board, direct and team messages, and structured work items. Each prompt includes an active-peer roster with work items, file scopes and claims, and agents are asked to send targeted direct peer messages instead of routing routine coordination through one agent. Duplicate claims and recruitment requests for already claimed or done work items are rejected with a clear conflict message.
- Peer review is on by default (`peerReview: true`). A reviewer can approve the exact commit, and Neil recruits a dedicated read-only reviewer when no other agent can take the review. Reviewers receive a bounded exact-head diff and normally approve or request changes plus retire in one chained shell call.
- With `review.autoMerge` enabled (the default), the runner merges an approved branch after the configured checks pass, writes `PATCH_SUMMARY`, completes the author's work items, and retires the author when no work remains. The author is woken only if the merge fails, changes were requested or more work remains. `neil finish` is the manual path.
- Idle agents wake for targeted messages, review decisions, relevant work notes and open review requests. Informational onboarding and retirement notes do not wake an idle peer on their own.
- A passing check is cached for the exact tree and command. `buildCacheDir` optionally shares tool-specific build caches between checkouts and runs of the same repository in a private, repository-scoped directory.
- A run completes when there are no runnable agents and no pending first turns. On a failed or timed-out run, Neil records the failure in `run.json` and does not publish a result branch (an explicitly requested patch is still exported if possible).

## Quickstart

You need **Git**, an authenticated agent CLI on macOS or Linux, and a Git repository with at least one commit. The examples use [Pi](https://github.com/earendil-works/pi); other adapters are configured through `agent`. Release binaries need no Go toolchain.

### 1. Install Neil

```sh
curl -fsSL https://raw.githubusercontent.com/ivolejon/neil/main/scripts/install.sh | sh
```

The installer downloads the matching macOS/Linux release binary, verifies `SHA256SUMS`, and installs to `~/.local/bin/neil` (override with `NEIL_INSTALL_DIR`).

```sh
neil update                 # update to the latest GitHub release
neil update --check         # check for an update without installing it
go install github.com/ivolejon/neil/cmd/neil@latest
go build -o neil ./cmd/neil # from this checkout (Go 1.23+)
```

### 2. Wire Neil into your harness

```sh
neil install
```

The interactive chooser installs the Pi extension plus the skill for Pi, Claude Code, OpenCode, or Codex / shared Agent Skills. Use `neil doctor` to check Git, the Pi adapter, detected tests, config lookup, and installed integrations. Run `/reload` in an open Pi session after installing or updating. Non-interactive examples:

```sh
neil install all
neil install pi claude opencode codex
neil install skill --skills-dir /path/to/skills
```

See [Harness installation details](docs/advanced.md#harness-installation-and-pi-extension-details) for target paths and options.

### 3. Run a prompt

From inside any Git repository:

```sh
neil "Fix the failing greeting test without changing existing output"
```

Neil uses the current repository, writes the prompt to a private temporary `task.md`, and looks for `NEIL_CONFIG`, `neil.json`, `.neil.json`, `neil.pi.json`, or `neil.pi.example.json` in the repository. If none exists, it generates a temporary Pi config with peer review and a detected test command (`go test ./...`, `cargo test`, `npm test`, `pnpm test`, `yarn test`, `bun test`, `python3 -m pytest`, `deno test`, `mix test`, or `composer test`).

Other forms:

```sh
neil quickstart                         # guided prompt + checks + run
neil --repo /path/to/repo "Update docs"
neil --check "make test" "Fix the parser"
neil --file task.md                     # use an existing task file
neil --config ./neil.json "Fix the parser"
neil run /path/to/repo "Update docs"    # explicit repo + prompt
neil run /path/to/repo task.md neil.pi.example.json  # explicit files
```

A prompt/quickstart run automatically starts a detached local dashboard and prints `Dashboard: http://127.0.0.1:…/`. It stays available for live viewing and replay after the command exits. On success Neil prints the result branch, review commands, and a `neil dashboard <run-directory>` command. Your current checkout, `HEAD`, index, and worktree are not changed.

If the target has an `origin` remote and `gh` is authenticated, Neil pushes the result branch and opens a draft pull request by default. Disable that with `"output": {"pullRequest": false}`. A useful task file includes concrete acceptance criteria, for example:

```markdown
# Add a `--version` flag

- `mytool --version` prints a single version line and exits 0.
- Existing commands keep their current behavior.
- Add a regression test and run `go test ./...`.
```

## Configuration

Start with [`neil.pi.example.json`](neil.pi.example.json). A minimal config looks like:

```json
{
  "agent": ["pi", "--print", "--no-session", "--no-approve", "--no-extensions", "--no-skills", "--", "{prompt}"],
  "checks": "go test ./...",
  "peerReview": true
}
```

> **Experimental: Docker sandbox.** The optional `sandbox` setting that runs agent turns and checks inside Docker containers is experimental. Its configuration, defaults and the list of verified platforms may change between releases, and the isolation boundary is only claimed for the platforms and network modes that have actually been verified (see the [advanced reference](docs/advanced.md#sandboxed-agent-containers)). It is off by default and never required to use Neil.

| Setting | What it controls |
| --- | --- |
| `agent` | Required command and arguments for the agent CLI. An argument exactly equal to `{prompt}` is replaced with the prompt; otherwise the prompt is sent on stdin. When the command is `pi`, Neil inherits the current Pi model/reasoning defaults unless the config sets them and adds `--mode json` unless a mode is set. |
| `checks` | Shell command run against the proposed merge in an integration checkout. A passing result is cached by exact tree and command. |
| `peerReview` | Whether a peer must approve before merge (default `true`). Requires `maxAgents >= 2`. |
| `maxAgents` | Concurrent active-agent cap (default `10`; range 1–256). Counts initial agents and recruits until retirement, including idle agents; specialist skill agents are counted separately. |
| `initialAgents` | Number of agents started with the run (default `1`; 1–`maxAgents`). |
| `partitionInitialAgents` | With `initialAgents > 1`, let the first agent create and claim work items before the other starters receive one unowned item each (default `true`); when the task stays a one-pass job, unnecessary starters are retired without running a turn. Set `false` to start all initial agents immediately. |
| `maxTurnsPerAgent` | Maximum turns per agent (default `4`; 1–1000). Reaching the limit retires the identity. |
| `timeoutSeconds` / `runTimeoutSeconds` | Per-turn timeout (default 3600 s) / whole-run timeout (default 3600 s). |
| `wakeStaggerSeconds` | Delay between agent starts within a round (default `0`). |
| `claimTtlSeconds` | How long a board claim remains active (default 3600 s). |
| `buildCacheDir` | Optional trusted directory for cross-run build caches, absolute or `~/...`. Must resolve outside the target repository and run directory, must not be group/world writable, and is scoped by canonical repository identity in a private `0700` subdirectory. Exposed to adapters and checks as `NEIL_BUILD_CACHE_DIR`. Disabled by default. |
| `sandbox` (experimental) | Optional opt-in Docker isolation for agent turns and checks: `{ "mode": "docker", "image": "...", "network": "none\|bridge\|allowlist", ... }`. Off by default; verified on Linux and on Apple Silicon Docker Desktop builds in the verified list. See the [advanced reference](docs/advanced.md#sandboxed-agent-containers). |
| `review` | Optional `{ "wakeIdle": bool, "autoReviewer": bool, "autoMerge": bool }`. `wakeIdle` defaults to `true`; `autoReviewer` defaults to `peerReview`; `autoMerge` defaults to `true`. |
| `output` | Optional `{ "branch": "...", "patch": "...", "pullRequest": "draft\|ready\|false" }`. Defaults: local `chore/{runId}` branch, no patch, draft PR when `origin` and `gh` are available. |
| `skills`, `hooks`, `budget`, `wake`, `skillAgents` | Optional runtime features: liveness skills, hooks, specialist testers, usage limits, wake ramp/backoff and event-driven automation. See the [advanced reference](docs/advanced.md). |

Old config keys `workers`, `maxTurnsPerSlot`, and `roles` are rejected; use `maxAgents`, `maxTurnsPerAgent`, and `maxAgents` + `agent` instead.

## Agent commands

Agents run on `PATH`, with `NEIL_RUN` and `NEIL_AGENT` set. The main commands available inside a run are:

| Moment | Command |
| --- | --- |
| Inspect the board | `neil board read`, `neil board grep [words]`, `neil board unfold G1,G2` |
| Publish findings or a claim | `neil board write OBSERVED\|FACT\|FAIL\|INVENTORY\|SUGGESTION "text"` · `neil claim "area" --delegation <id>` |
| Structure independent work | `neil work add "<title>" --files a,b [--depends W1,W2]` · `neil work list` · `neil work claim W1` · `neil work done W1` |
| Coordinate | `neil msg send <agent-N\|team> "text"` · `neil msg inbox` · `neil msg ack <id>` |
| Request help | `neil recruit "<one concrete task>"` · `neil recruit --status` |
| Request and give review | `neil review request <branch> --note "..."` · `neil review list` · `neil review show R1` · `neil review approve R1` · `neil review changes R1 --note "..."` |
| Verify and integrate | `neil check` · `neil merge <branch>` · `neil finish <branch> --idea "<one short line>"` |
| Finish | `neil retire --reason "..."` |

A review is tied to a specific commit; if the branch changes, request a new review. `neil check` runs the configured check once on a clean committed tree and records the passing result for reuse. `neil finish` enforces the same current-head approval and check gate, merges, writes `PATCH_SUMMARY` from the real diff and check evidence, completes the claimed work item, and retires the agent. Automatic merging of approved branches is governed by `review.autoMerge`. If a reviewer requests changes and retires, a fresh dedicated reviewer can be recruited for the new head.

Claim and recruitment text is normalized before duplicate checks; near-duplicates against active claims or pending requests, and recruits for already claimed or done work items, are rejected with the conflicting owner. Status recommendations for retirement are advisory only. See [advanced reference](docs/advanced.md) for exact note types, event types, wake policies, build-cache trust rules and the skill/hook action protocol.

## Inspect the result

By default a successful run creates a local `chore/{runId}` branch in the target repository, pointing to the exact team `main` tip. The neutral `chore` prefix is not a guess about the change type. Neil never checks out that branch or modifies your current branch, worktree, or index.

```sh
BASE=commit-from-run-json
BRANCH=chore/neil-12345
git -C /path/to/target-repo log --oneline "$BASE..$BRANCH"
git -C /path/to/target-repo diff "$BASE" "$BRANCH"
```

Configure `output` to change publication:

- `branch`: omit for `chore/{runId}`, set a template such as `feat/my-change-{runId}`, or set `false` to disable the branch. A type prefix (`feat/...`, `fix/...`, `chore/...`) is required; `{runId}` is the only supported placeholder.
- `patch`: omit or `false` for no patch, a path such as `"./artifacts/neil.patch"`, or `true` for `implementation.patch` in the run directory. Neil refuses to overwrite an existing destination.
- `pullRequest`: `"draft"` (default), `"ready"`, or `false`. Draft/ready pushes the result branch to `origin` and uses an authenticated `gh` CLI; a repository without `origin` skips this step.

The printed run directory contains `run.json` with `base`, `main`, `status`, `error`, `resultBranch`, `patchPath`, `pullRequestUrl`, usage/budget summaries, and `phases` timing data, plus per-turn prompt/stdout/stderr logs and shared board, message, review, recruitment, identity, usage, and event logs. If a run fails, inspect commits already landed in `shared/team.git` or use an explicitly exported patch; failed runs do not publish a result branch. Full run-directory details and patch verification commands are in the [advanced reference](docs/advanced.md#output-options-run-files-and-recovery).

## Activity dashboard

![Neil activity dashboard](docs/dashboard.png)

```sh
./neil dashboard /path/to/neil-run-directory
./neil dashboard --no-show-code /path/to/neil-run-directory
```

Open the printed loopback URL in a browser on the same machine. The server is read-only and needs no internet connection, frontend build, or extra runtime. The view follows turns, board entries and claims, messages, reviews, merges, recruitment, usage/cost, live file changes as an expandable folder/file tree, and committed code and Git diffs in a collapsible Git details section. Use the timeline to replay a run, filter by agent, or jump to the latest activity. Code and Git detail is on by default and is the only dashboard feature that reads repository content; disable it with `--no-show-code`. Board entries, messages, and recruitment tasks may contain sensitive local text, so treat the URL and shared content accordingly. Stop the dashboard with Ctrl+C; the run keeps going.

See [Dashboard details](docs/advanced.md#dashboard-details) for the panel layout, replay/streaming behavior, and code-view security boundaries.

## Use from Pi and other harnesses

`neil install` installs the Pi extension at `$PI_CODING_AGENT_DIR/extensions/neil.ts` (default `~/.pi/agent/extensions/neil.ts`) and the portable skill for the selected harnesses. The Pi extension enables background runs, `/neil`, dashboard URLs, status, and completion notifications:

```text
/neil Fix the failing greeting test without changing existing output
/neil --config ./neil.json Add the missing regression test
/neil --repo /path/to/target-repo Update the quickstart
/neil run /path/to/target-repo task.md neil.pi.example.json
/neil status
```

When the configured `agent` command is `pi` and does not set `--model` or `--thinking`, Neil inherits the current Pi session's provider/model and reasoning level through `PI_PROVIDER`, `PI_MODEL`, and `PI_REASONING_LEVEL`. Explicit flags in the config take precedence. The extension runs Neil in the background, reports the log path and any published branch/patch when finished, and does not modify your checkout or start additional model turns. Reloading or leaving the Pi session closes its dashboard and stops notifications; the Neil run and its log remain. Full installation, skill paths, and Pi extension details are in the [advanced reference](docs/advanced.md#harness-installation-and-pi-extension-details).

## Check Neil itself

```sh
go build ./...
go vet ./...
go test ./...
go test -race ./internal/runner ./internal/store ./internal/onboarding ./internal/harness
node --test internal/dashboard/replay_test.cjs
```

With Pi on `PATH`, the extension's offline RPC smoke test is `node --test .pi/tests/neil_rpc_test.cjs`. CI runs tests, vet, race tests, dashboard replay tests, and cross-platform builds on pushes and pull requests. On every push to `main`, CI also creates a release using Conventional Commits (`feat:` bumps minor, `BREAKING CHANGE:` or `!:` bumps major, otherwise patch). Explicitly pushed `v*` tags use the tag-triggered release workflow.
