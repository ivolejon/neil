package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestStableIdentityAndFreshCursor(t *testing.T) {
	dir := fixture(t)
	for _, id := range []string{"", "agent-01", "agent-0", "agent-+1", "agent-1/../agent-2", "worker1"} {
		if err := OnboardAgent(dir, id); err == nil {
			t.Errorf("unexpectedly accepted %q", id)
		}
	}
	if err := OnboardAgent(dir, "agent-1"); err != nil {
		t.Fatal(err)
	}
	id, err := GetIdentity(dir, "agent-1")
	if err != nil || id == nil || id.Slot != "agent-1" || id.Account != "agent-1" || id.Generation != 0 || id.Status != "active" {
		t.Fatalf("identity = %+v, %v", id, err)
	}
	data, err := os.ReadFile(RunPaths(dir).Identities)
	if err != nil || strings.Contains(string(data), "generation") {
		t.Fatalf("stable identity must not include generation: %s (%v)", data, err)
	}
	if _, err := AppendAgentMessage(dir, "agent-1", "team", "previous broadcast"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := RetireIdentity(dir, "agent-1", "agent-1", "done"); err != nil {
		t.Fatal(err)
	}
	if err := OnboardAgent(dir, "agent-1"); err == nil || !strings.Contains(err.Error(), "cannot be reused") {
		t.Fatalf("reused a retired ID: %v", err)
	}
	if err := OnboardAgent(dir, "agent-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(RunPaths(dir).Cursors, "agent-2.json")); err != nil {
		t.Fatal(err)
	}
	snapshot, err := SnapshotForSlot(dir, "agent-2", "agent-2", true)
	if err != nil || len(snapshot.Messages) != 0 || snapshot.NextCursor.MessageSeq != 1 || len(snapshot.Board) != 2 {
		t.Fatalf("fresh snapshot = %+v, %v", snapshot, err)
	}
}

func TestConcurrentRecruitQueueAndTerminalDecisions(t *testing.T) {
	dir := fixture(t)
	for _, id := range []string{"agent-1", "agent-2"} {
		if err := OnboardAgent(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ requester, task, want string }{
		{"agent-3", "valid task", "unknown agent"},
		{"agent-1", " ", "must not be empty"},
		{"agent-1", strings.Repeat("é", 2001), "at most 4000 bytes"},
		{"agent-1", "validate\x00 tests", "without NUL"},
		{"agent-1", "\xff invalid UTF-8", "without NUL"},
	} {
		if _, err := AppendRecruitRequest(dir, tc.requester, tc.task); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("invalid request: got %v, want %q", err, tc.want)
		}
	}
	const count = 30
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := AppendRecruitRequest(dir, fmt.Sprintf("agent-%d", i%2+1), fmt.Sprintf("  check error handling case %d  ", i)); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	requests, err := ReadRecruitRequests(dir)
	if err != nil || len(requests) != count {
		t.Fatalf("queue len %d, %v", len(requests), err)
	}
	tasks := make(map[string]bool, count)
	for i, request := range requests {
		if request.Seq != i+1 || request.ID != fmt.Sprintf("RQ%d", i+1) || !strings.HasPrefix(request.Task, "check error handling case ") || strings.TrimSpace(request.Task) != request.Task || !ValidAgentID(request.Requester) {
			t.Errorf("request %d = %+v", i, request)
		}
		tasks[request.Task] = true
		if _, err := time.Parse(time.RFC3339Nano, request.CreatedAt); err != nil {
			t.Error(err)
		}
	}
	if len(tasks) != count {
		t.Errorf("distinct tasks = %d, want %d", len(tasks), count)
	}

	// Concurrent duplicates serialize on the lifecycle lock: exactly one wins.
	var dupWG sync.WaitGroup
	var dupAccepted atomic.Int32
	var dupRejected atomic.Int32
	for i := 0; i < 20; i++ {
		dupWG.Add(1)
		go func(i int) {
			defer dupWG.Done()
			_, err := AppendRecruitRequest(dir, fmt.Sprintf("agent-%d", i%2+1), "Duplicate concurrent task")
			switch {
			case err == nil:
				dupAccepted.Add(1)
			case strings.Contains(err.Error(), "duplicate recruit request"):
				dupRejected.Add(1)
			default:
				t.Error(err)
			}
		}(i)
	}
	dupWG.Wait()
	if dupAccepted.Load() != 1 || dupRejected.Load() != 19 {
		t.Fatalf("concurrent duplicates accepted=%d rejected=%d, want 1/19", dupAccepted.Load(), dupRejected.Load())
	}
	if requests, err = ReadRecruitRequests(dir); err != nil || len(requests) != count+1 || requests[count].Task != "Duplicate concurrent task" {
		t.Fatalf("queue after duplicate rejection = %d entries, %v", len(requests), err)
	}
	requester := requests[0].Requester
	if _, _, err := RetireIdentity(dir, requester, requester, "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendRecruitRequest(dir, requester, "request after retirement"); err == nil || !strings.Contains(err.Error(), "has retired") {
		t.Fatalf("retired requester was not rejected: %v", err)
	}
	accepted := RecruitDecision{RequestID: requests[0].ID, Status: "accepted", Agent: "agent-3"}
	rejected := RecruitDecision{RequestID: requests[1].ID, Status: "rejected", Reason: "budget exhausted"}
	for _, decision := range []RecruitDecision{accepted, rejected} {
		if err := AppendRecruitDecision(dir, decision); err != nil {
			t.Fatal(err)
		}
	}
	if err := AppendRecruitDecision(dir, accepted); err == nil || !strings.Contains(err.Error(), "already has a decision") {
		t.Fatalf("duplicate outcome was not rejected: %v", err)
	}
	decisions, err := ReadRecruitDecisions(dir)
	if err != nil || len(decisions) != 2 {
		t.Fatalf("decisions = %+v, %v", decisions, err)
	}
	for i, want := range []RecruitDecision{accepted, rejected} {
		got := decisions[i]
		if _, err := time.Parse(time.RFC3339Nano, got.CreatedAt); err != nil {
			t.Error(err)
		}
		got.CreatedAt = ""
		if got != want {
			t.Errorf("decision %d = %+v, want %+v", i, got, want)
		}
	}
}
