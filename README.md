# neil

**Neil turns a coding task into a patch by letting a team of agents organize its own work.**

You provide a Git repository and a task. Agents share the same goal, choose what to tackle, and review each other's changes. Neil starts their turns, enforces the merge rules, and collects the work that landed into one patch for you to review.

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

## Quickstart

You'll need **Go 1.23 or newer**, **Git**, and an agent CLI on macOS or Linux. The included config uses [Pi](https://github.com/earendil-works/pi); install and authenticate it before running the example. Your target repository needs at least one commit.

1. **Build Neil.** From this repository:

   ```sh
   go build -o neil ./cmd/neil
   ./neil --help
   ```

2. **Write a task.** Save a goal and concrete acceptance criteria in `task.md`. For a Go CLI project, for example:

   ```markdown
   # Add a `--version` flag

   - `mytool --version` prints a single version line and exits successfully.
   - Existing commands keep their current behavior.
   - Add a regression test for the flag and run `go test ./...`.
   ```

3. **Run the team.** Replace the target path with your project. The example starts two agents, requires peer review, and runs `go test ./...` before each merge. `maxAgents` limits how many agents can join over the whole run. For other projects, copy [the config](neil.pi.example.json) and set `checks` to that project's test command.

   ```sh
   ./neil run /path/to/target-repo task.md neil.pi.example.json
   ```

   Neil prints the run directory and starting commit when it starts. At the end it prints the patch path when export succeeds.

## Follow one change through the team

Here's what the version-flag example looks like from an agent checkout. A claim is a coordination signal: agents read the board before choosing an area, and use messages to agree on overlaps or dependencies.

| Moment | Command | What it does |
| --- | --- | --- |
| See what's underway | `neil board read` | Shows recent claims, findings, and summaries. |
| Take a piece of work | `neil claim "Add the version flag" --delegation version` | Publishes a claim that expires after the configured TTL. |
| Coordinate with a peer | `neil msg send agent-2 "The flag prints one line"` | Sends a message to a specific active agent. Use `team` to address everyone. |
| Request another agent | `neil recruit "Add a regression test for --version"` | Queues a request for one concrete task. Neil decides after the round; use `neil recruit --status` to see the outcome. |
| Ask for review | `neil review request agent-1/version` | Records the exact commit at the tip of an already-pushed branch. |
| Review a branch | `neil review list`, then `neil review approve R1` or `neil review changes R1 --note "…"` | Records the reviewer's decision after they inspect the branch. |
| Integrate the change | `neil merge agent-1/version` | Tries the merge against current team `main` and runs the configured check. |
| Hand off or finish | `neil retire --reason "Version flag merged"` | Ends this agent's identity and records why. |

A review is tied to a specific commit. If the branch changes, request a new review. When merging, Neil uses a temporary integration checkout and advances team `main` after the configured checks pass. This lets agents develop in parallel while integrating one change at a time.

## How Neil runs the team

### Where the work lives

Neil captures the target repository's committed `HEAD` as the **base** and creates a local team repository at that commit. Every agent gets a separate checkout whose Git `origin` points to the team repository. At the end, Neil diffs the base against team `main` to produce the patch.

```mermaid
flowchart LR
    Source["Target repository at HEAD"] -->|Starting commit| Team["Local team repository"]
    Team <-->|Clone, fetch, push branches| A1["agent-1 checkout"]
    Team <-->|Clone, fetch, push branches| A2["agent-2 checkout"]
    A1 <-->|Read and write| Shared["Board, messages, reviews"]
    A2 <-->|Read and write| Shared
    Team -->|Diff base to team main| Patch["implementation.patch"]
```

### Agents, turns, and recruitment

An **agent** has a stable identity such as `agent-1`, with its own checkout, inbox, turns, and history. Each **turn** starts a fresh process for the configured agent CLI in that identity's existing checkout. Neil puts its `neil` binary on `PATH` and sets `NEIL_RUN` and `NEIL_AGENT`.

1. **Start the team.** Neil starts two agents when peer review is on, one when it is off. Each receives the goal, its identity, the current team `main` commit, and shared context.
2. **Wake agents with new context.** In later rounds, an eligible agent wakes when it has unread board notes or messages. Agents can end a turn while waiting for a peer and pick up again when they receive new context.
3. **Process recruitment between rounds.** An active agent can request help with a concrete task. Queuing a request is not approval: Neil processes requests in recorded order after the round, subject to the lifetime agent budget. An accepted recruit receives its delegated task, the source agent's identity, and shared context in its first turn, even if the source agent retired.
4. **Keep identities separate.** Retirement does not return budget or trigger a replacement. Neil never reuses an identity, and a recruit does not inherit anyone's inbox. Record handoffs on the board or in Git.

A run completes when there are no eligible agents to wake and no accepted recruits waiting for a first turn. If a turn fails or the run times out, Neil stops scheduling work. It still attempts to save the patch for work already merged, records the failure in `run.json`, and exits nonzero.

### Configure the team

Start with [`neil.pi.example.json`](neil.pi.example.json). These settings control the next run:

| Setting | What it controls |
| --- | --- |
| `maxAgents` | Required lifetime budget (1–256, at least 2 with peer review). Counts both initial agents and approved recruits. |
| `maxTurnsPerAgent` | Maximum turns for each agent (default 4; 1–1000). |
| `timeoutSeconds` / `runTimeoutSeconds` | Time limit for one turn / the whole run. |
| `wakeStaggerSeconds` | Delay between starts within a round. |
| `claimTtlSeconds` | How long a claim is visible as active. |
| `peerReview` | Whether a peer must approve before merge (`true` by default). |
| `checks` | Shell command run against the proposed merge in the integration checkout. |
| `agent` | Command and arguments for the agent CLI. Neil substitutes an argument that is exactly `{prompt}`, or sends the prompt on stdin if no such argument exists. |

Migrating an old config? Remove `workers`, set `maxAgents` to the lifetime budget you want, and rename `maxTurnsPerSlot` to `maxTurnsPerAgent`. Neil rejects the old keys for new runs.

## Inspect the result

Open the printed run directory. Start with `run.json` for the outcome, then read the patch and follow the logs for anything you want to understand.

```text
<run directory>/
  run.json                   Base, final main, status, agent counts and turns by agent
  implementation.patch       Changes merged into team main
  shared/
    board.jsonl              Claims, findings, and merge summaries
    identities.jsonl         Agent onboarding and retirement history
    messages.jsonl           Direct and team messages
    reviews.jsonl            Requests, decisions, and merge events
    recruit-requests.jsonl   Tasks queued for recruitment
    recruit-decisions.jsonl  Recruitment outcomes and any rejection reasons
    team.git/                Local team repository
  turns/agent-1/t1/          Prompt, stdout, stderr, and turn metadata
```

To check the patch against a clean copy of the exact starting commit, replace the paths and use the `base` value from `run.json`:

```sh
BASE=commit-from-run-json
PATCH=/absolute/path/to/run/implementation.patch

git clone /path/to/target-repo neil-review
cd neil-review
git switch --detach "$BASE"
git apply --stat "$PATCH"
git apply --check "$PATCH"
```

If you want to try the changes, run `git apply "$PATCH"` in that review checkout and run your project's tests. Use trusted adapters: agent commands run with your user permissions.

## Activity dashboard

![Neil's activity dashboard showing a legacy demo run with a replay timeline and coordination panels](docs/dashboard.png)

*This screenshot is from a legacy run. New runs show stable agent identities without slots or generation badges.*

While Neil is working, copy the printed run directory into a second terminal:

```sh
./neil dashboard /path/to/neil-run-directory
```

Open the printed URL in a browser on the same machine. The server is read-only, binds only to loopback, and needs no internet connection, frontend build, or extra runtime dependencies. Stop it with Ctrl+C; Neil can keep running independently.

The view follows recorded turns, board entries and claims, messages, reviews, merges, and recruitment requests and decisions. Scrub or play the timeline to see activity at a selected time, filter by agent, or select **Jump to latest** to resume following new data. Select a timeline marker to read its event and press Escape to close it. Older runs can still be replayed, with their original identities and filters; a legacy run without a finish marker may have an unknown state.

The dashboard shows records, not agent thoughts or process liveness: an abruptly stopped run can leave a turn marked open. It doesn't serve prompts, adapter output, or repository files. Board entries, messages, and recruitment tasks may still contain sensitive local text, so don't forward the server or share its content indiscriminately.

## Check Neil itself

```sh
go build ./...
go vet ./...
go test ./...
go test -race ./...
```
