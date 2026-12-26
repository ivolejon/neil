package runner_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

// waitForTurnStatus is a small shell helper used by the fake adapters below.
const reviewTestHelpers = `
wait_for_file() {
  i=0
  while [ ! -e "$NEIL_RUN/$1" ]; do
    sleep 0.02
    i=$((i+1))
    if [ "$i" -gt 500 ]; then echo "timeout waiting for $1" >&2; exit 90; fi
  done
}
wait_for_turn_done() {
  i=0
  while ! grep -q '"status": "completed"' "$NEIL_RUN/turns/$1/t$2/turn.json" 2>/dev/null; do
    sleep 0.02
    i=$((i+1))
    if [ "$i" -gt 500 ]; then echo "timeout waiting for $1 turn $2" >&2; exit 91; fi
  done
}
`

func TestWakeIdleAgentForReviewWhilePeersKeepRunning(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    id=$(neil review list | awk '$2 == "branch=agent-2/work" {print $1}')
    if [ -n "$id" ]; then
      neil review approve "$id" --note "reviewed while peers were still running"
      touch "$NEIL_RUN/reviewed-by-a"
      neil retire --reason "mid-round review done"
    elif [ ! -e "$NEIL_RUN/a-done-t1" ]; then
      touch "$NEIL_RUN/a-done-t1"
    else
      touch "$NEIL_RUN/a-early-done"
    fi
    ;;
  agent-2)
    wait_for_file a-done-t1
    neil recruit "Hold a long peer turn"
    wait_for_file agent-3-started
    neil msg send agent-1 "wake for early check"
    wait_for_file a-early-done
    make_branch agent-2/work agent-2.txt
    neil review request agent-2/work --note "please review mid-round"
    touch "$NEIL_RUN/review-created"
    wait_for_file reviewed-by-a
    neil merge agent-2/work
    neil retire --reason "merged after review"
    ;;
  agent-3)
    touch "$NEIL_RUN/agent-3-started"
    wait_for_file reviewed-by-a
    neil retire --reason "long peer finished"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 3, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	// agent-3 gets a normal first turn; recruit it through agent-2's request.
	// Because initial agents are 2 and maxAgents is 3, agent-3 is recruited
	// mid-turn and stays busy. Then agent-1, which already ended its turn, must
	// wake up for the new review request without waiting for agent-2/3.
	contains(t, read(t, dir, "reviewed-by-a"), "")
	if _, err := os.Stat(filepath.Join(dir, "turns", "agent-1", "t3", "turn.json")); err != nil {
		t.Fatalf("agent-1 was not woken for the review: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "agents", "agent-4")); !os.IsNotExist(err) {
		t.Fatalf("unexpected extra agent: %v", err)
	}
	contains(t, read(t, dir, "turns/agent-1/t3/prompt.md"), "Open review request needing a reviewer", "agent-2/work")
	m := readMetrics(t, dir)
	if m.Status != "completed" || m.AgentsUsed != 3 || m.TurnsByAgent["agent-1"] != 3 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func TestNoConcurrentTurnsForSameAgent(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+`
case "$NEIL_AGENT" in
  agent-1)
    if [ -e "$NEIL_RUN/turns/agent-1/t2/turn.json" ]; then
      neil retire --reason "done"
    else
      touch "$NEIL_RUN/agent-1-first"
      i=0
      while [ "$i" -lt 200 ]; do
        n=$(cat "$NEIL_RUN/agent-1-signals" 2>/dev/null || echo 0)
        if [ "$n" -ge 3 ]; then break; fi
        sleep 0.01
        i=$((i+1))
      done
    fi
    ;;
  agent-2)
    if [ ! -e "$NEIL_RUN/agent-2-signaled" ]; then
      touch "$NEIL_RUN/agent-2-signaled"
      n=1
      while [ "$n" -le 4 ]; do
        neil board write OBSERVED "wake signal $n"
        printf '%s\n' "$n" > "$NEIL_RUN/agent-1-signals"
        n=$((n+1))
        sleep 0.03
      done
    fi
    ;;
  *) exit 12 ;;
esac`, map[string]any{"peerReview": false, "maxAgents": 2, "timeoutSeconds": 10, "runTimeoutSeconds": 20})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	// Each agent must have exactly one turn record per executed turn; the
	// runner state machine prevents launching a second goroutine for an agent
	// that is already running, even when unread notes arrive continuously.
	if m := readMetrics(t, dir); m.Status != "completed" || m.Turns != m.TurnsByAgent["agent-1"]+m.TurnsByAgent["agent-2"] {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func TestAutoReviewerFallbackAndReadOnlyPrompt(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    make_branch agent-1/work agent-1.txt
    neil review request agent-1/work --note "fallback reviewer needed"
    wait_for_file reviewed-by-auto
    neil merge agent-1/work
    neil retire --reason "merged"
    ;;
  agent-2)
    neil retire --reason "no other active agent"
    ;;
  agent-3)
    cat > "$NEIL_RUN/auto-reviewer-prompt"
    if neil claim "should fail" > "$NEIL_RUN/claim-out" 2>&1; then exit 31; fi
    if neil merge agent-1/work > "$NEIL_RUN/merge-out" 2>&1; then exit 32; fi
    if git push origin agent-1/work > "$NEIL_RUN/push-out" 2>&1; then exit 33; fi
    id=$(neil review list | awk '$2 == "branch=agent-1/work" {print $1}')
    test -n "$id"
    neil review approve "$id" --note "auto review verified"
    touch "$NEIL_RUN/reviewed-by-auto"
    neil retire --reason "auto review finished"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 3, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	contains(t, read(t, dir, "auto-reviewer-prompt"),
		"Assigned review (dedicated reviewer)", "agent-1/work", "exact head",
		"Preloaded branch diff", "agent-1.txt", "neil check", "run relevant tests",
		"The configured check is the authoritative gate", "run extra per-file tests", "approve", "changes", "retire", "do not modify",
		"do not push", "Review request: R1", "Branch: agent-1/work", "Exact head:",
		"may only review and report")
	contains(t, read(t, dir, "claim-out"), "dedicated reviewer")
	contains(t, read(t, dir, "merge-out"), "dedicated reviewer")
	if out := read(t, dir, "push-out"); out == "" {
		t.Fatal("dedicated reviewer git push did not fail")
	}
	requests, err := store.ReadRecruitRequests(dir)
	if err != nil || len(requests) != 1 || requests[0].Requester != "system" {
		t.Fatalf("auto recruit request: %+v, %v", requests, err)
	}
	decisions, err := store.ReadRecruitDecisions(dir)
	if err != nil || len(decisions) != 1 || decisions[0].Status != "accepted" || decisions[0].Agent != "agent-3" {
		t.Fatalf("auto recruit decisions: %+v, %v", decisions, err)
	}
	identities, err := store.ReadIdentities(dir)
	if err != nil {
		t.Fatal(err)
	}
	foundReviewer := false
	for _, id := range identities {
		if id.Account == "agent-3" && id.ReviewOnly && id.ReviewRequestID == "R1" {
			foundReviewer = true
		}
	}
	if !foundReviewer {
		t.Fatalf("auto reviewer identity not marked review-only: %+v", identities)
	}
	if m := readMetrics(t, dir); m.Status != "completed" || m.AgentsUsed != 3 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
	outcomes, err := store.ReadReviewerOutcomes(dir)
	if err != nil || len(outcomes) != 1 || outcomes[0].Agent != "agent-3" ||
		outcomes[0].RequestID != "R1" || outcomes[0].Branch != "agent-1/work" ||
		outcomes[0].Outcome != "submitted" || outcomes[0].Decision != "approve" || outcomes[0].Reason != "" {
		t.Fatalf("dedicated reviewer outcome = %+v, %v", outcomes, err)
	}
	reviewer, err := store.AutoReviewerFor(dir, "agent-3")
	if err != nil || reviewer == nil || reviewer.RequestID != "R1" || reviewer.Branch != "agent-1/work" || reviewer.Head == "" {
		t.Fatalf("dedicated reviewer assignment = %+v, %v", reviewer, err)
	}
}

func TestSingleInitialAgentRecruitsReviewerOnDemand(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    make_branch agent-1/work agent-1.txt
    neil review request agent-1/work --note "review on demand"
    wait_for_file reviewed-by-reviewer
    neil merge agent-1/work
    neil retire --reason "merged after review"
    ;;
  agent-2)
    id=$(neil review list | awk '$2 == "branch=agent-1/work" {print $1}')
    test -n "$id"
    neil review approve "$id" --note "review done"
    touch "$NEIL_RUN/reviewed-by-reviewer"
    neil retire --reason "review done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "initialAgents": 1, "maxAgents": 2, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	contains(t, read(t, dir, "turns/agent-2/t1/prompt.md"),
		"Assigned review (dedicated reviewer)", "agent-1/work")
	if m := readMetrics(t, dir); m.InitialAgents != 1 || m.AgentsUsed != 2 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func TestReviewerOnboardingDoesNotWakeIdleAuthor(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    if [ -e "$NEIL_RUN/turns/agent-1/t2/turn.json" ]; then
      test -e "$NEIL_RUN/reviewed-by-reviewer"
      neil merge agent-1/work
      neil retire --reason "merged after review"
    else
      make_branch agent-1/work agent-1.txt
      neil review request agent-1/work --note "review wakes me only after decision"
    fi
    ;;
  agent-2)
    id=$(neil review list | awk '$2 == "branch=agent-1/work" {print $1}')
    test -n "$id"
    touch "$NEIL_RUN/reviewed-by-reviewer"
    neil review approve "$id" --note "review done"
    neil retire --reason "review done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "initialAgents": 1, "maxAgents": 2, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	// The idle author is not woken by reviewer onboarding, and after approval
	// the runner auto-merges and retires it without a second author turn.
	if m := readMetrics(t, dir); m.Status != "completed" || m.TurnsByAgent["agent-1"] != 1 || m.AgentsUsed != 2 {
		t.Fatalf("unexpected metrics (idle author woke before review decision?): %+v", m)
	}
	if m := readMetrics(t, dir); m.Main == "" {
		t.Fatalf("approved branch was not auto-merged: %+v", m)
	}
}

func TestNoAutoReviewerWhenMaxAgentsIsFull(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    make_branch agent-2/work agent-2.txt
    neil review request agent-2/work --note "reviewed by active peer"
    touch "$NEIL_RUN/request-created"
    wait_for_file approved-by-peer
    neil merge agent-2/work
    neil retire --reason "merged"
    ;;
  agent-2)
    wait_for_file request-created
    id=$(neil review list | awk '$2 == "branch=agent-2/work" {print $1}')
    test -n "$id"
    neil review approve "$id" --note "peer reviewed"
    touch "$NEIL_RUN/approved-by-peer"
    neil retire --reason "review delivered"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 2, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	if _, err := os.Stat(filepath.Join(dir, "agents", "agent-3")); !os.IsNotExist(err) {
		t.Fatalf("auto reviewer was spawned despite full maxAgents: %v", err)
	}
	if m := readMetrics(t, dir); m.Status != "completed" || m.AgentsUsed != 2 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
	if requests, err := store.ReadRecruitRequests(dir); err != nil || len(requests) != 0 {
		t.Fatalf("auto reviewer was recruited despite full maxAgents: %+v, %v", requests, err)
	}
	if outcomes, err := store.ReadReviewerOutcomes(dir); err != nil || len(outcomes) != 0 {
		t.Fatalf("unexpected reviewer outcomes at full capacity: %+v, %v", outcomes, err)
	}
}

func TestNewHeadsOnSameBranchDoNotDuplicateAutoReviewers(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    make_branch agent-1/work agent-1.txt
    neil review request agent-1/work --note "first head"
    wait_for_file auto-started
    printf 'second\n' > second.txt
    git add second.txt
    git commit -m "second head"
    git push origin agent-1/work
    neil review request agent-1/work --note "second head"
    touch "$NEIL_RUN/second-requested"
    sleep 0.8
    test ! -e "$NEIL_RUN/agents/agent-4"
    touch "$NEIL_RUN/no-duplicate"
    neil retire --reason "dedupe verified"
    ;;
  agent-2)
    neil retire --reason "no other active agent"
    ;;
  agent-3)
    touch "$NEIL_RUN/auto-started"
    wait_for_file second-requested
    # The reviewer may not approve the superseded first head.
    id=$(neil review list | awk '$2 == "branch=agent-1/work" {print $1}')
    if [ -n "$id" ]; then
      if neil review approve "$id" --note "should be superseded" > "$NEIL_RUN/stale-out" 2>&1; then
        # The review list only shows the latest head; approving that is not a
        # duplicate reviewer. Record that the old head was not used.
        :
      fi
    fi
    neil retire --reason "auto reviewer done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 4, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	contains(t, read(t, dir, "turns/agent-1/t1/stdout.txt"), "requested")
	requests, err := store.ReadRecruitRequests(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) != 1 {
		t.Fatalf("expected exactly one auto-reviewer recruit request, got %+v", requests)
	}
	if _, err := os.Stat(filepath.Join(dir, "agents", "agent-4")); !os.IsNotExist(err) {
		t.Fatalf("duplicate auto reviewer exists: %v", err)
	}
	if m := readMetrics(t, dir); m.AgentsUsed != 3 {
		t.Fatalf("unexpected agent count: %+v", m)
	}
}

func TestAutoReviewerRecruitedAgainAfterChangesRequested(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    if [ ! -e "$NEIL_RUN/a1-requested" ]; then
      make_branch agent-1/work agent-1.txt
      neil review request agent-1/work --note "first head" > /dev/null
      touch "$NEIL_RUN/a1-requested"
    else
      printf 'second\n' > second.txt
      git add second.txt
      git commit -m "second head"
      git push origin agent-1/work
      neil review request agent-1/work --note "second head" > /dev/null
    fi
    ;;
  agent-2)
    id=$(neil review list | awk '$2 == "branch=agent-1/work" {print $1}')
    test -n "$id"
    neil review changes "$id" --note "add second file"
    neil retire --reason "changes requested"
    ;;
  agent-3)
    id=$(neil review list | awk '$2 == "branch=agent-1/work" {print $1}')
    test -n "$id"
    neil review approve "$id" --note "second head approved"
    neil retire --reason "second review done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "initialAgents": 1, "maxAgents": 3, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	if m := readMetrics(t, dir); m.Status != "completed" || m.AgentsUsed != 3 || m.TurnsByAgent["agent-1"] != 2 || m.Main == f.base {
		t.Fatalf("unexpected metrics after re-review: %+v", m)
	}
	contains(t, read(t, dir, "implementation.patch"), "agent-1.txt", "second.txt")
	outcomes, err := store.ReadReviewerOutcomes(dir)
	if err != nil || len(outcomes) != 2 {
		t.Fatalf("reviewer outcomes = %+v, %v", outcomes, err)
	}
	f.sourceUntouched()
}

func TestReviewSchedulerHandlesRapidReviewWritesWithRaceDetector(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+`
case "$NEIL_AGENT" in
  agent-1)
    i=0
    while [ "$i" -lt 15 ]; do
      neil board write OBSERVED "rapid note $i" >/dev/null
      i=$((i+1))
    done
    neil retire --reason "rapid writes done"
    ;;
  agent-2)
    i=0
    while [ "$i" -lt 15 ]; do
      neil msg send team "rapid message $i" >/dev/null
      i=$((i+1))
    done
    neil retire --reason "rapid messages done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 4, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	if m := readMetrics(t, dir); m.Status != "completed" {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func TestReviewSchedulerDeduplicatesQuickRequests(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    make_branch agent-1/work agent-1.txt
    neil review request agent-1/work --note "first"
    neil review request agent-1/work --note "duplicate same head"
    wait_for_file auto-started
    touch "$NEIL_RUN/both-requested"
    sleep 0.4
    test ! -e "$NEIL_RUN/agents/agent-4"
    neil retire --reason "requests deduped"
    ;;
  agent-2)
    neil retire --reason "no other active"
    ;;
  agent-3)
    touch "$NEIL_RUN/auto-started"
    wait_for_file both-requested
    neil retire --reason "done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 4, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	if _, err := os.Stat(filepath.Join(dir, "agents", "agent-4")); !os.IsNotExist(err) {
		t.Fatalf("duplicate auto reviewer exists: %v", err)
	}
	if m := readMetrics(t, dir); m.AgentsUsed != 3 {
		t.Fatalf("unexpected agent count: %+v", m)
	}
}

func TestExistingActiveReviewerHandlingSuppressesDedicatedReviewer(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    if [ ! -e "$NEIL_RUN/a1-ready" ]; then
      wait_for_file peer-discovered
      sleep 0.4
      make_branch agent-1/work agent-1.txt
      neil review request agent-1/work --note "peer is already reviewing"
      touch "$NEIL_RUN/request-created"
      touch "$NEIL_RUN/a1-ready"
    fi
    wait_for_file reviewed-by-peer
    sleep 0.2
    test ! -e "$NEIL_RUN/agents/agent-3"
    neil retire --reason "peer review delivered"
    ;;
  agent-2)
    if [ ! -e "$NEIL_RUN/peer-discovered" ]; then
      touch "$NEIL_RUN/peer-discovered"
      exit 0
    fi
    # This turn carries the dispatched review notice. Hold longer than the
    # busy grace and verify that no dedicated reviewer is recruited.
    sleep 1.3
    id=$(neil review list | awk '$2 == "branch=agent-1/work" {print $1}')
    test -n "$id"
    neil review approve "$id" --note "existing active agent reviewed"
    touch "$NEIL_RUN/reviewed-by-peer"
    test ! -e "$NEIL_RUN/agents/agent-4"
    neil retire --reason "review complete"
    ;;
  *) echo "dedicated reviewer should not have been recruited" >&2; exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 4, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	if _, err := os.Stat(filepath.Join(dir, "agents", "agent-3")); !os.IsNotExist(err) {
		t.Fatalf("redundant dedicated reviewer was created: %v", err)
	}
	if requests, err := store.ReadRecruitRequests(dir); err != nil || len(requests) != 0 {
		t.Fatalf("unexpected auto-recruit requests: %+v, %v", requests, err)
	}
	events, err := store.ReadEvents(dir)
	if err != nil {
		t.Fatal(err)
	}
	reviews := 0
	for _, event := range events {
		if event.Type == "review.responded" {
			reviews++
		}
		if event.Type == "review.auto_recruited" {
			t.Fatalf("redundant auto reviewer event: %+v", event)
		}
	}
	if reviews != 1 {
		t.Fatalf("expected exactly one peer review response, got %d", reviews)
	}
}

func TestDedicatedReviewerSkipsSupersededRequestBeforeTurn(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    make_branch agent-1/work agent-1.txt
    wait_for_file peer-retired
    neil review request agent-1/work --note "first head"
    touch "$NEIL_RUN/request-created"
    i=0
    while [ ! -d "$NEIL_RUN/agents/agent-3" ]; do
      sleep 0.02
      i=$((i+1))
      if [ "$i" -gt 500 ]; then echo "no dedicated reviewer queued" >&2; exit 20; fi
    done
    printf 'second\n' > second.txt
    git add second.txt
    git commit -m "second head"
    git push origin agent-1/work
    neil review request agent-1/work --note "second head"
    i=0
    while [ ! -e "$NEIL_RUN/shared/auto-reviewer-outcomes.jsonl" ]; do
      sleep 0.02
      i=$((i+1))
      if [ "$i" -gt 500 ]; then echo "no reviewer outcome recorded" >&2; exit 21; fi
    done
    neil retire --reason "superseded request skipped"
    ;;
  agent-2)
    neil retire --reason "no peer available"
    touch "$NEIL_RUN/peer-retired"
    ;;
  *) echo "dedicated reviewer ran despite superseded request" >&2; exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 4, "maxTurnsPerAgent": 4,
		"wakeStaggerSeconds": 1.5, "timeoutSeconds": 15, "runTimeoutSeconds": 25,
		"output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	requests, err := store.ReadRecruitRequests(dir)
	if err != nil || len(requests) != 1 || requests[0].Requester != "system" {
		t.Fatalf("expected one dedicated recruit request, got %+v, %v", requests, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "turns", "agent-3", "t1", "turn.json")); !os.IsNotExist(err) {
		t.Fatalf("dedicated reviewer started a turn for a superseded request: %v", err)
	}
	outcomes, err := store.ReadReviewerOutcomes(dir)
	if err != nil || len(outcomes) != 1 || outcomes[0].Agent != "agent-3" ||
		outcomes[0].Outcome != "skipped" || outcomes[0].Reason != "superseded" {
		t.Fatalf("skipped reviewer outcome = %+v, %v", outcomes, err)
	}
	identity, err := store.GetIdentity(dir, "agent-3")
	if err != nil || identity == nil || identity.Status != "retired" {
		t.Fatalf("skipped dedicated reviewer was not retired: %+v, %v", identity, err)
	}
	if events, err := readEventsByType(dir, "review.responded"); err != nil || len(events) != 0 {
		t.Fatalf("unexpected duplicate review response: %+v, %v", events, err)
	}
}

func TestBusyActivePeerPreventsDedicatedReviewer(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    wait_for_file peer-busy
    make_branch agent-1/work agent-1.txt
    neil review request agent-1/work --note "busy peer should get priority"
    touch "$NEIL_RUN/request-created"
    sleep 1.2
    test ! -e "$NEIL_RUN/agents/agent-3" || { echo "dedicated reviewer started while peer was active" >&2; exit 31; }
    wait_for_file reviewed-by-peer
    neil merge agent-1/work
    neil retire --reason "reviewed by active peer"
    ;;
  agent-2)
    touch "$NEIL_RUN/peer-busy"
    wait_for_file request-created
    sleep 1.5
    id=$(neil review list | awk '$2 == "branch=agent-1/work" {print $1}')
    test -n "$id"
    neil review approve "$id" --note "busy peer reviewed"
    touch "$NEIL_RUN/reviewed-by-peer"
    neil retire --reason "review complete"
    ;;
  *) echo "dedicated reviewer should not have been recruited" >&2; exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 3, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	if _, err := os.Stat(filepath.Join(dir, "agents", "agent-3")); !os.IsNotExist(err) {
		t.Fatalf("dedicated reviewer was recruited while an active peer still existed: %v", err)
	}
	if requests, err := store.ReadRecruitRequests(dir); err != nil || len(requests) != 0 {
		t.Fatalf("unexpected recruit requests: %+v, %v", requests, err)
	}
	if m := readMetrics(t, dir); m.Status != "completed" || m.AgentsUsed != 2 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func TestDedicatedReviewerStopsWhenRequestResolvedMidTurn(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    make_branch agent-1/work agent-1.txt
    neil review request agent-1/work --note "resolve while dedicated reviewer runs"
    touch "$NEIL_RUN/request-created"
    wait_for_file peer-retired
    wait_for_file agent-3-started
    neil recruit "Review and approve the open R1 request for agent-1/work"
    wait_for_file reviewed-by-peer
    neil merge agent-1/work
    neil retire --reason "resolved while dedicated reviewer ran"
    ;;
  agent-2)
    touch "$NEIL_RUN/peer-retired"
    neil retire --reason "no peer available"
    ;;
  agent-3)
    touch "$NEIL_RUN/agent-3-started"
    sleep 8
    ;;
  agent-4)
    id=$(neil review list | awk '$2 == "branch=agent-1/work" {print $1}')
    test -n "$id"
    neil review approve "$id" --note "peer resolved mid-turn"
    touch "$NEIL_RUN/reviewed-by-peer"
    neil retire --reason "review complete"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 4, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 12, "runTimeoutSeconds": 25, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	outcomes, err := store.ReadReviewerOutcomes(dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, outcome := range outcomes {
		if outcome.Agent == "agent-3" {
			found = true
			if outcome.Outcome != "skipped" || outcome.Reason != "resolved" {
				t.Fatalf("unexpected dedicated reviewer outcome: %+v", outcome)
			}
		}
	}
	if !found {
		t.Fatalf("missing dedicated reviewer outcome: %+v", outcomes)
	}
	var turn struct {
		Status     string `json:"status"`
		DurationMs int64  `json:"durationMs"`
	}
	if err := json.Unmarshal([]byte(read(t, dir, "turns/agent-3/t1/turn.json")), &turn); err != nil {
		t.Fatal(err)
	}
	if turn.Status != "stopped" || turn.DurationMs >= 5000 {
		t.Fatalf("dedicated reviewer was not stopped promptly: %+v", turn)
	}
	if m := readMetrics(t, dir); m.Status != "completed" {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func readEventsByType(dir, typ string) ([]store.Event, error) {
	events, err := store.ReadEvents(dir)
	if err != nil {
		return nil, err
	}
	var matched []store.Event
	for _, event := range events {
		if event.Type == typ {
			matched = append(matched, event)
		}
	}
	return matched, nil
}

var _ = fmt.Sprintf
var _ = strings.Contains
var _ = time.Second
