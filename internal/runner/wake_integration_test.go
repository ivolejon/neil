package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWakeRampDoesNotAffectSmallTeam(t *testing.T) {
	f := setup(t)
	started := time.Now()
	dir, output, err := f.run(`
echo "$NEIL_AGENT" >> "$NEIL_RUN/starts.log"
case "$NEIL_AGENT" in
  agent-1|agent-2) neil retire --reason "small team done" ;;
  *) echo "unexpected agent $NEIL_AGENT" >&2; exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 2, "maxTurnsPerAgent": 1,
		"timeoutSeconds": 10, "runTimeoutSeconds": 20,
		// maxAgents == threshold: the team never exceeds the threshold.
		"wake": map[string]any{"maxStaggerSeconds": 5, "rampAgentThreshold": 2, "backoffSeconds": 0},
	})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	if elapsed > 3*time.Second {
		t.Fatalf("small team was delayed by ramp: elapsed=%v", elapsed)
	}
	starts := strings.Fields(strings.TrimSpace(read(t, dir, "starts.log")))
	if len(starts) != 2 {
		t.Fatalf("expected exactly two starts, got %v", starts)
	}
	seen := map[string]int{}
	for _, id := range starts {
		seen[id]++
	}
	if seen["agent-1"] != 1 || seen["agent-2"] != 1 {
		t.Fatalf("small team agents dropped or started twice: %v", seen)
	}
}

func TestWakeRampSpreadsLargeTeamStartsWithoutDroppingAgents(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(`
echo "$NEIL_AGENT $(date +%s)" >> "$NEIL_RUN/starts.log"
case "$NEIL_AGENT" in
  agent-1)
    neil recruit "Helper ramp 1"
    neil recruit "Helper ramp 2"
    neil recruit "Helper ramp 3"
    i=0
    while [ "$i" -lt 1000 ]; do
      lines=0
      if [ -f "$NEIL_RUN/starts.log" ]; then lines=$(wc -l < "$NEIL_RUN/starts.log" | tr -d ' '); fi
      if [ "$lines" -ge 4 ]; then break; fi
      sleep 0.02
      i=$((i+1))
    done
    sleep 0.3
    neil retire --reason "ramp checked"
    ;;
  agent-2|agent-3|agent-4)
    sleep 0.2
    neil retire --reason "helper done"
    ;;
  *) echo "unexpected agent $NEIL_AGENT" >&2; exit 12 ;;
esac`, map[string]any{
		"peerReview": false, "maxAgents": 4, "maxTurnsPerAgent": 2,
		"timeoutSeconds": 10, "runTimeoutSeconds": 25,
		// With threshold 1 and maxAgents 4 the ramp adds 2s/3, 4s/3 and 2s
		// before agents 2, 3 and 4 start respectively.
		"wake": map[string]any{"maxStaggerSeconds": 2, "rampAgentThreshold": 1, "backoffSeconds": 0},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	lines := strings.Split(strings.TrimSpace(read(t, dir, "starts.log")), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 starts (none dropped or duplicated), got %v", lines)
	}
	seen := map[string]int{}
	var firstSecond, lastSecond int64
	for i, line := range lines {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("malformed start record %q", line)
		}
		seen[fields[0]]++
		sec, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			t.Fatalf("parse timestamp %q: %v", line, err)
		}
		if i == 0 {
			firstSecond = sec
		}
		lastSecond = sec
	}
	for _, id := range []string{"agent-1", "agent-2", "agent-3", "agent-4"} {
		if seen[id] != 1 {
			t.Fatalf("expected %s exactly once, starts: %v", id, seen)
		}
	}
	if spread := lastSecond - firstSecond; spread < 2 {
		t.Fatalf("large team starts were not measurably spread: spread=%ds, lines=%v", spread, lines)
	}
	m := readMetrics(t, dir)
	if m.Status != "completed" || m.AgentsUsed != 4 {
		t.Fatalf("unexpected metrics after ramp run: %+v", m)
	}
}

func TestWakeBackoffRetriesRateLimitThenSucceeds(t *testing.T) {
	f := setup(t)
	started := time.Now()
	dir, output, err := f.run(`
n=0
if [ -f "$NEIL_RUN/attempts" ]; then n=$(cat "$NEIL_RUN/attempts"); fi
n=$((n+1))
echo "$n" > "$NEIL_RUN/attempts"
if [ "$n" -eq 1 ]; then
  echo "HTTP 429 Too Many Requests: rate limit exceeded" >&2
  exit 1
fi
neil retire --reason "recovered after 429"
`, map[string]any{
		"peerReview": false, "maxAgents": 1, "maxTurnsPerAgent": 1,
		"timeoutSeconds": 10, "runTimeoutSeconds": 20,
		"wake": map[string]any{"backoffSeconds": 0.8},
	})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	if got := strings.TrimSpace(read(t, dir, "attempts")); got != "2" {
		t.Fatalf("expected 2 adapter attempts, got %q", got)
	}
	if elapsed < 700*time.Millisecond {
		t.Fatalf("429 backoff was not honored: elapsed=%v", elapsed)
	}
	m := readMetrics(t, dir)
	if m.Status != "completed" || m.AgentsUsed != 1 || m.Turns != 1 || m.TurnsByAgent["agent-1"] != 1 {
		t.Fatalf("unexpected metrics after backoff retry: %+v", m)
	}
}

func TestWakeBackoffRepeatedAdapterFailuresThenSucceeds(t *testing.T) {
	f := setup(t)
	started := time.Now()
	dir, output, err := f.run(`
n=0
if [ -f "$NEIL_RUN/attempts" ]; then n=$(cat "$NEIL_RUN/attempts"); fi
n=$((n+1))
echo "$n" > "$NEIL_RUN/attempts"
if [ "$n" -le 2 ]; then
  echo "adapter failure $n" >&2
  exit 7
fi
neil retire --reason "recovered after repeated failures"
`, map[string]any{
		"peerReview": false, "maxAgents": 1, "maxTurnsPerAgent": 1,
		"timeoutSeconds": 10, "runTimeoutSeconds": 25,
		"wake": map[string]any{"backoffSeconds": 0.4},
	})
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	if got := strings.TrimSpace(read(t, dir, "attempts")); got != "3" {
		t.Fatalf("expected 3 adapter attempts, got %q", got)
	}
	if elapsed < 300*time.Millisecond {
		t.Fatalf("repeated-failure backoff was not honored: elapsed=%v", elapsed)
	}
	if m := readMetrics(t, dir); m.Status != "completed" || m.Turns != 1 {
		t.Fatalf("unexpected metrics after repeated-failure retry: %+v", m)
	}
}

func TestWakeBackoffInterruptedByRunTimeout(t *testing.T) {
	f := setup(t)
	started := time.Now()
	dir, output, err := f.run(`
echo x >> "$NEIL_RUN/attempts"
echo "HTTP 429 rate limited" >&2
exit 1
`, map[string]any{
		"peerReview": false, "maxAgents": 1, "maxTurnsPerAgent": 1,
		"timeoutSeconds": 10, "runTimeoutSeconds": 1,
		"wake": map[string]any{"backoffSeconds": 30},
	})
	elapsed := time.Since(started)
	if err == nil || !strings.Contains(err.Error(), "run timed out") {
		t.Fatalf("expected run timeout, got %v\n%s\n%s", err, output, diagnostics(dir))
	}
	if elapsed > 4*time.Second {
		t.Fatalf("run timeout did not interrupt backoff: elapsed=%v", elapsed)
	}
	if got := strings.TrimSpace(read(t, dir, "attempts")); got != "x" {
		t.Fatalf("adapter was retried during cancelled backoff: attempts=%q", got)
	}
}

func TestWakeBackoffInterruptedByContextCancellation(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	script := `
echo x >> "$NEIL_RUN/attempts"
echo "HTTP 429 rate limited" >&2
exit 1
`
	config := map[string]any{
		"peerReview": false, "maxAgents": 1, "maxTurnsPerAgent": 1,
		"timeoutSeconds": 10, "runTimeoutSeconds": 30,
		"wake": map[string]any{"backoffSeconds": 30},
	}
	var mu sync.Mutex
	var runDir string
	progress := progressFunc(func(line string) {
		if strings.HasPrefix(line, "Run directory: ") {
			dir, _, _ := strings.Cut(strings.TrimPrefix(line, "Run directory: "), "\n")
			mu.Lock()
			runDir = dir
			mu.Unlock()
		}
	})
	type result struct {
		dir    string
		output string
		err    error
	}
	done := make(chan result, 1)
	go func() {
		dir, output, err := f.runContext(ctx, script, config, progress)
		done <- result{dir: dir, output: output, err: err}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		dir := runDir
		mu.Unlock()
		if dir != "" {
			if data, err := os.ReadFile(filepath.Join(dir, "attempts")); err == nil && len(data) > 0 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("adapter did not record its first failed attempt")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancelledAt := time.Now()
	cancel()
	var res result
	select {
	case res = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("context cancellation did not interrupt backoff promptly")
	}
	if res.err == nil || !strings.Contains(res.err.Error(), "context canceled") {
		t.Fatalf("expected context cancellation error, got %v\n%s\n%s", res.err, res.output, diagnostics(res.dir))
	}
	if elapsed := time.Since(cancelledAt); elapsed > 3*time.Second {
		t.Fatalf("cancelled backoff took too long to stop: %v", elapsed)
	}
	if got := strings.TrimSpace(read(t, res.dir, "attempts")); got != "x" {
		t.Fatalf("adapter was retried during cancelled backoff: attempts=%q", got)
	}
}
