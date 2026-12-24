package store

import (
	"strings"
	"testing"
)

func TestWorkItemsOwnershipDependenciesAndFileOverlap(t *testing.T) {
	dir := fixture(t)
	for _, id := range []string{"agent-1", "agent-2"} {
		if err := OnboardAgent(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	a1, a2 := AgentActor("agent-1"), AgentActor("agent-2")
	w1, err := CreateWorkItem(dir, a1, "Parser core", []string{"internal/parser"}, nil)
	if err != nil || w1.ID != "W1" || w1.Status != WorkItemOpen {
		t.Fatalf("create W1: %+v, %v", w1, err)
	}
	claimed, err := ClaimWorkItem(dir, a1, w1.ID)
	if err != nil || claimed.Owner != "agent-1" || claimed.Status != WorkItemClaimed {
		t.Fatalf("claim W1: %+v, %v", claimed, err)
	}
	w2, err := CreateWorkItem(dir, a2, "Parser integration tests", []string{"internal/parser/main_test.go"}, []string{w1.ID})
	if err != nil || w2.ID != "W2" {
		t.Fatalf("create W2: %+v, %v", w2, err)
	}
	if _, err := ClaimWorkItem(dir, a2, w2.ID); err == nil || !strings.Contains(err.Error(), "blocked by W1") {
		t.Fatalf("blocked claim error = %v", err)
	}
	if _, err := CompleteWorkItem(dir, a2, w1.ID); err == nil || !strings.Contains(err.Error(), "not claimed by agent-2") {
		t.Fatalf("non-owner completion error = %v", err)
	}
	if done, err := CompleteWorkItem(dir, a1, w1.ID); err != nil || done.Status != WorkItemDone || done.DoneAt == "" {
		t.Fatalf("complete W1: %+v, %v", done, err)
	}
	if claimed, err := ClaimWorkItem(dir, a2, w2.ID); err != nil || claimed.Owner != "agent-2" || claimed.ClaimedAt == "" {
		t.Fatalf("claim W2 after dependency done: %+v, %v", claimed, err)
	}
	w3, err := CreateWorkItem(dir, a1, "Overlapping parser edit", []string{"internal/parser"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ClaimWorkItem(dir, a1, w3.ID); err == nil || !strings.Contains(err.Error(), "overlaps file") || !strings.Contains(err.Error(), "agent-2") {
		t.Fatalf("overlapping file claim error = %v", err)
	}
	items, err := ReadWorkItems(dir)
	if err != nil {
		t.Fatal(err)
	}
	formatted := strings.Join(FormatWorkItems(items), "\n")
	for _, want := range []string{"W1 [done] Parser core", "W2 [claimed] Parser integration tests", "owner=agent-2", "W3 [open] Overlapping parser edit", "files=internal/parser"} {
		if !strings.Contains(formatted, want) {
			t.Errorf("formatted work items missing %q:\n%s", want, formatted)
		}
	}
	if _, err := CreateWorkItem(dir, a1, "bad", []string{"../outside"}, nil); err == nil {
		t.Fatal("expected path validation error")
	}
	if _, err := CreateWorkItem(dir, a1, "missing dep", nil, []string{"W99"}); err == nil || !strings.Contains(err.Error(), "unknown work item dependency") {
		t.Fatalf("unknown dependency error = %v", err)
	}
}
