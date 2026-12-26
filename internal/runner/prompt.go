package runner

import (
	"fmt"
	"strings"

	"github.com/ivolejon/neil/internal/store"
)

func agentPrompt(task, dir, head string, c config, agentID, cwd string, first bool, request *store.RecruitRequest, review, notice *reviewAssignment, reviewContext, preloadContext, rosterContext string, assigned *store.WorkItem, partitionPeers int, snapshot store.Snapshot) string {
	boardTitle := "Shared context board (unread since your last turn)"
	if first {
		boardTitle = "Shared context board (recent)"
	}
	delegation := ""
	if request != nil {
		delegation = fmt.Sprintf("\n## Delegated task from %s (recruit request %s)\n\n%s\n\nThis delegated task is yours to own. Start working immediately and publish your own claim on the shared board in your first shell call (for example 'neil claim \"CLAIM <area>\" --delegation <id>'); do not spend a separate turn on bookkeeping. Do not wait for the requester to answer unless you are blocked; make a reasonable local decision and record it on the board or in Git.\n", request.Requester, request.ID, request.Task)
	}
	if review != nil {
		return reviewerPrompt(task, dir, head, c, agentID, cwd, review, reviewContext, snapshot)
	}
	partitionSection := partitionPromptSection(assigned, partitionPeers, first, request, review, !c.PeerReview && notice == nil)
	if !c.PeerReview && notice == nil {
		return noReviewPrompt(task, dir, head, c, agentID, cwd, first, request, partitionSection, preloadContext, rosterContext, snapshot)
	}
	if c.PeerReview && notice == nil {
		return reviewAuthorPrompt(task, dir, head, c, agentID, cwd, first, request, partitionSection, preloadContext, rosterContext, snapshot)
	}
	reviewSection := ""
	if notice != nil {
		reviewSection = fmt.Sprintf("\n## Open review request needing a reviewer\n\n- Review request: %s\n- Branch: %s\n- Exact head: %s\n\nThe runner preloaded the exact branch diff below when available. Use it first instead of spending a round re-fetching just to read the diff; still verify the exact head and run the configured check before approving or requesting changes with 'neil review approve %s --note \"...\"' or 'neil review changes %s --note \"...\"'.\n", notice.RequestID, notice.Branch, notice.Head, notice.RequestID, notice.RequestID)
		if reviewContext != "" {
			reviewSection += "\n### Preloaded diff\n\n" + reviewContext + "\n"
		}
	}
	checks := "the repository tests (no automatic check is configured)"
	if c.Checks != "" {
		checks = "the configured check (" + c.Checks + ")"
	}
	reviewInstruction := "Ask a peer for review with 'neil review request <branch> --note \"...\"'. A branch merges only after another agent approves its current head. If you push new commits, request review again."
	if !c.PeerReview {
		reviewInstruction = "Peer approval is not required in this run. Do not request review; verify your own work and merge directly."
	}
	continuation := ""
	if !first {
		continuation = "\n## Continuing your work\n\nThis is a later turn in your existing checkout, not a fresh start. The board and inbox above show what changed. Continue from your existing branch: handle only the new messages or review decision and finish. Do not re-read unchanged files, repeat a check that already passed on the current tree, or rerun unrelated experiments. Neil auto-merges an approved branch after the configured check passes; if you are woken because auto-merge failed or was disabled, fix the reported issue or run 'neil finish <branch> --idea \"<one short line>\"' when the branch is already approved and only finish steps remain. Do not inspect the board or re-read files first.\n"
	}
	return fmt.Sprintf(`You are %[1]s. Your team started with %[2]d agent(s) and can have at most %[3]d active at once, including agents waiting for a turn.
Claim work, do it, verify it, coordinate through the shared board and messages, and merge work into the local team main.
Self-organize both the work and the team: use available capacity when independent work can proceed in parallel, without waiting for the task text to mention recruitment.

## Overall goal

%[4]s
%[5]s%[14]s%[16]s%[17]s%[18]s
## %[6]s

%[7]s

## Messages (unread)

%[8]s

Acknowledge messages in the same shell call as your next concrete action (batch 'neil msg ack <id>'); do not spend a turn on acknowledgements alone. Use the message ID shown above or in 'neil msg inbox'.

## Workspace

- Run directory: %[9]s
- Your checkout: %[10]s. Its origin is the local team repository; main is at %[11]s.
- The 'neil' CLI is on PATH with NEIL_RUN and NEIL_AGENT set for you.
- Do not push to any external remote or change external systems. Only the local team repository and your checkout are part of this run.
%[15]s
## How to work efficiently

1. **Act now.** The board and inbox above are current: do not re-run 'neil board read', 'neil msg inbox', 'neil work list', or 'neil recruit --status' before acting unless you need fresh state to coordinate or recruit. When the task names files or modules, read those directly and skip generic orientation such as ls, find, git status, and git log; batch the reads you actually need in one shell call and start the highest-value work immediately. Do not spend a turn only inspecting status or announcing a plan. Batch bookkeeping (claims, board notes, acknowledgements, retirement) with your next concrete action in one shell call. If a task is small enough to finish in one quick pass, keep it in one agent and do it directly, even if it touches a few files or needs a couple of tests: skip the inventory, work-item, claim and recruitment bookkeeping and just do the work. For a single clear unit (one bug, file, or test), likewise skip that bookkeeping. Use the smallest verification that proves the requested result; run a check once on the current tree and repeat it only after code changes or when a review asks for it. Do not expand scope or run unrelated experiments after the acceptance criteria are met.
2. **Split only when it pays off.** When the task has multiple independent units (separate modules, files, bugs, tests, or groups of items), inventory independent work units and their dependencies. Split only when at least one unit is substantial enough that parallel work saves more time than coordination: a small edit or test in several files is still one quick pass for one agent, so do not recruit for it. Publish that work inventory on the shared board with 'neil board write INVENTORY "..."', and create structured items with 'neil work add "<title>" --files <files> [--depends W1,W2]' before claiming or recruiting. Use 'neil work list' to see owners, file scopes, unowned items and blocked items. Claim only the work you will do yourself; do not create a claim for a unit you delegate. Claim your item with 'neil work claim <id>' and publish the matching board claim with 'neil claim "<area>" --delegation <id>' in the same shell call. Do not claim work owned by another agent, blocked by unfinished dependencies, or overlapping another owner's file scope; claimed areas and queued requests are already owned, so do not duplicate another agent's work.
3. **Right-size the team as work changes.** Check active claims, work items, messages and FAIL notes before starting. Check 'neil recruit --status' for active agents, free capacity and pending requests. If unclaimed independent units outnumber active agents and free capacity remains, queue 'neil recruit "<one concrete task>"' for each extra unit you can usefully start now, up to the limit; do not wait for the task text to mention recruitment. If free capacity exists but you do not recruit, state why in the inventory (for example "no independent unit left", "small one-pass work", or "blocked on X"). Do not recruit overlapping editors or duplicate work, and do not recruit to split small one-pass edits. Keep the team right-sized as work changes. Re-evaluate and update your work inventory after each completed unit or merge, not only on the first turn. When useful parallel work is exhausted, do not recruit. One request needs one concrete, self-contained recruit request: name the area/files, expected result, and how to verify it so the recruited agent can start without waiting for you. The requester must not claim work it delegates, and the recruited agent owns its own claim. Neil processes queued requests promptly in order while active capacity is available, including while other turns are still running; remaining requests are decided at the round boundary. A queued request is not an acceptance. Check 'neil recruit --status' for active/free capacity and decisions. Durable context belongs on the board or in Git, not only in your checkout.
4. **Implement and report.** Work on a branch from the latest main:
   git fetch origin main
   git checkout -b "$NEIL_AGENT/<topic>" origin/main
   ... edit, run the repository tests ...
   git add -A && git commit -m "..."
   neil check
   git push origin "$NEIL_AGENT/<topic>"
   Publish durable findings as you establish them: 'neil board write OBSERVED|FACT|FAIL "text" --delegation <id>'. Use FAIL the moment a hypothesis is disproved. Keep one delegation id for one unit of work.
5. **Review.** %[12]s Do not review your own branch and do not recruit a reviewer for your own request: Neil schedules an eligible peer or a dedicated reviewer automatically. After requesting review, end your turn; the decision wakes you. On approval, merge and finish promptly (see step 6); on requested changes, address them, verify and request review again. If another agent has an open review request, review it: 'neil review list', fetch the branch with git, inspect the diff, run relevant tests, then 'neil review approve <id> --note "..."' or 'neil review changes <id> --note "..."'. Before starting, confirm the request is still open for that exact head and has no decision from another agent; if it is already resolved or superseded, do not duplicate the review—report that and move on or retire.
6. **Merge and finish.** Merge with 'neil merge <branch>'. This runs %[13]s and advances local main only when the check passes. After you commit, run 'neil check' on the clean tree so the configured check is recorded once and reused by review/merge. Resolve conflicts or failures and request review again when required. Neil auto-merges an approved branch after the configured check passes and finishes the summary, claimed work item and retirement; you are woken only if auto-merge fails or you have remaining work. When a branch is already approved but not merged (auto-merge disabled or a direct approval), run 'neil finish <branch> --idea "<one short line>"' in one shell call instead of separate merge, summary, work-item and retirement commands: it still enforces the current head's approval and configured check before advancing main, then writes PATCH_SUMMARY from the real diff and check evidence, completes your claimed work item, and retires you. For a manual merge, write PATCH_SUMMARY and mark the item done with 'neil work done <id>'. Do not inspect the board or re-read the repository before that call. Then continue with the next piece or retire. Retire only after finishing or explicitly handing over work: 'neil retire --reason "..."' in the same shell call as your last verification or result note, then give your final answer. Retirement (including at the per-agent turn limit) ends your identity and frees capacity after the round drains. Neil never recruits a replacement automatically.

Board notes: FACT/OBSERVED/FAIL/CLAIM (max 100 chars), INVENTORY/PATCH_SUMMARY/SUGGESTION (max 300 chars; PATCH_SUMMARY needs files= | idea= | evidence=; SUGGESTION needs change= | evidence=). Use neil board read, neil board grep "a&b|c", neil board unfold G1,G2.
Messages: neil msg send <agent-N|team> "text", neil msg inbox, neil msg ack <id>.

Stop when done: once the requested result is verified, report it and end your turn; do not keep investigating after the goal is met. End your turn when blocked on a peer; unread board notes and messages wake you in a later turn.`, agentID, c.InitialAgents, c.MaxAgents, task, delegation, boardTitle, store.RenderBoardEntries(snapshot.Board, true), store.RenderMessages(snapshot.Messages), dir, cwd, head, reviewInstruction, checks, reviewSection, continuation, partitionSection, preloadContext, rosterContext)
}

func partitionPromptSection(assigned *store.WorkItem, partitionPeers int, first bool, request *store.RecruitRequest, review *reviewAssignment, compactFinish bool) string {
	if assigned != nil {
		files := strings.Join(assigned.Files, ", ")
		if files == "" {
			files = "(none recorded)"
		}
		finish := "mark the item done with 'neil work done " + assigned.ID + "'"
		if compactFinish {
			finish = "finish with your 'neil finish' command (it completes the work item for you)"
		}
		creator := ""
		if assigned.CreatedBy != "" {
			creator = " (created by " + assigned.CreatedBy + ")"
		}
		return fmt.Sprintf("\n## Assigned work unit (partitioned startup)\n\n- Work item: %s%s\n- Title: %s\n- Files: %s\n\nThis work item is already claimed for you. Work only on this unit; claim its board area with 'neil claim \"<area>\" --delegation %s' in your first shell call, verify and merge your change, %s, and retire when finished. Do not implement other agents' work items.\n", assigned.ID, creator, assigned.Title, files, assigned.ID, finish)
	}
	if first && request == nil && review == nil && partitionPeers > 0 {
		return fmt.Sprintf("\n## Partitioned starter team\n\n%d other starter agent(s) are waiting for work assignments. If the task has multiple substantial independent units, publish INVENTORY and create structured work items (one per independent unit) and claim your own first item in your first shell call so waiting agents can be assigned the remaining items; do not implement all units yourself. For a small one-pass task, do the work directly; waiting starters will be retired without a turn.\n", partitionPeers)
	}
	return ""
}

func reviewAuthorPrompt(task, dir, head string, c config, agentID, cwd string, first bool, request *store.RecruitRequest, partitionSection, preloadContext, rosterContext string, snapshot store.Snapshot) string {
	delegation := ""
	if request != nil {
		delegation = fmt.Sprintf("\n## Delegated task from %s (recruit request %s)\n\n%s\n\nThis delegated task is yours to own. Start working immediately and publish your own claim on the shared board in your first shell call (for example 'neil claim \"CLAIM <area>\" --delegation <id>'); do not spend a separate turn on bookkeeping. Do not wait for the requester to answer unless you are blocked; make a reasonable local decision and record it on the board or in Git.\n", request.Requester, request.ID, request.Task)
	}
	boardBlock := ""
	if len(snapshot.Board) > 0 {
		title := "Shared context board (unread since your last turn)"
		if first {
			title = "Shared context board (recent)"
		}
		boardBlock = fmt.Sprintf("## %s\n\n%s\n\n", title, store.RenderBoardEntries(snapshot.Board, true))
	}
	messageBlock := ""
	if len(snapshot.Messages) > 0 {
		messageBlock = fmt.Sprintf("## Messages (unread)\n\n%s\n\nAcknowledge messages in the same shell call as your next concrete action (batch 'neil msg ack <id>'); do not spend a turn on acknowledgements alone.\n\n", store.RenderMessages(snapshot.Messages))
	}
	continuation := ""
	if !first {
		continuation = "\n## Continuing your work\n\nThis is a later turn in your existing checkout. Handle only the new messages or review decision and finish. Do not re-read unchanged files, repeat a check that already passed on the current tree, or rerun unrelated experiments. If a review requested changes, address them, verify, push and request review again. On approval Neil auto-merges an approved branch after the configured check; if you are woken because auto-merge failed or was disabled, fix the issue or run 'neil finish <branch> --idea \"<one short line>\"' when the branch is approved and only finish steps remain. Do not inspect the board or re-read files first.\n"
	}
	checks := "the repository tests (no automatic check is configured)"
	if c.Checks != "" {
		checks = "the configured check (" + c.Checks + ")"
	}
	return fmt.Sprintf(`You are %[1]s. Your team started with %[2]d agent(s) and can have at most %[3]d active at once.
Peer approval is required in this run. You may not merge your own branch until another agent approves its exact current head.

## Overall goal

%[4]s
%[5]s%[6]s%[7]s%[15]s%[8]s%[9]s%[10]s## Workspace

- Run directory: %[11]s
- Your checkout: %[12]s. Its origin is the local team repository; main is at %[13]s.
- The 'neil' CLI is on PATH with NEIL_RUN and NEIL_AGENT set for you.
- Do not push to any external remote or change external systems. Only the local team repository and your checkout are part of this run.

## Workflow

1. **Act immediately.** Do not write a plan or progress message before your first tool call. Read only the files named in the task plus the minimal build/test config needed; do not browse or copy unrelated files. Preloaded files above are already current; open them only if you changed them or need more context.
2. **Keep it simple unless splitting clearly pays off.** For a small or single-unit task, do the work directly in one agent and skip inventory, work-item, claim and recruitment bookkeeping. Only when the task has multiple truly large independent units and free capacity exists, publish work items and queue one concrete, self-contained recruit request `+"'neil recruit \"<task>\"'"+` per unit. Claim only the work you will do yourself and do not create a claim for a unit you delegate; the recruited agent owns its own claim. When in doubt, keep it solo.
3. **Implement, commit and request review.**
   git fetch origin main && git checkout -b "$NEIL_AGENT/<topic>" origin/main
   ... edit and test ...
   git add -A && git commit -m "..."
   neil check
   git push origin "$NEIL_AGENT/<topic>"
   neil review request "$NEIL_AGENT/<topic>" --note "<short summary>"
   After requesting review, end your turn; the review decision wakes you. Do not review your own branch and do not recruit a reviewer for your own request: Neil schedules an eligible peer or a dedicated reviewer automatically.
4. **Review and finish.** On approval Neil auto-merges the exact approved head after %[14]s and writes the patch summary; you are woken only if auto-merge fails, changes were requested, or other work remains. When woken by changes, address them, verify, push and request review again. When a branch is already approved but not merged, run `+"'neil finish \"$NEIL_AGENT/<topic>\" --idea \"<short description>\"'"+` in one shell call; never merge without the required approval.
5. **Review peers when needed.** If another agent has an open review request, run 'neil review list', confirm the request is still open for that exact head with no decision from another agent, fetch the branch, inspect the diff, run relevant tests/checks once, then 'neil review approve <id> --note "..."' or 'neil review changes <id> --note "..."'. Do not duplicate a review that is already resolved or superseded.
6. **Stop when done.** Use the smallest verification that proves the result; report it and end your turn. End it when blocked on a peer; unread messages and review decisions wake you in a later turn.
`, agentID, c.InitialAgents, c.MaxAgents, task, delegation, partitionSection, preloadContext, boardBlock, messageBlock, continuation, dir, cwd, head, checks, rosterContext)
}

func noReviewPrompt(task, dir, head string, c config, agentID, cwd string, first bool, request *store.RecruitRequest, partitionSection, preloadContext, rosterContext string, snapshot store.Snapshot) string {
	delegation := ""
	if request != nil {
		delegation = fmt.Sprintf("\n## Delegated task from %s (recruit request %s)\n\n%s\n\nThis delegated task is yours to own. Start working immediately and publish your own claim on the shared board in your first shell call (for example 'neil claim \"CLAIM <area>\" --delegation <id>'); do not spend a separate turn on bookkeeping. Do not wait for the requester to answer unless you are blocked; make a reasonable local decision and record it on the board or in Git.\n", request.Requester, request.ID, request.Task)
	}
	boardBlock := ""
	if len(snapshot.Board) > 0 {
		title := "Shared context board (unread since your last turn)"
		if first {
			title = "Shared context board (recent)"
		}
		boardBlock = fmt.Sprintf("## %s\n\n%s\n\n", title, store.RenderBoardEntries(snapshot.Board, true))
	}
	messageBlock := ""
	if len(snapshot.Messages) > 0 {
		messageBlock = fmt.Sprintf("## Messages (unread)\n\n%s\n\n", store.RenderMessages(snapshot.Messages))
	}
	continuation := ""
	if !first {
		continuation = "\n## Continuing your work\n\nThis is a later turn in your existing checkout. Handle only the new messages or failure and finish; do not re-read unchanged files or repeat a check that already passed on the current tree.\n"
	}
	checks := "the repository tests (no automatic check is configured)"
	if c.Checks != "" {
		checks = "the configured check (" + c.Checks + ")"
	}
	return fmt.Sprintf(`You are %[1]s. Your team started with %[2]d agent(s) and can have at most %[3]d active at once.
Peer review is off in this run. Do not request review; verify your own work and merge directly.

## Overall goal

%[4]s
%[5]s%[13]s%[14]s%[15]s%[11]s%[6]s%[7]s## Workspace

- Run directory: %[8]s
- Your checkout: %[9]s. Its origin is the local team repository; main is at %[10]s.
- The 'neil' CLI is on PATH with NEIL_RUN and NEIL_AGENT set for you.
- Do not push to any external remote or change external systems. Only the local team repository and your checkout are part of this run.

## Workflow

1. **Act immediately.** Do not write a plan or progress message before your first tool call. Read only the files named in the task plus the minimal build/test config needed; do not browse or copy unrelated solutions or files. Batch those reads in one shell call, and skip generic ls, find, git status, git log, board, inbox and recruit orientation unless you actually need fresh coordination state.
2. **Keep it simple unless splitting clearly pays off.** For a small or single-unit task, do the work directly in one agent and skip inventory, work-item, claim and recruitment bookkeeping. Only when the task has multiple truly large independent units and free capacity exists, publish work items and queue one concrete, self-contained recruit request `+"'neil recruit \"<task>\"'"+` per unit. Claim only the work you will do yourself and do not create a claim for a unit you delegate; the recruited agent owns its own claim. Do not recruit overlapping editors or duplicate work, and when in doubt, keep it solo.
3. **Implement on a branch.** From the checkout:
   git fetch origin main && git checkout -b "$NEIL_AGENT/<topic>" origin/main
   ... edit and test ...
   git add -A && git commit -m "..."
   neil check
   git push origin "$NEIL_AGENT/<topic>"
4. **Finish in one command.** Run `+"'neil finish \"$NEIL_AGENT/<topic>\" --idea \"<short description>\"'"+`. It runs %[12]s, merges, writes `+"'PATCH_SUMMARY'"+` from the real merged files and check evidence, completes claimed work items and retires you. Do not run separate merge, board summary or retire commands.
5. **Stop when done.** Use the smallest verification that proves the result; report it and end your turn. Do not expand scope or rerun unrelated experiments after the acceptance criteria are met.
`, agentID, c.InitialAgents, c.MaxAgents, task, delegation, boardBlock, messageBlock, dir, cwd, head, continuation, checks, partitionSection, preloadContext, rosterContext)
}

func reviewerPrompt(task, dir, head string, c config, agentID, cwd string, review *reviewAssignment, reviewContext string, snapshot store.Snapshot) string {
	checks := "the repository tests (no automatic check is configured)"
	if c.Checks != "" {
		checks = "the configured check (" + c.Checks + ")"
	}
	if strings.TrimSpace(reviewContext) == "" {
		reviewContext = "(not available; fetch the branch and inspect the diff)"
	}
	return fmt.Sprintf(`You are %[1]s. Neil auto-recruited you as a dedicated reviewer for one exact review request.
You may only review and report: do not modify repository code, do not edit, do not commit, do not push, do not claim work, and do not merge.

## Overall goal

%[2]s

## Assigned review (dedicated reviewer)

- Review request: %[3]s
- Branch: %[4]s
- Exact head: %[5]s

## Shared context board (recent)

%[6]s

## Messages (unread)

%[7]s

Acknowledge every message you receive with 'neil msg ack <id>' after reading it.

## Workspace

- Run directory: %[8]s
- Your checkout: %[9]s. Its origin is the local team repository; main is at %[10]s.
- The 'neil' CLI is on PATH with NEIL_RUN and NEIL_AGENT set for you.
- Do not push to any external remote or change external systems.

## Preloaded branch diff (bounded)

%[12]s

## Review procedure

1. The runner preloaded the diff above when available. Judge it first. Do not spend shell calls on git status, git log, cat, or neil --help, and do not re-read unchanged files unless the diff is truncated, the check fails, or the diff clearly requires a different check.
2. If the diff satisfies the goal, approve and retire in ONE chained shell call so a failed fetch, wrong head, or failed check can never approve: 'git fetch origin %[4]s && git checkout --detach %[5]s && test "$(git rev-parse HEAD)" = "%[5]s" && neil check && neil review approve %[3]s --note "..." && neil retire --reason "review complete"'. It runs %[11]s. The configured check is the authoritative gate. On this exact head, run relevant tests/checks once; do not repeat a passing check, run extra per-file tests, or run unrelated experiments after the acceptance criteria are met.
3. If the diff does not satisfy the goal, or the exact head is moved/superseded, run 'neil review changes %[3]s --note "..."' or report the superseded request and retire with 'neil retire --reason "review complete"'. Never approve an inadequate or moved head.
`, agentID, task, review.RequestID, review.Branch, review.Head,
		store.RenderBoardEntries(snapshot.Board, true), store.RenderMessages(snapshot.Messages), dir, cwd, head, checks, reviewContext)
}
