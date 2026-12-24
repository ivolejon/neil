package runner_test

import (
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/store"
)

func TestDeadlineAndDigestReportWithoutWakingAgents(t *testing.T) {
	f := setup(t)
	dir := f.runOK(`
i=0
while ! grep -q '"account":"skill:test-deadline"' "$NEIL_RUN/shared/board.jsonl" ||
      ! grep -q '"account":"skill:test-digest"' "$NEIL_RUN/shared/board.jsonl"; do
  sleep 0.02
  i=$((i+1))
  if [ "$i" -gt 300 ]; then echo "missing deadline or digest" >&2; exit 93; fi
done
`, map[string]any{
		"peerReview": false, "maxAgents": 1, "maxTurnsPerAgent": 3,
		"timeoutSeconds": 12, "runTimeoutSeconds": 20,
		"wake": map[string]any{"tickerSeconds": 0.01},
		"skills": []any{
			map[string]any{"name": "test-deadline", "builtin": "deadline", "thresholdSeconds": 20, "intervalSeconds": 0.02},
			map[string]any{"name": "test-digest", "builtin": "progress_digest", "intervalSeconds": 0.02, "maxActions": 1},
		},
	})
	if metrics := readMetrics(t, dir); metrics.Status != "completed" || metrics.Turns != 1 {
		t.Fatalf("informational liveness notes changed scheduling: %+v", metrics)
	}
	skills := map[string]string{
		"skill:test-deadline": "Run deadline approaching",
		"skill:test-digest":   "0 claims, 0 merges, 1 active agents; risks: 0",
	}
	notes, err := store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	if err != nil {
		t.Fatal(err)
	}
	noteCounts, actionCounts := make(map[string]int), make(map[string]int)
	for _, note := range notes {
		if want, ok := skills[note.Account]; ok {
			noteCounts[note.Account]++
			if !strings.Contains(note.Text, want) {
				t.Errorf("unexpected note from %s: %s", note.Account, note.Text)
			}
		}
	}
	for _, event := range readEvents(t, dir) {
		if _, ok := skills[event.Actor.ID]; !ok {
			continue
		}
		if event.Type == "action.applied" && eventPayload(t, event)["action"] == "board_note" {
			actionCounts[event.Actor.ID]++
		}
	}
	for skill := range skills {
		if noteCounts[skill] != 1 || actionCounts[skill] != 1 {
			t.Errorf("%s produced %d notes and %d applied actions; want 1 of each", skill, noteCounts[skill], actionCounts[skill])
		}
	}
}
