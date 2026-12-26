package store

import (
	"strings"
	"testing"
)

func TestFindRecruitConflictRejectsAssignedOrDoneWorkItem(t *testing.T) {
	dir := fixture(t)
	for _, id := range []string{"agent-1", "agent-2"} {
		if err := OnboardAgent(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	item, err := CreateWorkItem(dir, AgentActor("agent-1"), "First unit", []string{"a.txt"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	task := "Work item " + item.ID + ": implement the first unit"
	if conflict, err := FindRecruitConflict(dir, RecruitRequest{Seq: 1, ID: "RQ1", Requester: "agent-1", Task: task}); err != nil || conflict != nil {
		t.Fatalf("open work item conflict = %+v, %v", conflict, err)
	}
	if _, err := ClaimWorkItem(dir, AgentActor("agent-2"), item.ID); err != nil {
		t.Fatal(err)
	}
	conflict, err := FindRecruitConflict(dir, RecruitRequest{Seq: 1, ID: "RQ1", Requester: "agent-1", Task: task})
	if err != nil || conflict == nil || conflict.Kind != "work-item" || conflict.ID != item.ID || conflict.Owner != "agent-2" {
		t.Fatalf("claimed work item conflict = %+v, %v", conflict, err)
	}
	if !strings.Contains(conflict.Describe(), "work item W1 by agent-2") {
		t.Fatalf("unexpected conflict description: %s", conflict.Describe())
	}
	if _, err := CompleteWorkItem(dir, AgentActor("agent-2"), item.ID); err != nil {
		t.Fatal(err)
	}
	conflict, err = FindRecruitConflict(dir, RecruitRequest{Seq: 1, ID: "RQ1", Requester: "agent-1", Task: task})
	if err != nil || conflict == nil || conflict.Kind != "work-item" || conflict.ID != item.ID {
		t.Fatalf("done work item conflict = %+v, %v", conflict, err)
	}
}
