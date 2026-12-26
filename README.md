<img src="docs/logo.svg" alt="Neil logo" width="240">

# neil

**Neil lets a team of agents organize its own work and delivers the result as a local Git branch.**

You provide a Git repository and a task. Agents share the same goal, choose what to tackle, and review each other's changes. Neil starts their turns, enforces the merge rules, and publishes what landed for you to review.

[Quickstart](#quickstart) · [Agent commands](#follow-one-change-through-the-team) · [How Neil runs the team](#how-neil-runs-the-team) · [Run results](#inspect-the-result)

## How self-orchestration works

**Agents decide what to do. Neil decides when to wake them and what can merge.**

The shared board shows what agents are taking on and what they've learned. Messages let agents coordinate dependencies. Git branches let them develop in parallel; peer review and checks bring the results together on a shared `main`.

```mermaid
flowchart LR
    Goal["Shared goal"] --> Context["Read the board and inbox"]
    Context --> Claim["Claim a piece of work"]
    Claim --> Build["Build and test on a branch"]
    Build --> Review["Get a peer review"]
    Review --> Merge["Merge and share the result"]
    Merge -.->|More work or a peer to help| Context
```

For example, one agent might claim a new CLI flag while another claims its regression test. They agree on the output format by message, work in their own checkouts, and review each other's branches. Those roles come from the work they claim. An agent who finishes early can review a peer's change or take the next open piece.

Team size is part of that self-organization. Neil starts with one agent by default so a single clear unit does not pay for duplicate onboarding, inventory and claims. For work with multiple independent units the default prompt tells the agent to inventory them, claim one and check `neil recruit --status` for active agents, free capacity and pending requests. When independent work outnumbers the active agents and the cap allows it, agents claim those units and request additional agents themselves; when work is no longer parallelizable, they stop recruiting. You do not need to add recruitment instructions to `task.md`. Set `initialAgents` to start a larger team immediately.

## Quickstart

You need **Git**, an authenticated agent CLI on macOS or Linux, and a Git repository with at least one commit. The examples use [Pi](https://github.com/earendil-works/pi); other adapters can be configured in the `agent` field. Release binaries need no Go toolchain.

### 1. Install Neil

```sh
curl -fsSL https://raw.githubusercontent.com/ivolejon/neil/main/scripts/install.sh | sh
```

The installer downloads the matching macOS/Linux release binary, checks `SHA256SUMS`, and installs to `~/.local/bin/neil` (override with `NEIL_INSTALL_DIR`). It tells you if that directory is missing from `PATH`.

Update an installed binary to the latest GitHub release with:

```sh
neil update
neil update --check
```

Alternatives:

```sh
go install github.com/ivolejon/neil/cmd/neil@latest
# or, from this checkout (requires Go 1.23+):
go build -o neil ./cmd/neil
```

### 2. Wire Neil into your harness

```sh
neil install
```

The interactive chooser installs the global Pi extension plus the skill for Pi, Claude Code, OpenCode, or Codex / shared Agent Skills. Use `neil doctor` to check Git, the Pi adapter, detected tests, config lookup, and installed integrations. Run `/reload` in an open Pi session after installing or updating its extension.

### 3. Run a prompt

From inside any Git repository:

```sh
neil "Fix the failing greeting test without changing existing output"
```

Neil uses the current repository, writes the prompt to a private temporary `task.md`, and looks for `NEIL_CONFIG`, `neil.json`, `.neil.json`, `neil.pi.json`, or `neil.pi.example.json` in the repository. If none exists, it generates a temporary Pi config with peer review and a detected test command (`go test ./...`, `cargo test`, `npm test`, `pnpm test`, `yarn test`, `bun test`, `python3 -m pytest`, `deno test`, `mix test`, or `composer test`). It prints which config/checks it used.

Useful forms:

```sh
neil quickstart                         # guided prompt + checks + run
neil --repo /path/to/repo "Update docs"
neil --check "make test" "Fix the parser"
neil --file task.md                     # use an existing task file
neil --config ./neil.json "Fix the parser"
neil run /path/to/repo "Update docs"    # explicit repo + prompt
neil run /path/to/repo task.md neil.pi.example.json  # explicit files
```

For a prompt/quickstart run, Neil automatically starts a detached local dashboard and prints `Dashboard: http://127.0.0.1:…/`. It stays available for live viewing and replay after the command exits. On success it prints `Branch: chore/neil-…` by default, review commands, and the `neil dashboard <run-directory>` command for replay. It leaves your current checkout untouched. If the target has an `origin` remote and `gh` is authenticated, Neil also pushes the result branch and opens a **draft pull request** by default (disable with `"output": {"pullRequest": false}`). A more detailed task file can include acceptance criteria and commands, for example:

```markdown
# Add a `--version` flag

- `mytool --version` prints a single version line and exits 0.
- Existing commands keep their current behavior.
- Add a regression test and run `go test ./...`.
```

## Follow one change through the team

Here's what the version-flag example looks like from an agent checkout. A claim is a coordination signal: agents read the board before choosing an area, and use messages to agree on overlaps or dependencies.

| Moment | Command | What it does |
| --- | --- | --- |
| See what's underway | `neil board read` | Shows recent claims, findings, and summaries. |
| Structure independent work | `neil work add "Version flag core" --files cmd/version.go` | Adds a structured work item with file scope and optional `--depends W1,W2`. `neil work list` shows unowned, blocked and claimed items. |
| Take a piece of work | `neil work claim W1` then `neil claim "Add the version flag" --delegation version` | Assigns the work item to the active agent, rejects unfinished dependencies and overlapping file scopes, and publishes a board claim that expires after the configured TTL. `neil work done W1` closes the item after merge. |
| Coordinate with a peer | `neil msg send agent-2 "The flag prints one line"` | Sends a message to a specific active agent. Use `team` to address everyone. |
| Acknowledge a message | `neil msg ack M1` | Records that the recipient read and acknowledged that message. |
| Request another agent | `neil recruit "Add a regression test for --version"` | Queues a request for one concrete task. Overlapping requests are rejected with a clear reason instead of queueing duplicate work. Neil processes requests promptly when active capacity is available; `neil recruit --status` shows free capacity, queued requests and outcomes, work items, active claims, work inventories, detected duplicates, and retirement recommendations. |
| Ask for review | `neil review request agent-1/version` | Records the exact commit at the tip of an already-pushed branch. |
| Review a branch | `neil review list`, then `neil review approve R1` or `neil review changes R1 --note "…"` | Records the reviewer's decision after they inspect the branch. |
| Integrate the change | `neil merge agent-1/version` | Tries the merge against current team `main` and runs the configured check, reusing a recorded passing result for the exact merged tree and command. |
| Record the configured check | `neil check` | Runs the configured check once on a clean committed tree and records the passing result for that exact tree so review and merge can reuse it. |
| Finish after review approval | `neil finish agent-1/version --idea "Add version flag"` | Safely merges an approved branch (same approval and check gate), writes `PATCH_SUMMARY` from the real diff/check evidence, completes the agent's claimed work item, and retires the agent. With `review.autoMerge` enabled, Neil performs this automatically after approval and wakes the author only on failure or remaining work. |
| Hand off or finish | `neil retire --reason "Version flag merged"` | Ends this agent's identity and records why. |

A review is tied to a specific commit. If the branch changes, request a new review. When merging, Neil uses a temporary integration checkout and advances team `main` after the configured checks pass. This lets agents develop in parallel while integrating one change at a time.

Claim and recruitment text is normalized (case, punctuation, spacing, generic action words, and simple word endings) before comparison. A near-duplicate is rejected when it overlaps an active, unexpired claim or a queued, undecided recruitment request; the error names the conflicting note or request and its owner. Distinct areas that only share generic words are not treated as duplicates. Rejected requests do not consume a queue slot or advance the concurrent limit, and equal agents and the configured claim TTL remain unchanged. Status recommendations are advisory: an active agent with no unique work (for example, only a duplicate claim) is suggested for retirement, but Neil never retires it automatically, and an agent with a legitimate distinct claim is never flagged merely for sharing similar words.

## How Neil runs the team

### Where the work lives

Neil captures the target repository's committed `HEAD` as the **base** and creates a local team repository at that commit. Every agent gets a separate checkout whose Git `origin` points to the team repository. After a successful run, Neil publishes the exact tip of team `main` to a new local branch in the target repository.

```mermaid
flowchart LR
    Source["Target repository at HEAD"] -->|Starting commit| Team["Local team repository"]
    Team <-->|Clone, fetch, push branches| A1["agent-1 checkout"]
    Team <-->|Clone, fetch, push branches| A2["agent-2 checkout"]
    A1 <-->|Read and write| Shared["Board, messages, reviews"]
    A2 <-->|Read and write| Shared
    Team -->|Publish exact main tip on success| Result["New local branch in target repository"]
```

### Agents, turns, and recruitment

An **agent** has a stable identity such as `agent-1`, with its own checkout, inbox, turns, and history. Each **turn** starts a fresh process for the configured agent CLI in that identity's existing checkout. Neil puts its `neil` binary on `PATH` and sets `NEIL_RUN` and `NEIL_AGENT`.

1. **Start the team.** Neil starts one agent by default (`initialAgents: 1`); set `initialAgents` when a task should begin with a larger team. With partitioned startup (`partitionInitialAgents`, default on), extra starters wait until the first agent creates and claims work items, then each receives one unowned work item; small one-pass tasks do not pay for extra turns. Each receives the goal, its identity, the current team `main` commit, and shared context.
2. **Wake agents with new context.** An eligible idle agent wakes for targeted messages, review decisions, relevant work notes, or an open review request, even while slower peers are still running. Informational onboarding and retirement notes stay visible on the board but do not wake an idle peer on their own. A single agent never runs two turns at once. Set `review.wakeIdle: false` to restore waiting for the round to drain.
3. **Auto-merge approved work.** When `review.autoMerge` is on (the default), an idle author's approved branch is merged by the runner after the configured check passes, then the runner writes `PATCH_SUMMARY`, completes the author's claimed work items and retires it when no other work remains. The author is woken only if the merge conflicts, checks fail, or other work remains. The same exact-head approval and check rules still apply, and `neil finish` remains the manual path when auto-merge is disabled.
4. **End identities when they retire or run out of turns.** An agent can explicitly retire with a reason; Neil also records retirement when an agent reaches `maxTurnsPerAgent`. Retirement takes effect only after that agent's turn process has actually ended, so capacity is never released while its process is still running. If an open review request has no other available agent to review it and `maxAgents` allows, Neil recruits a dedicated read-only reviewer as a fallback (`review.autoReviewer`, default on with peer review).
5. **Process recruitment as capacity is available.** The default prompt instructs active agents to right-size the team as work changes, so they request help with `neil recruit` when independent work justifies another agent. While turns are running, Neil watches the request log and accepts queued requests in recorded order as soon as active capacity is free, starting the new agent's first turn immediately instead of waiting for slower peers to finish. If the cap is full, remaining requests are decided at the round boundary after retirement/finish processing; requests cannot be accommodated within the active-agent cap are rejected rather than deferred. An accepted recruit receives its task, the source agent's identity, and shared context in its first turn, even if the source agent retired.

For example, with `maxAgents: 3`, agents `agent-1` through `agent-3` can all be active, even if some are waiting for new context. Once `agent-2` retires and the round drains, a queued request can bring in `agent-4`: three active agents, four total. Retirement alone never triggers recruitment. Neil never reuses an identity, and a recruit does not inherit anyone's inbox. Record handoffs on the board or in Git.

A run completes when there are no eligible agents to wake and no accepted recruits waiting for a first turn. If a turn fails or the run times out, Neil stops scheduling work. It records the failure in `run.json` and exits nonzero without publishing a branch. If you explicitly requested a patch, Neil still attempts to export the work already merged.

### Configure the team

Start with [`neil.pi.example.json`](neil.pi.example.json). These settings control the next run:

| Setting | What it controls |
| --- | --- |
| `maxAgents` | Optional concurrent active-agent cap (omit for default 10; range 1–256, at least 2 with peer review). Counts initial agents and onboarded recruits until retirement, including idle agents; specialist skill agents are counted separately. |
| `initialAgents` | Optional number of agents started with the run (default 1; range 1–`maxAgents`). Additional agents are recruited when independent work justifies them; with peer review enabled, a dedicated reviewer is recruited on demand when a review request is opened. |
| `partitionInitialAgents` | Optional boolean (default `true`). With `initialAgents > 1`, only the first starter begins immediately. Other starters wait for the first agent to publish and claim structured work items, receive one unowned work item each, and run in parallel; if the task stays a one-pass job they are retired without burning a turn. Set `false` to start every initial agent concurrently as before. |
| `skillAgents` | Optional concurrent active-specialist cap for opt-in skill agents (default 2; range 0–256). It never consumes or changes the regular team's `maxAgents`; `0` allows no specialist agents. |
| `maxTurnsPerAgent` | Maximum turns for each agent (default 4; 1–1000). Reaching the limit ends the identity. |
| `timeoutSeconds` / `runTimeoutSeconds` | Time limit for one turn (default 3600 seconds) / the whole run. |
| `wakeStaggerSeconds` | Delay between starts within a round. |
| `claimTtlSeconds` | How long a claim is visible as active. |
| `peerReview` | Whether a peer must approve before merge (`true` by default). |
| `checks` | Shell command run against the proposed merge in the integration checkout. |
| `buildCacheDir` | Optional opt-in trusted directory for cross-run build caches (absolute path or `~/...`). Neil rejects paths inside the target repository or run directory, scopes the cache by the canonical repository path in a private `0700` subdirectory, and exposes it to adapters and checks as `NEIL_BUILD_CACHE_DIR`. Map it to tool-specific cache variables in `checks` or the adapter command, for example `ZIG_LOCAL_CACHE_DIR="$NEIL_BUILD_CACHE_DIR/zig-local" zig build test`. Disabled by default. |
| `agent` | Command and arguments for the agent CLI. Neil substitutes an argument that is exactly `{prompt}`, or sends the prompt on stdin if no such argument exists. |
| `output` | Optional branch and patch settings. Omit for a local `chore/{runId}` branch and no patch. |
| `skills` | Optional list of Go-loop skills: `name` and one of `command` or `builtin`. Supports [opt-in liveness skills](#liveness-and-progress) and the [specialist tester skill](#specialist-test-agents-tester-skill). If both `skills` and `hooks` are absent or empty, the skill loop stays disabled. |
| `hooks` | Optional list of external hooks: `name`, `command`, optional `events`, `timeoutSeconds`, `maxOutputBytes`. Each hook receives event JSON on stdin and returns JSON Lines actions on stdout. |
| `budget` | Optional skill-loop limits (`maxSkillCycles`, `maxHookRuns`, `maxActions`, `maxOutputBytes`, `timeoutSeconds`) and usage limits (`maxTokens`, `maxCostUsd`, `warnAtPercent`). |
| `wake` | Optional wake settings: skill-loop scan controls (`tickerSeconds`, `events`) plus opt-in start ramp and backoff (`maxStaggerSeconds`, `rampAgentThreshold`, `backoffSeconds`). |
| `review` | Optional review scheduler settings: `wakeIdle` (default `true`) wakes idle agents mid-round for unread context and review requests; `autoReviewer` (default `peerReview`) recruits one read-only reviewer per open branch/head when no other agent can review and capacity allows; `autoMerge` (default `true`) merges an approved branch after the configured check and finishes the author when no other work remains. |

All four runtime fields are opt-in and optional; a config without them behaves exactly as before. Review settings are optional too: `wakeIdle` defaults to `true`, `autoReviewer` defaults to the `peerReview` value, and `autoMerge` defaults to `true`; `run.json` records `autoMerge` so the CLI and runner agree on whether approval wakes the author or lets the runner merge it. A dedicated auto-reviewer appears as a normal agent and counts against `maxAgents`, but may only review and report: it cannot claim, recruit, request review, push code, or merge, and it retires after its assigned review. Auto-recruitment is skipped when `maxAgents` is full, leaving the request available to active agents. A hook runs with a timeout and bounded output, and its failures are logged without stopping the run. Hooks never write shared logs directly: they emit actions (board note, message, recruit, retire, stop-turn, log) and the runner validates and applies them. Skill and system identities use separate `skill:`/`system` namespaces and cannot impersonate `agent-N` identities, and a skill action cannot change an agent's identity.

Migrating an old config? Remove `workers`, set `maxAgents` if you want a limit other than 10, and rename `maxTurnsPerSlot` to `maxTurnsPerAgent`. Neil rejects the old keys for new runs.

### Wake ramp and backoff

The top-level `wake` object accepts three optional scheduling fields in addition to the skill-loop scan settings described below. Unlike the skill-loop scan, ramp and backoff apply whenever they are non-zero and do not require `skills` or `hooks`. Their defaults preserve existing behavior: `maxStaggerSeconds` 0, `rampAgentThreshold` 16, and `backoffSeconds` 0.

```json
{
  "agent": ["pi", "--print", "--no-session", "--no-approve", "--", "{prompt}"],
  "wake": { "maxStaggerSeconds": 120, "rampAgentThreshold": 16, "backoffSeconds": 15 }
}
```

- `maxStaggerSeconds` (number 0–86400, default 0) enables a progressive start ramp when the number of active agents exceeds `rampAgentThreshold`. Active agents are non-retired agents, including newly onboarded ones. Each launch adds spacing of `maxStaggerSeconds * min(active - threshold, maxAgents - threshold) / (maxAgents - threshold)`, capped at `maxStaggerSeconds`; if `maxAgents <= rampAgentThreshold` and active agents exceed the threshold, the extra spacing is `maxStaggerSeconds`. The extra spacing is added to `wakeStaggerSeconds` for initial starts, recruits, and idle/review wakes. Teams at or below the threshold get zero ramp delay. The ramp only affects launch spacing; it never changes permissions, claims, review, merge, or check rules.
- `rampAgentThreshold` (integer 1–256, default 16) sets the active-agent count at or below which the ramp never applies. It is validated even when `maxStaggerSeconds` is 0.
- `backoffSeconds` (number 0–86400, default 0) enables bounded retry with exponential backoff. When it is greater than 0, adapter failures—including rate-limit/429 responses and repeated failures—are retried in the same turn, up to 4 total attempts. The wait before the first retry is `backoffSeconds`; each subsequent retry doubles it, capped at 8× `backoffSeconds`. While a turn backs off, a global gate delays other launches until the delay expires. Waits honor the run timeout and context cancellation and abort promptly; a turn timeout or `stop_turn` is not retried. A retry reuses the same agent identity and turn, so it consumes no extra turn and never double-starts an agent. Each backoff emits a `turn.backoff` event.

Existing configs without these keys and legacy run directories behave unchanged.

### Events and the opt-in skill loop

New runs write `shared/events.jsonl` as an atomic, append-only index of what happened. Each line is one JSON object with a contiguous `seq` starting at 1, an UTC `at` timestamp (`2006-01-02T15:04:05.000Z`), an `actor`, a `type`, and a bounded flat `payload`:

```json
{"seq":7,"at":"2026-02-01T10:00:08.000Z","actor":{"kind":"skill","id":"skill:audit"},"type":"action.applied","payload":{"action":"board_note","target":"G4"}}
```

- **Actors and identity safety.** `actor.kind` is `agent`, `system`, or `skill`. Agent actors require a canonical `agent-N` ID; `system` is the fixed `{"kind":"system","id":"system"}` identity; skills live in `skill:<name>` with a lowercase name (`[a-z0-9][a-z0-9._-]{0,31}`) that cannot be `system` or start with `agent-`. System and skill identities can never present themselves as an ordinary agent.
- **Event types.** Types use `<namespace>.<name>`; namespaces are `run`, `turn`, `board`, `message`, `review`, `merge`, `recruit`, `retire`, `action`, `hook`, and `skill`. Sources emit run/turn lifecycle (including `turn.backoff` when a retrying turn waits), `board.note`, `message.sent`/`delivered`/`acked`, `review.requested`/`responded`, `merge.completed`, `recruit.requested`/`decided`, `retire.recorded`, and runner action/hook outcomes (`action.applied`, `action.rejected`, `hook.completed`, `hook.failed`).
- **Bounded payloads.** Payloads are flat JSON objects with scalar values only, at most 2048 encoded bytes, 16 keys, and 512-byte strings. Prompt, stdout/stderr, file contents, paths, diffs, patches, board detail, message bodies, and task text are excluded by key validation and size limits; the event log is an index, not a transcript.
- **Old runs.** A run directory without `shared/events.jsonl` (or with legacy worker IDs) still reads and replays normally; missing event logs parse as empty and the dashboard replays the existing board/message/review/recruit artifacts. A config without the fields below keeps the previous scheduling and turn behavior: the skill loop is not started, no hooks run, and no actions are applied.

The skill loop is strictly opt-in and starts only when `skills` or `hooks` is non-empty. All four runtime blocks are optional and reject unknown fields:

```json
{
  "agent": ["pi", "--print", "--no-session", "--no-approve", "--", "{prompt}"],
  "skills": [
    {
      "name": "audit",
      "events": ["board", "message"],
      "intervalSeconds": 10,
      "command": ["./scripts/audit-hook", "--strict"],
      "timeoutSeconds": 2,
      "maxOutputBytes": 32768
    },
    { "name": "watcher", "events": ["turn"], "builtin": "log" }
  ],
  "hooks": [
    { "name": "global-audit", "events": ["board", "review"], "command": ["./scripts/hook.sh"], "timeoutSeconds": 5, "maxOutputBytes": 65536 }
  ],
  "budget": { "maxSkillCycles": 10000, "maxHookRuns": 200, "maxActions": 1000, "maxOutputBytes": 65536, "timeoutSeconds": 5, "maxTokens": 2000000, "maxCostUsd": 25, "warnAtPercent": 80 },
  "wake": { "tickerSeconds": 0.25, "events": ["board", "message"] }
}
```

- `skills[]`: `name` is required and unique; each entry sets exactly one of `command` (nonempty string array) or `builtin` (`log` or one of the liveness names below). Optional `events` filters by event namespace (`run`, `turn`, `board`, `message`, `review`, `merge`, `recruit`, `retire`; empty means all) or by exact event type such as `turn.finished`; internal `action`/`hook`/`skill` events are never subscribable. `intervalSeconds` adds a periodic tick (default 0 for `command` and `log`), and `timeoutSeconds`/`maxOutputBytes` override the budget defaults for commands.
- `hooks[]`: `name` is required and unique, `command` is required, and `events`, `timeoutSeconds`, `maxOutputBytes` are optional. `events` accepts the same namespaces or exact event types as `skills[]`. Hooks and skills run as `skill:<name>` actors; the runner owns applying their returned actions, so a hook cannot write the shared logs directly.
- `budget`: bounds skill-loop cycles, hook executions, applied actions, hook output bytes, and default hook/skill timeouts. Exhausting a skill-loop budget logs the refusal and continues the run. The same block also accepts run usage limits `maxTokens`, `maxCostUsd`, and `warnAtPercent`; see [Usage and budget](#usage-and-budget).
- `wake`: `tickerSeconds` controls how often the loop scans for new events (default 0.25); `events` restricts which event namespaces or exact event types wake it (empty means all). The same object accepts the opt-in ramp and backoff fields in [Wake ramp and backoff](#wake-ramp-and-backoff).

When a hook or command-based skill fires, it receives one JSON object on stdin. `tick` is true for periodic/interval runs and false for event-driven wake-ups; `events` contains the new matching records:

```json
{"hook":"audit","actor":{"kind":"skill","id":"skill:audit"},"tick":false,"events":[{"seq":5,"at":"2026-02-01T10:00:06.000Z","actor":{"kind":"agent","id":"agent-1"},"type":"board.note","payload":{"label":"G3","noteType":"FACT"}}]}
```

The hook prints zero or more JSON Lines actions on stdout. Each line is one strict JSON object; unknown fields (including `actor`, `slot`, `account`, `from`, `as`), trailing data, lines over 16 KiB are rejected, and action lines beyond 64 are ignored and logged. Invalid output is logged and recorded as `action.rejected`, but never stops the run.

| `action` | Allowed fields | Notes |
| --- | --- | --- |
| `board_note` | `noteType`, `text`, optional `detail` (≤8 KiB), `delegation` (≤100) | `noteType` is `FACT`, `OBSERVED`, `FAIL`, `CLAIM`, `INVENTORY`, `PATCH_SUMMARY`, `TEST_RESULT`, or `SUGGESTION`; `text` follows board validation. |
| `message` | `to`, `text` | `to` is `team` or an `agent-N`; text ≤4000 characters. |
| `recruit` | `task` | Nonempty task ≤4000 bytes; queued through the normal recruitment budget. |
| `retire` | `reason`, optional `agent` | Only an agent principal can retire, and only itself: skill/system principals get `skill/system cannot change agent identity`. |
| `stop_turn` | optional `reason`, optional `agent` | An agent may stop itself; a skill/system must name a valid target agent. The stopped turn is graceful, not a run failure. |
| `log` | optional `level`, `message` | Level is `debug`, `info`, `warn`, or `error` (default `info`); written to runner progress output, not to event payloads. |

Example action output from a hook that wants to add a board note and report a diagnostic:

```jsonl
{"action":"board_note","noteType":"OBSERVED","text":"hook checked the board"}
{"action":"log","level":"info","message":"audit hook completed"}
```

**Canonical action names.** The accepted action names are `board_note`, `message`, `recruit`, `retire`, `stop_turn`, and `log` (table above). Early planning examples such as `board.write` and `message.send` are not canonical and are rejected; existing configs and hooks keep using the canonical names.

**Hook environment and security boundary.** External hooks and `command` skills run only when explicitly listed in the config; there is no implicit discovery. They execute local executables/scripts with your user permissions, so the config file is trusted code—treat it like any other build or CI configuration. No Python runtime is required or assumed. Whenever an external command is configured, Neil prints a warning to run progress output: `Warning: external hooks/skills execute local commands from your config with your user permissions; only enable them from trusted config`. A run without hooks or command skills prints no such warning and executes no external hooks.

A hook runs with the repository root as its working directory. Its environment contains `NEIL_REPO` (that repository root), `NEIL_SKILL` (the configured hook/skill name), the compatibility alias `NEIL_HOOK`, and `PWD`; every inherited `NEIL_*` variable—including `NEIL_RUN`, `NEIL_AGENT`, `NEIL_SLOT`, `NEIL_ACCOUNT`, and `NEIL_USAGE_FILE`—is deliberately stripped. A hook therefore cannot invoke the `neil` CLI as an agent or write shared logs/usage directly; it returns actions on stdout and the runner applies them under the hook's `skill:<name>` identity. `skill`/`system` principals cannot send messages as an agent, retire an agent, or change agent identity.

Hooks are dispatched while the skill loop runs during agent rounds and receive one final event-driven drain after the loop goroutine stops and before finalization, so events emitted at the end of the last round (such as `retire.recorded` or `merge.completed`) are not missed. `run.finished` is appended during finalization after that drain, so it is visible in the event log and dashboard but is not dispatched to external hooks; subscribe to the `run` namespace or `run.started` for run-level setup.

### Liveness and progress

Liveness skills are off by default. To enable one, add a named entry to `skills`; to disable it for a run, omit that entry. Each liveness builtin may appear once per run. For example:

```json
{
  "agent": ["pi", "--print", "--no-session", "--no-approve", "--", "{prompt}"],
  "skills": [
    { "name": "deadline", "builtin": "deadline" },
    { "name": "quiet", "builtin": "silence_watchdog", "thresholdSeconds": 90, "cooldownSeconds": 120, "maxActions": 2 },
    { "name": "progress", "builtin": "progress_digest", "intervalSeconds": 120 }
  ]
}
```

| Builtin | What it reports | Default interval | Default threshold | Default action cap |
| --- | --- | --- | --- | --- |
| `deadline` | One board reminder before the run timeout. | 1 s | 60 s remaining | 1 per run |
| `publish_nudge` | A completed turn without a board note from its agent. | On turn completion | — | 3 per agent |
| `idle_watchdog` | An idle agent that still has an unresolved claim or an eligible review. | 5 s | 120 s idle | 3 per agent |
| `silence_watchdog` | A running turn with no recent output or agent activity. | 5 s | 120 s silent | 3 per agent |
| `progress_digest` | A summary of claims, merges, active agents, and risks. It does not wake agents or alter scheduling. | 60 s | — | 20 per run |

Liveness skills have fixed triggers: they ignore `wake.events` and do not accept per-skill `events` filters. `intervalSeconds` and `thresholdSeconds` accept fractional seconds down to 0.001 for periodic skills; set `thresholdSeconds` only for `deadline` and the watchdogs. `publish_nudge` runs on turn completion and does not take a positive interval. `cooldownSeconds` defaults to 60 seconds and, like the other liveness durations, can be at most 86400 seconds. `maxActions` (1–1000000) is a per-skill cap in addition to the global action budget; agent-specific skills track it independently for each agent. Cooldowns also apply independently to each agent and skill.

Reminders and digests are recorded on the board and visible in the dashboard. The idle reminder uses normal review/wake scheduling for the addressed agent; it does not bypass eligibility, turn limits, or agent permissions.

### Specialist test agents (tester skill)

Independent testing is opt-in through the built-in `tester` skill. A run with no `tester` entry (or no `skills`/`hooks`) starts no specialist agents and behaves exactly as before. Add the skill only when you want separate test agents, optionally with a judge:

```json
{
  "agent": ["pi", "--print", "--no-session", "--no-approve", "--", "{prompt}"],
  "maxAgents": 4,
  "skillAgents": 2,
  "skills": [
    { "name": "tester", "builtin": "tester", "maxTurns": 2, "judge": true, "judgeTurns": 1, "turnTimeoutSeconds": 600 }
  ]
}
```

`skillAgents` is a separate cap on concurrently running specialist orchestrations (default 2; range 0–256); each orchestration runs one test agent and, when enabled, one judge in sequence. Specialist agents never count against or consume the regular team's `maxAgents`, and ordinary agents keep the same claims, recruitment, review, merge, and check rules. Setting `skillAgents` to 0 allows the config to parse but starts no specialist agents: the tester logs a skip and emits `skill.skipped`, so the skill degrades to a bounded no-op.

A `skills[]` entry for the tester sets `name` (required, unique, lowercase skill name that cannot imitate `agent-N` or `system`) and `builtin: "tester"` (at most one tester per run). Its optional fields are:

| Field | Bounds and default |
| --- | --- |
| `maxTurns` | Turns per specialist test agent (default 1; 1–100). Each specialist agent has its own turn budget independent of `maxTurnsPerAgent`. |
| `judge` | Whether to start a separate judge agent (boolean, default `false`). |
| `judgeTurns` | Turns for the judge (default `maxTurns`; 1–100). Requires `judge: true`; it is rejected otherwise. |
| `turnTimeoutSeconds` | Timeout for one specialist turn (0.01–86400 seconds). If omitted, it inherits the skill's `timeoutSeconds` when set, otherwise the run's `timeoutSeconds`. |
| `intervalSeconds` / `events` | When the tester scans/starts a testing round, using the normal skill triggers. If both are omitted the tester runs once on `run.started` instead of silently never firing. |
| `timeoutSeconds` / `maxOutputBytes` | Existing skill bounds (0.01–3600 seconds; 256 bytes–16 MiB). |

Unknown fields, duplicate tester entries, out-of-range values, and tester-only options on another builtin are rejected during config parsing with a clear error. Each specialist agent gets its own identity (`skillName` in `identities.jsonl`), own checkout at `skill-agents/<agent-N>/checkout` cloned from team `main`, own test directory at `skill-agents/<agent-N>/tests`, own turn budget, and its own turn timeout. Push is disabled for that checkout (`remote.origin.pushurl` points at a nonexistent local path). A specialist cannot modify team checkouts or merged `main`, and the CLI blocks `neil claim`, `neil recruit`, `neil review request`, `neil review approve`, `neil review changes`, and `neil merge` for specialist identities (`specialist agent agent-N may only test and report`). Specialist agents may read the repository, run tests, send board notes and messages, use `neil test report`, and retire; they are retired automatically when their bounded turns end. Failures inside the tester skill, including a broken or over-budget specialist turn or an exhausted `skillAgents` cap, are logged and bounded and never stop the regular team run. The tester emits `skill.started`, `skill.finished`, `skill.failed`, and `skill.skipped` events; when a tester runs, `run.json` records `skillAgents`, `skillAgentsUsed`, `skillTurns`, and `skillTurnsByAgent`.

The specialist prompt asks each test agent and judge to keep larger artifacts in its own test directory, publish a structured result with `neil test report` (passing an artifact path relative to the run directory, for example `skill-agents/<agent-N>/tests/result.txt`), and use board notes and messages for additional concise status. Structured test results use the canonical `neil test report` path; an active agent (normally a specialist) runs:

```sh
neil test report --suite unit --status passed --summary "all packages pass" --artifact logs/unit.txt --skill tester --role tester
neil test list
```

`--status` is `passed`, `failed`, `error`, or `skipped`; `--suite` is a nonempty single line up to 120 characters, `--summary` at most 500 characters, and `--artifact` a safe relative path up to 200 bytes. When `--skill` is omitted, an active specialist's identity `skillName` is recorded automatically; an explicit `--skill` overrides it. `--role` stays explicit (the specialist prompt passes `--role tester` or `--role judge`). Results are stored as an index in `shared/test-results.jsonl`; artifact contents stay in the specialist's own test directory and are not copied into shared logs, board messages, or the dashboard. Each report publishes a `TEST_RESULT` board note (`test suite=<name> status=<status> | evidence=<summary|artifact|id>`), broadcasts a team message with the result ID, suite, status, agent, summary, and artifact path, and records a `skill.test_result` event. Missing result files in older runs read as empty.

In the read-only dashboard, a specialist identity is projected with `skillName`, its lane is marked `Skill · <name>`, and it and its turns are excluded from the team's active/total counters; specialist usage remains visible separately in the usage breakdown. Structured test results remain available in `shared/test-results.jsonl` and through `neil test list`; older snapshots without `testResults` remain valid and the dashboard never serves artifact contents.

### MCP stdio adapter

`neil mcp` is an opt-in stdio MCP server that exposes a thin tool adapter to the same agent CLI. Start it inside an active Neil turn (with `NEIL_RUN` and `NEIL_AGENT` set); it is never launched automatically and does not change the CLI or run flow when unused. Each newline-delimited JSON-RPC 2.0 request is answered with one newline-delimited response; `initialize`, `tools/list`, `tools/call`, and `ping` are supported.

Tools map to the canonical CLI, so identity, active/retired checks, recipient validation, locking, claim/board rules and audit logs are identical:

| Tool | Maps to |
| --- | --- |
| `board_read`, `board_write`, `board_grep`, `board_unfold` | `neil board read/write/grep/unfold` |
| `msg_send`, `msg_inbox`, `msg_ack` | `neil msg send/inbox/ack` |
| `claim` | `neil claim` |
| `recruit`, `recruit_status` | `neil recruit <task>`, `neil recruit --status` |
| `retire` | `neil retire` |

The MCP surface exposes no shell, repository, patch or arbitrary file-reading tool. `board_write` accepts inline text only (no `--detail <file>` path), arguments are type-checked against the advertised JSON schemas, unknown tools/methods return JSON-RPC errors, and CLI validation failures are returned as MCP tool results with `isError: true`. Closing the process disables MCP without affecting normal CLI behavior.

### Usage and budget

Neil records reported tokens and cost in `shared/usage.jsonl`. Each record identifies its agent, turn, and model; a turn can produce more than one record for the same model:

```json
{"at":"2026-02-01T10:00:08.000Z","agent":"agent-1","slot":"agent-1","account":"agent-1","turn":2,"model":"openai/gpt-5","inputTokens":1200,"outputTokens":350,"cacheReadTokens":800,"cacheWriteTokens":0,"totalTokens":2350,"costUsd":0.031,"source":"pi-json"}
```

Numeric fields are omitted when the adapter did not report them. A missing field means `unknown`, never zero; a reported zero stays a known zero. `source` is `pi-json`, `usage-file`, or `unknown`. Old runs without `shared/usage.jsonl` keep working and show usage as `unknown`.

**Pi JSON mode.** When the `agent` command is `pi`, Neil adds `--mode json` unless the config already sets `--mode` (an explicit `--mode text` or other mode is preserved). Neil records the authoritative assistant `message.usage` from each complete `message_end` event in the turn's JSONL stdout. Each record is timestamped when Neil observes the event. The dashboard and budget checks can see it before the turn ends, and it is not counted again at turn exit. Streaming `message_update` records are ignored so repeated cumulative usage is not double-counted, and compaction summary usage is included. For example:

```json
{
  "agent": ["pi", "--mode", "json", "--no-session", "--no-approve", "--no-extensions", "--no-skills", "--", "{prompt}"],
  "budget": { "maxTokens": 2000000, "maxCostUsd": 25, "warnAtPercent": 80 }
}
```

If `pi` runs with a non-JSON mode, it cannot report usage unless it uses the usage-file protocol below; that turn is recorded as `unknown`.

**Other adapters (`NEIL_USAGE_FILE`).** Neil sets `NEIL_USAGE_FILE` in the adapter environment to a per-turn file path. An optional adapter can write reported usage there before exiting. The file may contain one JSON object, a JSON array, or JSON Lines. Records can use the `shared/usage.jsonl` field names, or Pi-style fields:

```jsonl
{"model":"openai/gpt-5","inputTokens":1200,"outputTokens":350,"cacheReadTokens":800,"cacheWriteTokens":0,"totalTokens":2350,"costUsd":0.031}
{"model":"anthropic/claude-sonnet","usage":{"input":1000,"output":200,"cacheRead":0,"cacheWrite":50,"totalTokens":1250,"cost":{"total":0.02}}}
```

Missing fields stay `unknown`, and records default to `source: "usage-file"`. If neither Pi JSON mode nor a readable usage file reports usage, the turn gets an explicit `source: "unknown"` record with no numeric fields instead of zero usage.

**Limits and warnings.** `budget` accepts `maxTokens`, `maxCostUsd`, and `warnAtPercent` (default 80):

```json
"budget": {
  "maxTokens": 2000000,
  "maxCostUsd": 25,
  "warnAtPercent": 80
}
```

Known usage is summed against both limits. When the configured threshold is reached, Neil posts an `OBSERVED` budget warning to the board with the current token/cost totals and notes unknown usage when present. Warnings have a 60-second cooldown so several turns finishing near the limit do not spam the board. When either limit is reached, Neil stops starting new turns, lets turns already in progress finish, and records the budget stop as an explicit run policy in `run.json`, not as an agent failure. A pure budget stop keeps `status: "completed"` and no `error`; `run.json` records `stopReason` with the exhausted limit plus `usage` and `budget` summaries. Normal patch and result-branch publication rules still apply. `runTimeoutSeconds` remains a separate wall-clock safeguard. Unknown usage is shown as `unknown` and is never counted as zero spend.

## Inspect the result

By default, a successful run creates a local `chore/{runId}` branch, where `runId` is the run directory's basename (for example, `chore/neil-12345`). The neutral `chore` prefix does not infer a feature type. The branch points to the exact team `main` tip, including its commit history; with no commits landed, it points to the base. Neil imports the Git objects it needs and creates a new local ref. It doesn't check out that branch, change your current branch or `HEAD`, stage anything, or modify your worktree or index. Then, if the target has an `origin` remote and `gh` is authenticated, Neil pushes the result branch and opens a draft pull request by default. Set `"output": {"pullRequest": false}` to keep everything local-only. An explicitly requested patch path is a separate file write.

Review the result without switching branches. Use the `base` value from `run.json` and the short branch name printed by Neil:

```sh
BASE=commit-from-run-json
BRANCH=chore/neil-12345
git -C /path/to/target-repo log --oneline "$BASE..$BRANCH"
git -C /path/to/target-repo diff "$BASE" "$BRANCH"
```

### Customize outputs

Set `output` in the run config, for example:

```json
{
  "output": {
    "branch": "feat/agent-dashboard-{runId}",
    "patch": false,
    "pullRequest": false
  }
}
```

- **`branch`**: Omit for `chore/{runId}`, set a string such as `feat/agent-dashboard` to override, or set `false` to disable publication. Names must have the form `<type>/<description>`, with a nonempty lowercase type such as `feat`, `fix`, `docs`, `chore`, or a custom lowercase type. `{runId}` is the only supported placeholder. Neil validates the name before running. Neil never overwrites an existing branch or publishes to a branch already checked out in any worktree, even if it is unborn.
- **`patch`**: Omit or set `false` for no patch, set a path such as `"./artifacts/neil.patch"` for an explicit export, or set `true` for the legacy `implementation.patch` in Neil's run directory. Relative paths resolve from the target repository root; absolute paths also work. The destination's parent directory must exist. Neil refuses to overwrite an existing destination.
- **`pullRequest`**: Default `"draft"` creates a draft GitHub PR by pushing the result branch to `origin` and running `gh pr create --draft`. Set `"ready"` for a normal PR or `false` to disable pushing and PR creation. If the repository has no `origin` remote, the PR step is skipped. Pull requests require the `gh` CLI to be installed and authenticated.

For patch-only output use `"branch": false` with a patch destination. Setting both options to `false` leaves only diagnostic run artifacts. If you request both, Neil exports the patch first and only tries to publish the branch if patch export succeeds. An output collision or publication failure produces a nonzero exit; the team repository remains available.

### Run files and recovery

Open the printed run directory for `run.json` and the logs. `run.json` includes `resultBranch` only if a branch was created, `patchPath` only if a patch was exported, `pullRequestUrl` when a PR was created, and a `phases` summary of queue, adapter, model, tool, check, review-wait and merge time. Neil also prints `Branch:`, `Patch:`, and `Pull request:` for those artifacts, a `Phases:` timing line, plus copy-pasteable `Review:` git commands and a `neil dashboard <run-directory>` command. New runs record `agentLimitMode: "concurrent"`; `agentsUsed` is the historical total and can exceed `maxAgents`.

```text
<run directory>/
  run.json                   Base, final main, status, agent counts, turns, usage/budget summaries, phase timings and stopReason
  shared/check-results.jsonl Passing configured-check results keyed by exact tree and command
  implementation.patch       Only if output.patch was explicitly set to true
  shared/
    board.jsonl              Claims, findings, and merge summaries
    events.jsonl             Append-only bounded run/board/message/review/merge/recruit/retire events
    identities.jsonl         Agent onboarding and retirement history
    messages.jsonl           Direct and team messages
    message-deliveries.jsonl Messages included in each agent's turn prompt
    message-acks.jsonl       Explicit acknowledgements from message recipients
    reviews.jsonl            Requests, decisions, and merge events
    recruit-requests.jsonl   Tasks queued for recruitment
    recruit-decisions.jsonl  Recruitment outcomes and any rejection reasons
    usage.jsonl              Reported tokens and cost by agent, turn, and model
    team.git/                Local team repository
  turns/agent-1/t1/          Prompt, stdout, stderr, and turn metadata
```

If the run failed, inspect the landed work in `shared/team.git` (for example, `git -C "$RUN/shared/team.git" log --oneline main`, with `RUN` set to the printed run directory). The target has no result branch from that run, but you can recover commits from the local team repository or use an explicitly exported patch if available.

To check an exported patch against a clean copy of the exact starting commit, use the `base` and `patchPath` values from `run.json`:

```sh
BASE=commit-from-run-json
PATCH=/absolute/path/to/exported.patch

git clone /path/to/target-repo neil-review
cd neil-review
git switch --detach "$BASE"
git apply --stat "$PATCH"
git apply --check "$PATCH"
```

If you want to try the changes, run `git apply "$PATCH"` in that review checkout and run your project's tests. Use trusted adapters: agent commands run with your user permissions.

## Activity dashboard

![Neil's activity dashboard showing a demo run with a replay timeline, stable agent lanes, message delivery status, and coordination panels](docs/dashboard.png)

While Neil is working, copy the printed run directory into a second terminal:

```sh
./neil dashboard /path/to/neil-run-directory
# Code and Git details are on by default; disable with --no-show-code:
./neil dashboard /path/to/neil-run-directory
./neil dashboard --no-show-code /path/to/neil-run-directory
```

Open the printed URL in a browser on the same machine. The server is read-only, binds only to loopback, and needs no internet connection, frontend build, or extra runtime dependencies. The page opens a same-origin Server-Sent Events stream at `/api/events`; the server sends an initial snapshot and pushes changed snapshots as run files, Git refs or agent worktrees change (active runs also receive lightweight observed-time updates, with keepalive comments when idle). If the stream is unavailable or disconnects, the page falls back to polling `/api/run` every 750 ms and resumes the stream automatically. Stop it with Ctrl+C; Neil can keep running independently.

The view follows recorded turns, board entries and claims, messages, reviews, merges, and recruitment requests and decisions. Coordination & repository groups the panels as **Context** (board notes and claims), **Messages** (tabs for the message list and the zig-zag diagram), **Delivery** (tabs for Code & Git, Reviews and Merges; Code & Git is the default view) and **Team** (Recruitment), plus conditional Skill & hooks and Watchdog & hook actions panels. The **Turn timeline** panel has **Turns** and **Usage & cost** tabs sharing the same replay position and focus filter, and shows the recorded phase timing summary when present. Specialist test agents from the opt-in tester skill appear as separate lanes marked `Skill · <name>` and are excluded from the team's active and total counters. Bounded skill and hook lifecycle events and skill/watchdog actions from `shared/events.jsonl` appear as **Skill & hooks** and **Watchdog & hook actions** activity groups using whitelisted metadata only; older runs without that log are unchanged. It also shows an **Usage & cost** panel with known tokens and cost per agent and cumulatively over time, plus the number of unknown usage records/turns; missing usage is never rendered as zero, and legacy runs without `shared/usage.jsonl` show usage as unknown. Messages show sender → recipient with a protocol pill (`a2a` for a direct message, `broadcast` for the team) and a receipt pill. `Pending` means the message was not yet delivered at the selected time. `Delivered` means it was handed off in the recipient's next recorded turn. `Acked` means the recipient explicitly acknowledged it with `neil msg ack <id>`; `Ack X/Y` counts explicit acknowledgements for a team broadcast. Delivery and acknowledgement times are read from durable logs, with a conservative cursor fallback for older runs. Scrub or play the timeline to see activity at a selected time, filter by agent, or select **Jump to latest** to resume following new data. Select a timeline marker to show its event in a temporary toast; it auto-dismisses after a few seconds, closes on click elsewhere or Escape, and never stays pinned. An idle agent counts as active until its retirement marker, even in a completed replay. Older runs retain their original identities and filters; stable-agent runs without `agentLimitMode` still show a lifetime agent budget, and a legacy run without a finish marker may have an unknown state.

**Code and Git view.** `neil dashboard [--show-code|--no-show-code] <run-directory>` shows committed code and Git details by default inside the **Delivery** panel in Coordination & repository, as the first and default **Code & Git** tab beside **Reviews** and **Merges** (either flag may appear before or after the run directory; the default is on). With `--no-show-code`, no `code` projection is present in the snapshot or API, no repository objects are read, and the tab shows only a short disabled hint. With code enabled, the tab updates live while the run is running: it shows committed branches with merge status, branch commits and contributors, changed files, and bounded unified diffs for active unmerged branches before merge; after merges it also shows team-branch commits with files and the aggregate files and unified diff from the run's recorded `base` to the committed team branch of `shared/team.git`. The dashboard labels this branch **Team branch** rather than `main`, so it is not mistaken for the target repository's `main` branch. A **Live file changes** log shows uncommitted working-tree file changes from validated `agents/agent-N/checkout` directories as one newest-first stream (file path, status, `+/-`, updated time and bounded diff), without per-agent grouping; changes are pushed over `/api/events` as files are written. Replay cuts commits, branches, branch diffs/files, live working-tree entries and the aggregate diff by the selected time; future changes are not shown. `neil dashboard` never checks out a branch or serves an arbitrary file: committed content comes only from the verified bare team repository, and live files are read only from regular files inside validated agent checkouts with symlinks rejected and output bounded; prompts, stdout/stderr, repository metadata outside those checkouts and arbitrary paths are never read. Branch names and committed text are rendered with DOM text nodes only and code text uses a compact monospace font. Output is bounded and sets `truncated: true` when capped (diff bytes, commits, branches, files). Missing/unsafe team repositories or legacy runs without one show a safe unavailable message instead of failing the dashboard. The existing loopback binding, exact Host check, CSP and symlink protections apply unchanged.

The dashboard shows records, not agent thoughts or process liveness: an abruptly stopped run can leave a turn marked open. It shows the result branch at the completed point in the timeline, if one was published. It doesn't serve patch paths, prompts, adapter output, or repository files; the code view (on by default, disabled with `--no-show-code`) is the only exception and exposes bounded committed branch and team-branch objects and live uncommitted files/diffs from validated agent checkouts. Board entries, messages, and recruitment tasks may still contain sensitive local text, so don't forward the server or share its content indiscriminately.

## Install into Pi and other harnesses

Install `neil` on `PATH` first. Then run:

```sh
neil install
```

In a terminal this opens an interactive chooser for **Pi**, **Claude Code**, **OpenCode**, and **Codex / shared Agent Skills**. Each row shows whether the harness was detected and whether its destination is writable. Move with ↑/↓ (or j/k), toggle with Space, use `a` for all, `n` for none, Enter to install the selected rows, or `q`/Esc to cancel. Detected writable harnesses are selected by default; without a terminal, the same detected targets are installed directly.

Targets differ by harness capability:

- **Pi** gets a native extension at `$PI_CODING_AGENT_DIR/extensions/neil.ts` (default `~/.pi/agent/extensions/neil.ts`), enabling background runs, `/neil`, dashboard URLs, status, and completion notifications, plus a skill at `~/.pi/agent/skills/neil/SKILL.md` so the model can also choose Neil without the slash command.
- **Claude Code**, **OpenCode**, and **Codex / shared Agent Skills** get the portable `SKILL.md` only. It teaches the model when and how to run `neil` from its shell; these harnesses do not get Pi's background notification extension.

Non-interactive usage accepts one or more targets:

```sh
neil install pi claude opencode codex
neil install all
neil install skill --skills-dir /path/to/skills
```

`skill` installs only the portable `SKILL.md` (default `~/.agents/skills/neil/SKILL.md`) into a custom skills root. Other targets write to their harness convention (`~/.claude/skills`, `~/.config/opencode/skills`, or `~/.agents/skills/neil/SKILL.md`). Use `--pi-dir` or `--skills-dir` to override paths and `--force` to replace an existing unmanaged file. Managed files carry a marker and update safely on later installs. Run `/reload` in an open Pi session after installing or updating. The integration sources are [integrations/pi/neil.ts](integrations/pi/neil.ts) and [skills/neil/SKILL.md](skills/neil/SKILL.md).

## Run Neil from Pi

After installing the Pi extension, use it in any Pi session. The extension uses `NEIL_BIN` if set, otherwise `./neil` if present in the current directory or `neil` on `PATH`.

When the configured `agent` command is `pi` (or a path to `pi`) and does not already specify `--model` or `--thinking`, Neil inherits the current Pi session's provider/model and reasoning level as worker defaults. This applies both through `/neil run` and when running `neil run` from Pi's shell, which exposes `PI_PROVIDER`, `PI_MODEL`, and `PI_REASONING_LEVEL`. Explicit `--model` or `--thinking` flags in the Neil config take precedence.

```text
/neil Fix the failing greeting test without changing existing output
/neil --config ./neil.json Add the missing regression test
/neil --repo /path/to/target-repo Update the quickstart
/neil run /path/to/target-repo task.md neil.pi.example.json
/neil status
```

With a prompt, `/neil` runs in the current repository. It writes the prompt to a private `task.md` in the run log directory and uses `NEIL_CONFIG`, `neil.json`, `.neil.json`, `neil.pi.json`, or `neil.pi.example.json` when present; otherwise it generates a temporary config using `pi` and peer review. `--config` and `--repo` override the config or repository. The explicit `/neil run <repo> <task.md> <config.json>` form remains available; quote paths with spaces.

Neil runs in the background while you keep using Pi. The extension shows a local dashboard URL and notifies you on success or failure with the log path and any published branch or exported patch recorded by Neil. It does not send log or agent text to the model, start another model turn, switch branches, or apply a patch. It monitors one run at a time per Pi session. Reloading or leaving the session closes its dashboard and stops notifications, but the Neil run and its log remain. To reopen the dashboard later, use `neil dashboard <run-directory>` with the path printed in the log.

## Check Neil itself

```sh
go build ./...
go vet ./...
go test ./...
go test -race ./...
node --test internal/dashboard/replay_test.cjs
```

With Pi on `PATH`, you can also run the extension's offline RPC smoke test: `node --test .pi/tests/neil_rpc_test.cjs`.

Every push to `main` runs the test/build CI. After green tests, the release job automatically publishes a new GitHub release and tags it using Conventional Commits (`feat:` bumps minor, `BREAKING CHANGE:` or `!:` bumps major, otherwise patch). Manually pushed `v*` tags still use the tag-triggered release workflow.
