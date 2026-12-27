# Neil: advanced reference

Detailed configuration and integration reference. Core usage lives in the [README](../README.md).

## Team startup, peer coordination, and wakeups

### Partitioned initial startup

`partitionInitialAgents` defaults to `true`. With `initialAgents > 1`, only the first starter begins immediately. It publishes and claims structured work items; the runner then pre-claims one unowned, unblocked item per waiting starter and starts it with an explicit `Assigned work unit` prompt. If the first agent finishes a one-pass task without creating work items, waiting starters are retired without running a turn. Set `partitionInitialAgents: false` to start all configured agents concurrently.

Each owner is expected to finish and merge its own work item directly. Agents are told not to wait for another agent's integration plan or permission, and not to sleep-poll their inbox.

### Peer roster and direct coordination

When other active agents exist, author prompts include a compact `Team roster (active peers)` section listing each peer's active work items, status, file scopes, open claims and dedicated-reviewer role. Agents are instructed to use direct `neil msg send <agent-N> "..."` messages for dependencies, overlaps, handoffs and blockers, to prefer direct peer messages over team broadcasts, and to reply/ack direct messages. Independent workers are asked to make a concrete first peer check-in to another worker rather than routing routine coordination through the coordinator. Single-agent runs omit the roster.

`neil recruit` requests that name a claimed or done work item are rejected with a `work item` conflict reason, so waiting or finished work cannot spawn duplicate workers. Claims and recruits still use normalized near-duplicate checks.

### Prompt context

On the first author turn, the runner preloads bounded contents of safe relative file paths named in the task from team `main` (max 8 files, 8 KiB per file, 16 KiB total; missing, binary and oversized files are skipped). Reviewers receive a bounded diff from team `main` to the exact review head. Preloaded content is advisory context; agents still verify the exact head and run the configured check before approving or merging.

### Idle wake policy

An eligible idle agent wakes for targeted messages, review decisions, relevant work notes, an open review request, or a recruit that can start immediately while peers run. Informational `ONBOARD` and `RETIRE` board notes use `NoBoardWake` and do not wake idle peers on their own. Set `review.wakeIdle: false` to wait for the round to drain instead of waking idle agents mid-round. Dedicated reviewers are recruited read-only when no other active ordinary agent can review; after a changes-requested reviewer retires, a fresh dedicated reviewer may be recruited for a new head on the same branch.

## Checks, build cache, and automatic merge

### Authoritative check and exact-tree cache

`neil check` runs the configured `checks` command once on a clean committed tree and records a passing result in `shared/check-results.jsonl` keyed by the exact tree object id and exact command. It reports an error if the working tree is dirty, so commit changes first. Failed checks are never cached. `neil merge`, `neil finish`, reviewer checks and auto-merge reuse a passing result only for the exact same tree and command; a changed tree runs the check again. The check command is always the authoritative merge gate.

### Cross-run build cache

`buildCacheDir` is opt-in and disabled by default. It accepts an absolute path or `~/...`. Neil canonicalizes existing symlinks, rejects paths inside the target repository or run directory, rejects non-directory roots and rejects group/world-writable roots. The cache is scoped by canonical repository identity (canonical `origin` URL when present, otherwise canonical repository path) in a private `0700` subdirectory, so unrelated repositories never share a cache and clones of the same repository do.

Adapters, `neil check`, merge checks and auto-merge checks receive `NEIL_BUILD_CACHE_DIR` pointing at that scoped directory. Map it to tool-specific cache variables in `checks` or the adapter command, for example:

```json
{
  "checks": "ZIG_LOCAL_CACHE_DIR=\"$NEIL_BUILD_CACHE_DIR/zig-local\" zig build test",
  "buildCacheDir": "~/.cache/neil-build"
}
```

### Automatic merge after review

`review.autoMerge` defaults to `true`. When an idle author's review request has a valid exact-head approval, the runner merges it through the same approval and configured-check gate, writes `PATCH_SUMMARY` from the real merged files and check evidence, completes the author's claimed work items, and retires the author when no other open claim, unmerged request or claimed item remains. The author is woken only when the merge fails or other work remains. On a failed auto-merge, the author receives a direct failure reason. If auto-merge is disabled or a branch is approved without runner auto-merge, `neil finish <branch> --idea "..."` performs the same gate and finish steps manually; `neil merge <branch>` remains available for explicit merges.

## Sandboxed agent containers

`sandbox` is opt-in and disabled by default (`"mode": "off"`). With `"mode": "docker"`, agent adapter turns and configured checks run in a container instead of directly on the host. Without Docker configured, Neil behaves exactly as before and has no Docker dependency.

```json
{
  "sandbox": {
    "mode": "docker",
    "image": "ghcr.io/me/neil-dev@sha256:...",
    "network": "none",
    "cpus": 2,
    "memoryMb": 4096,
    "pidsLimit": 512,
    "env": ["ANTHROPIC_API_KEY"],
    "readOnlyMounts": [
      { "host": "~/.pi/agent", "container": "/tmp/.pi/agent" }
    ]
  }
}
```

- **Platform.** On Linux, `none` and `allowlist` are verified; `bridge` has process/filesystem isolation but no egress restriction. On macOS, Apple Silicon with `none` or `allowlist` is supported for the Docker Desktop server builds in the verified list (currently **Docker Desktop 4.93.0 (240920)**). Intel Macs, `bridge` on macOS and unlisted Desktop builds are rejected with no fallback to local execution. Set `"allowUnverifiedDesktop": true` to admit another Desktop build explicitly: every runtime probe (image, architecture, `neil` version and the bidirectional lock probe) still runs and must pass, but `run.json` records `boundaryVerified: false` and `networkVerified: false` (and omits `dockerDesktopVerified`, which is only set when true) for that build. Verified builds record both flags true plus `dockerDesktop`, `dockerDesktopVerified` and `lockProtocol`; host-side CLI checks require the daemon build to match the recorded build. See [phase 5 results](plans/sandbox.md#fas-5-macos-med-docker-desktop).
- **Image.** Neil never pulls images. The image must already exist locally as `linux/<host-arch>` and provide `/bin/sh`, `git`, and a `neil` binary matching the runner's version (`neil --version` is compared before any agent starts). Build it from a release binary, for example:

  ```dockerfile
  FROM alpine:3.20
  RUN apk add --no-cache git ca-certificates
  COPY neil /usr/local/bin/neil
  COPY pi /usr/local/bin/pi
  ```
- **Mounts and paths.** The run directory is bind-mounted read-write at the same absolute path inside the container, so checkouts, `shared/team.git`, logs, usage files and `neil` agent commands work unchanged. `readOnlyMounts` adds explicit read-only host paths for agent CLI config or credentials; the Docker socket and parents of the run directory or target repository are rejected. Agent containers never see the target repository or your home directory unless listed. For Docker Desktop diagnostics, the run directory and any cache or explicit mount source must be accessible under **Settings → Resources → File sharing**. The tested Desktop installation did not require a sharing change for the default `/var/folders/.../T`, `/tmp`, or `/private/tmp`. Setting `TMPDIR=/private/tmp` selects that run root if the default is not shareable. Host-dispatched checks map a canonical macOS working path (such as `/private/var/...`) to the spelling recorded for the container's bind mount (such as `/var/...`).
- **Desktop locks.** Docker Desktop does not relay `flock` or POSIX record locks between the Mac and the Linux VM on the tested share. Neil instead uses atomic directory creation under `shared/locks` (`directory-v1`) to serialize writes for Desktop runs. A killed holder can leave its lock behind. Never delete or steal a lock or its protocol marker from a live run; if a lock was abandoned, stop the run and start a new one. Linux and non-sandbox runs still use `flock` and retain automatic release on process exit.
- **Environment.** The container receives only `HOME=/tmp`, `LANG`, `LC_ALL`, `TERM`, `TZ`, `NEIL_*` and the variables explicitly listed in `sandbox.env`. Host PATH and the rest of the host environment are not inherited. An unset `sandbox.env` variable fails the run before any agent starts. `HOME` is a writable tmpfs, so mount agent config under `/tmp` (for example `/tmp/.pi/agent`).
- **Hardening.** Containers run with `--read-only`, a tmpfs `/tmp`, `--cap-drop ALL`, `--security-opt no-new-privileges`, the host uid/gid, and the configured CPU, memory and PID limits. Timeouts and cancellations remove the container explicitly; stale containers from crashed runs are cleaned up on the next sandboxed run. Docker never falls back to local execution: a missing daemon, image, architecture or `neil` version fails the run.
- **Checks.** Both runner-side checks (auto-merge, `neil finish`, `neil merge`) and the agent's `neil check` run in the same image. Inside the container (`NEIL_SANDBOX_INNER=1`) the CLI runs checks natively. `buildCacheDir` is mounted read-write at the same path and `NEIL_BUILD_CACHE_DIR` keeps working.
- **Network.** `network` is required: `"none"` blocks all egress, `"bridge"` allows unrestricted Docker bridge traffic, and `"allowlist"` routes agents and checks through a per-run proxy sidecar on an internal Docker network. The proxy allows only the host names in `sandbox.allowHosts` (a name also covers its subdomains), checks TLS SNI on port 443, and appends blocked attempts to `shared/sandbox-network.jsonl` (capped at 1 MiB); `run.json` reports the blocked count. Include your model API host in `allowHosts` or model calls will be blocked. The proxy returns HTTP redirects to the client so the redirect target is checked separately. Only `none` and `allowlist` restrict egress; `bridge` does not.
- **Limits of the boundary.** Linux containers share the Docker daemon's kernel (the Linux VM kernel on Docker Desktop); this is filesystem, environment and network isolation, not protection against a container escape. Rootless Docker is recommended because the Docker socket grants control of the daemon and is never mounted into agent containers. In `allowlist` mode, trust the allowed destinations: the policy checks host names, not where a destination forwards traffic. Agents can write shared run files, including the network log; it is not a tamper-proof audit trail. Agents can still write board entries, messages, reviews and commits that Neil trusts, and hooks and external skills still run on the host.
- **Doctor.** `neil doctor` reports Docker CLI, daemon version, rootless or rootful mode, image architecture and the image probe (git and matching `neil`) when the project config enables the sandbox.

Run the real Docker checks with `NEIL_DOCKER_TEST=1 go test ./internal/sandbox -run TestRealDockerBoundary -v`. This requires Docker, a cached or pullable `golang:1.23.12-bookworm` base (override with `NEIL_DOCKER_TEST_BASE` for a compatible image with git, curl, flock, getent and CA roots), and HTTPS access to `example.com` from Docker's bridge as a positive control. The suite builds a matching Neil binary for the Linux image and exercises the production gate. It checks Desktop host/guest lock contention, concurrent writes, and safe failure after a killed lock holder. The normal `go test ./...` suite does not need Docker.

## Runtime scheduling, hooks and skills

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


## Output options, run files and recovery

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
    work-items.jsonl         Append-only work item snapshots (open/claimed/done, owner, files, dependencies)
    auto-reviewers.jsonl     Dedicated read-only reviewer assignments
    auto-reviewer-outcomes.jsonl Reviewer submitted/skipped terminal outcomes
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


## Dashboard details

### Activity dashboard

![Neil's activity dashboard showing a demo run with a replay timeline, stable agent lanes, message delivery status, and coordination panels](dashboard.png)

While Neil is working, copy the printed run directory into a second terminal:

```sh
./neil dashboard /path/to/neil-run-directory
# Code and Git details are on by default; disable with --no-show-code:
./neil dashboard /path/to/neil-run-directory
./neil dashboard --no-show-code /path/to/neil-run-directory
```

Open the printed URL in a browser on the same machine. The server is read-only, binds only to loopback, and needs no internet connection, frontend build, or extra runtime dependencies. The page opens a same-origin Server-Sent Events stream at `/api/events`; the server sends an initial snapshot and pushes changed snapshots as run files, Git refs or agent worktrees change (active runs also receive lightweight observed-time updates, with keepalive comments when idle). If the stream is unavailable or disconnects, the page falls back to polling `/api/run` every 750 ms and resumes the stream automatically. Stop it with Ctrl+C; Neil can keep running independently.

The view follows recorded turns, board entries and claims, messages, reviews, merges, and recruitment requests and decisions. When `run.json` records a sandbox, the header shows a **Sandbox** badge with the network mode and verification state (`verified`, `unverified` or `no egress boundary`); its tooltip lists the image, Docker Desktop build and verification, lock protocol and blocked network attempt count. Legacy runs without sandbox metadata show no badge. Coordination & repository groups the panels as **Context** (board notes and claims), **Messages** (tabs for the message list and the zig-zag diagram), **Delivery** (tabs for Code & Git, Reviews and Merges; Code & Git is the default view) and **Team** (Recruitment), plus conditional Skill & hooks and Watchdog & hook actions panels. The **Turn timeline** panel has **Turns** and **Usage & cost** tabs sharing the same replay position and focus filter, and shows the recorded phase timing summary when present. Specialist test agents from the opt-in tester skill appear as separate lanes marked `Skill · <name>` and are excluded from the team's active and total counters. Bounded skill and hook lifecycle events and skill/watchdog actions from `shared/events.jsonl` appear as **Skill & hooks** and **Watchdog & hook actions** activity groups using whitelisted metadata only; older runs without that log are unchanged. It also shows an **Usage & cost** panel with known tokens and cost per agent and cumulatively over time, plus the number of unknown usage records/turns; missing usage is never rendered as zero, and legacy runs without `shared/usage.jsonl` show usage as unknown. Messages show sender → recipient with a protocol pill (`a2a` for a direct message, `broadcast` for the team) and a receipt pill. `Pending` means the message was not yet delivered at the selected time. `Delivered` means it was handed off in the recipient's next recorded turn. `Acked` means the recipient explicitly acknowledged it with `neil msg ack <id>`; `Ack X/Y` counts explicit acknowledgements for a team broadcast. Delivery and acknowledgement times are read from durable logs, with a conservative cursor fallback for older runs. Scrub or play the timeline to see activity at a selected time, filter by agent, or select **Jump to latest** to resume following new data. Select a timeline marker to show its event in a temporary toast; it auto-dismisses after a few seconds, closes on click elsewhere or Escape, and never stays pinned. An idle agent counts as active until its retirement marker, even in a completed replay. Older runs retain their original identities and filters; stable-agent runs without `agentLimitMode` still show a lifetime agent budget, and a legacy run without a finish marker may have an unknown state.

**Code and Git view.** `neil dashboard [--show-code|--no-show-code] <run-directory>` shows committed code and Git details by default inside the **Delivery** panel in Coordination & repository, as the first and default **Code & Git** tab beside **Reviews** and **Merges** (either flag may appear before or after the run directory; the default is on). With `--no-show-code`, no `code` projection is present in the snapshot or API, no repository objects are read, and the tab shows only a short disabled hint. With code enabled, the tab updates live while the run is running: it shows committed branches with merge status, branch commits and contributors, changed files, and bounded unified diffs for active unmerged branches before merge; after merges it also shows team-branch commits with files and the aggregate files and unified diff from the run's recorded `base` to the committed team branch of `shared/team.git`. The dashboard labels this branch **Team branch** rather than `main`, so it is not mistaken for the target repository's `main` branch. A **Live changes** tree shows uncommitted working-tree file changes from validated `agents/agent-N/checkout` directories grouped into collapsible folders and files (path, status, `+/-`, updated time and lazy-loaded bounded diff); recently changed files receive a visual pulse and services are not grouped per agent. Git details (committed branches, commits, files and diffs) sit in a collapsible disclosure below it. Changes are pushed over `/api/events` as files are written. Replay cuts commits, branches, branch diffs/files, live working-tree entries and the aggregate diff by the selected time; future changes are not shown. `neil dashboard` never checks out a branch or serves an arbitrary file: committed content comes only from the verified bare team repository, and live files are read only from regular files inside validated agent checkouts with symlinks rejected and output bounded; prompts, stdout/stderr, repository metadata outside those checkouts and arbitrary paths are never read. Branch names and committed text are rendered with DOM text nodes only and code text uses a compact monospace font. Output is bounded and sets `truncated: true` when capped (diff bytes, commits, branches, files). Missing/unsafe team repositories or legacy runs without one show a safe unavailable message instead of failing the dashboard. The existing loopback binding, exact Host check, CSP and symlink protections apply unchanged.

The dashboard shows records, not agent thoughts or process liveness: an abruptly stopped run can leave a turn marked open. It shows the result branch at the completed point in the timeline, if one was published. It doesn't serve patch paths, prompts, adapter output, or repository files; the code view (on by default, disabled with `--no-show-code`) is the only exception and exposes bounded committed branch and team-branch objects and live uncommitted files/diffs from validated agent checkouts. Board entries, messages, and recruitment tasks may still contain sensitive local text, so don't forward the server or share its content indiscriminately.


## Harness installation and Pi extension details

### Install into Pi and other harnesses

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

`skill` installs only the portable `SKILL.md` (default `~/.agents/skills/neil/SKILL.md`) into a custom skills root. Other targets write to their harness convention (`~/.claude/skills`, `~/.config/opencode/skills`, or `~/.agents/skills/neil/SKILL.md`). Use `--pi-dir` or `--skills-dir` to override paths and `--force` to replace an existing unmanaged file. Managed files carry a marker and update safely on later installs. Run `/reload` in an open Pi session after installing or updating. The integration sources are [integrations/pi/neil.ts](../integrations/pi/neil.ts) and [skills/neil/SKILL.md](../skills/neil/SKILL.md).

### Run Neil from Pi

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
