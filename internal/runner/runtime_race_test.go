package runner_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

// runDirWriter captures runner progress and publishes the run directory as
// soon as it is announced, so test goroutines can append events while the
// run and its skill loop are active.
type runDirWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	once  sync.Once
	found chan string
}

func newRunDirWriter() *runDirWriter {
	return &runDirWriter{found: make(chan string, 1)}
}

func (w *runDirWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	_, _ = w.buf.Write(p)
	text := w.buf.String()
	w.mu.Unlock()
	const marker = "Run directory: "
	if idx := strings.Index(text, marker); idx >= 0 {
		rest := text[idx+len(marker):]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			dir := strings.TrimSpace(rest[:nl])
			w.once.Do(func() { w.found <- dir })
		}
	}
	return len(p), nil
}

func (w *runDirWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

func assertContiguousEvents(t *testing.T, events []store.Event) {
	t.Helper()
	seen := make(map[int]bool, len(events))
	for i, event := range events {
		if event.Seq != i+1 {
			t.Fatalf("event %d has seq %d, want %d", i, event.Seq, i+1)
		}
		if seen[event.Seq] {
			t.Fatalf("duplicate event seq %d", event.Seq)
		}
		seen[event.Seq] = true
		if len(event.Payload) > store.MaxEventPayloadBytes {
			t.Fatalf("event %d payload too large: %d", event.Seq, len(event.Payload))
		}
		if err := store.ValidateActor(event.Actor); err != nil {
			t.Fatalf("event %d has invalid actor %+v: %v", event.Seq, event.Actor, err)
		}
	}
}

// TestConcurrentEventsWithSkillLoopRace runs two fake adapters writing board
// notes and messages in parallel while a hook subscribes to those events and
// returns runner-owned actions. Under -race this exercises the skill loop,
// event log and store locks together; after the run every event must parse
// with a contiguous, duplicate-free sequence and none of the expected writes
// may be lost.
func TestConcurrentEventsWithSkillLoopRace(t *testing.T) {
	f := setup(t)
	hook := filepath.Join(f.dir, "concurrent-hook.sh")
	f.write(hook, `#!/bin/sh
set -eu
cat >/dev/null
sleep 0.02
printf '%s\n' '{"action":"log","level":"info","message":"concurrent hook handled events"}'
`, 0700)
	dir, output, err := f.run(`
case "$NEIL_AGENT" in
  agent-1|agent-2)
    i=1
    while [ "$i" -le 8 ]; do
      neil board write OBSERVED "$NEIL_AGENT concurrent note $i" &
      neil msg send team "$NEIL_AGENT concurrent message $i" &
      i=$((i+1))
    done
    wait
    i=0
    while [ "$i" -lt 1500 ]; do
      if grep -q '"type":"action.applied"' "$NEIL_RUN/shared/events.jsonl" 2>/dev/null; then break; fi
      sleep 0.01
      i=$((i+1))
    done
    neil retire --reason "concurrent test complete"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 2, "maxTurnsPerAgent": 1,
		"timeoutSeconds": 20, "runTimeoutSeconds": 35,
		"wake":   map[string]any{"tickerSeconds": 0.01},
		"budget": map[string]any{"maxHookRuns": 20, "maxActions": 100, "maxSkillCycles": 5000},
		"hooks": []any{map[string]any{
			"name": "testhook", "events": []any{"board", "message"},
			"command": []any{hook}, "timeoutSeconds": 2, "maxOutputBytes": 4096,
		}},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	events := readEvents(t, dir)
	assertContiguousEvents(t, events)

	boardNotes, messages := 0, 0
	for _, event := range events {
		payload := eventPayload(t, event)
		switch event.Type {
		case "board.note":
			if event.Actor.Kind == "agent" && payload["noteType"] == "OBSERVED" {
				boardNotes++
			}
		case "message.sent":
			if event.Actor.Kind == "agent" && payload["to"] == "team" {
				messages++
			}
		case "action.applied", "action.rejected", "hook.completed", "hook.failed":
			if event.Actor.Kind != "skill" || event.Actor.ID != "skill:testhook" {
				t.Errorf("%s actor = %+v, want skill:testhook", event.Type, event.Actor)
			}
		}
	}
	if boardNotes != 16 {
		t.Errorf("got %d agent OBSERVED board.note events, want 16:\n%s", boardNotes, read(t, dir, "shared/events.jsonl"))
	}
	if messages != 16 {
		t.Errorf("got %d agent message.sent events to team, want 16:\n%s", messages, read(t, dir, "shared/events.jsonl"))
	}
	if countEvents(events, "hook.completed", "hook", "testhook") == 0 {
		t.Errorf("hook.completed missing:\n%s", read(t, dir, "shared/events.jsonl"))
	}
	if countEvents(events, "action.applied", "action", "log") == 0 {
		t.Errorf("hook action.applied missing:\n%s", read(t, dir, "shared/events.jsonl"))
	}

	// The durable board and message logs must agree with the event counts.
	notes, err := store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	if err != nil {
		t.Fatal(err)
	}
	observed := 0
	for _, note := range notes {
		if note.Type == "OBSERVED" && (note.Account == "agent-1" || note.Account == "agent-2") {
			observed++
		}
	}
	if observed != 16 {
		t.Errorf("board has %d agent OBSERVED notes, want 16", observed)
	}
	stored, err := store.ReadMessages(dir)
	if err != nil {
		t.Fatal(err)
	}
	agentMessages := 0
	for _, message := range stored {
		if message.To == "team" && (message.FromAccount == "agent-1" || message.FromAccount == "agent-2") {
			agentMessages++
		}
	}
	if agentMessages != 16 {
		t.Errorf("messages log has %d agent messages to team, want 16", agentMessages)
	}
}

// TestConcurrentAppendsAreAtomicWithSkillLoop drives direct AppendEvent calls
// from Go goroutines and append-emitting CLI processes at the same time while
// an interval skill loop continuously reads the log. The resulting JSONL must
// be one valid atomic log with every event present exactly once.
func TestConcurrentAppendsAreAtomicWithSkillLoop(t *testing.T) {
	f := setup(t)
	startMarker := filepath.Join(f.dir, "start-appends")
	shellDone := filepath.Join(f.dir, "shell-done")
	goDone := filepath.Join(f.dir, "go-done")
	script := `case "$NEIL_AGENT" in
  agent-1)
    i=0
    while [ ! -e '` + startMarker + `' ] && [ "$i" -lt 3000 ]; do sleep 0.01; i=$((i+1)); done
    n=1
    while [ "$n" -le 4 ]; do
      (
        j=1
        while [ "$j" -le 4 ]; do
          neil board write OBSERVED "proc $n note $j"
          neil msg send team "proc $n message $j"
          j=$((j+1))
        done
      ) &
      n=$((n+1))
    done
    wait
    touch '` + shellDone + `'
    i=0
    while [ ! -e '` + goDone + `' ] && [ "$i" -lt 3000 ]; do sleep 0.01; i=$((i+1)); done
    neil retire --reason "atomicity test complete"
    ;;
  *) exit 12 ;;
esac`

	writer := newRunDirWriter()
	type result struct {
		dir, output string
		err         error
	}
	done := make(chan result, 1)
	go func() {
		dir, output, err := f.runWithProgress(script, map[string]any{
			"peerReview": false, "maxAgents": 1, "maxTurnsPerAgent": 1,
			"timeoutSeconds": 25, "runTimeoutSeconds": 45,
			"wake":   map[string]any{"tickerSeconds": 0.01},
			"budget": map[string]any{"maxSkillCycles": 2000, "maxActions": 500},
			"skills": []any{map[string]any{"name": "ticklog", "builtin": "log", "intervalSeconds": 0.02}},
		}, writer)
		done <- result{dir: dir, output: output, err: err}
	}()

	var dir string
	select {
	case dir = <-writer.found:
	case <-time.After(20 * time.Second):
		t.Fatal("run directory was not announced")
	}
	// Wait for the interval skill loop to have applied at least one action so
	// the concurrent appends overlap with an active skill loop.
	eventsPath := store.RunPaths(dir).Events
	deadline := time.Now().Add(15 * time.Second)
	skillActive := false
	for time.Now().Before(deadline) {
		data, _ := os.ReadFile(eventsPath)
		if bytes.Contains(data, []byte(`"id":"skill:ticklog"`)) {
			skillActive = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !skillActive {
		f.write(goDone, "release\n", 0600)
		<-done
		t.Fatalf("skill loop never became active in %s", dir)
	}

	// Release the agent's parallel CLI processes, then race them with direct
	// AppendEvent calls from multiple Go goroutines.
	f.write(startMarker, "go\n", 0600)
	const goroutines, rounds = 8, 15
	var wg sync.WaitGroup
	errs := make(chan error, goroutines*rounds)
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				if _, err := store.AppendEvent(dir, store.SystemActor(), "skill.completed", map[string]any{
					"worker": g, "round": r,
				}); err != nil {
					errs <- err
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent AppendEvent: %v", err)
	}

	shellDeadline := time.Now().Add(25 * time.Second)
	shellFinished := false
	for time.Now().Before(shellDeadline) {
		if _, err := os.Stat(shellDone); err == nil {
			shellFinished = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.write(goDone, "release\n", 0600)
	var res result
	select {
	case res = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("run did not complete after concurrent appends")
	}
	if res.err != nil {
		t.Fatalf("run: %v\n%s\n%s", res.err, res.output, diagnostics(res.dir))
	}
	if !shellFinished {
		t.Fatal("agent CLI processes did not finish")
	}

	events := readEvents(t, dir)
	assertContiguousEvents(t, events)
	// Every line in the file must be a parsed event: no torn or partial rows.
	raw := read(t, dir, "shared/events.jsonl")
	lines := 0
	for _, line := range strings.Split(raw, "\n") {
		if strings.TrimSpace(line) != "" {
			lines++
		}
	}
	if lines != len(events) {
		t.Fatalf("events file has %d lines but %d parsed events", lines, len(events))
	}

	seenGoroutine := make(map[[2]int]bool, goroutines*rounds)
	boardNotes, messages := 0, 0
	for _, event := range events {
		switch event.Type {
		case "skill.completed":
			payload := eventPayload(t, event)
			w, r := int(payload["worker"].(float64)), int(payload["round"].(float64))
			key := [2]int{w, r}
			if seenGoroutine[key] {
				t.Fatalf("duplicate goroutine event %v", key)
			}
			seenGoroutine[key] = true
		case "board.note":
			if eventPayload(t, event)["noteType"] == "OBSERVED" {
				boardNotes++
			}
		case "message.sent":
			if eventPayload(t, event)["to"] == "team" {
				messages++
			}
		}
	}
	if len(seenGoroutine) != goroutines*rounds {
		t.Errorf("got %d goroutine events, want %d", len(seenGoroutine), goroutines*rounds)
	}
	if boardNotes != 16 {
		t.Errorf("got %d board.note events, want 16", boardNotes)
	}
	if messages != 16 {
		t.Errorf("got %d message.sent events, want 16", messages)
	}
	if countEvents(events, "action.applied", "action", "log") == 0 {
		t.Error("skill loop never applied a builtin log action")
	}
}

// TestLegacyRunDirectoryWithoutEventsStillReads verifies a run directory that
// predates shared/events.jsonl remains readable, is not modified by reads, and
// that a new run without any skills/hooks keeps the historical behaviour.
func TestLegacyRunDirectoryWithoutEventsStillReads(t *testing.T) {
	oldDir := t.TempDir()
	shared := filepath.Join(oldDir, "shared")
	if err := os.MkdirAll(shared, 0700); err != nil {
		t.Fatal(err)
	}
	writeFile := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(filepath.Join(oldDir, "run.json"), `{"repo":"/tmp/repo","base":"0123456789abcdef","initialAgents":1,"maxAgents":1,"peerReview":false,"status":"completed","startedAt":"2026-02-01T10:00:00.000Z","finishedAt":"2026-02-01T10:00:05.000Z"}`+"\n")
	writeFile(filepath.Join(shared, "identities.jsonl"), `{"slot":"worker1","account":"worker1-g1","generation":1,"status":"active","createdAt":"2026-02-01T10:00:01.000Z"}`+"\n")
	writeFile(filepath.Join(shared, "board.jsonl"), `{"seq":1,"label":"G1","type":"OBSERVED","slot":"worker1","account":"worker1-g1","text":"legacy observation","createdAt":"2026-02-01T10:00:02.000Z"}`+"\n")
	writeFile(filepath.Join(shared, "messages.jsonl"), `{"seq":1,"id":"M1","from":"worker1","fromAccount":"worker1-g1","to":"team","text":"legacy message","createdAt":"2026-02-01T10:00:03.000Z"}`+"\n")
	writeFile(filepath.Join(shared, "reviews.jsonl"), `{"seq":1,"kind":"request","id":"R1","branch":"feat/old","head":"abc123","authorSlot":"worker1","authorAccount":"worker1-g1","note":"legacy review","createdAt":"2026-02-01T10:00:04.000Z"}`+"\n")
	if err := os.MkdirAll(filepath.Join(oldDir, "turns", "worker1", "t1"), 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(filepath.Join(oldDir, "turns", "worker1", "t1", "turn.json"), `{"slot":"worker1","account":"worker1-g1","turn":1,"startedAt":"2026-02-01T10:00:01.000Z","status":"completed","durationMs":1000}`+"\n")

	events, err := store.ReadEvents(oldDir)
	if err != nil || len(events) != 0 {
		t.Fatalf("legacy ReadEvents = %+v, %v; want empty", events, err)
	}
	if _, err := os.Stat(store.RunPaths(oldDir).Events); !os.IsNotExist(err) {
		t.Fatalf("reading a legacy run created events.jsonl: %v", err)
	}
	board, err := store.BoardRead(oldDir)
	if err != nil || !strings.Contains(board, "legacy observation") {
		t.Fatalf("BoardRead = %q, %v", board, err)
	}
	messages, err := store.ReadMessages(oldDir)
	if err != nil || len(messages) != 1 || messages[0].Text != "legacy message" {
		t.Fatalf("ReadMessages = %+v, %v", messages, err)
	}
	reviews, err := store.ReadJSONL[map[string]any](store.RunPaths(oldDir).Reviews)
	if err != nil || len(reviews) != 1 || reviews[0]["id"] != "R1" {
		t.Fatalf("reviews = %+v, %v", reviews, err)
	}
	identities, err := store.ReadIdentities(oldDir)
	if err != nil || len(identities) != 1 || identities[0].Status != "active" {
		t.Fatalf("identities = %+v, %v", identities, err)
	}

	// A run without skills or hooks config keeps the historical behaviour and
	// still writes a valid append-only event log.
	f := setup(t)
	dir := f.runOK(`
neil board write OBSERVED "default run without skills"
neil retire --reason "legacy-compatible run done"
`, map[string]any{"peerReview": false, "maxAgents": 1, "maxTurnsPerAgent": 1})
	events = readEvents(t, dir)
	assertContiguousEvents(t, events)
	if countEvents(events, "board.note", "noteType", "OBSERVED") != 1 {
		t.Fatalf("default run missing board.note event:\n%s", read(t, dir, "shared/events.jsonl"))
	}
	if countEvents(events, "run.started", "", "") != 1 || countEvents(events, "run.finished", "", "") != 1 {
		t.Fatalf("default run missing run events:\n%s", read(t, dir, "shared/events.jsonl"))
	}
}
