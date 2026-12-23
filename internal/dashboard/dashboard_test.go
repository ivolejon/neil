package dashboard

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

func publish(t *testing.T, dir, path, text string) {
	t.Helper()
	if err := store.AtomicWrite(filepath.Join(dir, path), []byte(text)); err != nil {
		t.Fatal(err)
	}
}

const runStart = `{"base":"abc123","workers":2,"status":"running","startedAt":"2026-02-01T10:00:00Z","repo":"/PRIVATE_REPO","checks":"PRIVATE_CHECKS"}`
const turnPath = "turns/worker1/g1-t1/turn.json"

func TestSnapshotProjectsPublishedActivity(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, "run.json", runStart)
	publish(t, dir, "shared/identities.jsonl", `{"slot":"worker1","account":"worker1-g1","generation":1,"createdAt":"2026-02-01T10:00:01Z","status":"active"}
{"slot":"worker1","account":"worker1-g1","generation":1,"createdAt":"2026-02-01T10:00:01Z","status":"retired","retiredAt":"2026-02-01T10:00:12Z"}
{"slot":"worker1","account":"worker1-g2","generation":2,"createdAt":"2026-02-01T10:00:13Z","status":"active"}
`)
	publish(t, dir, "shared/board.jsonl", `{"slot":"worker1","account":"worker1-g1","type":"CLAIM","text":"Use <tags> as text","detail":"PRIVATE_DETAIL","createdAt":"2026-02-01T10:00:04+00:00","expiresAt":"2026-02-01T11:00:04Z"}
{"slot":"worker1","account":"worker1-g1","type":"FAIL","text":"First approach did not work","createdAt":"2026-02-01T10:00:09Z"}
`)
	publish(t, dir, "shared/messages.jsonl", `{"from":"worker1","fromAccount":"worker1-g1","to":"worker2","text":"Hello\n<em>worker2</em>","createdAt":"2026-02-01T11:00:03+01:00"}`)
	publish(t, dir, "shared/reviews.jsonl", `{"kind":"request","id":"R1","branch":"worker1/example","head":"abc123","authorSlot":"worker1","authorAccount":"worker1-g1","note":"Please review it","createdAt":"2026-02-01T10:00:05Z"}
{"kind":"review","requestId":"R1","branch":"worker1/example","head":"abc123","reviewerSlot":"worker2","reviewerAccount":"worker2-g1","decision":"changes","note":"Needs a test","createdAt":"2026-02-01T10:00:06Z"}
{"kind":"review","requestId":"R1","branch":"worker1/example","head":"abc123","reviewerSlot":"worker2","reviewerAccount":"worker2-g1","decision":"approve","note":"Verified","createdAt":"2026-02-01T10:00:07Z"}
{"kind":"merged","requestId":"R1","branch":"worker1/example","head":"abc123","commit":"def456","mergedBySlot":"worker1","mergedByAccount":"worker1-g1","note":"PRIVATE_CHECK_OUTPUT","createdAt":"2026-02-01T10:00:08Z"}
`)
	publish(t, dir, turnPath, `{"slot":"worker1","account":"worker1-g1","turn":1,"startedAt":"2026-02-01T10:00:02Z","status":"failed","durationMs":1234,"error":"PRIVATE_DIAGNOSTIC"}`)
	publish(t, dir, "turns/worker1/g2-t2/turn.json", `{"slot":"worker1","account":"worker1-g2","turn":2,"startedAt":"2026-02-01T10:00:14Z","status":"running","durationMs":0}`)
	publish(t, dir, "turns/worker2/g1-t1/prompt.md", "PRIVATE_PROMPT")
	publish(t, dir, "turns/worker2/g1-t1/.neil-in-progress", `{"bad":"private temp file"}`)
	s, err := runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != "running" || s.Workers != 2 || s.Name != filepath.Base(dir) || s.FinishedAt != nil || s.StartedAt.Format(time.RFC3339) != "2026-02-01T10:00:00Z" || s.ObservedAt.IsZero() {
		t.Errorf("unexpected run metadata: %+v", s.runRecord)
	}
	if len(s.Identities) != 2 || s.Identities[0].RetiredAt == nil || s.Identities[1].RetiredAt != nil || s.Identities[1].Generation != 2 {
		t.Errorf("unexpected identities: %+v", s.Identities)
	}
	if len(s.Turns) != 2 || s.Turns[0].Status != "failed" || s.Turns[0].DurationMs != 1234 || s.Turns[1].Status != "running" || s.Turns[1].DurationMs != 0 {
		t.Errorf("unexpected turns: %+v", s.Turns)
	}
	want := []struct{ kind, label string }{{"message", "To worker2"}, {"board", "CLAIM"}, {"review", "Review requested"}, {"review", "Changes requested"}, {"review", "Review approved"}, {"merge", "Merged into main"}, {"board", "FAIL"}}
	if len(s.Events) != len(want) {
		t.Fatalf("unexpected events: %+v", s.Events)
	}
	for i, e := range s.Events {
		if e.Kind != want[i].kind || e.Label != want[i].label || e.At.Location() != time.UTC || (i > 0 && e.At.Before(s.Events[i-1].At)) {
			t.Errorf("unexpected event %d: %+v", i, e)
		}
	}
	if s.Events[0].Text != "Hello\n<em>worker2</em>" || s.Events[1].Text != "Use <tags> as text" || s.Events[1].ExpiresAt == nil || !strings.Contains(s.Events[2].Text, "Please review it") || s.Events[3].Account != "worker2-g1" || !strings.Contains(s.Events[5].Text, "def456") {
		t.Errorf("lost recorded event details: %+v", s.Events)
	}
	b, err := json.Marshal(s)
	if err != nil || strings.Contains(string(b), "PRIVATE_") {
		t.Errorf("unexpected JSON: %s (%v)", b, err)
	}
}

const agentRun = `{"base":"abc123","initialAgents":1,"maxAgents":4,"agentsUsed":2,"turnsByAgent":{"agent-1":1,"agent-2":1},"status":"completed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:06Z"}`

func TestStableAgentSnapshot(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, "run.json", agentRun)
	publish(t, dir, "shared/identities.jsonl", `{"slot":"agent-1","account":"agent-1","generation":0,"createdAt":"2026-02-01T10:00:00Z","status":"active"}
{"slot":"agent-1","account":"agent-1","createdAt":"2026-02-01T10:00:00Z","status":"retired","retiredAt":"2026-02-01T10:00:03Z"}
{"slot":"agent-2","account":"agent-2","createdAt":"2026-02-01T10:00:04Z","status":"active"}
`)
	publish(t, dir, "shared/recruit-requests.jsonl", `{"seq":1,"id":"RQ1","requester":"agent-1","task":"Check the docs","createdAt":"2026-02-01T10:00:02Z"}
{"seq":2,"id":"RQ2","requester":"agent-1","task":"Check the docs","createdAt":"2026-02-01T10:00:02Z"}
{"seq":3,"id":"RQ3","requester":"agent-2","task":"Check the tests","createdAt":"2026-02-01T10:00:05Z"}
`)
	publish(t, dir, "shared/recruit-decisions.jsonl", `{"requestId":"RQ1","status":"accepted","agent":"agent-2","createdAt":"2026-02-01T10:00:04Z"}
{"requestId":"RQ2","status":"rejected","reason":"duplicate task","createdAt":"2026-02-01T10:00:04Z"}
`)
	publish(t, dir, "shared/messages.jsonl", `{"from":"agent-1","fromAccount":"agent-1","to":"team","text":"Goal context","createdAt":"2026-02-01T10:00:01Z"}`)
	publish(t, dir, "turns/agent-1/t1/turn.json", `{"slot":"agent-1","account":"agent-1","turn":1,"startedAt":"2026-02-01T10:00:01Z","status":"completed","durationMs":2000}`)
	publish(t, dir, "turns/agent-2/t1/turn.json", `{"slot":"agent-2","account":"agent-2","turn":1,"startedAt":"2026-02-01T10:00:05Z","status":"completed","durationMs":1000}`)
	publish(t, dir, "turns/agent-2/t2/prompt.md", "PRIVATE_PROMPT")
	publish(t, dir, turnPath, "PRIVATE_LEGACY")
	publish(t, dir, "turns/agent-1/g1-t1/turn.json", "PRIVATE_LEGACY")
	s, err := runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if s.InitialAgents == nil || *s.InitialAgents != 1 || s.AgentsUsed == nil || *s.AgentsUsed != 2 || s.MaxAgents != 4 || s.Workers != 0 || s.TurnsByAgent["agent-2"] != 1 {
		t.Errorf("unexpected run metadata: %+v", s.runRecord)
	}
	if len(s.Identities) != 2 || s.Identities[0].Account != "agent-1" || s.Identities[0].RetiredAt == nil || s.Identities[1].Account != "agent-2" || s.Identities[1].RetiredAt != nil {
		t.Errorf("unexpected identities: %+v", s.Identities)
	}
	if len(s.Turns) != 2 || s.Turns[0].Account != "agent-1" || s.Turns[1].Account != "agent-2" || s.Turns[0].Turn != 1 || s.Turns[1].Turn != 1 {
		t.Errorf("unexpected turns: %+v", s.Turns)
	}
	want := []struct{ kind, account, label, text string }{
		{"message", "agent-1", "To team", "Goal context"},
		{"recruit", "agent-1", "Recruitment requested", "RQ1 · Check the docs"},
		{"recruit", "agent-1", "Recruitment requested", "RQ2 · Check the docs"},
		{"recruit", "agent-1", "Recruitment accepted", "RQ1 → agent-2"},
		{"recruit", "agent-1", "Recruitment rejected", "RQ2 · duplicate task"},
		{"recruit", "agent-2", "Recruitment requested", "RQ3 · Check the tests"},
	}
	if len(s.Events) != len(want) {
		t.Fatalf("unexpected events: %+v", s.Events)
	}
	for i, e := range s.Events {
		v := want[i]
		if e.Kind != v.kind || e.Account != v.account || e.Slot != v.account || e.Label != v.label || e.Text != v.text {
			t.Errorf("unexpected event %d: %+v", i, e)
		}
	}
	b, err := json.Marshal(s)
	if err != nil || strings.Contains(string(b), `"workers"`) || strings.Contains(string(b), `"generation"`) || strings.Contains(string(b), `"agentLimitMode"`) || strings.Contains(string(b), "PRIVATE_") {
		t.Errorf("unexpected JSON: %s (%v)", b, err)
	}
}

func TestConcurrentAgentLimitProjection(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name, mode string
		valid      bool
	}{
		{"concurrent", `,"agentLimitMode":"concurrent"`, true},
		{"historical lifetime", "", false},
		{"unrecognized mode", `,"agentLimitMode":"other"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			publish(t, dir, "run.json", `{"base":"abc123","initialAgents":2,"maxAgents":3,"agentsUsed":4`+tc.mode+`}`)
			s, err := runFiles(dir).snapshot()
			if !tc.valid {
				if err == nil {
					t.Fatal("accepted agentsUsed above maxAgents without concurrent mode")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(s)
			if err != nil || !strings.Contains(string(b), `"agentLimitMode":"concurrent"`) ||
				!strings.Contains(string(b), `"maxAgents":3`) || !strings.Contains(string(b), `"agentsUsed":4`) {
				t.Errorf("unexpected projection: %s (%v)", b, err)
			}
		})
	}
}

func TestLegacySnapshot(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, "run.json", `{"base":"abc","workers":1,"finishedAt":"2026-02-01T11:00:00+01:00"}`)
	run := runFiles(dir)
	s, err := run.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != "completed" || s.StartedAt.Format(time.RFC3339) != "2026-02-01T10:00:00Z" || s.Identities == nil || s.Turns == nil || s.Events == nil {
		t.Errorf("unexpected legacy empty run: %+v", s)
	}
	publish(t, dir, "run.json", `{"base":"abc","workers":1}`)
	s, err = run.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != "unknown" || !s.StartedAt.Equal(s.ObservedAt) {
		t.Errorf("unexpected legacy unfinished empty run: %+v", s)
	}
	publish(t, dir, "shared/board.jsonl", `{"slot":"worker1","account":"worker1-g1","type":"FACT","text":"A later activity","createdAt":"2026-02-01T10:00:05Z"}`)
	publish(t, dir, turnPath, `{"slot":"worker1","account":"worker1-g1","turn":1,"startedAt":"2026-02-01T10:00:02Z","status":"completed","durationMs":5000}`)
	publish(t, dir, "turns/agent-1/t1/turn.json", "PRIVATE_STABLE_AGENT")
	publish(t, dir, "shared/recruit-requests.jsonl", "PRIVATE_STABLE_AGENT")
	s, err = run.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != "unknown" || s.StartedAt.Format(time.RFC3339) != "2026-02-01T10:00:02Z" {
		t.Errorf("expected earliest recorded start: %+v", s)
	}
}

func TestSnapshotIgnoresSymlinks(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	publish(t, dir, "run.json", runStart)
	publish(t, other, "board.jsonl", `{"type":"FACT","text":"PRIVATE_OTHER","createdAt":"2026-02-01T10:00:04Z"}`)
	publish(t, other, "turn.json", `{"slot":"worker1","account":"worker1-g1","turn":1,"startedAt":"2026-02-01T10:00:02Z","status":"completed","durationMs":5000}`)
	link := func(old, new string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(new), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(old, new); err != nil {
			t.Fatal(err)
		}
	}
	link(other, filepath.Join(dir, "shared"))
	link(other, filepath.Join(dir, "turns/worker1/g1-t1"))
	link(filepath.Join(other, "turn.json"), filepath.Join(dir, "turns/worker1/g1-t2/turn.json"))
	s, err := runFiles(dir).snapshot()
	if err != nil || len(s.Events)+len(s.Turns) != 0 {
		t.Errorf("snapshot used a link: %+v (%v)", s, err)
	}
}

func TestServe(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, "run.json", runStart)
	publish(t, dir, turnPath, `{"slot":"worker1","account":"worker1-g1","turn":1,"startedAt":"2026-02-01T10:00:02Z","status":"running","durationMs":0}`)
	publish(t, dir, "turns/worker1/g1-t1/stdout.txt", "PRIVATE_OUTPUT")
	assets := fstest.MapFS{
		"index.html": {Data: []byte("index")}, "app.js": {Data: []byte("app")}, "style.css": {Data: []byte("style")},
		"private.txt": {Data: []byte("not public")},
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r, w := io.Pipe()
	defer r.Close()
	done := make(chan error, 1)
	go func() {
		err := Serve(ctx, dir, w, assets)
		w.CloseWithError(err)
		done <- err
	}()
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "http://127.0.0.1:") {
		t.Fatalf("unexpected URL: %q, %v", line, err)
	}
	url := strings.TrimSpace(line)
	client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request := func(method, path, host string, status int) (string, http.Header) {
		t.Helper()
		req, err := http.NewRequest(method, url+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if host != "" {
			req.Host = host
		}
		req.Header.Set("Origin", "https://example.test")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || status != resp.StatusCode || resp.Header.Get("Access-Control-Allow-Origin") != "" || resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: got status %d headers %v, %v; want %d with no CORS or caching", method, path, resp.StatusCode, resp.Header, err, status)
		}
		return string(body), resp.Header
	}
	for _, tc := range []struct{ path, data, mime string }{{"", "index", "text/html"}, {"app.js", "app", "text/javascript"}, {"style.css", "style", "text/css"}} {
		if body, h := request(http.MethodGet, tc.path, "", 200); body != tc.data || !strings.HasPrefix(h.Get("Content-Type"), tc.mime) || h.Get("Content-Security-Policy") == "" {
			t.Errorf("asset %q: body=%q headers=%v", tc.path, body, h)
		}
	}
	for _, path := range []string{"private.txt", "index.html", "app.js/", "../app.js", "%61pp.js", "api%2frun", "run.json", "shared/board.jsonl", "turns/worker1/g1-t1/stdout.txt"} {
		request(http.MethodGet, path, "", 404)
	}
	request(http.MethodGet, "api/run", "rebind.example.test", 403)
	request(http.MethodPost, "api/run", "", 405)
	request(http.MethodOptions, "api/run", "", 405)
	before, _ := request(http.MethodGet, "api/run", "", 200)
	if !strings.Contains(before, `"status":"running"`) || !strings.Contains(before, `"durationMs":0`) {
		t.Errorf("missing running metadata: %s", before)
	}
	publish(t, dir, turnPath, `{"slot":"worker1","account":"worker1-g1","turn":1,"startedAt":"2026-02-01T10:00:02Z","status":"failed","durationMs":15,"error":"PRIVATE_OUTPUT"}`)
	publish(t, dir, "run.json", `{"base":"abc123","workers":2,"status":"failed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:03Z","resultBranch":"chore/invalid","patchPath":"/PRIVATE_PATCH"}`)
	after, _ := request(http.MethodGet, "api/run", "", 200)
	var s snapshot
	if err := json.Unmarshal([]byte(after), &s); err != nil || s.Status != "failed" || s.FinishedAt == nil || len(s.Turns) != 1 || s.Turns[0].Status != "failed" || s.Turns[0].DurationMs != 15 || strings.Contains(after, "PRIVATE_") || strings.Contains(after, `"resultBranch"`) || strings.Contains(after, `"patchPath"`) {
		t.Errorf("missing clean terminal metadata: %s (%v)", after, err)
	}
	publish(t, dir, "run.json", `{"base":"abc123","initialAgents":2,"maxAgents":2,"status":"completed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:03Z","resultBranch":"feat/agent-dashboard","patchPath":"/PRIVATE_PATCH"}`)
	completed, _ := request(http.MethodGet, "api/run", "", 200)
	if !strings.Contains(completed, `"resultBranch":"feat/agent-dashboard"`) || strings.Contains(completed, "PRIVATE_") || strings.Contains(completed, `"patchPath"`) {
		t.Errorf("expected only the branch to be published: %s", completed)
	}
	publish(t, dir, "shared/board.jsonl", "PRIVATE_INVALID_JSON")
	bad, _ := request(http.MethodGet, "api/run", "", 500)
	if !json.Valid([]byte(bad)) || strings.Contains(bad, "PRIVATE_") || strings.Contains(bad, dir) {
		t.Errorf("bad error response: %q", bad)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("server did not stop")
	}
}

func TestMessageRouteProtocolAndAckProjection(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, "run.json", `{"base":"abc123","initialAgents":2,"maxAgents":4,"agentsUsed":2,"status":"completed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:08Z"}`)
	publish(t, dir, "shared/identities.jsonl", `{"slot":"agent-1","account":"agent-1","createdAt":"2026-02-01T10:00:00Z","status":"active"}
{"slot":"agent-2","account":"agent-2","createdAt":"2026-02-01T10:00:00Z","status":"active"}
`)
	publish(t, dir, "shared/messages.jsonl", `{"seq":1,"id":"M1","from":"agent-1","fromAccount":"agent-1","to":"agent-2","text":"Direct request","createdAt":"2026-02-01T10:00:01Z"}
{"seq":2,"id":"M2","from":"agent-1","fromAccount":"agent-1","to":"team","text":"Team update","createdAt":"2026-02-01T10:00:02Z"}
{"seq":3,"id":"M3","from":"agent-2","fromAccount":"agent-2","to":"agent-1","text":"Waiting for a turn","createdAt":"2026-02-01T10:00:03Z"}
`)
	publish(t, dir, "turns/agent-1/t1/turn.json", `{"slot":"agent-1","account":"agent-1","turn":1,"startedAt":"2026-02-01T10:00:06Z","status":"completed","durationMs":1000}`)
	publish(t, dir, "turns/agent-2/t1/turn.json", `{"slot":"agent-2","account":"agent-2","turn":1,"startedAt":"2026-02-01T10:00:05Z","status":"completed","durationMs":1000}`)
	publish(t, dir, "shared/cursors/agent-1.json", `{"boardSeq":0,"messageSeq":2}`)
	publish(t, dir, "shared/cursors/agent-2.json", `{"boardSeq":0,"messageSeq":2}`)
	s, err := runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Events) != 3 {
		t.Fatalf("events: %+v", s.Events)
	}
	direct, broadcast, pending := s.Events[0], s.Events[1], s.Events[2]
	if direct.MessageID != "M1" || direct.To != "agent-2" || direct.Protocol != "a2a" || len(direct.Acks) != 1 || direct.Acks[0].Account != "agent-2" || direct.Acks[0].DeliveredAt == nil || direct.Acks[0].DeliveredAt.Format(time.RFC3339) != "2026-02-01T10:00:05Z" || direct.Acks[0].AckedAt != nil {
		t.Errorf("direct message projection: %+v", direct)
	}
	if broadcast.MessageID != "M2" || broadcast.To != "team" || broadcast.Protocol != "broadcast" || len(broadcast.Acks) != 1 || broadcast.Acks[0].Account != "agent-2" || broadcast.Acks[0].DeliveredAt == nil || broadcast.Acks[0].DeliveredAt.Format(time.RFC3339) != "2026-02-01T10:00:05Z" || broadcast.Acks[0].AckedAt != nil {
		t.Errorf("broadcast message projection: %+v", broadcast)
	}
	if pending.MessageID != "M3" || pending.Protocol != "a2a" || len(pending.Acks) != 1 || pending.Acks[0].Account != "agent-1" || pending.Acks[0].DeliveredAt != nil || pending.Acks[0].AckedAt != nil {
		t.Errorf("pending message projection: %+v", pending)
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	containsAll := []string{`"messageId":"M1"`, `"to":"agent-2"`, `"protocol":"a2a"`, `"account":"agent-2"`, `"protocol":"broadcast"`}
	for _, want := range containsAll {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %s in %s", want, b)
		}
	}
}

func TestRecordedMessageDeliveriesAndAcksProjectExactTimes(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, "run.json", `{"base":"abc123","initialAgents":2,"maxAgents":4,"agentsUsed":2,"status":"completed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:12Z"}`)
	publish(t, dir, "shared/identities.jsonl", `{"slot":"agent-1","account":"agent-1","createdAt":"2026-02-01T10:00:00Z","status":"active"}
{"slot":"agent-2","account":"agent-2","createdAt":"2026-02-01T10:00:00Z","status":"active"}
`)
	publish(t, dir, "shared/messages.jsonl", `{"seq":1,"id":"M1","from":"agent-1","fromAccount":"agent-1","to":"agent-2","text":"Direct request","createdAt":"2026-02-01T10:00:01Z"}
{"seq":2,"id":"M2","from":"agent-1","fromAccount":"agent-1","to":"team","text":"Team update","createdAt":"2026-02-01T10:00:02Z"}
`)
	publish(t, dir, "shared/message-deliveries.jsonl", `{"seq":1,"messageId":"M1","account":"agent-2","createdAt":"2026-02-01T10:00:07Z"}
{"seq":2,"messageId":"M2","account":"agent-2","createdAt":"2026-02-01T10:00:08Z"}
{"seq":3,"messageId":"M1","account":"agent-2","createdAt":"2026-02-01T10:00:10Z"}
`)
	publish(t, dir, "shared/message-acks.jsonl", `{"seq":1,"messageId":"M1","account":"agent-2","createdAt":"2026-02-01T10:00:09Z"}
`)
	s, err := runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Events) != 2 {
		t.Fatalf("events: %+v", s.Events)
	}
	direct, broadcast := s.Events[0], s.Events[1]
	if len(direct.Acks) != 1 || direct.Acks[0].Account != "agent-2" || direct.Acks[0].DeliveredAt == nil || direct.Acks[0].DeliveredAt.Format(time.RFC3339) != "2026-02-01T10:00:07Z" || direct.Acks[0].AckedAt == nil || direct.Acks[0].AckedAt.Format(time.RFC3339) != "2026-02-01T10:00:09Z" {
		t.Errorf("recorded direct delivery/ack: %+v", direct)
	}
	if len(broadcast.Acks) != 1 || broadcast.Acks[0].Account != "agent-2" || broadcast.Acks[0].DeliveredAt == nil || broadcast.Acks[0].DeliveredAt.Format(time.RFC3339) != "2026-02-01T10:00:08Z" || broadcast.Acks[0].AckedAt != nil {
		t.Errorf("recorded broadcast delivery/ack: %+v", broadcast)
	}
	b, err := json.Marshal(s)
	if err != nil || !strings.Contains(string(b), `"deliveredAt"`) || !strings.Contains(string(b), `"ackedAt"`) {
		t.Errorf("receipt fields missing: %s (%v)", b, err)
	}
}
