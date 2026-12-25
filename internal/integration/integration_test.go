package integration

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ivolejon/neil/internal/gitutil"
	"github.com/ivolejon/neil/internal/store"
)

const branch = "worker1/change"

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitutil.Run(context.Background(), dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func fixture(t *testing.T) (runDir, source, worker, base string) {
	t.Helper()
	source = t.TempDir()
	git(t, source, "init", "-b", "main")
	git(t, source, "-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "base")
	base = git(t, source, "rev-parse", "HEAD")
	runDir = t.TempDir()
	paths, err := store.EnsureSharedLayout(runDir)
	if err != nil {
		t.Fatal(err)
	}
	git(t, runDir, "clone", "--bare", source, paths.TeamGit)
	worker = filepath.Join(runDir, "worker")
	git(t, runDir, "clone", paths.TeamGit, worker)
	git(t, worker, "config", "user.name", "worker1-g1")
	git(t, worker, "config", "user.email", "worker1-g1@example.com")
	git(t, worker, "config", "commit.gpgsign", "false")
	git(t, worker, "checkout", "-b", branch)
	commitFile(t, worker, "candidate.txt", "change\n")
	return runDir, source, worker, base
}

func commitFile(t *testing.T, worker, name, text string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(worker, name), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	git(t, worker, "add", "--", name)
	git(t, worker, "commit", "-m", "update "+name)
	git(t, worker, "push", "origin", "HEAD")
	return git(t, worker, "rev-parse", "HEAD")
}

func containsError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func containsResult(t *testing.T, got string, err error, want string) {
	t.Helper()
	if err != nil || !strings.Contains(got, want) {
		t.Fatalf("result = %q, err = %v, want %q", got, err, want)
	}
}

func TestReviewApprovalWithdrawalAndStaleHead(t *testing.T) {
	runDir, _, worker, _ := fixture(t)
	result, err := Request(runDir, worker, "worker1", "worker1-g1", branch, "please review")
	containsResult(t, result, err, "requested R1")
	_, err = Respond(runDir, worker, "worker1", "worker1-g1", "R1", "approve", "")
	containsError(t, err, "cannot review your own branch")
	_, err = Respond(runDir, worker, "worker2", "worker2-g1", "R1", "changes", "  ")
	containsError(t, err, "requesting changes requires --note")
	result, err = Respond(runDir, worker, "worker2", "worker2-g1", "R1", "approve", "looks good")
	containsResult(t, result, err, "approved R1")
	result, err = List(runDir)
	containsResult(t, result, err, "status=approved approvals=worker2-g1")
	result, err = Respond(runDir, worker, "worker2", "worker2-g1", "R1", "changes", "needs tests")
	containsResult(t, result, err, "changes requested R1")
	result, err = Show(runDir, "R1")
	containsResult(t, result, err, "approvers: -\nchanges requested: worker2-g1 (needs tests)")
	_, err = Merge(runDir, worker, "worker1", "worker1-g1", branch, true, "")
	containsError(t, err, "needs an approval from another worker")

	head := commitFile(t, worker, "test.txt", "tests\n")
	_, err = Respond(runDir, worker, "worker2", "worker2-g1", "R1", "approve", "")
	containsError(t, err, "head changed")
	_, err = Merge(runDir, worker, "worker1", "worker1-g1", branch, true, "")
	containsError(t, err, "head changed")
	result, err = Request(runDir, worker, "worker1", "worker1-g1", branch, "new head")
	containsResult(t, result, err, "requested R2 "+branch+" at "+head)
	result, err = List(runDir)
	containsResult(t, result, err, "R2 branch=")
	if strings.Contains(result, "R1 branch=") {
		t.Fatalf("superseded request still listed: %q", result)
	}
	result, err = Respond(runDir, worker, "worker2", "worker2-g1", "R2", "approve", "")
	containsResult(t, result, err, "approved R2")
	result, err = Merge(runDir, worker, "worker1", "worker1-g1", branch, true, "")
	containsResult(t, result, err, "merged "+branch)
	result, err = Show(runDir, "R2")
	containsResult(t, result, err, "merged commit="+head)
	_, err = Merge(runDir, worker, "worker1", "worker1-g1", branch, true, "")
	containsError(t, err, "already merged")
	if open, err := HasOpenReviews(runDir); err != nil || open {
		t.Fatalf("HasOpenReviews = %t, %v; want false, nil", open, err)
	}
	messages, err := store.ReadMessages(runDir)
	if err != nil || len(messages) != 5 || messages[0].To != "team" || messages[1].To != "worker1" {
		t.Fatalf("review notifications = %+v, %v", messages, err)
	}
}

func TestMergeRequiresPeerApprovalAndPassingChecks(t *testing.T) {
	runDir, source, worker, base := fixture(t)
	team := store.RunPaths(runDir).TeamGit
	_, err := Merge(runDir, worker, "worker1", "worker1-g1", branch, true, "")
	containsError(t, err, "no review request")
	result, err := Request(runDir, worker, "worker1", "worker1-g1", branch, "")
	containsResult(t, result, err, "requested R1")
	result, err = Respond(runDir, worker, "worker2", "worker2-g1", "R1", "approve", "")
	containsResult(t, result, err, "approved R1")
	_, err = Merge(runDir, worker, "worker1", "worker1-g1", branch, true, "echo denied >&2; exit 1")
	containsError(t, err, "checks failed")
	containsError(t, err, "denied")
	if head := git(t, team, "rev-parse", "refs/heads/main"); head != base {
		t.Fatalf("failing checks advanced main: %s vs %s", head, base)
	}
	result, err = Merge(runDir, worker, "worker1", "worker1-g1", branch, true, "test -f candidate.txt && printf 'checked\\n'")
	containsResult(t, result, err, "\nchecked")
	if got := git(t, team, "show", "refs/heads/main:candidate.txt"); got != "change" {
		t.Fatalf("integrated candidate contents = %q", got)
	}
	if head := git(t, source, "rev-parse", "HEAD"); head != base {
		t.Fatalf("source HEAD changed to %s", head)
	}
	if matches, err := filepath.Glob(filepath.Join(runDir, "merge-*")); err != nil || len(matches) != 0 {
		t.Fatalf("temporary merge checkouts remain: %v, %v", matches, err)
	}
}

func TestMergeRechecksApprovalAfterChecks(t *testing.T) {
	runDir, _, worker, base := fixture(t)
	team := store.RunPaths(runDir).TeamGit
	result, err := Request(runDir, worker, "worker1", "worker1-g1", branch, "")
	containsResult(t, result, err, "requested R1")
	result, err = Respond(runDir, worker, "worker2", "worker2-g1", "R1", "approve", "")
	containsResult(t, result, err, "approved R1")

	started := filepath.Join(runDir, "checks-started")
	finish := filepath.Join(runDir, "checks-finish")
	t.Setenv("TEST_CHECK_STARTED", started)
	t.Setenv("TEST_CHECK_FINISH", finish)
	done := make(chan error, 1)
	go func() {
		_, err := Merge(runDir, worker, "worker1", "worker1-g1", branch, true, `
			touch "$TEST_CHECK_STARTED" || exit 1
			i=0
			while [ ! -f "$TEST_CHECK_FINISH" ]; do
				[ "$i" -lt 100 ] || exit 1
				i=$((i + 1))
				sleep 0.1
			done`)
		done <- err
	}()
	t.Cleanup(func() {
		_ = os.WriteFile(finish, nil, 0600)
		<-done
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("checks did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	result, err = Respond(runDir, worker, "worker2", "worker2-g1", "R1", "changes", "approval withdrawn")
	containsResult(t, result, err, "changes requested R1")
	if err := os.WriteFile(finish, nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		done <- err // Cleanup also waits for completion on failure paths.
		containsError(t, err, "needs an approval from another worker")
	case <-time.After(5 * time.Second):
		t.Fatal("merge did not return after checks finished")
	}
	if head := git(t, team, "rev-parse", "refs/heads/main"); head != base {
		t.Fatalf("withdrawn approval advanced main: %s vs %s", head, base)
	}
}

func TestMergeWithoutPeerReviewAndConflict(t *testing.T) {
	runDir, _, worker, base := fixture(t)
	team := store.RunPaths(runDir).TeamGit
	result, err := Merge(runDir, worker, "worker1", "worker1-g1", branch, false, "")
	containsResult(t, result, err, "merged "+branch)
	main := git(t, team, "rev-parse", "refs/heads/main")
	events, err := readEvents(runDir)
	if err != nil || len(events) != 1 || events[0].Kind != "merged" || events[0].Commit != main {
		t.Fatalf("merge events = %+v, %v", events, err)
	}
	git(t, worker, "checkout", "-b", "worker1/conflict", base)
	commitFile(t, worker, "candidate.txt", "different\n")
	_, err = Merge(runDir, worker, "worker1", "worker1-g1", "worker1/conflict", false, "")
	containsError(t, err, "merge conflict")
	if head := git(t, team, "rev-parse", "refs/heads/main"); head != main {
		t.Fatalf("conflict advanced main: %s vs %s", head, main)
	}
}

func TestAutoReviewerMayOnlyAnswerAssignedRequestAndHead(t *testing.T) {
	runDir, _, worker, _ := fixture(t)
	result, err := Request(runDir, worker, "worker1", "worker1-g1", branch, "first request")
	containsResult(t, result, err, "requested R1")
	req, ok := lookup(mustReadEvents(t, runDir), "request", "R1")
	if !ok {
		t.Fatal("R1 not found")
	}
	if err := store.AppendAutoReviewer(runDir, store.AutoReviewer{
		Agent: "agent-9", RequestID: "R1", Branch: req.Branch, Head: req.Head,
	}); err != nil {
		t.Fatal(err)
	}
	// The assignment allows exactly this request at this head.
	result, err = Respond(runDir, worker, "agent-9", "agent-9", "R1", "approve", "verified assigned head")
	containsResult(t, result, err, "approved R1")
	outcomes, err := store.ReadReviewerOutcomes(runDir)
	if err != nil || len(outcomes) != 1 || outcomes[0].Agent != "agent-9" || outcomes[0].RequestID != "R1" ||
		outcomes[0].Outcome != "submitted" || outcomes[0].Decision != "approve" || outcomes[0].Reason != "" {
		t.Fatalf("auto reviewer outcome = %+v, %v", outcomes, err)
	}
	// A dedicated reviewer records one terminal outcome per assignment.
	_, err = Respond(runDir, worker, "agent-9", "agent-9", "R1", "approve", "second decision")
	containsError(t, err, "already recorded an outcome")

	// A second branch/request cannot be reviewed by that dedicated reviewer.
	head2 := commitFile(t, worker, "second.txt", "second\n")
	result, err = Request(runDir, worker, "worker1", "worker1-g1", branch, "second request")
	containsResult(t, result, err, "requested R2 "+branch+" at "+head2)
	_, err = Respond(runDir, worker, "agent-9", "agent-9", "R2", "approve", "wrong request")
	containsError(t, err, "may only review assigned request R1")
	// The earlier head is superseded and can no longer be approved.
	_, err = Respond(runDir, worker, "agent-9", "agent-9", "R1", "approve", "stale head")
	containsError(t, err, "superseded")
}

func TestDedicatedReviewerCannotDuplicateDecisionForResolvedHead(t *testing.T) {
	runDir, _, worker, _ := fixture(t)
	result, err := Request(runDir, worker, "worker1", "worker1-g1", branch, "review")
	containsResult(t, result, err, "requested R1")
	req, ok := lookup(mustReadEvents(t, runDir), "request", "R1")
	if !ok {
		t.Fatal("R1 not found")
	}
	if err := store.AppendAutoReviewer(runDir, store.AutoReviewer{
		Agent: "agent-9", RequestID: "R1", Branch: req.Branch, Head: req.Head,
	}); err != nil {
		t.Fatal(err)
	}
	result, err = Respond(runDir, worker, "worker2", "worker2-g1", "R1", "approve", "peer approved first")
	containsResult(t, result, err, "approved R1")
	_, err = Respond(runDir, worker, "agent-9", "agent-9", "R1", "approve", "duplicate policy")
	containsError(t, err, "already resolved by worker2-g1")
	events := mustReadEvents(t, runDir)
	decisions := 0
	for _, e := range events {
		if e.Kind == "review" && e.RequestID == "R1" {
			decisions++
		}
	}
	if decisions != 1 {
		t.Fatalf("dedicated reviewer added a duplicate decision: %+v", events)
	}
	if outcomes, err := store.ReadReviewerOutcomes(runDir); err != nil || len(outcomes) != 0 {
		t.Fatalf("dedicated reviewer recorded an outcome after rejection: %+v, %v", outcomes, err)
	}
}

func TestRequestActionabilityStates(t *testing.T) {
	runDir, _, worker, _ := fixture(t)
	result, err := Request(runDir, worker, "worker1", "worker1-g1", branch, "review me")
	containsResult(t, result, err, "requested R1")
	req, ok := lookup(mustReadEvents(t, runDir), "request", "R1")
	if !ok {
		t.Fatal("R1 not found")
	}
	if actionable, reason, err := RequestState(runDir, "R1", branch, req.Head); err != nil || !actionable || reason != "" {
		t.Fatalf("open request state = %t %q %v", actionable, reason, err)
	}
	if actionable, reason, err := RequestActionable(runDir, worker, "R1", branch, req.Head); err != nil || !actionable || reason != "" {
		t.Fatalf("open request with remote = %t %q %v", actionable, reason, err)
	}
	if actionable, reason, err := RequestActionable(runDir, worker, "R1", branch, "wrong-head"); err != nil || actionable || reason != "unavailable" {
		t.Fatalf("mismatched assignment = %t %q %v", actionable, reason, err)
	}

	// A moved remote head without a new request supersedes the assignment.
	moved := commitFile(t, worker, "moved.txt", "new head\n")
	if actionable, reason, err := RequestActionable(runDir, worker, "R1", branch, req.Head); err != nil || actionable || reason != "superseded" {
		t.Fatalf("moved head = %t %q %v (head %s)", actionable, reason, err, moved)
	}
	if actionable, reason, err := RequestState(runDir, "R1", branch, req.Head); err != nil || !actionable {
		t.Fatalf("event-only state before new request = %t %q %v", actionable, reason, err)
	}
	result, err = Request(runDir, worker, "worker1", "worker1-g1", branch, "new head")
	containsResult(t, result, err, "requested R2")
	if actionable, reason, err := RequestState(runDir, "R1", branch, req.Head); err != nil || actionable || reason != "superseded" {
		t.Fatalf("superseded request = %t %q %v", actionable, reason, err)
	}
	result, err = Respond(runDir, worker, "worker2", "worker2-g1", "R2", "approve", "ok")
	containsResult(t, result, err, "approved R2")
	req2, ok := lookup(mustReadEvents(t, runDir), "request", "R2")
	if !ok {
		t.Fatal("R2 not found")
	}
	if actionable, reason, err := RequestState(runDir, "R2", branch, req2.Head); err != nil || actionable || reason != "resolved" {
		t.Fatalf("approved request = %t %q %v", actionable, reason, err)
	}
	if actionable, reason, err := RequestState(runDir, "R99", branch, req2.Head); err != nil || actionable || reason != "unavailable" {
		t.Fatalf("unknown request = %t %q %v", actionable, reason, err)
	}
}

func mustReadEvents(t *testing.T, runDir string) []event {
	t.Helper()
	events, err := readEvents(runDir)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func TestMergeReusesPassingCheckForExactTree(t *testing.T) {
	runDir, _, worker, _ := fixture(t)
	checks := `printf x >> "` + filepath.Join(runDir, "check-count") + `"; test -f candidate.txt`
	result, err := Request(runDir, worker, "agent-1", "agent-1", branch, "cached check")
	containsResult(t, result, err, "requested R1")
	result, err = Respond(runDir, worker, "agent-2", "agent-2", "R1", "approve", "ok")
	containsResult(t, result, err, "approved R1")
	head := git(t, worker, "rev-parse", "HEAD")
	tree := git(t, worker, "rev-parse", "HEAD^{tree}")
	if err := store.AppendPassingCheck(runDir, store.CheckResult{Tree: tree, Head: head, Agent: "agent-1", Checks: checks}); err != nil {
		t.Fatal(err)
	}
	merged, err := MergeWithResult(runDir, worker, "agent-1", "agent-1", branch, true, checks)
	if err != nil {
		t.Fatal(err)
	}
	if !merged.CheckCached || merged.CheckMs != 0 {
		t.Fatalf("merge did not reuse cached check: %+v", merged)
	}
	if data, err := os.ReadFile(filepath.Join(runDir, "check-count")); err == nil {
		t.Fatalf("cached check command ran anyway: %q", data)
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	events, err := store.ReadEvents(runDir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range events {
		if event.Type != "merge.completed" {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload["checkCached"] != true {
			t.Fatalf("merge.completed missing checkCached: %v", payload)
		}
		found = true
	}
	if !found {
		t.Fatal("missing merge.completed event")
	}
}
