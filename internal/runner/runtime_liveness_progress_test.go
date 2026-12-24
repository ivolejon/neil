package runner

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

func TestLivenessDeadlineWindow(t *testing.T) {
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		deadline time.Time
		tick     bool
		want     bool
	}{
		{"too early", now.Add(time.Second + time.Nanosecond), true, false},
		{"threshold inclusive", now.Add(time.Second), true, true},
		{"inside window", now.Add(time.Millisecond), true, true},
		{"not a tick", now.Add(time.Millisecond), false, false},
		{"expired", now, true, false},
		{"no deadline", time.Time{}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var state progressLivenessState
			calls := 0
			for i := 0; i < 2; i++ {
				err := state.run("deadline", time.Second, "", tc.deadline, nil, tc.tick, now, func(target, text, detail string) {
					calls++
					if target != "" || !strings.Contains(text, "1s left") || !strings.Contains(detail, tc.deadline.Format(time.RFC3339)) {
						t.Errorf("unexpected deadline notice: %q, %q, %q", target, text, detail)
					}
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			if calls > 1 || (calls == 1) != tc.want {
				t.Fatalf("notice count = %d, want single notice: %v", calls, tc.want)
			}
		})
	}
}

func TestLivenessPublishNudgeTracksOwnNotesWithinEachTurn(t *testing.T) {
	a := store.AgentActor("agent-1")
	b := store.AgentActor("agent-2")
	skill, err := store.SkillActor("helper")
	if err != nil {
		t.Fatal(err)
	}
	var events []store.Event
	add := func(actor store.Actor, typ, payload string) {
		events = append(events, store.Event{Seq: len(events) + 1, Actor: actor, Type: typ, Payload: json.RawMessage(payload)})
	}
	turn := func(actor store.Actor, typ string, n int, status string) {
		add(actor, "turn."+typ, fmt.Sprintf(`{"turn":%d,"status":%q}`, n, status))
	}
	add(a, "board.note", `{}`) // Before turn 1; does not count.
	turn(a, "started", 1, "")
	turn(b, "started", 1, "")
	add(b, "board.note", `{}`)
	add(skill, "board.note", `{}`)

	var state progressLivenessState
	var notices []string
	run := func() {
		t.Helper()
		if err := state.run("publish_nudge", 0, "", time.Time{}, events, false, time.Time{}, func(target, text, _ string) {
			notices = append(notices, target+": "+text)
		}); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if len(notices) != 0 {
		t.Fatalf("notice before a turn finished: %v", notices)
	}

	turn(a, "finished", 1, "completed")
	turn(a, "finished", 1, "completed") // Duplicate logical completion.
	turn(b, "finished", 1, "completed")
	turn(b, "started", 2, "")
	turn(b, "finished", 2, "completed") // Prior turn's note no longer counts.
	turn(a, "started", 2, "")
	turn(a, "finished", 2, "failed")
	turn(a, "started", 3, "")
	turn(a, "finished", 3, "stopped")
	run()
	run() // Replaying the snapshot does not replay a nudge.
	if len(notices) != 2 || !strings.Contains(notices[0], "agent-1: agent-1 finished turn 1") || !strings.Contains(notices[1], "agent-2: agent-2 finished turn 2") {
		t.Fatalf("unexpected notices: %v", notices)
	}
}

func TestLivenessProgressDigestIsPeriodicAndReadOnly(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	for _, agent := range []string{"agent-1", "agent-2"} {
		if err := store.OnboardAgent(dir, agent); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := store.RetireIdentity(dir, "agent-2", "agent-2", "done"); err != nil {
		t.Fatal(err)
	}
	paths := store.RunPaths(dir)
	for i, expiry := range []time.Time{now, now.Add(time.Hour)} {
		if _, err := store.AppendNote(dir, store.Note{Type: "CLAIM", Slot: "agent-1", Account: "agent-1",
			Text: fmt.Sprintf("Task %d", i), ExpiresAt: expiry.Format(time.RFC3339Nano)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.AppendJSONL(paths.Reviews, map[string]any{"kind": "request", "id": "R1", "branch": "agent-1/work", "head": "abcd"}); err != nil {
		t.Fatal(err)
	}
	for typ, payload := range map[string]map[string]any{
		"merge.completed": {"branch": "agent-2/feature"},
		"turn.finished":   {"turn": 1, "status": "failed"},
	} {
		if _, err := store.AppendEvent(dir, store.AgentActor("agent-2"), typ, payload); err != nil {
			t.Fatal(err)
		}
	}
	events, err := store.ReadEvents(dir)
	if err != nil {
		t.Fatal(err)
	}
	before, err := store.ReadJSONL[store.Note](paths.Board)
	if err != nil {
		t.Fatal(err)
	}

	var state progressLivenessState
	calls := 0
	note := func(target, text, detail string) {
		calls++
		if target != "" || text != "Progress: 1 claims, 1 merges, 1 active agents; risks: 2." ||
			!strings.Contains(detail, "1 open reviews and 1 failed turns") {
			t.Errorf("unexpected digest: %q, %q, %q", target, text, detail)
		}
	}
	if err := state.run("progress_digest", 0, dir, time.Time{}, events, false, now, note); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatal("digest emitted without a tick")
	}
	if err := state.run("progress_digest", 0, dir, time.Time{}, events, true, now, note); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("emitted %d digests, want 1", calls)
	}
	after, err := store.ReadJSONL[store.Note](paths.Board)
	if err != nil {
		t.Fatal(err)
	}
	afterEvents, err := store.ReadEvents(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) || len(afterEvents) != len(events) {
		t.Fatal("digest bypassed the skill action path and wrote run state")
	}
}
