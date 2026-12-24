package store

import (
	"os"
	"strings"
	"testing"
)

func TestReviewerOutcomesValidateAndReadRecords(t *testing.T) {
	dir := t.TempDir()
	if outcomes, err := ReadReviewerOutcomes(dir); err != nil || len(outcomes) != 0 {
		t.Fatalf("empty outcomes = %+v, %v", outcomes, err)
	}
	if outcome, err := ReviewerOutcomeFor(dir, "agent-3"); err != nil || outcome != nil {
		t.Fatalf("missing outcome = %+v, %v", outcome, err)
	}

	base := ReviewerOutcome{Agent: "agent-3", RequestID: "R1", Branch: "agent-1/work", Head: "abc123"}
	bad := []ReviewerOutcome{
		{Agent: "worker3", RequestID: "R1", Branch: "b", Head: "h", Outcome: "skipped", Reason: "resolved"},
		{Agent: "agent-3", RequestID: "", Branch: "b", Head: "h", Outcome: "skipped", Reason: "resolved"},
		{Agent: "agent-3", RequestID: "R1", Branch: "b", Head: "h", Outcome: "other", Reason: "resolved"},
		{Agent: "agent-3", RequestID: "R1", Branch: "b", Head: "h", Outcome: "submitted", Decision: "maybe"},
		{Agent: "agent-3", RequestID: "R1", Branch: "b", Head: "h", Outcome: "skipped", Reason: "closed"},
		{Agent: "agent-3", RequestID: "R1", Branch: "b", Head: "h", Outcome: "skipped", Decision: "approve", Reason: "resolved"},
	}
	for _, record := range bad {
		if err := AppendReviewerOutcome(dir, record); err == nil {
			t.Fatalf("accepted invalid outcome %+v", record)
		}
	}
	if outcomes, err := ReadReviewerOutcomes(dir); err != nil || len(outcomes) != 0 {
		t.Fatalf("invalid outcomes were recorded: %+v, %v", outcomes, err)
	}

	approve := base
	approve.Outcome, approve.Decision = "submitted", "approve"
	if err := AppendReviewerOutcome(dir, approve); err != nil {
		t.Fatal(err)
	}
	if err := AppendReviewerOutcome(dir, approve); err == nil || !strings.Contains(err.Error(), "already has") {
		t.Fatalf("duplicate outcome error = %v", err)
	}
	skip := base
	skip.Agent, skip.Outcome, skip.Reason = "agent-4", "skipped", "superseded"
	if err := AppendReviewerOutcome(dir, skip); err != nil {
		t.Fatal(err)
	}
	outcomes, err := ReadReviewerOutcomes(dir)
	if err != nil || len(outcomes) != 2 || outcomes[0].Seq != 1 || outcomes[0].CreatedAt == "" || outcomes[0].Decision != "approve" ||
		outcomes[1].Seq != 2 || outcomes[1].Reason != "superseded" || outcomes[1].Decision != "" {
		t.Fatalf("unexpected outcomes: %+v, %v", outcomes, err)
	}
	got, err := ReviewerOutcomeFor(dir, "agent-4")
	if err != nil || got == nil || got.Reason != "superseded" {
		t.Fatalf("outcome for agent-4 = %+v, %v", got, err)
	}
	// The outcome projection only stores bounded machine-readable fields.
	data, err := os.ReadFile(autoReviewerOutcomesPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "Prompt") || strings.Contains(string(data), "stdout") {
		t.Fatalf("unexpected private fields in outcome log: %s", data)
	}
}
