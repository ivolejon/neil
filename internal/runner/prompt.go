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
		delegation = fmt.Sprintf("\n## Delegated task from %s (recruit request %s)\n\n%s\n", request.Requester, request.ID, request.Task)
	}
	reviewSection := ""
	if review != nil {
		reviewSection = fmt.Sprintf("\n## Assigned review (dedicated reviewer)\n\nReview request %s for branch %s at exact head %s. You may only review and report: do not edit, commit, or push repository code and do not merge. Fetch the branch, inspect the diff, run relevant tests, then approve or request changes with 'neil review approve %s --note \"...\"' or 'neil review changes %s --note \"...\"'. Retire with 'neil retire --reason \"...\"' after reporting.\n", review.RequestID, review.Branch, review.Head, review.RequestID, review.RequestID)
	} else if notice != nil {
		reviewSection = fmt.Sprintf("\n## Open review request needing a reviewer\n\nReview request %s for branch %s at head %s. Fetch the branch, inspect the diff, run relevant tests, then approve or request changes with 'neil review approve %s --note \"...\"' or 'neil review changes %s --note \"...\"'.\n", notice.RequestID, notice.Branch, notice.Head, notice.RequestID, notice.RequestID)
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

1. Read the board, your messages and the repository. On your first turn, before starting a long serial sequence, inventory independent work units (separate modules, files, bugs, tests, or groups of items). Check 'neil recruit --status' for active agents, free capacity and pending requests. If unclaimed independent units outnumber active agents and capacity remains, create claims and queue 'neil recruit "<one concrete task>"' for each extra unit you can usefully start now, up to the limit. Do not recruit overlapping editors or duplicate work; do not wait for the task text to mention recruitment. Pick your own unclaimed work; if the area you want has no claim, create one with 'neil claim "CLAIM <area>" --delegation <id>'.
2. Check active claims, messages and FAIL notes before starting so you do not duplicate another agent. Acknowledge each message you receive with 'neil msg ack <id>' once you have read it. Claimed areas and queued requests are already owned; do not create overlapping work.
3. If another agent has an open review request, review it: 'neil review list', fetch the branch with git, inspect the diff, run relevant tests, then 'neil review approve <id> --note "..."' or 'neil review changes <id> --note "..."'.
4. Implement on a branch from the latest main:
   git fetch origin main
   git checkout -b "$NEIL_AGENT/<topic>" origin/main
   ... edit, run the repository tests ...
   git add -A && git commit -m "..."
   git push origin "$NEIL_AGENT/<topic>"
5. Publish durable findings as you establish them: 'neil board write OBSERVED|FACT|FAIL "text" --delegation <id>'. Use FAIL the moment a hypothesis is disproved. Keep one delegation id for one unit of work.
6. %[12]s
7. Merge with 'neil merge <branch>'. This runs %[13]s and advances local main only when the check passes. Resolve conflicts or failures and request review again when required.
8. Publish 'neil board write PATCH_SUMMARY "files=A | idea=B | evidence=C" --delegation <id>' after a merge, then continue with the next piece or retire.
9. Keep the team right-sized as work changes. When independent unclaimed work remains and 'neil recruit --status' shows free capacity, queue a concrete recruit request with 'neil recruit "<task>"'; when useful parallel work is exhausted, do not recruit. One request needs one concrete task. Neil processes queued requests promptly in order while active capacity is available, including while other turns are still running; remaining requests are decided at the round boundary. A queued request is not an acceptance. Check 'neil recruit --status' for active/free capacity and decisions. Durable context belongs on the board or in Git, not only in your checkout.
10. Retire only after finishing or explicitly handing over work: 'neil retire --reason "..."'. Retirement (including at the per-agent turn limit) ends your identity and frees capacity after the round drains. Neil never recruits a replacement automatically.

Board notes: FACT/OBSERVED/FAIL/CLAIM (max 100 chars), PATCH_SUMMARY/SUGGESTION (max 300 chars; PATCH_SUMMARY needs files= | idea= | evidence=; SUGGESTION needs change= | evidence=). Use neil board read, neil board grep "a&b|c", neil board unfold G1,G2.
Messages: neil msg send <agent-N|team> "text", neil msg inbox, neil msg ack <id>.

Do not end your turn while you can still advance your claimed work. End it when you retire or when you are blocked on a peer; unread board notes and messages wake you in a later turn.`, agentID, c.InitialAgents, c.MaxAgents, task, delegation, boardTitle, store.RenderBoardEntries(snapshot.Board, true), store.RenderMessages(snapshot.Messages), dir, cwd, head, reviewInstruction, checks, reviewSection)
}
