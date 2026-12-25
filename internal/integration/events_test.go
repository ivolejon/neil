package integration

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/store"
)

func integrationEvents(t *testing.T, dir string) []store.Event {
	t.Helper()
	events, err := store.ReadEvents(dir)
	if err != nil {
		t.Fatalf("ReadEvents: %v", err)
	}
	for i, event := range events {
		if event.Seq != i+1 {
			t.Fatalf("event %d has seq %d", i, event.Seq)
		}
		if len(event.Payload) > store.MaxEventPayloadBytes {
			t.Fatalf("event payload too large: %d", len(event.Payload))
		}
	}
	return events
}

func eventsOfType(events []store.Event, typ string) []store.Event {
	var matched []store.Event
	for _, event := range events {
		if event.Type == typ {
			matched = append(matched, event)
		}
	}
	return matched
}

func eventMap(t *testing.T, event store.Event) map[string]any {
	t.Helper()
	var raw map[string]any
	if err := json.Unmarshal(event.Payload, &raw); err != nil {
		t.Fatalf("payload %s: %v", event.Payload, err)
	}
	return raw
}

func TestReviewAndMergeEmitAgentEventsWithBoundedPayloads(t *testing.T) {
	runDir, _, worker, _ := fixture(t)
	head := git(t, worker, "rev-parse", "HEAD")

	result, err := Request(runDir, worker, "agent-1", "agent-1", branch, "please review SECRET_REVIEW_NOTE")
	containsResult(t, result, err, "requested R1")
	result, err = Respond(runDir, worker, "agent-2", "agent-2", "R1", "approve", "approved SECRET_APPROVAL_NOTE")
	containsResult(t, result, err, "approved R1")
	result, err = Merge(runDir, worker, "agent-1", "agent-1", branch, true, "")
	containsResult(t, result, err, "merged "+branch)
	mergedCommit := git(t, store.RunPaths(runDir).TeamGit, "rev-parse", "refs/heads/main")

	events := integrationEvents(t, runDir)
	wantTypes := []string{"review.requested", "message.sent", "review.responded", "message.sent", "merge.completed"}
	if len(events) != len(wantTypes) {
		t.Fatalf("got %d events want %d: %+v", len(events), len(wantTypes), events)
	}
	for i, typ := range wantTypes {
		if events[i].Type != typ {
			t.Errorf("event %d type = %s, want %s", i, events[i].Type, typ)
		}
	}

	requested := eventsOfType(events, "review.requested")
	if len(requested) != 1 || requested[0].Actor != (store.Actor{Kind: "agent", ID: "agent-1"}) {
		t.Fatalf("review.requested = %+v", requested)
	}
	reqPayload := eventMap(t, requested[0])
	if len(reqPayload) != 3 || reqPayload["reviewId"] != "R1" || reqPayload["branch"] != branch || reqPayload["head"] != head {
		t.Errorf("unexpected review.requested payload: %v", reqPayload)
	}

	responded := eventsOfType(events, "review.responded")
	if len(responded) != 1 || responded[0].Actor != (store.Actor{Kind: "agent", ID: "agent-2"}) {
		t.Fatalf("review.responded = %+v", responded)
	}
	respPayload := eventMap(t, responded[0])
	if len(respPayload) != 3 || respPayload["reviewId"] != "R1" || respPayload["decision"] != "approve" || respPayload["head"] != head {
		t.Errorf("unexpected review.responded payload: %v", respPayload)
	}

	merged := eventsOfType(events, "merge.completed")
	if len(merged) != 1 || merged[0].Actor != (store.Actor{Kind: "agent", ID: "agent-1"}) {
		t.Fatalf("merge.completed = %+v", merged)
	}
	mergePayload := eventMap(t, merged[0])
	if len(mergePayload) != 5 || mergePayload["branch"] != branch || mergePayload["commit"] != mergedCommit || mergePayload["reviewId"] != "R1" {
		t.Errorf("unexpected merge.completed payload: %v", mergePayload)
	}
	if _, ok := mergePayload["durationMs"].(float64); !ok {
		t.Errorf("merge.completed missing durationMs: %v", mergePayload)
	}
	if _, ok := mergePayload["checkMs"].(float64); !ok {
		t.Errorf("merge.completed missing checkMs: %v", mergePayload)
	}
	if mergePayload["commit"] != head {
		t.Errorf("merge commit = %q, want branch head %q", mergePayload["commit"], head)
	}

	// Review notes and message bodies stay out of the append-only event log.
	raw, err := os.ReadFile(store.RunPaths(runDir).Events)
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"SECRET_REVIEW_NOTE", "SECRET_APPROVAL_NOTE", "please review", "approved " + "SECRET"} {
		if strings.Contains(string(raw), leaked) {
			t.Errorf("events log leaked %q: %s", leaked, raw)
		}
	}
}

func TestLegacyWorkerAccountsEmitNoEvents(t *testing.T) {
	runDir, _, worker, _ := fixture(t)
	result, err := Request(runDir, worker, "worker1", "worker1-g1", branch, "legacy request")
	containsResult(t, result, err, "requested R1")
	result, err = Respond(runDir, worker, "worker2", "worker2-g1", "R1", "approve", "legacy approval")
	containsResult(t, result, err, "approved R1")
	result, err = Merge(runDir, worker, "worker1", "worker1-g1", branch, true, "")
	containsResult(t, result, err, "merged "+branch)

	events, err := store.ReadEvents(runDir)
	if err != nil || len(events) != 0 {
		t.Fatalf("legacy accounts produced events: %+v, %v", events, err)
	}
	if _, err := os.Stat(store.RunPaths(runDir).Events); !os.IsNotExist(err) {
		t.Fatalf("legacy accounts created events.jsonl: %v", err)
	}
}
