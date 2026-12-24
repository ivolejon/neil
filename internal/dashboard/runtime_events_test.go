package dashboard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuntimeSkillHookAndActionEventProjection(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, "run.json", `{"base":"abc123","initialAgents":1,"maxAgents":4,"agentsUsed":2,"status":"completed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:20Z"}`)
	publish(t, dir, "shared/events.jsonl", `{"seq":1,"at":"2026-02-01T10:00:01.000Z","actor":{"kind":"skill","id":"skill:audit"},"type":"skill.started","payload":{"skill":"audit","role":"tester","agent":"agent-3","prompt":"PRIVATE_PROMPT","stdout":"PRIVATE_STDOUT","text":"PRIVATE_TEXT"}}
{"seq":2,"at":"2026-02-01T10:00:02.000Z","actor":{"kind":"skill","id":"skill:audit"},"type":"action.applied","payload":{"action":"board_note","target":"agent-1","diff":"PRIVATE_DIFF","content":"PRIVATE_CONTENT"}}
{"seq":3,"at":"2026-02-01T10:00:03.000Z","actor":{"kind":"skill","id":"skill:audit"},"type":"action.rejected","payload":{"action":"message","reason":"recipient is not an active agent","output":"PRIVATE_OUTPUT"}}
{"seq":4,"at":"2026-02-01T10:00:04.000Z","actor":{"kind":"agent","id":"agent-3"},"type":"skill.test_result","payload":{"resultId":"T1","suite":"unit\nsuite","status":"passed","agent":"agent-3","role":"tester","content":"PRIVATE_CONTENT"}}
{"seq":5,"at":"2026-02-01T10:00:05.000Z","actor":{"kind":"skill","id":"skill:hook"},"type":"hook.completed","payload":{"hook":"audit","events":2,"actions":1,"stdout":"PRIVATE_STDOUT"}}
{"seq":6,"at":"2026-02-01T10:00:06.000Z","actor":{"kind":"skill","id":"../outside"},"type":"hook.failed","payload":{"hook":"audit","reason":"exit","body":"PRIVATE_BODY"}}
{"seq":7,"at":"2026-02-01T10:00:07.000Z","actor":{"kind":"system","id":"system"},"type":"run.started","payload":{"base":"abc123"}}
{"seq":8,"at":"2026-02-01T10:00:08.000Z","actor":{"kind":"agent","id":"agent-1"},"type":"board.note","payload":{"text":"PRIVATE_BOARD"}}
{"seq":9,"at":"2026-02-01T10:00:09.000Z","actor":{"kind":"skill","id":"skill:watcher"},"type":"skill.skipped","payload":{"skill":"watcher","reason":"skillAgents cap reached","detail":"PRIVATE_DETAIL"}}
{"seq":10,"at":"2026-02-01T10:00:10.000Z","actor":{"kind":"agent","id":"agent-3"},"type":"action.applied","payload":{"action":"log","message":"PRIVATE_LOG"}}
{"seq":11,"at":"2026-02-01T10:00:11.000Z","actor":{"kind":"skill","id":"skill:audit"},"type":"skill.finished","payload":{"skill":"audit","role":"tester","agent":"agent-3","turns":2,"output":"PRIVATE_OUTPUT"}}
`)
	s, err := runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Events) != 9 {
		t.Fatalf("events = %d, want 9: %+v", len(s.Events), s.Events)
	}
	want := []struct{ kind, label, text string }{
		{"skill", "Skill started", "skill=audit · role=tester · agent=agent-3"},
		{"action", "Action applied", "action=board_note · target=agent-1"},
		{"action", "Action rejected", "action=message · reason=recipient is not an active agent"},
		{"skill", "Test result", "agent=agent-3 · result=T1 · suite=unit suite · status=passed · role=tester"},
		{"skill", "Hook completed", "hook=audit · events=2 · actions=1"},
		{"skill", "Hook failed", "hook=audit · reason=exit"},
		{"skill", "Skill skipped", "skill=watcher · reason=skillAgents cap reached"},
		{"action", "Action applied", "action=log"},
		{"skill", "Skill finished", "skill=audit · role=tester · agent=agent-3 · turns=2"},
	}
	for i, w := range want {
		got := s.Events[i]
		if got.Kind != w.kind || got.Label != w.label || got.Text != w.text || got.At.Location().String() != "UTC" {
			t.Errorf("event %d = %+v, want %+v", i, got, w)
		}
	}
	if s.Events[5].Slot != "system" || s.Events[5].Account != "system" {
		t.Errorf("invalid actor id was not normalized: %+v", s.Events[5])
	}
	if s.Events[0].Slot != "skill:audit" || s.Events[3].Slot != "agent-3" {
		t.Errorf("unexpected actor projection: %+v %+v", s.Events[0], s.Events[3])
	}
	body, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, forbidden := range []string{"PRIVATE_", `"prompt"`, `"stdout"`, `"diff"`, `"content"`, `"detail"`, `"output"`, `"body"`, `"message"`, `"payload"`} {
		if strings.Contains(strings.ToLower(text), forbidden) {
			t.Errorf("runtime event projection leaked %q: %s", forbidden, text)
		}
	}
	for _, wantText := range []string{"Skill started", "Action applied", "Test result", "Hook completed"} {
		if !strings.Contains(text, wantText) {
			t.Errorf("snapshot missing projected event %q: %s", wantText, text)
		}
	}
}

func TestRuntimeEventsIgnoreSymlinkedEventLog(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	publish(t, dir, "run.json", `{"base":"abc123","initialAgents":1,"maxAgents":2,"agentsUsed":1,"status":"completed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:20Z"}`)
	secret := `{"seq":1,"at":"2026-02-01T10:00:01.000Z","actor":{"kind":"skill","id":"skill:audit"},"type":"action.applied","payload":{"action":"board_note"}}` + "\n"
	publish(t, other, "events.jsonl", secret)
	if err := os.MkdirAll(filepath.Join(dir, "shared"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, "events.jsonl"), filepath.Join(dir, "shared", "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	s, err := runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Events) != 0 {
		t.Fatalf("followed symlinked event log: %+v", s.Events)
	}
}

func TestRuntimeEventsAbsentLeavesLegacySnapshotUnchanged(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, "run.json", `{"base":"abc","workers":1,"finishedAt":"2026-02-01T11:00:00+01:00"}`)
	s, err := runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Events) != 0 || len(s.Turns) != 0 || len(s.Identities) != 0 {
		t.Fatalf("legacy snapshot changed: %+v", s)
	}
	body, _ := json.Marshal(s)
	for _, key := range []string{`"code"`, `"testResults"`, `"reviewers"`} {
		if strings.Contains(string(body), key) {
			t.Errorf("legacy snapshot gained %s: %s", key, body)
		}
	}
}

func TestRuntimeEventsIgnoreUnknownAndUnboundedTypes(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, "run.json", `{"base":"abc123","initialAgents":1,"maxAgents":2,"agentsUsed":1,"status":"completed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:20Z"}`)
	longType := "skill." + strings.Repeat("a", 70)
	publish(t, dir, "shared/events.jsonl", `{"seq":1,"at":"2026-02-01T10:00:01.000Z","actor":{"kind":"skill","id":"skill:audit"},"type":"skill.future_event","payload":{"skill":"audit","prompt":"PRIVATE_PROMPT"}}
{"seq":2,"at":"2026-02-01T10:00:02.000Z","actor":{"kind":"skill","id":"skill:audit"},"type":"`+longType+`","payload":{"skill":"audit"}}
{"seq":3,"at":"2026-02-01T10:00:03.000Z","actor":{"kind":"skill","id":"skill:audit"},"type":"action.applied","payload":{"action":"board_note"}}
`)
	s, err := runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Events) != 1 || s.Events[0].Kind != "action" || s.Events[0].Label != "Action applied" {
		t.Fatalf("unexpected runtime events: %+v", s.Events)
	}
	body, _ := json.Marshal(s)
	if strings.Contains(string(body), "PRIVATE_") || strings.Contains(string(body), "skill.future_event") || strings.Contains(string(body), longType) {
		t.Errorf("unknown runtime event leaked: %s", body)
	}
}
