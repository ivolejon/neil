package runner_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/store"
)

type capturedHookInput struct {
	Hook   string        `json:"hook"`
	Actor  store.Actor   `json:"actor"`
	Tick   bool          `json:"tick"`
	Events []store.Event `json:"events"`
}

func readCapturedHookInputs(t *testing.T, path string) []capturedHookInput {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read hook capture %s: %v", path, err)
	}
	var inputs []capturedHookInput
	for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var input capturedHookInput
		if err := json.Unmarshal([]byte(line), &input); err != nil {
			t.Fatalf("hook capture %s line %d: %v: %s", path, i+1, err, line)
		}
		inputs = append(inputs, input)
	}
	return inputs
}

func hookCaptureScript(capture string) string {
	return "#!/bin/sh\nset -eu\ninput=$(cat)\nprintf '%s\\n' \"$input\" >> '" + capture + "'\n"
}

func capturedEvents(t *testing.T, inputs []capturedHookInput) []store.Event {
	t.Helper()
	seen := map[int]bool{}
	var events []store.Event
	for _, input := range inputs {
		for _, event := range input.Events {
			if seen[event.Seq] {
				t.Fatalf("hook received event seq %d (%s) more than once", event.Seq, event.Type)
			}
			seen[event.Seq] = true
			events = append(events, event)
		}
	}
	return events
}

func hasEventType(events []store.Event, typ string) bool {
	for _, event := range events {
		if event.Type == typ {
			return true
		}
	}
	return false
}

// TestHookObservesLifecycleAndAppliesEventFilters drives a real review/merge
// workflow with a mid-run recruit and checks that an external hook receives
// the run, turn, board, message, review, recruit, merge and retire lifecycle
// from shared/events.jsonl. A second hook configured with events:["board"]
// must only receive board namespace events, and the unfiltered hook must not
// receive the internal action/hook/skill namespaces that would let it trigger
// itself. run.finished is emitted during finalization after the skill loop
// stops, so hooks observe run.started rather than run.end.
func TestHookObservesLifecycleAndAppliesEventFilters(t *testing.T) {
	f := setup(t)
	allCapture := filepath.Join(f.dir, "all-hook-capture.jsonl")
	boardCapture := filepath.Join(f.dir, "board-hook-capture.jsonl")
	allHook := filepath.Join(f.dir, "all-hook.sh")
	boardHook := filepath.Join(f.dir, "board-hook.sh")
	f.write(allHook, hookCaptureScript(allCapture), 0700)
	f.write(boardHook, hookCaptureScript(boardCapture), 0700)

	dir, output, err := f.run(`
branch="agent-1/work"
case "$NEIL_AGENT" in
  agent-1)
    git fetch origin main
    git checkout -b "$branch" origin/main
    echo lifecycle > lifecycle.txt
    git add lifecycle.txt
    git commit -m "lifecycle hook fixture"
    git push origin "$branch"
    neil claim "lifecycle hook audit" --delegation lifecycle
    neil board write OBSERVED "lifecycle note from agent-1"
    neil msg send team "lifecycle message from agent-1"
    neil review request "$branch" --note "please review lifecycle change"
    touch "$NEIL_RUN/review-requested"
    neil recruit "Prepare a lifecycle handoff note" > "$NEIL_RUN/recruit-reply"
    i=0
    while [ ! -e "$NEIL_RUN/helper-done" ] && [ "$i" -lt 500 ]; do sleep 0.02; i=$((i+1)); done
    test -e "$NEIL_RUN/helper-done"
    sleep 0.25
    i=0
    while [ ! -e "$NEIL_RUN/review-approved" ] && [ "$i" -lt 500 ]; do sleep 0.02; i=$((i+1)); done
    test -e "$NEIL_RUN/review-approved"
    neil merge "$branch"
    touch "$NEIL_RUN/merge-done"
    sleep 0.25
    neil retire --reason "lifecycle work merged"
    ;;
  agent-2)
    i=0
    while [ ! -e "$NEIL_RUN/review-requested" ] && [ "$i" -lt 500 ]; do sleep 0.02; i=$((i+1)); done
    test -e "$NEIL_RUN/review-requested"
    pending=""
    i=0
    while [ -z "$pending" ] && [ "$i" -lt 500 ]; do
      pending=$(neil review list | awk '$2 == "branch=agent-1/work" {print $1}')
      [ -n "$pending" ] || sleep 0.02
      i=$((i+1))
    done
    test -n "$pending"
    neil review approve "$pending" --note "lifecycle change approved"
    touch "$NEIL_RUN/review-approved"
    i=0
    while [ ! -e "$NEIL_RUN/merge-done" ] && [ "$i" -lt 500 ]; do sleep 0.02; i=$((i+1)); done
    test -e "$NEIL_RUN/merge-done"
    sleep 0.25
    neil retire --reason "lifecycle review done"
    ;;
  agent-3)
    touch "$NEIL_RUN/helper-started"
    sleep 0.1
    neil retire --reason "lifecycle helper done"
    touch "$NEIL_RUN/helper-done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 3, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 20, "runTimeoutSeconds": 35,
		"wake":   map[string]any{"tickerSeconds": 0.01},
		"budget": map[string]any{"maxHookRuns": 500, "maxSkillCycles": 50000, "maxActions": 1000},
		"hooks": []any{
			map[string]any{"name": "lifecycle-all", "command": []any{allHook}, "timeoutSeconds": 2, "maxOutputBytes": 1024},
			map[string]any{"name": "lifecycle-board", "events": []any{"board"}, "command": []any{boardHook}, "timeoutSeconds": 2, "maxOutputBytes": 1024},
		},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}

	allInputs := readCapturedHookInputs(t, allCapture)
	if len(allInputs) == 0 {
		t.Fatal("unfiltered hook was never invoked")
	}
	for i, input := range allInputs {
		if input.Hook != "lifecycle-all" || input.Actor != (store.Actor{Kind: "skill", ID: "skill:lifecycle-all"}) || input.Tick {
			t.Errorf("all hook input %d = %+v, want skill:lifecycle-all, tick=false", i, input)
		}
	}
	allEvents := capturedEvents(t, allInputs)
	for _, typ := range []string{
		"run.started", "turn.started", "turn.finished", "board.note", "message.sent",
		"review.requested", "review.responded", "recruit.requested", "recruit.decided",
		"merge.completed", "retire.recorded",
	} {
		if !hasEventType(allEvents, typ) {
			t.Errorf("unfiltered hook never observed %s; captured types: %s", typ, capturedTypes(allEvents))
		}
	}
	for _, event := range allEvents {
		namespace, _, _ := strings.Cut(event.Type, ".")
		switch namespace {
		case "action", "hook", "skill":
			t.Errorf("unfiltered hook received internal event %s (seq %d)", event.Type, event.Seq)
		}
	}

	boardInputs := readCapturedHookInputs(t, boardCapture)
	if len(boardInputs) == 0 {
		t.Fatal("board-filtered hook was never invoked")
	}
	for i, input := range boardInputs {
		if input.Hook != "lifecycle-board" || input.Actor != (store.Actor{Kind: "skill", ID: "skill:lifecycle-board"}) || input.Tick {
			t.Errorf("board hook input %d = %+v, want skill:lifecycle-board, tick=false", i, input)
		}
	}
	boardEvents := capturedEvents(t, boardInputs)
	if !hasEventType(boardEvents, "board.note") {
		t.Errorf("board-filtered hook did not receive board.note; captured types: %s", capturedTypes(boardEvents))
	}
	for _, event := range boardEvents {
		if !strings.HasPrefix(event.Type, "board.") {
			t.Errorf("board-filtered hook received non-board event %s (seq %d)", event.Type, event.Seq)
		}
	}

	// The event log itself records the full lifecycle including run.finished,
	// which is written during finalization after the hook loop has stopped.
	events := readEvents(t, dir)
	for _, typ := range []string{
		"run.started", "turn.started", "turn.finished", "board.note", "message.sent",
		"review.requested", "review.responded", "recruit.requested", "recruit.decided",
		"merge.completed", "retire.recorded", "run.finished",
	} {
		if !hasEventType(events, typ) {
			t.Errorf("event log missing %s:\n%s", typ, read(t, dir, "shared/events.jsonl"))
		}
	}
	if got := countEvents(events, "run.finished", "", ""); got != 1 {
		t.Errorf("run.finished count = %d, want 1", got)
	}
}

func capturedTypes(events []store.Event) string {
	seen := map[string]bool{}
	var types []string
	for _, event := range events {
		if !seen[event.Type] {
			seen[event.Type] = true
			types = append(types, event.Type)
		}
	}
	return strings.Join(types, ",")
}
