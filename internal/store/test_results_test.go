package store

import (
	"strings"
	"testing"
)

func TestPublishTestResultRecordsBoardMessageAndEvent(t *testing.T) {
	dir := t.TempDir()
	if _, err := EnsureSharedLayout(dir); err != nil {
		t.Fatal(err)
	}
	if err := OnboardAgent(dir, "agent-1"); err != nil {
		t.Fatal(err)
	}
	result, err := PublishTestResult(dir, TestResult{
		Agent: "agent-1", Skill: "tester", Role: "tester", Suite: "unit",
		Status: "passed", Summary: "go test ./...", Artifact: "reports/unit.txt", Head: "abc123",
	})
	if err != nil {
		t.Fatalf("PublishTestResult: %v", err)
	}
	if result.ID != "T1" || result.Seq != 1 {
		t.Fatalf("unexpected result identity: %+v", result)
	}
	results, err := ReadTestResults(dir)
	if err != nil || len(results) != 1 || results[0] != result {
		t.Fatalf("ReadTestResults = %+v, %v", results, err)
	}
	notes, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, note := range notes {
		if note.Type == "TEST_RESULT" && note.Account == "agent-1" &&
			strings.Contains(note.Text, "unit") && strings.Contains(note.Text, "passed") {
			found = true
		}
	}
	if !found {
		t.Fatalf("test result board note missing: %+v", notes)
	}
	messages, err := ReadMessages(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || messages[0].To != "team" ||
		!strings.Contains(messages[0].Text, "unit") || !strings.Contains(messages[0].Text, "passed") {
		t.Fatalf("test result message missing: %+v", messages)
	}
	events, err := ReadEvents(dir)
	if err != nil {
		t.Fatal(err)
	}
	var resultEvent bool
	for _, event := range events {
		if event.Type == "skill.test_result" && event.Actor.ID == "agent-1" {
			resultEvent = true
		}
	}
	if !resultEvent {
		t.Fatalf("missing skill.test_result event: %+v", events)
	}
	// Missing artifact file is a legacy/default-compatible empty projection.
	emptyDir := t.TempDir()
	if got, err := ReadTestResults(emptyDir); err != nil || len(got) != 0 {
		t.Fatalf("legacy run test results = %+v, %v", got, err)
	}
}

func TestTestResultValidationIsBounded(t *testing.T) {
	for _, tc := range []TestResult{
		{Agent: "bad", Suite: "unit", Status: "passed"},
		{Agent: "agent-1", Suite: "", Status: "passed"},
		{Agent: "agent-1", Suite: "two\nlines", Status: "passed"},
		{Agent: "agent-1", Suite: "unit", Status: "unknown"},
		{Agent: "agent-1", Suite: "unit", Status: "passed", Summary: "two\nlines"},
		{Agent: "agent-1", Suite: "unit", Status: "passed", Summary: strings.Repeat("x", 501)},
		{Agent: "agent-1", Suite: "unit", Status: "passed", Artifact: "../escape"},
		{Agent: "agent-1", Suite: "unit", Status: "passed", Artifact: "/absolute"},
		{Agent: "agent-1", Suite: "unit", Status: "passed", Skill: "agent-2"},
		{Agent: "agent-1", Suite: "unit", Status: "passed", Role: "other"},
		{Agent: "agent-1", Suite: "unit", Status: "passed", Head: "bad head"},
	} {
		if _, err := AppendTestResult(t.TempDir(), tc); err == nil {
			t.Fatalf("invalid result accepted: %+v", tc)
		}
	}
	// A long summary is truncated on the board while the structured record and
	// team message retain the validated summary.
	dir := t.TempDir()
	if _, err := EnsureSharedLayout(dir); err != nil {
		t.Fatal(err)
	}
	if err := OnboardAgent(dir, "agent-1"); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("y", 450)
	if _, err := PublishTestResult(dir, TestResult{Agent: "agent-1", Suite: "s", Status: "failed", Summary: long}); err != nil {
		t.Fatal(err)
	}
	notes, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		t.Fatal(err)
	}
	for _, note := range notes {
		if note.Type == "TEST_RESULT" && len([]rune(note.Text)) > 300 {
			t.Fatalf("board result exceeded cap: %d", len([]rune(note.Text)))
		}
	}
}
