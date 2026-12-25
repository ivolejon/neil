package dashboard

import (
	"encoding/json"
	"fmt"
	"time"
)

// collectLivePhases derives the phase summary from published turn records and
// the bounded event log while a run is still active (or for legacy runs whose
// run.json predates phase summaries). Completed runs with a recorded summary
// keep exactly what run.json published.
func (r runFiles) collectLivePhases(s *snapshot) error {
	if s.Phases != nil {
		return nil
	}
	phases := &phaseSummary{}
	hasData := false
	for _, t := range s.Turns {
		if t.QueueMs > 0 || t.AdapterMs > 0 || t.ModelMs > 0 || t.ToolMs > 0 || t.ModelRounds > 0 || t.ToolCalls > 0 {
			hasData = true
		}
		phases.QueueMs += t.QueueMs
		phases.AdapterMs += t.AdapterMs
		phases.ModelMs += t.ModelMs
		phases.ToolMs += t.ToolMs
		phases.ModelRounds += t.ModelRounds
		phases.ToolCalls += t.ToolCalls
	}
	requested := map[string]time.Time{}
	decided := map[string]bool{}
	if err := readLog(r, "events.jsonl", func(raw rawStoredEvent) {
		switch raw.Type {
		case "review.requested":
			var payload struct {
				ReviewID string `json:"reviewId"`
			}
			if json.Unmarshal(raw.Payload, &payload) == nil && payload.ReviewID != "" && !raw.At.IsZero() {
				requested[payload.ReviewID] = raw.At.UTC()
			}
		case "review.responded":
			var payload struct {
				ReviewID string `json:"reviewId"`
			}
			if json.Unmarshal(raw.Payload, &payload) == nil && payload.ReviewID != "" && !decided[payload.ReviewID] {
				if start, ok := requested[payload.ReviewID]; ok && !raw.At.IsZero() && !raw.At.Before(start) {
					phases.ReviewWaitMs += raw.At.Sub(start).Milliseconds()
					decided[payload.ReviewID] = true
					hasData = true
				}
			}
		case "merge.completed":
			var payload map[string]json.RawMessage
			if json.Unmarshal(raw.Payload, &payload) == nil {
				readInt := func(key string) int64 {
					var n int64
					if rawValue, ok := payload[key]; ok {
						_ = json.Unmarshal(rawValue, &n)
					}
					return n
				}
				checkMs, mergeMs := readInt("checkMs"), readInt("durationMs")
				phases.CheckMs += checkMs
				phases.MergeMs += mergeMs
				if checkMs > 0 || mergeMs > 0 {
					hasData = true
				}
			}
		}
	}); err != nil {
		return fmt.Errorf("read events for live phases: %w", err)
	}
	if hasData {
		s.Phases = phases
	}
	return nil
}
