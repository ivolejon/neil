package store

import (
	"os"
	"strings"
	"testing"
)

func eventTypes(t *testing.T, dir string) []Event {
	t.Helper()
	events, err := ReadEvents(dir)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func TestStoreEmittersWriteBoundedEvents(t *testing.T) {
	dir := fixture(t)
	for _, id := range []string{"agent-1", "agent-2"} {
		if err := OnboardAgent(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := AppendNote(dir, Note{Type: "FACT", Text: "bounded observation", Slot: "agent-1", Account: "agent-1", DelegationID: "d1"}); err != nil {
		t.Fatal(err)
	}
	msg, err := AppendAgentMessage(dir, "agent-1", "agent-2", "please check")
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordMessageDeliveries(dir, "agent-2", []Message{msg}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := AckMessage(dir, "agent-2", msg.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendRecruitRequest(dir, "agent-1", "check the board"); err != nil {
		t.Fatal(err)
	}
	skill, err := SkillActor("audit")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AppendRecruitRequestFrom(dir, skill, "skill requested follow-up"); err != nil {
		t.Fatal(err)
	}
	if err := AppendRecruitDecision(dir, RecruitDecision{RequestID: "RQ1", Status: "accepted", Agent: "agent-2"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := RetireIdentity(dir, "agent-1", "agent-1", "handover"); err != nil {
		t.Fatal(err)
	}

	events := eventTypes(t, dir)
	want := []struct{ typ, kind, id string }{
		{"board.note", "agent", "agent-1"},   // onboard agent-1
		{"board.note", "agent", "agent-2"},   // onboard agent-2
		{"board.note", "agent", "agent-1"},   // manual note
		{"message.sent", "agent", "agent-1"}, // message
		{"message.delivered", "system", "system"},
		{"message.acked", "agent", "agent-2"},
		{"recruit.requested", "agent", "agent-1"},
		{"recruit.requested", "skill", "skill:audit"},
		{"recruit.decided", "system", "system"},
		{"board.note", "agent", "agent-1"}, // RETIRE note
		{"retire.recorded", "agent", "agent-1"},
	}
	if len(events) != len(want) {
		t.Fatalf("got %d events want %d: %+v", len(events), len(want), events)
	}
	for i, w := range want {
		ev := events[i]
		if ev.Seq != i+1 || ev.Type != w.typ || ev.Actor.Kind != w.kind || ev.Actor.ID != w.id {
			t.Errorf("event %d = %+v, want %s %s/%s", i, ev, w.typ, w.kind, w.id)
		}
	}
	if string(events[6].Payload) != `{"requestId":"RQ1"}` || string(events[7].Payload) != `{"requestId":"RQ2"}` {
		t.Errorf("unexpected recruit payloads: %s %s", events[6].Payload, events[7].Payload)
	}
	if string(events[2].Payload) != `{"delegation":"d1","label":"G3","noteType":"FACT"}` {
		t.Errorf("unexpected board payload: %s", events[2].Payload)
	}
	if string(events[3].Payload) != `{"messageId":"M1","to":"agent-2"}` {
		t.Errorf("unexpected message payload: %s", events[3].Payload)
	}
	if string(events[8].Payload) != `{"agent":"agent-2","requestId":"RQ1","status":"accepted"}` {
		t.Errorf("unexpected decision payload: %s", events[8].Payload)
	}
	if string(events[10].Payload) != `{"slot":"agent-1"}` {
		t.Errorf("unexpected retire payload: %s", events[10].Payload)
	}
	raw := readEventsFile(t, dir)
	for _, forbidden := range []string{`"text"`, `"detail"`, `"prompt"`, `"stdout"`, `"stderr"`, "bounded observation", "please check", "handover"} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("events log leaked %q: %s", forbidden, raw)
		}
	}
	// Skill recruits are queued under their namespaced identity, never agent-N.
	requests, err := ReadRecruitRequests(dir)
	if err != nil || len(requests) != 2 || requests[1].Requester != "skill:audit" {
		t.Fatalf("unexpected requests: %+v, %v", requests, err)
	}
}

func readEventsFile(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(RunPaths(dir).Events)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestLegacyStoreEmittersDoNotInventEvents(t *testing.T) {
	dir := fixture(t)
	if _, err := OnboardGeneration(dir, "worker1", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendNote(dir, Note{Type: "FACT", Text: "legacy note", Slot: "worker1", Account: "worker1-g1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendMessage(dir, Message{From: "worker1", FromAccount: "worker1-g1", To: "team", Text: "legacy message"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := RetireIdentity(dir, "worker1", "worker1-g1", "legacy retire"); err != nil {
		t.Fatal(err)
	}
	if events, err := ReadEvents(dir); err != nil || len(events) != 0 {
		t.Fatalf("legacy emitters created events: %+v, %v", events, err)
	}
}
