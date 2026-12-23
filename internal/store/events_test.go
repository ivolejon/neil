package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func eventFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if _, err := EnsureSharedLayout(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestActorNamespacesCannotImitateAgents(t *testing.T) {
	system := SystemActor()
	if system.Kind != "system" || system.ID != "system" || ValidateActor(system) != nil {
		t.Fatalf("unexpected system actor: %+v", system)
	}
	agent := AgentActor("agent-12")
	if agent.Kind != "agent" || agent.ID != "agent-12" || ValidateActor(agent) != nil {
		t.Fatalf("unexpected agent actor: %+v", agent)
	}
	for _, invalid := range []string{"", "agent-0", "agent-01", "agent-x", "worker1"} {
		if got := AgentActor(invalid); got != (Actor{}) || ValidateActor(got) == nil {
			t.Errorf("AgentActor(%q) = %+v, want rejected", invalid, got)
		}
	}
	if ValidateActor(Actor{Kind: "agent", ID: "agent-1"}) != nil {
		t.Fatal("valid agent rejected")
	}
	for _, missing := range []Actor{
		{},
		{Kind: "agent", ID: "agent-0"},
		{Kind: "system", ID: "agent-1"},
		{Kind: "skill", ID: "skill:agent-1"},
		{Kind: "skill", ID: "skill:system"},
		{Kind: "skill", ID: "agent-1"},
		{Kind: "skill", ID: "skill:Bad"},
		{Kind: "other", ID: "x"},
	} {
		if err := ValidateActor(missing); err == nil {
			t.Errorf("ValidateActor(%+v) succeeded, want rejection", missing)
		}
	}
	skill, err := SkillActor("audit_1")
	if err != nil || skill.Kind != "skill" || skill.ID != "skill:audit_1" || ValidateActor(skill) != nil {
		t.Fatalf("unexpected skill actor: %+v, %v", skill, err)
	}
	for _, invalid := range []string{"", "Audit", "agent-1", "agent-foo", "system", "../x", "a b", strings.Repeat("a", 33)} {
		if _, err := SkillActor(invalid); err == nil {
			t.Errorf("SkillActor(%q) succeeded, want rejection", invalid)
		}
	}
	// A skill actor is deliberately not treated as an agent by identity mapping.
	if actor, ok := ActorFromIdentity("agent-1", "skill:audit"); !ok || actor.Kind != "skill" {
		t.Fatalf("skill identity not mapped: %+v, %v", actor, ok)
	}
	if actor, ok := ActorFromIdentity("any", "system"); !ok || actor != system {
		t.Fatalf("system identity not mapped: %+v, %v", actor, ok)
	}
	if actor, ok := ActorFromIdentity("any", "agent-2"); !ok || actor != AgentActor("agent-2") {
		t.Fatalf("agent identity not mapped: %+v, %v", actor, ok)
	}
	for _, account := range []string{"worker1-g1", "skill:agent-1", "skill:", "", "agent-0"} {
		if _, ok := ActorFromIdentity("worker1", account); ok {
			t.Errorf("identity %q should not map", account)
		}
	}
}

func TestEventTypesAndFilters(t *testing.T) {
	for _, typ := range []string{
		"run.started", "run.finished", "turn.started", "turn.finished", "board.note",
		"message.sent", "message.delivered", "message.acked", "review.requested",
		"review.responded", "merge.completed", "recruit.requested", "recruit.decided",
		"retire.recorded", "action.applied", "action.rejected", "hook.completed", "hook.failed",
	} {
		if !ValidEventType(typ) || !ValidEventFilter(typ) {
			t.Errorf("event type %q rejected", typ)
		}
	}
	for _, filter := range []string{"run", "turn", "board", "message", "review", "merge", "recruit", "retire", "action", "hook", "skill"} {
		if !ValidEventFilter(filter) {
			t.Errorf("event filter %q rejected", filter)
		}
		if ValidEventType(filter) {
			t.Errorf("namespace %q accepted as a full event type", filter)
		}
	}
	for _, invalid := range []string{"", "board", "board.", ".note", "board.Note", "Board.note", "board.note.more", "unknown.thing", "board.note!", "board.a-b"} {
		if ValidEventType(invalid) {
			t.Errorf("event type %q accepted", invalid)
		}
	}
	for _, invalid := range []string{"", "unknown", "board.", "board.note.more", "board.Note"} {
		if ValidEventFilter(invalid) {
			t.Errorf("event filter %q accepted", invalid)
		}
	}
}

func TestEventPayloadValidation(t *testing.T) {
	actor := AgentActor("agent-1")
	ok := []any{
		nil,
		map[string]any{"label": "G1", "seq": 2, "ok": true},
		struct {
			Label string `json:"label"`
		}{Label: "G2"},
	}
	for _, payload := range ok {
		if _, err := encodeEventPayload(payload); err != nil {
			t.Errorf("valid payload %#v rejected: %v", payload, err)
		}
	}
	if raw, err := encodeEventPayload(nil); err != nil || string(raw) != "{}" {
		t.Fatalf("nil payload = %s, %v", raw, err)
	}
	bad := []struct {
		payload any
		want    string
	}{
		{[]string{"x"}, "must be an object"},
		{map[string]any{"nested": map[string]any{"a": 1}}, "must be a scalar"},
		{map[string]any{"list": []any{1}}, "must be a scalar"},
		{map[string]any{"empty": nil}, "must be a scalar"},
		{map[string]any{"prompt": "secret"}, "not allowed"},
		{map[string]any{"STDOUT": "secret"}, "not allowed"},
		{map[string]any{"text": "secret"}, "not allowed"},
		{map[string]any{"bad-key": "x"}, "identifier"},
		{map[string]any{"s": strings.Repeat("x", 513)}, "exceeds 512 bytes"},
		{map[string]any{"s": "a\x00b"}, "NUL"},
		{map[string]any{"big": strings.Repeat("x", MaxEventPayloadBytes)}, "exceeds 2048 bytes"},
		{map[string]any{"ok": "x", "a": 1, "b": 2, "c": 3, "d": 4, "e": 5, "f": 6, "g": 7, "h": 8, "i": 9, "j": 10, "k": 11, "l": 12, "m": 13, "n": 14, "o": 15, "p": 16}, "more than 16 keys"},
	}
	for _, tc := range bad {
		if _, err := encodeEventPayload(tc.payload); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("payload %#v: got %v, want %s", tc.payload, err, tc.want)
		}
	}
	if _, err := AppendEvent(t.TempDir(), actor, "board.note", map[string]any{"prompt": "secret"}); err == nil {
		t.Error("AppendEvent accepted a forbidden payload key")
	}
	if _, err := AppendEvent(t.TempDir(), actor, "board.note", map[string]any{"nested": []string{"x"}}); err == nil {
		t.Error("AppendEvent accepted a nested payload value")
	}
}

func TestEventParserStrictness(t *testing.T) {
	valid := `{"seq":1,"at":"2026-02-01T10:00:00.000Z","actor":{"kind":"agent","id":"agent-1"},"type":"board.note","payload":{"label":"G1"}}`
	event, err := ParseEvent([]byte(valid))
	if err != nil || event.Seq != 1 || event.Actor != (Actor{Kind: "agent", ID: "agent-1"}) || event.Type != "board.note" || string(event.Payload) != `{"label":"G1"}` {
		t.Fatalf("ParseEvent(valid) = %+v, %v", event, err)
	}
	for _, tc := range []struct{ line, want string }{
		{`{"seq":0,"at":"2026-02-01T10:00:00.000Z","actor":{"kind":"system","id":"system"},"type":"run.started","payload":{}}`, "seq must be positive"},
		{`{"seq":1,"at":"2026-02-01 10:00:00","actor":{"kind":"system","id":"system"},"type":"run.started","payload":{}}`, "timestamp"},
		{`{"seq":1,"at":"2026-02-01T10:00:00.000Z","actor":{"kind":"skill","id":"agent-1"},"type":"run.started","payload":{}}`, "skill actor"},
		{`{"seq":1,"at":"2026-02-01T10:00:00.000Z","actor":{"kind":"agent","id":"agent-1"},"type":"unknown.started","payload":{}}`, "invalid event type"},
		{`{"seq":1,"at":"2026-02-01T10:00:00.000Z","actor":{"kind":"agent","id":"agent-1"},"type":"board.note","payload":[]}`, "must be an object"},
		{`{"seq":1,"at":"2026-02-01T10:00:00.000Z","actor":{"kind":"agent","id":"agent-1"},"type":"board.note","payload":{"prompt":"secret"}}`, "not allowed"},
		{`{"seq":1,"at":"2026-02-01T10:00:00.000Z","actor":{"kind":"agent","id":"agent-1"},"type":"board.note","payload":{},"extra":1}`, "unknown field"},
		{valid + `{}`, "unexpected data"},
		{`{"seq":1,"at":"2026-02-01T10:00:00.000Z","actor":{"kind":"agent","id":"agent-1"},"type":"board.note"}`, "payload"},
	} {
		if _, err := ParseEvent([]byte(tc.line)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ParseEvent(%s): got %v, want %s", tc.line, err, tc.want)
		}
	}
	data := valid + "\n" + strings.Replace(valid, `"seq":1`, `"seq":3`, 1) + "\n"
	if _, err := ParseEvents([]byte(data)); err == nil || !strings.Contains(err.Error(), "expected seq 2") {
		t.Errorf("ParseEvents gap: %v", err)
	}
	two := valid + "\n\n" + strings.Replace(valid, `"seq":1`, `"seq":2`, 1) + "\n"
	events, err := ParseEvents([]byte(two))
	if err != nil || len(events) != 2 || events[1].Seq != 2 {
		t.Fatalf("ParseEvents two = %+v, %v", events, err)
	}
	if events, err := ParseEvents([]byte("\n \n")); err != nil || len(events) != 0 {
		t.Fatalf("ParseEvents empty = %+v, %v", events, err)
	}
}

func TestAppendEventAtomicallyAndReadOldDirectory(t *testing.T) {
	dir := eventFixture(t)
	events, err := ReadEvents(dir)
	if err != nil || len(events) != 0 {
		t.Fatalf("missing events log should be empty: %+v, %v", events, err)
	}
	first, err := AppendEvent(dir, SystemActor(), "run.started", map[string]any{"base": "abc123"})
	if err != nil || first.Seq != 1 || first.Actor != SystemActor() || first.Type != "run.started" || string(first.Payload) != `{"base":"abc123"}` {
		t.Fatalf("first event: %+v, %v", first, err)
	}
	if parsed, err := ParseEvent([]byte(mustJSON(t, first))); err != nil || parsed.Seq != 1 {
		t.Fatalf("appended event does not parse: %+v, %v", parsed, err)
	}
	skill, _ := SkillActor("audit")
	second, err := AppendEvent(dir, skill, "hook.completed", nil)
	if err != nil || second.Seq != 2 || string(second.Payload) != "{}" {
		t.Fatalf("second event: %+v, %v", second, err)
	}
	events, err = ReadEvents(dir)
	if err != nil || len(events) != 2 || events[0].Seq != 1 || events[1].Seq != 2 || events[1].Actor != skill {
		t.Fatalf("ReadEvents = %+v, %v", events, err)
	}
	if _, err := AppendEvent(dir, Actor{Kind: "agent", ID: "worker1"}, "board.note", nil); err == nil {
		t.Fatal("AppendEvent accepted a non-canonical agent identity")
	}
	if _, err := AppendEvent(dir, SystemActor(), "board", nil); err == nil {
		t.Fatal("AppendEvent accepted a bare namespace as a type")
	}
	// A corrupted log must be rejected instead of silently overwritten.
	if err := os.WriteFile(RunPaths(dir).Events, []byte("{broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendEvent(dir, SystemActor(), "run.finished", nil); err == nil {
		t.Fatal("AppendEvent accepted a corrupted event log")
	}
	// Legacy directories without shared/events.jsonl remain valid.
	legacy := t.TempDir()
	if events, err := ReadEvents(legacy); err != nil || len(events) != 0 {
		t.Fatalf("legacy dir: %+v, %v", events, err)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAppendEventConcurrentSequenceAndRace(t *testing.T) {
	dir := eventFixture(t)
	const writers = 24
	const perWriter = 5
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				actor, err := SkillActor(fmt.Sprintf("worker-%d", w))
				if err != nil {
					errs <- err
					return
				}
				if _, err := AppendEvent(dir, actor, "skill.ran", map[string]any{"index": i}); err != nil {
					errs <- err
					return
				}
			}
		}(w)
	}
	// Concurrent readers must never observe a partial file.
	stop := make(chan struct{})
	readErr := make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				readErr <- nil
				return
			default:
				if _, err := ReadEvents(dir); err != nil {
					readErr <- err
					return
				}
			}
		}
	}()
	wg.Wait()
	close(stop)
	if err := <-readErr; err != nil {
		t.Fatalf("concurrent read: %v", err)
	}
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	events, err := ReadEvents(dir)
	if err != nil || len(events) != writers*perWriter {
		t.Fatalf("event count = %d, %v; want %d", len(events), err, writers*perWriter)
	}
	seen := make(map[int]bool)
	for i, event := range events {
		if event.Seq != i+1 || seen[event.Seq] {
			t.Fatalf("sequence not contiguous at %d: %+v", i, event)
		}
		seen[event.Seq] = true
	}
	// Only the fixed event fields exist on disk; no prompt/stdout keys sneak in.
	data, err := os.ReadFile(filepath.Join(dir, "shared", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"prompt", "stdout", "stderr"} {
		if strings.Contains(string(data), `"`+forbidden+`"`) {
			t.Errorf("events log contains forbidden key %q", forbidden)
		}
	}
}
