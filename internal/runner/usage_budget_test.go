package runner_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type usageRunRecord struct {
	Status       string `json:"status"`
	Error        string `json:"error"`
	StopReason   string `json:"stopReason"`
	ResultBranch string `json:"resultBranch"`
	PatchPath    string `json:"patchPath"`
	Usage        *struct {
		Records             int     `json:"records"`
		TotalTokens         int64   `json:"totalTokens"`
		CostUSD             float64 `json:"costUsd"`
		KnownTokenRecords   int     `json:"knownTokenRecords"`
		UnknownTokenRecords int     `json:"unknownTokenRecords"`
		UnknownCostRecords  int     `json:"unknownCostRecords"`
	} `json:"usage"`
	Budget *struct {
		MaxTokens  int64   `json:"maxTokens"`
		MaxCostUSD float64 `json:"maxCostUsd"`
		Percent    float64 `json:"percent"`
		Exhausted  bool    `json:"exhausted"`
		Reason     string  `json:"reason"`
	} `json:"budget"`
}

func readUsageRun(t *testing.T, dir string) usageRunRecord {
	t.Helper()
	var record usageRunRecord
	if err := json.Unmarshal([]byte(read(t, dir, "run.json")), &record); err != nil {
		t.Fatal(err)
	}
	return record
}

func TestBudgetStopPreservesPatchAndBranchAndReportsUsage(t *testing.T) {
	f := setup(t)
	script := adapterFunctions + `
make_branch team-work landed.txt
printf 'follow-up\n' >> landed.txt
git add landed.txt
git commit -qm 'follow-up'
git push -q origin team-work
neil merge team-work
cat > "$NEIL_USAGE_FILE" <<'JSON'
{"model":"fake/model","inputTokens":900,"outputTokens":200,"totalTokens":1100,"costUsd":1.25,"source":"usage-file"}
JSON
`
	dir, output, err := f.run(script, map[string]any{
		"peerReview": false, "maxTurnsPerAgent": 4,
		"budget": map[string]any{"maxTokens": 1000, "maxCostUsd": 25, "warnAtPercent": 80},
		"output": map[string]any{"branch": "feat/budget-stop", "patch": true},
	})
	if err != nil {
		t.Fatalf("budget policy stop must not be an agent error: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	record := readUsageRun(t, dir)
	if record.Status != "completed" || record.Error != "" || !strings.Contains(record.StopReason, "budget exhausted") || !strings.Contains(record.StopReason, "maxTokens") {
		t.Fatalf("unexpected run policy stop record: %+v\n%s", record, output)
	}
	if record.ResultBranch == "" || record.PatchPath == "" {
		t.Fatalf("budget stop dropped output artifacts: %+v", record)
	}
	if got := read(t, dir, "implementation.patch"); !strings.Contains(got, "+++ b/landed.txt") || !strings.Contains(got, "+follow-up") {
		t.Errorf("budget stop patch lost merged work:\n%s", got)
	}
	if got := f.git("rev-parse", "refs/heads/"+record.ResultBranch); got == f.base {
		t.Errorf("result branch did not preserve merged team main: %s", got)
	}
	if record.Usage == nil || record.Usage.Records != 1 || record.Usage.TotalTokens != 1100 || record.Usage.CostUSD != 1.25 ||
		record.Usage.KnownTokenRecords != 1 || record.Usage.UnknownTokenRecords != 0 {
		t.Errorf("unexpected run usage summary: %+v", record.Usage)
	}
	if record.Budget == nil || !record.Budget.Exhausted || record.Budget.MaxTokens != 1000 || record.Budget.Percent < 109.99 || record.Budget.Percent > 110.01 || !strings.Contains(record.Budget.Reason, "maxTokens") {
		t.Errorf("unexpected run budget summary: %+v", record.Budget)
	}
	usageLog := read(t, dir, "shared/usage.jsonl")
	contains(t, usageLog, `"agent":"agent-1"`, `"turn":1`, `"model":"fake/model"`, `"totalTokens":1100`, `"costUsd":1.25`, `"source":"usage-file"`)
	board := read(t, dir, "shared/board.jsonl")
	contains(t, board, "Budget warning:", "110%")
	if strings.Count(board, "Budget warning:") != 1 {
		t.Errorf("expected one cooldown-limited board warning:\n%s", board)
	}
	// Only the first turn may have run; the exhausted budget must prevent a
	// second turn even though the warning board note made one runnable.
	if turns := readUsageRun(t, dir); turns.Usage == nil || turns.Usage.Records != 1 {
		t.Fatalf("budget stop still started another turn: %+v", turns)
	}
}

func TestLiveBudgetStopsPreparingTurnWithoutCancelingActiveTurn(t *testing.T) {
	f := setup(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("NEIL_TEST_GIT", realGit)
	t.Setenv("NEIL_TEST_GATE", f.dir)
	t.Setenv("PATH", f.dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	// The second turn pauses during read-only preparation, after the scheduler
	// has selected it but before it starts. Only release it once usage is live.
	f.write(filepath.Join(f.dir, "git"), `#!/bin/sh
set -eu
if [ "${3-}" = rev-parse ] && [ "${4-}" = refs/heads/main ]; then
  if ! mkdir "$NEIL_TEST_GATE/first-preparation" 2>/dev/null; then
    touch "$NEIL_TEST_GATE/preparing"
    n=0
    while [ ! -f "$NEIL_TEST_GATE/release" ]; do
      n=$((n + 1))
      if [ "$n" -ge 400 ]; then echo 'timed out waiting for budget test gate' >&2; exit 1; fi
      sleep 0.02
    done
  fi
fi
exec "$NEIL_TEST_GIT" "$@"
`, 0700)
	dir := f.runOK(`
mkdir "$NEIL_TEST_GATE/adapter-started"
while [ ! -f "$NEIL_TEST_GATE/preparing" ]; do sleep 0.02; done
printf '{"at":"2026-02-01T10:00:00Z","agent":"%s","turn":1,"costUsd":1}\n' "$NEIL_AGENT" > "$NEIL_RUN/shared/usage.tmp"
mv "$NEIL_RUN/shared/usage.tmp" "$NEIL_RUN/shared/usage.jsonl"
# A warning while our adapter is still running proves the scheduler checked
# live usage, independently of any post-turn accounting.
while ! grep -q 'Budget warning:' "$NEIL_RUN/shared/board.jsonl"; do sleep 0.02; done
touch "$NEIL_TEST_GATE/release"
touch "$NEIL_TEST_GATE/adapter-finished"
`, map[string]any{
		"maxAgents": 2, "maxTurnsPerAgent": 1,
		"timeoutSeconds": 5, "runTimeoutSeconds": 10,
		"budget": map[string]any{"maxCostUsd": 1},
		"output": map[string]any{"branch": false, "patch": false},
	})
	if record := readMetrics(t, dir); record.Turns != 1 || record.Status != "completed" {
		t.Fatalf("expected just the active turn to complete: %+v", record)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "adapter-finished")); err != nil {
		t.Fatalf("active adapter did not finish: %v", err)
	}
	if record := readUsageRun(t, dir); !strings.Contains(record.StopReason, "maxCostUsd") {
		t.Fatalf("expected a cost budget stop, got %q", record.StopReason)
	}
}

func TestUnknownUsageIsExplicitAndNeverTriggersBudgets(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(`:`, map[string]any{
		"peerReview": false, "maxTurnsPerAgent": 1,
		"budget": map[string]any{"maxTokens": 10, "maxCostUsd": 1, "warnAtPercent": 80},
		"output": map[string]any{"branch": false, "patch": false},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, output)
	}
	record := readUsageRun(t, dir)
	if record.Status != "completed" || record.StopReason != "" {
		t.Fatalf("unknown usage must not look like exhausted spend: %+v", record)
	}
	if record.Usage == nil || record.Usage.UnknownTokenRecords != 1 || record.Usage.UnknownCostRecords != 1 ||
		record.Usage.KnownTokenRecords != 0 || record.Usage.TotalTokens != 0 {
		t.Errorf("unexpected unknown usage summary: %+v", record.Usage)
	}
	usageLog := read(t, dir, "shared/usage.jsonl")
	contains(t, usageLog, `"source":"unknown"`, `"agent":"agent-1"`)
	if strings.Contains(usageLog, "totalTokens") || strings.Contains(usageLog, "costUsd") {
		t.Errorf("unknown usage must omit numeric fields instead of writing zero:\n%s", usageLog)
	}
	if record.Budget == nil || record.Budget.Exhausted || record.Budget.Percent != 0 {
		t.Errorf("unknown usage must not trigger exhaustion: %+v", record.Budget)
	}
	board := read(t, dir, "shared/board.jsonl")
	if strings.Contains(board, "Budget warning:") {
		t.Errorf("unknown usage emitted a budget warning:\n%s", board)
	}
}

func TestPiJSONModeUsageIsReadWithoutNEILUsageFile(t *testing.T) {
	f := setup(t)
	pi := filepath.Join(f.dir, "pi")
	script := `#!/bin/sh
set -eu
printf '%s\n' "$@" > "$NEIL_RUN/pi-args"
cat <<'JSON'
{"type":"session","version":3}
{"type":"message_update","usage":{"input":999,"output":999,"totalTokens":1998,"cost":{"total":9.99}},"assistantMessageEvent":{"type":"text_delta","delta":"x"}}
{"type":"message_end","message":{"role":"assistant","model":"provider/pi-model","usage":{"input":300,"output":100,"cacheRead":50,"cacheWrite":50,"totalTokens":500,"cost":{"input":0.1,"output":0.2,"cacheRead":0.05,"cacheWrite":0.05,"total":0.4}}}}
JSON
`
	if err := os.WriteFile(pi, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	dir, output, err := f.run("unused", map[string]any{
		"peerReview": false, "maxTurnsPerAgent": 1,
		"agent":  []string{pi, "--print", "--", "{prompt}"},
		"budget": map[string]any{"maxTokens": 600, "maxCostUsd": 1, "warnAtPercent": 80},
		"output": map[string]any{"branch": false, "patch": false},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	args := read(t, dir, "pi-args")
	contains(t, args, "--mode\njson\n")
	record := readUsageRun(t, dir)
	if record.Usage == nil || record.Usage.Records != 1 || record.Usage.TotalTokens != 500 || record.Usage.CostUSD != 0.4 || record.Usage.UnknownTokenRecords != 0 {
		t.Errorf("unexpected Pi usage summary: %+v", record.Usage)
	}
	usageLog := read(t, dir, "shared/usage.jsonl")
	contains(t, usageLog, `"source":"pi-json"`, `"model":"provider/pi-model"`, `"totalTokens":500`, `"inputTokens":300`, `"costUsd":0.4`)
	if strings.Contains(usageLog, "1998") || strings.Contains(usageLog, "9.99") {
		t.Errorf("message_update usage was double counted:\n%s", usageLog)
	}
	contains(t, read(t, dir, "shared/board.jsonl"), "Budget warning:", "83%")
}
