# neil

**Neil turns a coding task into a patch by letting a team of agents organize its own work.**

You provide a Git repository and a task. Every worker starts with the same goal. Workers choose what to tackle, share what they learn, and review each other's changes. Neil starts their turns, enforces the merge rules, and collects the work that landed into one patch for you to review.

[Quickstart](#quickstart) · [Worker commands](#follow-one-change-through-the-team) · [How Neil runs the team](#how-neil-runs-the-team) · [Run results](#inspect-the-result)

## How self-orchestration works

**Workers decide what to do. Neil decides when to wake them and what can merge.**

The shared board shows what workers are taking on and what they've learned. Messages let workers coordinate dependencies. Git branches let them develop in parallel; peer review and checks bring the results together on a shared `main`.

```mermaid
flowchart LR
    Goal["Shared goal"] --> Context["Read the board and inbox"]
    Context --> Claim["Claim a piece of work"]
    Claim --> Build["Build and test on a branch"]
    Build --> Review["Get a peer review"]
    Review --> Merge["Merge and share the result"]
    Merge -.->|More work or a peer to help| Context
```

For example, one worker might claim a new CLI flag while another claims its regression test. They agree on the output format by message, work in their own checkouts, and review each other's branches. Those roles come from the work they claim. A worker who finishes early can review a peer's change or take the next open piece.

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

3. **Run the team.** Replace the target path with your project. The example uses four worker slots, requires peer review, and runs `go test ./...` before each merge. For other projects, copy [the config](neil.pi.example.json) and set `checks` to that project's test command.

   ```sh
   ./neil run /path/to/target-repo task.md neil.pi.example.json
   ```

   Neil prints the run directory and starting commit when it starts. At the end it prints the patch path when export succeeds.

## Follow one change through the team

Here's what the version-flag example looks like from a worker checkout. A claim is a coordination signal: workers read the board before choosing an area, and use messages to agree on overlaps or dependencies.

| Moment | Command | What it does |
| --- | --- | --- |
| See what's underway | `neil board read` | Shows recent claims, findings, and summaries. |
| Take a piece of work | `neil claim "Add the version flag" --delegation version` | Publishes a claim that expires after the configured TTL. |
| Coordinate with a peer | `neil msg send worker2 "The flag prints one line"` | Sends a message to another slot. Use `team` to address everyone. |
| Ask for review | `neil review request worker1/version` | Records the exact commit at the tip of an already-pushed branch. |
| Review a branch | `neil review list`, then `neil review approve R1` or `neil review changes R1 --note "…"` | Records the reviewer's decision after they inspect the branch. |
| Integrate the change | `neil merge worker1/version` | Tries the merge against current team `main` and runs the configured check. |
| Hand off or finish | `neil retire --reason "Version flag merged"` | Retires the current worker generation and records why. |

A review is tied to a specific commit. If the branch changes, request a new review. When merging, Neil uses a temporary integration checkout and advances team `main` after the configured checks pass. This lets several workers develop in parallel while integrating one change at a time.

## How Neil runs the team

### Where the work lives

Neil captures the target repository's committed `HEAD` as the **base** and creates a local team repository at that commit. Every worker gets a separate checkout whose Git `origin` points to the team repository. At the end, Neil diffs the base against team `main` to produce the patch.

```mermaid
flowchart LR
    Source["Target repository at HEAD"] -->|Starting commit| Team["Local team repository"]
    Team <-->|Clone, fetch, push branches| W1["Worker 1 checkout"]
    Team <-->|Clone, fetch, push branches| W2["Worker 2 checkout"]
    W1 <-->|Read and write| Shared["Board, messages, reviews"]
    W2 <-->|Read and write| Shared
    Team -->|Diff base to team main| Patch["implementation.patch"]
```

### Turns, slots, and generations

A **slot** is a stable team position, such as `worker2`. A **generation** is the identity occupying that slot, such as `worker2-g1`. A **turn** is one invocation of the agent CLI.

1. **Start a round.** Neil wakes every slot for its first turn. Each agent receives the goal, its identity, the current team `main` commit, and a board and message snapshot.
2. **Work in a checkout.** Agents use the same `neil` binary to claim work, exchange messages, and review branches. Neil puts it on their `PATH` and sets `NEIL_RUN`, `NEIL_SLOT`, and `NEIL_ACCOUNT`.
3. **Wake workers with new context.** In later rounds, an eligible slot wakes when it has unread notes or messages. Agents can end a turn while waiting for a peer and pick up again when they receive new context.
4. **Replace a retired worker when work remains and budgets allow.** A replacement gets a new identity, a fresh checkout, and the recent board. This is why workers record decisions and handoffs on the board or in Git.

A run completes when no eligible slot has a reason to wake, for example when all slots are out of turns. If a turn fails or the run times out, Neil stops scheduling work. It still attempts to save the patch for work already merged, records the failure in `run.json`, and exits nonzero.

### Configure the team

Start with [`neil.pi.example.json`](neil.pi.example.json). These settings control the next run:

| Setting | What it controls |
| --- | --- |
| `workers` | Number of team slots available per round. |
| `maxAgents` | Total generations across the run, including the initial workers and any replacements. |
| `maxTurnsPerSlot` | Total turns a slot can take, shared by its generations. |
| `timeoutSeconds` / `runTimeoutSeconds` | Time limit for one turn / the whole run. |
| `wakeStaggerSeconds` | Delay between starts within a round. |
| `claimTtlSeconds` | How long a claim is visible as active. |
| `peerReview` | Whether a peer must approve before merge (`true` by default). Keep at least two workers for peer review. |
| `checks` | Shell command run against the proposed merge in the integration checkout. |
| `agent` | Command and arguments for the agent CLI. Neil substitutes an argument that is exactly `{prompt}`, or sends the prompt on stdin if no such argument exists. |

## Inspect the result

Open the printed run directory. Start with `run.json` for the outcome, then read the patch and follow the logs for anything you want to understand.

```text
<run directory>/
  run.json                  Base, final main, status, worker and turn counts
  implementation.patch      Changes merged into team main
  shared/
    board.jsonl             Claims, findings, and merge summaries
    messages.jsonl          Direct and team messages
    reviews.jsonl           Requests, decisions, and merge events
    team.git/               Local team repository
  turns/worker1/g1-t1/       Prompt, stdout, stderr, and turn metadata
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

![Neil's activity dashboard showing a demo run with a replay timeline, three agent lanes, and the board, messages, reviews, and merges](docs/dashboard.png)

While Neil is working, copy the printed run directory into a second terminal:

```sh
./neil dashboard /path/to/neil-run-directory
```

Open the printed URL in a browser on the same machine. The server is read-only, binds only to loopback, and needs no internet connection, frontend build, or extra runtime dependencies. Stop it with Ctrl+C; Neil can keep running independently.

The view follows recorded turns, board entries and claims, messages, reviews, and merges. Scrub or play the timeline to see activity at a selected time, filter by agent or slot, or select **Jump to latest** to resume following new data. You can also replay runs from older Neil versions; a legacy run without a finish marker may have an unknown state.

The dashboard shows records, not agent thoughts or process liveness: an abruptly stopped run can leave a turn marked open. It doesn't serve prompts, adapter output, or repository files. Board entries and messages may still contain sensitive local text, so don't forward the server or share its content indiscriminately.

## Check Neil itself

```sh
go build ./...
go vet ./...
go test ./...
go test -race ./...
```
