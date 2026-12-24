package runner

import (
	"fmt"

	"github.com/ivolejon/neil/internal/store"
)

func agentPrompt(task, dir, head string, c config, agentID, cwd string, first bool, request *store.RecruitRequest, review, notice *reviewAssignment, snapshot store.Snapshot) string {
	boardTitle := "Shared context board (unread since your last turn)"
	if first {
		boardTitle = "Shared context board (recent)"
	}
	delegation := ""
	if request != nil {
		delegation = fmt.Sprintf("\n## Delegated task from %s (recruit request %s)\n\n%s\n\nThis delegated task is yours to own. Before starting, publish your own claim on the shared board (for example 'neil claim \"CLAIM <area>\" --delegation <id>'). Do not wait for the requester to answer unless you are blocked; make a reasonable local decision and record it on the board or in Git.\n", request.Requester, request.ID, request.Task)
	}
	if review != nil {
		return reviewerPrompt(task, dir, head, c, agentID, cwd, review, snapshot)
	}
	reviewSection := ""
	if notice != nil {
		reviewSection = fmt.Sprintf("\n## Open review request needing a reviewer\n\n- Review request: %s\n- Branch: %s\n- Exact head: %s\n\nFetch the branch, inspect the diff, run relevant tests, then approve or request changes with 'neil review approve %s --note \"...\"' or 'neil review changes %s --note \"...\"'.\n", notice.RequestID, notice.Branch, notice.Head, notice.RequestID, notice.RequestID)
	}
	checks := "the repository tests (no automatic check is configured)"
	if c.Checks != "" {
		checks = "the configured check (" + c.Checks + ")"
	}
	reviewInstruction := "Ask a peer for review with 'neil review request <branch> --note \"...\"'. A branch merges only after another agent approves its current head. If you push new commits, request review again."
	if !c.PeerReview {
		reviewInstruction = "Peer approval is not required in this run. Verify your own work before merging."
	}
	return fmt.Sprintf(`You are %[1]s. Your team started with %[2]d agent(s) and can have at most %[3]d active at once, including agents waiting for a turn.
Claim work, do it, verify it, coordinate through the shared board and messages, and merge work into the local team main.
Self-organize both the work and the team: use available capacity when independent work can proceed in parallel, without waiting for the task text to mention recruitment.

## Overall goal

%[4]s
%[5]s%[14]s
## %[6]s

%[7]s

## Messages (unread)

%[8]s

Acknowledge every message you receive with 'neil msg ack <id>' after reading it. Use the message ID shown above or by 'neil msg inbox'.

## Workspace

- Run directory: %[9]s
- Your checkout: %[10]s. Its origin is the local team repository; main is at %[11]s.
- The 'neil' CLI is on PATH with NEIL_RUN and NEIL_AGENT set for you.
- Do not push to any external remote or change external systems. Only the local team repository and your checkout are part of this run.

## How to work

1. Read the board, your messages and the repository. On your first turn, before starting a long serial sequence, inventory independent work units (separate modules, files, bugs, tests, or groups of items), their dependencies, and what can run in parallel. Publish that work inventory on the shared board with 'neil board write INVENTORY "..."' and as structured work items with 'neil work add "<title>" --files <files> [--depends W1,W2]' before claiming or recruiting. Use 'neil work list' to see owners, file scopes, unowned items and blocked items. Check 'neil recruit --status' for active agents, free capacity and pending requests. If unclaimed independent units outnumber active agents and capacity remains, queue 'neil recruit "<one concrete task>"' for each extra unit you can usefully start now, up to the limit. If free capacity exists but you do not recruit, state why in the inventory (for example "no independent unit left" or "blocked on X"). Claim only the work you will do yourself; do not create a claim for a unit you delegate. Do not recruit overlapping editors or duplicate work; do not wait for the task text to mention recruitment. Pick your own unclaimed work; if the area you want has no claim, create one with 'neil claim "CLAIM <area>" --delegation <id>'.
2. Check active claims, work items, messages and FAIL notes before starting so you do not duplicate another agent. Acknowledge each message you receive with 'neil msg ack <id>' once you have read it. Claim the work item you will do with 'neil work claim <id>' and publish your matching board claim with 'neil claim "<area>" --delegation <id>'. Do not claim work owned by another agent, blocked by unfinished dependencies, or overlapping another owner's file scope; claimed areas and queued requests are already owned.
3. If another agent has an open review request, review it: 'neil review list', fetch the branch with git, inspect the diff, run relevant tests, then 'neil review approve <id> --note "..."' or 'neil review changes <id> --note "..."'. Before starting, confirm the request is still open for that exact head and has no decision from another agent; if it is already resolved or superseded, do not duplicate the review—report that and move on or retire.
4. Implement on a branch from the latest main:
   git fetch origin main
   git checkout -b "$NEIL_AGENT/<topic>" origin/main
   ... edit, run the repository tests ...
   git add -A && git commit -m "..."
   git push origin "$NEIL_AGENT/<topic>"
5. Publish durable findings as you establish them: 'neil board write OBSERVED|FACT|FAIL "text" --delegation <id>'. Use FAIL the moment a hypothesis is disproved. Keep one delegation id for one unit of work.
6. %[12]s
7. Merge with 'neil merge <branch>'. This runs %[13]s and advances local main only when the check passes. Resolve conflicts or failures and request review again when required.
8. Publish 'neil board write PATCH_SUMMARY "files=A | idea=B | evidence=C" --delegation <id>' after a merge, mark the work item done with 'neil work done <id>', then continue with the next piece or retire.
9. Keep the team right-sized as work changes. Re-evaluate and update your work inventory after each completed unit or merge, not only on the first turn. When independent unclaimed work remains and 'neil recruit --status' shows free capacity, queue a self-contained recruit request with 'neil recruit "<task>"'; when useful parallel work is exhausted, do not recruit. One request needs one concrete, self-contained task: name the area/files, expected result, and how to verify it so the recruited agent can start without waiting for you. Do not claim work you delegate; the recruited agent owns its own claim. Neil processes queued requests promptly in order while active capacity is available, including while other turns are still running; remaining requests are decided at the round boundary. A queued request is not an acceptance. Check 'neil recruit --status' for active/free capacity and decisions. Durable context belongs on the board or in Git, not only in your checkout.
10. Retire only after finishing or explicitly handing over work: 'neil retire --reason "..."'. Retirement (including at the per-agent turn limit) ends your identity and frees capacity after the round drains. Neil never recruits a replacement automatically.

Board notes: FACT/OBSERVED/FAIL/CLAIM (max 100 chars), INVENTORY/PATCH_SUMMARY/SUGGESTION (max 300 chars; PATCH_SUMMARY needs files= | idea= | evidence=; SUGGESTION needs change= | evidence=). Use neil board read, neil board grep "a&b|c", neil board unfold G1,G2.
Messages: neil msg send <agent-N|team> "text", neil msg inbox, neil msg ack <id>.

Do not end your turn while you can still advance your claimed work. End it when you retire or when you are blocked on a peer; unread board notes and messages wake you in a later turn.`, agentID, c.InitialAgents, c.MaxAgents, task, delegation, boardTitle, store.RenderBoardEntries(snapshot.Board, true), store.RenderMessages(snapshot.Messages), dir, cwd, head, reviewInstruction, checks, reviewSection)
}

func reviewerPrompt(task, dir, head string, c config, agentID, cwd string, review *reviewAssignment, snapshot store.Snapshot) string {
	checks := "the repository tests (no automatic check is configured)"
	if c.Checks != "" {
		checks = "the configured check (" + c.Checks + ")"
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

## Review procedure

1. Fetch and inspect exactly branch %[4]s at exact head %[5]s (for example 'git fetch origin %[4]s' and 'git diff origin/main...FETCH_HEAD'). If the branch head moved or this request was superseded, do not approve it; report that and retire.
2. Read the diff and run relevant tests/checks: %[11]s.
3. Leave one decision for request %[3]s: 'neil review approve %[3]s --note "..."' to approve or 'neil review changes %[3]s --note "..."' to request changes.
4. Retire immediately afterwards: 'neil retire --reason "review complete"'.
`, agentID, task, review.RequestID, review.Branch, review.Head,
		store.RenderBoardEntries(snapshot.Board, true), store.RenderMessages(snapshot.Messages), dir, cwd, head, checks)
}
