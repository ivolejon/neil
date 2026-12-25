package runner_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ivolejon/neil/internal/dashboard"
	"github.com/ivolejon/neil/internal/store"
)

func TestPiReportsUsageWhileRunningAndStopsNextTurnAtBudget(t *testing.T) {
	f := setup(t)
	agent := writeFakePi(t, f, `
# First report reaches the cost limit. The second JSON value is not a
# complete JSONL record until we print its newline.
printf '%s\n%s' \
  '{"type":"message_end","message":{"role":"assistant","model":"live-model","usage":{"totalTokens":110,"cost":{"total":0.5}}}}' \
  '{"type":"message_end","message":{"role":"assistant","model":"live-model","usage":{"totalTokens":12}}}'
while [ ! -f "$NEIL_RUN/complete-line" ]; do sleep 0.02; done
printf '\n'
while [ ! -f "$NEIL_RUN/allow-exit" ]; do sleep 0.02; done
# Accept a valid final JSON value even without a trailing newline at exit.
printf '%s' '{"type":"message_end","message":{"role":"assistant","model":"live-model","usage":{"cost":{"total":0.125}}}}'
`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var runDir string
	var observed chan error
	progress := progressFunc(func(line string) {
		if strings.HasPrefix(line, "Run directory: ") {
			runDir, _, _ = strings.Cut(strings.TrimPrefix(line, "Run directory: "), "\n")
		}
		if strings.HasPrefix(line, "Starting agent-1 turn 1\n") && observed == nil {
			observed = make(chan error, 1)
			go func(dir string, done chan<- error) {
				liveCtx, stop := context.WithTimeout(ctx, 5*time.Second)
				defer stop()
				err := observeLivePiUsage(liveCtx, dir)
				if err != nil {
					cancel()
				}
				done <- err
			}(runDir, observed)
		}
	})
	dir, output, err := f.runContext(ctx, "", map[string]any{
		"peerReview": false, "initialAgents": 1, "maxAgents": 1, "maxTurnsPerAgent": 2,
		"agent":  agent,
		"budget": map[string]any{"maxTokens": 1000, "maxCostUsd": 0.5, "warnAtPercent": 80},
		"output": map[string]any{"branch": false, "patch": false},
	}, progress)
	if observed == nil {
		t.Fatalf("Pi turn did not start: %v\n%s", err, output)
	}
	if liveErr := <-observed; liveErr != nil {
		t.Fatalf("observe live Pi usage: %v\n%s\n%s", liveErr, output, diagnostics(dir))
	}
	if err != nil {
		t.Fatalf("budget exhaustion should not interrupt the active turn: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	record := readUsageRun(t, dir)
	if record.Status != "completed" || !strings.Contains(record.StopReason, "maxCostUsd") || record.Budget == nil || !record.Budget.Exhausted {
		t.Errorf("expected completed budget stop: %+v\n%s", record, output)
	}
	if _, err := os.Stat(filepath.Join(dir, "turns", "agent-1", "t2")); !os.IsNotExist(err) {
		t.Errorf("a new turn was attempted after the live budget was exhausted: %v", err)
	}
	if u := record.Usage; u == nil || u.Records != 3 || u.TotalTokens != 122 || u.CostUSD != 0.625 || u.UnknownCostRecords != 1 || u.UnknownTokenRecords != 1 {
		t.Errorf("unexpected final usage; each event should count exactly once: %+v", u)
	}
}

func observeLivePiUsage(ctx context.Context, dir string) error {
	assets := fstest.MapFS{"index.html": {}, "app.js": {}, "style.css": {}, "favicon.svg": {}}
	ctx, cancel := context.WithCancel(ctx)
	r, w := io.Pipe()
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		w.CloseWithError(dashboard.Serve(ctx, dir, w, assets))
	}()
	defer func() {
		cancel()
		r.Close()
		<-serverDone
	}()
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil {
		return fmt.Errorf("start dashboard: %w", err)
	}
	url := strings.TrimSpace(line) + "api/run"
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	wait := func(records int, tokens int64, unknownCost int, requireWarning bool) error {
		for {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			if err != nil {
				return err
			}
			resp, err := client.Do(req)
			if err != nil {
				return err
			}
			var snapshot struct {
				UsageSummary store.UsageSummary `json:"usageSummary"`
				Turns        []struct{ Status string }
				Events       []struct{ Text string }
			}
			err = json.NewDecoder(resp.Body).Decode(&snapshot)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK || err != nil {
				return fmt.Errorf("dashboard snapshot: %s (%v)", resp.Status, err)
			}
			if len(snapshot.Turns) != 1 || snapshot.Turns[0].Status != "running" {
				return fmt.Errorf("expected one running turn, got %+v", snapshot.Turns)
			}
			warned := false
			for _, e := range snapshot.Events {
				warned = warned || strings.HasPrefix(e.Text, "Budget warning:") && strings.Contains(e.Text, "cost $0.50/$0.50 (100%)")
			}
			u := snapshot.UsageSummary
			if u.Records > records {
				return fmt.Errorf("expected at most %d complete records, got %+v", records, u)
			}
			if u.Records == records && u.TotalTokens == tokens && u.CostUSD == 0.5 && u.UnknownCostRecords == unknownCost && (!requireWarning || warned) {
				return nil
			}
			select {
			case <-ticker.C:
			case <-ctx.Done():
				return fmt.Errorf("waiting for %d live usage records (last summary: %+v, budget warning: %t): %w", records, u, warned, ctx.Err())
			}
		}
	}
	if err := wait(1, 110, 0, true); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "complete-line"), nil, 0600); err != nil {
		return err
	}
	if err := wait(2, 122, 1, false); err != nil {
		return err
	}
	// Make another turn runnable, then let the current turn finish normally.
	if _, err := store.AppendMessage(dir, store.Message{From: "agent-2", FromAccount: "agent-2", To: "agent-1", Text: "continue with another turn"}); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "allow-exit"), nil, 0600)
}
