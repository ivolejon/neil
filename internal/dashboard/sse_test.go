package dashboard

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type sseMessage struct {
	event string
	data  string
}

func readSSEMessage(r *bufio.Reader) (sseMessage, error) {
	var msg sseMessage
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return sseMessage{}, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if msg.event == "" && msg.data == "" {
				continue
			}
			return msg, nil
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			msg.event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		}
		if strings.HasPrefix(line, "data:") {
			msg.data = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
	}
}

func startEventServer(t *testing.T, dir string, opts Options) *httptest.Server {
	t.Helper()
	ts := httptest.NewUnstartedServer(nil)
	host := ts.Listener.Addr().String()
	ts.Config.Handler = handlerWithOptions(runFiles(dir), host, map[string]asset{}, opts)
	ts.Start()
	t.Cleanup(ts.Close)
	return ts
}

func openEventStream(t *testing.T, ts *httptest.Server) (*http.Response, *bufio.Reader, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events", nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		cancel()
		t.Fatalf("event stream status %d: %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		resp.Body.Close()
		cancel()
		t.Fatalf("event stream content type = %q", ct)
	}
	if resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		resp.Header.Get("Content-Security-Policy") == "" || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		resp.Body.Close()
		cancel()
		t.Fatalf("event stream security headers = %v", resp.Header)
	}
	return resp, bufio.NewReader(resp.Body), cancel
}

func TestEventStreamPushesInitialChangedSnapshotsAndObservedTime(t *testing.T) {
	oldInterval := eventStreamInterval
	eventStreamInterval = 20 * time.Millisecond
	t.Cleanup(func() { eventStreamInterval = oldInterval })

	dir := t.TempDir()
	publish(t, dir, "run.json", runStart)
	publish(t, dir, "shared/board.jsonl", `{"seq":1,"slot":"worker1","account":"worker1-g1","type":"FACT","text":"first entry","createdAt":"2026-02-01T10:00:02Z"}`)
	ts := startEventServer(t, dir, Options{})
	resp, reader, cancel := openEventStream(t, ts)
	defer func() { resp.Body.Close(); cancel() }()

	first, err := readSSEMessage(reader)
	if err != nil || first.event != "snapshot" {
		t.Fatalf("first stream message = %+v, %v", first, err)
	}
	if !json.Valid([]byte(first.data)) || !strings.Contains(first.data, "first entry") || strings.Contains(first.data, `"code"`) || strings.Contains(first.data, "PRIVATE") {
		t.Fatalf("initial snapshot = %s", first.data)
	}

	observed, err := readSSEMessage(reader)
	if err != nil || observed.event != "observed" {
		t.Fatalf("observed stream message = %+v, %v", observed, err)
	}
	if _, err := time.Parse(time.RFC3339Nano, observed.data); err != nil {
		t.Fatalf("observed time %q: %v", observed.data, err)
	}

	publish(t, dir, "shared/board.jsonl", `{"seq":1,"slot":"worker1","account":"worker1-g1","type":"FACT","text":"first entry","createdAt":"2026-02-01T10:00:02Z"}
{"seq":2,"slot":"worker1","account":"worker1-g1","type":"FACT","text":"second entry","createdAt":"2026-02-01T10:00:03Z"}`)
	for {
		msg, err := readSSEMessage(reader)
		if err != nil {
			t.Fatalf("waiting for changed snapshot: %v", err)
		}
		if msg.event == "failed" {
			t.Fatalf("unexpected failed event: %s", msg.data)
		}
		if msg.event == "observed" {
			continue
		}
		if msg.event == "snapshot" && strings.Contains(msg.data, "second entry") {
			break
		}
	}
}

func TestEventStreamPushesLiveCodeChanges(t *testing.T) {
	oldInterval := eventStreamInterval
	eventStreamInterval = 25 * time.Millisecond
	t.Cleanup(func() { eventStreamInterval = oldInterval })

	dir, _, _ := makeCodeFixture(t)
	team := filepath.Join(dir, "shared", "team.git")
	checkout := filepath.Join(dir, "agents", "agent-1", "checkout")
	if err := os.RemoveAll(checkout); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(checkout), 0700); err != nil {
		t.Fatal(err)
	}
	testGit(t, filepath.Dir(checkout), "2026-02-01T10:00:06Z", "agent-1", "clone", "-q", team, checkout)
	writeTestFile(t, filepath.Join(checkout, "live.txt"), "FIRST_LIVE\n")

	ts := startEventServer(t, dir, Options{ShowCode: true})
	resp, reader, cancel := openEventStream(t, ts)
	defer func() { resp.Body.Close(); cancel() }()

	first, err := readSSEMessage(reader)
	if err != nil || first.event != "snapshot" || !strings.Contains(first.data, `"code":{"available":true`) || !strings.Contains(first.data, "FIRST_LIVE") {
		t.Fatalf("initial code snapshot = %+v, %v", first, err)
	}
	writeTestFile(t, filepath.Join(checkout, "live.txt"), "SECOND_LIVE\n")
	for {
		msg, err := readSSEMessage(reader)
		if err != nil {
			t.Fatalf("waiting for live code snapshot: %v", err)
		}
		if msg.event == "failed" {
			t.Fatalf("unexpected failed event: %s", msg.data)
		}
		if msg.event == "snapshot" && strings.Contains(msg.data, "SECOND_LIVE") {
			return
		}
	}
}

func TestEventStreamRespectsShowCodeFlag(t *testing.T) {
	oldInterval := eventStreamInterval
	eventStreamInterval = 20 * time.Millisecond
	t.Cleanup(func() { eventStreamInterval = oldInterval })

	dir, _, _ := makeCodeFixture(t)
	ts := startEventServer(t, dir, Options{})
	resp, reader, cancel := openEventStream(t, ts)
	defer func() { resp.Body.Close(); cancel() }()
	first, err := readSSEMessage(reader)
	if err != nil || first.event != "snapshot" {
		t.Fatalf("first stream message = %+v, %v", first, err)
	}
	for _, forbidden := range []string{`"code"`, "PRIVATE_COMMITTED_CONTENT", "PRIVATE_UNMERGED_BRANCH_CONTENT", "PRIVATE_UNCOMMITTED"} {
		if strings.Contains(first.data, forbidden) {
			t.Errorf("flag-off event stream leaked %q: %s", forbidden, first.data)
		}
	}
}

func TestEventStreamRecoversAfterReadFailure(t *testing.T) {
	oldInterval := eventStreamInterval
	eventStreamInterval = 20 * time.Millisecond
	t.Cleanup(func() { eventStreamInterval = oldInterval })

	dir := t.TempDir()
	publish(t, dir, "run.json", runStart)
	publish(t, dir, "shared/board.jsonl", `{"seq":1,"slot":"worker1","account":"worker1-g1","type":"FACT","text":"clean entry","createdAt":"2026-02-01T10:00:02Z"}`)
	ts := startEventServer(t, dir, Options{})
	resp, reader, cancel := openEventStream(t, ts)
	defer func() { resp.Body.Close(); cancel() }()
	if first, err := readSSEMessage(reader); err != nil || first.event != "snapshot" {
		t.Fatalf("first stream message = %+v, %v", first, err)
	}
	publish(t, dir, "shared/board.jsonl", "PRIVATE_INVALID_JSON")
	for {
		msg, err := readSSEMessage(reader)
		if err != nil {
			t.Fatalf("waiting for failed event: %v", err)
		}
		if msg.event == "observed" {
			continue
		}
		if msg.event != "failed" || !json.Valid([]byte(msg.data)) || strings.Contains(msg.data, "PRIVATE_") {
			t.Fatalf("unexpected failure message = %+v", msg)
		}
		break
	}
	publish(t, dir, "shared/board.jsonl", `{"seq":1,"slot":"worker1","account":"worker1-g1","type":"FACT","text":"recovered entry","createdAt":"2026-02-01T10:00:02Z"}`)
	for {
		msg, err := readSSEMessage(reader)
		if err != nil {
			t.Fatalf("waiting for recovered snapshot: %v", err)
		}
		if msg.event == "snapshot" && strings.Contains(msg.data, "recovered entry") {
			return
		}
	}
}

func TestEventStreamSecurityAndSafeErrors(t *testing.T) {
	oldInterval := eventStreamInterval
	eventStreamInterval = 20 * time.Millisecond
	t.Cleanup(func() { eventStreamInterval = oldInterval })

	dir := t.TempDir()
	publish(t, dir, "run.json", runStart)
	ts := startEventServer(t, dir, Options{})

	// Host and method checks run before opening the stream.
	wrongHost := httptest.NewRequest(http.MethodGet, "http://rebind.example.test/api/events", nil)
	wrongHost.Host = "rebind.example.test"
	rec := httptest.NewRecorder()
	handlerWithOptions(runFiles(dir), "127.0.0.1:12345", map[string]asset{}, Options{}).ServeHTTP(rec, wrongHost)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong Host /api/events status = %d", rec.Code)
	}
	post := httptest.NewRequest(http.MethodPost, "http://"+ts.Listener.Addr().String()+"/api/events", nil)
	post.Host = ts.Listener.Addr().String()
	rec = httptest.NewRecorder()
	handlerWithOptions(runFiles(dir), ts.Listener.Addr().String(), map[string]asset{}, Options{}).ServeHTTP(rec, post)
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != http.MethodGet {
		t.Fatalf("POST /api/events status=%d Allow=%q", rec.Code, rec.Header().Get("Allow"))
	}

	publish(t, dir, "shared/board.jsonl", "PRIVATE_INVALID_JSON")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusInternalServerError || !json.Valid(body) ||
		strings.Contains(string(body), "PRIVATE_") || strings.Contains(string(body), dir) {
		t.Fatalf("bad event stream error: status=%d body=%q err=%v", resp.StatusCode, body, err)
	}
}
