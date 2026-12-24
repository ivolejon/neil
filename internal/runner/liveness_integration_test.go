package runner_test

import (
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/store"
)

func watchdogConfig(name, builtin string) map[string]any {
	return map[string]any{
		"name": name, "builtin": builtin, "intervalSeconds": 0.02,
		"thresholdSeconds": 0.1, "cooldownSeconds": 0.04, "maxActions": 1,
	}
}

func TestSilenceWatchdogDuringSlowAdapterTurn(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		name := "disabled"
		if enabled {
			name = "enabled"
		}
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			const actor = "skill:test-silence"
			// Run a second skill in both cases so removal of the watchdog is
			// tested even when the skill loop remains active.
			skills := []any{map[string]any{
				"name": "test-tick", "builtin": "log", "intervalSeconds": 0.02,
			}}
			script := ""
			if enabled {
				skills = append(skills, watchdogConfig("test-silence", "silence_watchdog"))
				// Don't make the positive test depend on the watchdog running
				// within a specific wall-clock window on a loaded machine.
				script = `
i=0
while ! grep -q '"account":"` + actor + `"' "$NEIL_RUN/shared/board.jsonl"; do
  sleep 0.02
  i=$((i+1))
  if [ "$i" -gt 300 ]; then echo "missing silence reminder" >&2; exit 90; fi
done
`
			}
			// Stay quiet for several threshold and cooldown intervals to
			// exercise the per-run cap, then finish the turn normally.
			dir := f.runOK(script+`
sleep 0.4
neil retire --reason "slow adapter completed normally"
`, map[string]any{
				"peerReview": false, "maxAgents": 1, "maxTurnsPerAgent": 2,
				"timeoutSeconds": 12, "runTimeoutSeconds": 20,
				"wake": map[string]any{"tickerSeconds": 0.01}, "skills": skills,
			})

			var started, finished, reminder int
			var tickDuringTurn bool
			events := readEvents(t, dir)
			for _, event := range events {
				if event.Actor == store.AgentActor("agent-1") {
					switch event.Type {
					case "turn.started":
						started = event.Seq
					case "turn.finished":
						finished = event.Seq
						if got := eventPayload(t, event)["status"]; got != "completed" {
							t.Errorf("unexpected turn status: %v", got)
						}
					}
				}
				switch event.Type {
				case "action.rejected":
					t.Errorf("unexpected rejected action: %+v", event)
				case "action.applied":
					if event.Actor.ID == "skill:test-tick" {
						tickDuringTurn = tickDuringTurn || (started != 0 && finished == 0)
						continue
					}
					if !enabled || event.Actor.ID != actor || eventPayload(t, event)["action"] != "board_note" {
						t.Errorf("unexpected applied action: %+v", event)
						continue
					}
					if reminder != 0 {
						t.Errorf("duplicate silence reminder: first seq %d, next seq %d", reminder, event.Seq)
					}
					reminder = event.Seq
				}
			}
			if !tickDuringTurn {
				t.Error("skill loop did not run during the slow adapter turn")
			}
			if enabled && !(started > 0 && started < reminder && reminder < finished) {
				t.Errorf("expected reminder during the same live turn: start=%d reminder=%d finish=%d", started, reminder, finished)
			}
			if m := readMetrics(t, dir); m.Status != "completed" || m.Turns != 1 {
				t.Errorf("watchdog changed the turn lifecycle: %+v", m)
			}

			notes := livenessBoardNotes(t, dir, actor)
			if !enabled {
				if len(notes) != 0 {
					t.Fatalf("disabled watchdog wrote notes: %+v", notes)
				}
				return
			}
			if len(notes) != 1 || notes[0].Type != "OBSERVED" {
				t.Fatalf("expected one OBSERVED watchdog note, got %+v", notes)
			}
			contains(t, strings.ToLower(notes[0].Text), "agent-1", "silent")
		})
	}
}

func TestIdleWatchdogWakesAgentWithOpenClaim(t *testing.T) {
	f := setup(t)
	// Keep the second agent's turn open until the idle agent wakes. This rules
	// out a new turn being started merely because the round reached a boundary.
	dir := f.runOK(reviewTestHelpers+`
case "$NEIL_AGENT" in
  agent-1)
    if [ ! -e "$NEIL_RUN/turns/agent-1/t2/turn.json" ]; then
      neil claim "work still open" --delegation watchdog-test
    else
      touch "$NEIL_RUN/idle-agent-woke"
      neil retire --reason "resumed work after idle reminder"
    fi
    ;;
  agent-2)
    wait_for_file idle-agent-woke
    neil retire --reason "idle agent got another turn"
    ;;
  *) exit 91 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 2, "maxTurnsPerAgent": 3,
		"timeoutSeconds": 15, "runTimeoutSeconds": 20,
		"wake":   map[string]any{"tickerSeconds": 0.01},
		"skills": []any{watchdogConfig("test-idle", "idle_watchdog")},
	})

	const actor = "skill:test-idle"
	notes := livenessBoardNotes(t, dir, actor)
	if len(notes) != 1 || notes[0].Type != "OBSERVED" {
		t.Fatalf("expected one idle watchdog note, got %+v", notes)
	}
	contains(t, strings.ToLower(notes[0].Text), "agent-1", "claim")
	contains(t, read(t, dir, "turns/agent-1/t2/prompt.md"), notes[0].Text)
	if m := readMetrics(t, dir); m.Status != "completed" || m.TurnsByAgent["agent-1"] != 2 || m.TurnsByAgent["agent-2"] != 1 {
		t.Errorf("unexpected agent lifecycle: %+v", m)
	}
}

func TestPublishNudgeSeesFinalTurnWithoutWaitingForTick(t *testing.T) {
	f := setup(t)
	// Use a ticker longer than the entire run. The log skill marks the first
	// cycle so the adapter ends its turn only after that cycle has read events.
	dir := f.runOK(`
i=0
while ! grep -q '"id":"skill:first-cycle"' "$NEIL_RUN/shared/events.jsonl"; do
  sleep 0.02
  i=$((i+1))
  if [ "$i" -gt 300 ]; then echo "missing skill cycle marker" >&2; exit 92; fi
done
`, map[string]any{
		"peerReview": false, "maxAgents": 1, "maxTurnsPerAgent": 1,
		"wake": map[string]any{"tickerSeconds": 60, "events": []any{"merge"}},
		"skills": []any{
			map[string]any{"name": "first-cycle", "builtin": "log", "intervalSeconds": 1},
			map[string]any{"name": "test-publish", "builtin": "publish_nudge"},
		},
	})

	notes := livenessBoardNotes(t, dir, "skill:test-publish")
	if len(notes) != 1 || notes[0].Type != "OBSERVED" {
		t.Fatalf("expected one publish nudge for the final turn, got %+v", notes)
	}
	contains(t, notes[0].Text, "agent-1", "turn 1", "without a board note")
	if m := readMetrics(t, dir); m.Status != "completed" || m.Turns != 1 {
		t.Errorf("unexpected run lifecycle: %+v", m)
	}
}

func livenessBoardNotes(t *testing.T, dir, actor string) []store.Note {
	t.Helper()
	notes, err := store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	if err != nil {
		t.Fatal(err)
	}
	var matching []store.Note
	for _, note := range notes {
		if note.Account == actor {
			matching = append(matching, note)
		}
	}
	return matching
}
