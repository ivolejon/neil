package dashboard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSnapshotProjectsPhaseSummaryWithoutSensitiveData(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, "run.json", `{"base":"abc123","initialAgents":1,"maxAgents":2,"agentsUsed":1,"status":"completed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:10Z","phases":{"queueMs":12,"adapterMs":7000,"modelMs":5000,"toolMs":2000,"checkMs":1500,"reviewWaitMs":3000,"mergeMs":1600,"modelRounds":4,"toolCalls":3}}`)
	s, err := runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if s.Phases == nil || s.Phases.AdapterMs != 7000 || s.Phases.CheckMs != 1500 || s.Phases.ReviewWaitMs != 3000 || s.Phases.ModelRounds != 4 || s.Phases.ToolCalls != 3 {
		t.Fatalf("phases = %+v", s.Phases)
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	phases, ok := decoded["phases"].(map[string]any)
	if !ok || phases["mergeMs"] != float64(1600) {
		t.Fatalf("phases missing from snapshot JSON: %s", data)
	}
	for _, private := range []string{"PRIVATE_", "prompt", "stdout", "/tmp"} {
		if strings.Contains(string(data), private) {
			t.Fatalf("snapshot leaked %q: %s", private, data)
		}
	}
	// The asset pair exposes the phase line in the Turns tab.
	for _, name := range []string{"index.html", "app.js"} {
		data, err := os.ReadFile(filepath.Join("webassets", name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "phase-summary") && !strings.Contains(string(data), "renderPhases") {
			t.Fatalf("%s missing phase summary rendering", name)
		}
	}
}

func TestSnapshotComputesLivePhasesWhileRunIsActive(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, "run.json", `{"base":"abc123","initialAgents":1,"maxAgents":2,"status":"running","startedAt":"2026-02-01T10:00:00Z"}`)
	publish(t, dir, "turns/agent-1/t1/turn.json", `{"slot":"agent-1","account":"agent-1","turn":1,"startedAt":"2026-02-01T10:00:01Z","status":"completed","durationMs":1200,"queueMs":20,"adapterMs":1150,"modelMs":900,"toolMs":250,"modelRounds":3,"toolCalls":4}`)
	publish(t, dir, "shared/events.jsonl", `{"seq":1,"at":"2026-02-01T10:00:02Z","actor":{"kind":"agent","id":"agent-1"},"type":"review.requested","payload":{"reviewId":"R1"}}
{"seq":2,"at":"2026-02-01T10:00:05Z","actor":{"kind":"agent","id":"agent-2"},"type":"review.responded","payload":{"reviewId":"R1"}}
{"seq":3,"at":"2026-02-01T10:00:06Z","actor":{"kind":"agent","id":"agent-1"},"type":"merge.completed","payload":{"checkMs":300,"durationMs":500}}`)
	s, err := runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if s.Phases == nil {
		t.Fatal("missing live phase summary")
	}
	if s.Phases.QueueMs != 20 || s.Phases.AdapterMs != 1150 || s.Phases.ModelMs != 900 || s.Phases.ToolMs != 250 ||
		s.Phases.ModelRounds != 3 || s.Phases.ToolCalls != 4 || s.Phases.ReviewWaitMs != 3000 ||
		s.Phases.CheckMs != 300 || s.Phases.MergeMs != 500 {
		t.Fatalf("unexpected live phases: %+v", *s.Phases)
	}
	// run.json phases stay authoritative once the run finalized.
	publish(t, dir, "run.json", `{"base":"abc123","initialAgents":1,"maxAgents":2,"status":"completed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:10Z","phases":{"queueMs":1,"adapterMs":2,"modelMs":3,"toolMs":4,"checkMs":5,"reviewWaitMs":6,"mergeMs":7,"modelRounds":8,"toolCalls":9}}`)
	s, err = runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if s.Phases == nil || s.Phases.QueueMs != 1 || s.Phases.MergeMs != 7 || s.Phases.ToolCalls != 9 {
		t.Fatalf("published phases were overwritten: %+v", s.Phases)
	}
}
