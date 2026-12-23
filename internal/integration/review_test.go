package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/ivolejon/neil/internal/store"
)

func writeReviewEvents(t *testing.T, runDir string, entries ...event) {
	t.Helper()
	if _, err := store.EnsureSharedLayout(runDir); err != nil {
		t.Fatal(err)
	}
	err := store.WithLock(runDir, "reviews", func() error {
		current, err := readEvents(runDir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := appendEvent(runDir, current, e); err != nil {
				return err
			}
			current = append(current, e)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func openByID(t *testing.T, runDir string) map[string]OpenRequest {
	t.Helper()
	open, err := OpenRequests(runDir)
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]OpenRequest, len(open))
	for _, req := range open {
		if _, dup := byID[req.ID]; dup {
			t.Fatalf("duplicate open request %s: %+v", req.ID, open)
		}
		byID[req.ID] = req
	}
	return byID
}

func TestOpenRequestsEmptyAndMalformed(t *testing.T) {
	runDir := t.TempDir()
	open, err := OpenRequests(runDir)
	if err != nil || len(open) != 0 {
		t.Fatalf("OpenRequests(empty) = %+v, %v; want empty, nil", open, err)
	}

	if _, err := store.EnsureSharedLayout(runDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.RunPaths(runDir).Reviews, []byte("{not json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenRequests(runDir); err == nil {
		t.Fatal("OpenRequests accepted malformed review log")
	}
}

func TestOpenRequestsLatestPerBranchAndDecisions(t *testing.T) {
	runDir := t.TempDir()
	writeReviewEvents(t, runDir,
		event{Kind: "request", ID: "R1", Branch: "worker1/a", Head: "aaa", AuthorSlot: "worker1", AuthorAccount: "worker1-g1"},
		event{Kind: "request", ID: "R2", Branch: "worker2/b", Head: "bbb", AuthorSlot: "worker2", AuthorAccount: "worker2-g2"},
		event{Kind: "request", ID: "R3", Branch: "worker1/a", Head: "ccc", AuthorSlot: "worker1", AuthorAccount: "worker1-g1"},
	)

	byID := openByID(t, runDir)
	if len(byID) != 2 {
		t.Fatalf("open requests = %+v; want R2 and R3", byID)
	}
	if _, ok := byID["R1"]; ok {
		t.Fatal("superseded R1 is still open")
	}
	got := byID["R3"]
	want := OpenRequest{ID: "R3", Branch: "worker1/a", Head: "ccc", AuthorSlot: "worker1", AuthorAccount: "worker1-g1"}
	if got != want {
		t.Fatalf("R3 = %+v; want %+v", got, want)
	}
	if got := byID["R2"]; got.Head != "bbb" || got.AuthorAccount != "worker2-g2" {
		t.Fatalf("R2 = %+v", got)
	}

	// A decision on the latest request closes it, without reopening older heads.
	writeReviewEvents(t, runDir,
		event{Kind: "review", RequestID: "R3", Branch: "worker1/a", Head: "ccc", ReviewerSlot: "worker3", ReviewerAccount: "worker3-g3", Decision: "changes", Note: "fix"},
	)
	byID = openByID(t, runDir)
	if len(byID) != 1 || byID["R2"].ID != "R2" {
		t.Fatalf("after R3 changes open requests = %+v; want only R2", byID)
	}

	// The same rule applies to approvals.
	writeReviewEvents(t, runDir,
		event{Kind: "review", RequestID: "R2", Branch: "worker2/b", Head: "bbb", ReviewerSlot: "worker3", ReviewerAccount: "worker3-g3", Decision: "approve"},
	)
	if byID := openByID(t, runDir); len(byID) != 0 {
		t.Fatalf("after R2 approval open requests = %+v; want none", byID)
	}
}

func TestOpenRequestsMergedDoesNotFallBack(t *testing.T) {
	runDir := t.TempDir()
	writeReviewEvents(t, runDir,
		event{Kind: "request", ID: "R1", Branch: "worker1/a", Head: "aaa", AuthorSlot: "worker1", AuthorAccount: "worker1-g1"},
		event{Kind: "request", ID: "R2", Branch: "worker1/a", Head: "bbb", AuthorSlot: "worker1", AuthorAccount: "worker1-g1"},
		event{Kind: "merged", RequestID: "R2", Branch: "worker1/a", Head: "bbb", Commit: "mmm"},
		event{Kind: "request", ID: "R3", Branch: "worker2/b", Head: "ccc", AuthorSlot: "worker2", AuthorAccount: "worker2-g2"},
		event{Kind: "merged", RequestID: "R3", Branch: "worker2/b", Head: "ccc", Commit: "nnn"},
	)
	if byID := openByID(t, runDir); len(byID) != 0 {
		t.Fatalf("open requests after merges = %+v; want none", byID)
	}
}

func TestOpenRequestsDoesNotReviveAfterNewHead(t *testing.T) {
	runDir, _, worker, _ := fixture(t)
	result, err := Request(runDir, worker, "worker1", "worker1-g1", branch, "first")
	containsResult(t, result, err, "requested R1")
	byID := openByID(t, runDir)
	if len(byID) != 1 || byID["R1"].AuthorAccount != "worker1-g1" || byID["R1"].Head == "" {
		t.Fatalf("open after request = %+v", byID)
	}

	head := commitFile(t, worker, "candidate.txt", "second\n")
	_, err = Request(runDir, worker, "worker1", "worker1-g1", branch, "second")
	containsResult(t, "", err, "")
	byID = openByID(t, runDir)
	if len(byID) != 1 {
		t.Fatalf("open after new head = %+v; want only R2", byID)
	}
	if _, ok := byID["R1"]; ok {
		t.Fatal("old head R1 is still open")
	}
	if got := byID["R2"]; got.Head != head || got.Branch != branch {
		t.Fatalf("R2 = %+v; want head %s", got, head)
	}

	_, err = Respond(runDir, worker, "worker2", "worker2-g1", "R2", "approve", "ok")
	if err != nil {
		t.Fatal(err)
	}
	if byID := openByID(t, runDir); len(byID) != 0 {
		t.Fatalf("open after approval = %+v; want none", byID)
	}
}

func TestOpenRequestsConcurrentReadsAndWrites(t *testing.T) {
	runDir := t.TempDir()
	if _, err := store.EnsureSharedLayout(runDir); err != nil {
		t.Fatal(err)
	}
	const iterations = 40
	done := make(chan struct{})
	var wg sync.WaitGroup
	for reader := 0; reader < 4; reader++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
				}
				open, err := OpenRequests(runDir)
				if err != nil {
					t.Errorf("OpenRequests during writes: %v", err)
					return
				}
				seen := map[string]bool{}
				for _, req := range open {
					if seen[req.Branch] {
						t.Errorf("multiple open requests for branch %s: %+v", req.Branch, open)
						return
					}
					seen[req.Branch] = true
					if req.AuthorAccount == "" || req.AuthorSlot == "" {
						t.Errorf("missing author isolation fields in %+v", req)
						return
					}
				}
			}
		}()
	}
	err := store.WithLock(runDir, "reviews", func() error {
		current, err := readEvents(runDir)
		if err != nil {
			return err
		}
		for i := 0; i < iterations; i++ {
			e := event{Kind: "request", ID: fmt.Sprintf("R%d", i+1), Branch: fmt.Sprintf("b%d", i%5), Head: fmt.Sprintf("h%d", i),
				AuthorSlot: fmt.Sprintf("worker%d", i%3), AuthorAccount: fmt.Sprintf("worker%d-g%d", i%3, i%3)}
			if err := appendEvent(runDir, current, e); err != nil {
				return err
			}
			current = append(current, e)
		}
		return nil
	})
	close(done)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	open, err := OpenRequests(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 5 {
		t.Fatalf("open requests = %+v; want latest request for each of 5 branches", open)
	}
	if matches, _ := filepath.Glob(filepath.Join(runDir, "shared", "locks", "reviews.lock")); len(matches) != 1 {
		t.Fatalf("reviews lock not used: %v", matches)
	}
}
