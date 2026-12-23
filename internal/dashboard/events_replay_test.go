package dashboard

import "testing"

// The event log is additive: runs written before shared/events.jsonl existed,
// and new runs that also have the log, both replay through the published
// board/message/review artifacts without changing the projection.
func TestEventLogCompatibilityWithReplay(t *testing.T) {
	for _, withEvents := range []bool{false, true} {
		name := "without-events"
		if withEvents {
			name = "with-events"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			publish(t, dir, "run.json", runStart)
			publish(t, dir, "shared/identities.jsonl", `{"slot":"worker1","account":"worker1-g1","generation":1,"createdAt":"2026-02-01T10:00:01Z","status":"active"}`)
			publish(t, dir, "shared/board.jsonl", `{"seq":1,"slot":"worker1","account":"worker1-g1","type":"FACT","text":"observed behavior","createdAt":"2026-02-01T10:00:04Z"}`)
			publish(t, dir, "shared/messages.jsonl", `{"seq":1,"id":"M1","from":"worker1","fromAccount":"worker1-g1","to":"team","text":"status update","createdAt":"2026-02-01T10:00:03Z"}`)
			publish(t, dir, turnPath, `{"slot":"worker1","account":"worker1-g1","turn":1,"startedAt":"2026-02-01T10:00:02Z","status":"completed","durationMs":1000}`)
			if withEvents {
				publish(t, dir, "shared/events.jsonl", `{"seq":1,"at":"2026-02-01T10:00:02.000Z","actor":{"kind":"system","id":"system"},"type":"run.started","payload":{"base":"abc123"}}
{"seq":2,"at":"2026-02-01T10:00:03.000Z","actor":{"kind":"agent","id":"agent-1"},"type":"message.sent","payload":{"messageId":"M1","to":"team"}}
`)
			}
			s, err := runFiles(dir).snapshot()
			if err != nil {
				t.Fatalf("snapshot: %v", err)
			}
			if len(s.Turns) != 1 || s.Turns[0].Status != "completed" {
				t.Fatalf("turns did not replay: %+v", s.Turns)
			}
			var sawBoard, sawMessage bool
			for _, event := range s.Events {
				if event.Kind == "board" && event.Label == "FACT" && event.Text == "observed behavior" {
					sawBoard = true
				}
				if event.Kind == "message" && event.MessageID == "M1" && event.Text == "status update" {
					sawMessage = true
				}
			}
			if !sawBoard || !sawMessage {
				t.Fatalf("published activity missing from replay: %+v", s.Events)
			}
		})
	}
}
