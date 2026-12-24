package runner_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/store"
)

// piJSONScript returns a fake Pi executable that emits JSON-mode event lines.
// The runner must read usage from assistant message_end records, ignore other
// Pi events, and sum multiple assistant responses within one turn.
func writeFakePi(t *testing.T, f fixture, body string) []string {
	t.Helper()
	dir := filepath.Join(f.dir, "fake-pi-bin")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "pi")
	f.write(path, "#!/bin/sh\nset -eu\n"+body+"\n", 0700)
	return []string{path, "--print", "--mode", "json", "--no-session", "--", "{prompt}"}
}

type budgetRunRecord struct {
	Status       string         `json:"status"`
	Error        string         `json:"error"`
	StopReason   string         `json:"stopReason"`
	ResultBranch string         `json:"resultBranch"`
	PatchPath    string         `json:"patchPath"`
	Turns        int            `json:"turns"`
	TurnsByAgent map[string]int `json:"turnsByAgent"`
	Usage        *usageSummary  `json:"usage"`
	Budget       *budgetSummary `json:"budget"`
	AgentsUsed   int            `json:"agentsUsed"`
}

type usageSummary struct {
	Records             int   `json:"records"`
	TotalTokens         int64 `json:"totalTokens"`
	KnownTokenRecords   int   `json:"knownTokenRecords"`
	UnknownTokenRecords int   `json:"unknownTokenRecords"`
	KnownCostRecords    int   `json:"knownCostRecords"`
	UnknownCostRecords  int   `json:"unknownCostRecords"`
}

type budgetSummary struct {
	MaxTokens     int64   `json:"maxTokens"`
	MaxCostUSD    float64 `json:"maxCostUsd"`
	WarnAtPercent float64 `json:"warnAtPercent"`
	Percent       float64 `json:"percent"`
	Exhausted     bool    `json:"exhausted"`
	Reason        string  `json:"reason"`
}

func readBudgetRun(t *testing.T, dir string) budgetRunRecord {
	t.Helper()
	var record budgetRunRecord
	if err := json.Unmarshal([]byte(read(t, dir, "run.json")), &record); err != nil {
		t.Fatal(err)
	}
	return record
}

func readUsageRecords(t *testing.T, dir string) []store.UsageRecord {
	t.Helper()
	records, err := store.ReadUsage(dir)
	if err != nil {
		t.Fatal(err)
	}
	return records
}

func boardNotes(t *testing.T, dir string) []store.Note {
	t.Helper()
	notes, err := store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	if err != nil {
		t.Fatal(err)
	}
	return notes
}

// A reachable next turn must not start once the budget is exhausted. The stop
// is a run policy, not an agent failure: run.json stays completed, the reason
// is explicit, and result-branch/patch publication still runs.
func TestBudgetExhaustionStopsNewTurnsAndPreservesArtifacts(t *testing.T) {
	f := setup(t)
	var runDir string
	progress := progressFunc(func(line string) {
		if strings.HasPrefix(line, "Run directory: ") {
			runDir, _, _ = strings.Cut(strings.TrimPrefix(line, "Run directory: "), "\n")
		}
		if strings.HasPrefix(line, "Finished agent-1 turn 1") && runDir != "" {
			// Make agent-1 runnable for a second turn. Without a budget stop
			// the scheduler would start t2 at the next round boundary.
			if _, err := store.AppendMessage(runDir, store.Message{
				From: "agent-2", FromAccount: "agent-2", To: "agent-1", Text: "continue with another turn",
			}); err != nil {
				t.Errorf("append wake message: %v", err)
			}
		}
	})
	agent := writeFakePi(t, f, `
printf '%s\n' "$NEIL_AGENT" >> "$NEIL_RUN/invocation-count"
if [ "$NEIL_AGENT" = agent-1 ]; then
  git fetch -q origin main
  git checkout -q -b work origin/main
  printf 'landed\n' > landed.txt
  git add landed.txt
  git -c user.name=agent-1 -c user.email=agent-1@neil.local -c commit.gpgsign=false commit -qm "land work"
  git push -q origin work
  neil merge work >&2
fi
printf '%s\n' '{"type":"message_end","message":{"role":"assistant","model":"fake-model","provider":"fake-provider","usage":{"input":80,"output":30,"cacheRead":0,"cacheWrite":0,"cost":{"total":0.5}}}}'
`)
	dir, output, err := f.runContext(context.Background(), "", map[string]any{
		"peerReview": false, "maxAgents": 1, "maxTurnsPerAgent": 4,
		"agent":  agent,
		"budget": map[string]any{"maxTokens": 100, "maxCostUsd": 25, "warnAtPercent": 80},
		"output": map[string]any{"branch": "feat/budget-stop", "patch": true},
	}, progress)
	if err != nil {
		t.Fatalf("budget stop must not fail the run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	record := readBudgetRun(t, dir)
	if record.Status != "completed" || record.Error != "" {
		t.Errorf("budget stop must be a completed policy stop, not an agent failure: %+v", record)
	}
	if record.StopReason == "" || !strings.Contains(strings.ToLower(record.StopReason), "maxtokens") {
		t.Errorf("run.json lacks clear budget stopReason: %+v", record)
	}
	if record.Turns != 1 || record.TurnsByAgent["agent-1"] != 1 {
		t.Errorf("a new turn started after budget exhaustion: turns=%d byAgent=%v", record.Turns, record.TurnsByAgent)
	}
	if _, err := os.Stat(filepath.Join(dir, "turns", "agent-1", "t2")); !os.IsNotExist(err) {
		t.Errorf("second turn directory exists after budget exhaustion: %v", err)
	}
	if invocations := strings.Fields(read(t, dir, "invocation-count")); len(invocations) != 1 {
		t.Errorf("adapter ran %d times, want 1: %v", len(invocations), invocations)
	}
	// Patch and result-branch publication rules stay intact for a policy stop.
	if record.ResultBranch != "feat/budget-stop" {
		t.Errorf("result branch not published: %+v", record)
	}
	if record.PatchPath == "" || !strings.HasSuffix(record.PatchPath, "implementation.patch") {
		t.Errorf("patch path missing: %+v", record)
	}
	contains(t, read(t, dir, "implementation.patch"), "landed.txt", "+landed")
	if record.Usage == nil || record.Usage.TotalTokens != 110 || record.Usage.KnownTokenRecords != 1 {
		t.Errorf("run.json usage summary missing/incomplete: %+v", record.Usage)
	}
	if record.Budget == nil || !record.Budget.Exhausted || !strings.Contains(strings.ToLower(record.Budget.Reason), "maxtokens") {
		t.Errorf("run.json budget summary missing exhaustion reason: %+v", record.Budget)
	}
	records := readUsageRecords(t, dir)
	if len(records) != 1 || records[0].Agent != "agent-1" || records[0].Turn != 1 || records[0].Model != "fake-model" ||
		records[0].TotalTokens == nil || *records[0].TotalTokens != 110 || records[0].CostUSD == nil || *records[0].CostUSD != 0.5 ||
		records[0].Source != "pi-json" {
		t.Errorf("unexpected usage records: %+v", records)
	}
	if got := read(t, f.repo, "greeting.txt"); got != "uncommitted source edit\n" {
		t.Errorf("source greeting changed to %q", got)
	}
	if got := f.git("rev-parse", "HEAD"); got != f.base {
		t.Errorf("source HEAD changed to %s", got)
	}
}

// Pi JSON mode reports usage on assistant message_end records. Multiple
// responses in one turn are summed, and a turn with no reported usage is
// recorded as unknown instead of zero.
func TestPiJSONUsageAndUnknownAreRecorded(t *testing.T) {
	f := setup(t)
	agent := writeFakePi(t, f, `
case "$NEIL_AGENT" in
agent-1)
  printf '%s\n' '{"type":"session","id":"s1"}'
  printf '%s\n' '{"type":"message_end","message":{"role":"user","content":[]}}'
  printf '%s\n' '{"type":"message_end","message":{"role":"assistant","model":"fake-model","provider":"fake-provider","usage":{"input":100,"output":50,"cacheRead":0,"cacheWrite":0,"cost":{"total":0.10}}}}'
  printf '%s\n' '{"type":"message_end","message":{"role":"assistant","model":"fake-model","provider":"fake-provider","usage":{"input":20,"output":10,"cacheRead":5,"cacheWrite":2,"cost":{"total":0.05}}}}'
  ;;
agent-2)
  printf '%s\n' '{"type":"message_end","message":{"role":"user","content":[]}}'
  ;;
*) exit 12 ;;
esac
`)
	dir, output, err := f.run("", map[string]any{
		"peerReview": true, "maxAgents": 2, "maxTurnsPerAgent": 1, "agent": agent,
		"budget": map[string]any{"maxTokens": 1000, "maxCostUsd": 10, "warnAtPercent": 80},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	record := readBudgetRun(t, dir)
	if record.Status != "completed" || record.StopReason != "" {
		t.Errorf("unexpected run state: %+v", record)
	}
	records := readUsageRecords(t, dir)
	byAgent := map[string][]store.UsageRecord{}
	for _, r := range records {
		byAgent[r.Agent] = append(byAgent[r.Agent], r)
	}
	if len(byAgent["agent-1"]) == 0 {
		t.Fatalf("no usage records for agent-1: %+v", records)
	}
	var total int64 = 187
	var tokens int64
	var cost float64
	for _, r := range byAgent["agent-1"] {
		if r.Turn != 1 || r.Model != "fake-model" || r.Source != "pi-json" || r.TotalTokens == nil || r.CostUSD == nil {
			t.Errorf("unexpected known usage record: %+v", r)
			continue
		}
		tokens += *r.TotalTokens
		cost += *r.CostUSD
	}
	if tokens != total || cost < 0.149 || cost > 0.151 {
		t.Errorf("Pi JSON usage sum = %d tokens / $%f, want 187 / $0.15: %+v", tokens, cost, byAgent["agent-1"])
	}
	unknown := byAgent["agent-2"]
	if len(unknown) == 0 {
		t.Fatalf("missing unknown usage record for agent-2: %+v", records)
	}
	for _, r := range unknown {
		if r.Turn != 1 || r.TotalTokens != nil || r.CostUSD != nil || r.Source != "unknown" {
			t.Errorf("unreported usage must stay unknown, not zero: %+v", r)
		}
	}
	summary := store.SummarizeUsage(records)
	if summary.TotalTokens != 187 || summary.UnknownTokenRecords == 0 || summary.UnknownTokenRecords != len(unknown) {
		t.Errorf("unknown usage was lost in summary: %+v (records=%+v)", summary, records)
	}
	if record.Usage == nil || record.Usage.TotalTokens != 187 || record.Usage.UnknownTokenRecords == 0 {
		t.Errorf("run.json usage summary does not preserve unknown usage: %+v", record.Usage)
	}
}

// Non-Pi adapters report usage through the optional NEIL_USAGE_FILE protocol.
// The runner supplies the per-turn path, stamps agent/turn, and keeps
// explicit zero values distinct from missing fields.
func TestUsageFileProtocolRecordsNonPiAdapterUsage(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(`
test -n "$NEIL_USAGE_FILE"
test "$NEIL_USAGE_FILE" = "$NEIL_RUN/turns/$NEIL_AGENT/t1/usage-report.json"
cat > "$NEIL_USAGE_FILE" <<'JSON'
{"model":"other-model","inputTokens":0,"outputTokens":0,"cacheReadTokens":0,"cacheWriteTokens":0,"totalTokens":0,"costUsd":0}
{"model":"other-model","inputTokens":10,"outputTokens":5,"cacheReadTokens":2,"cacheWriteTokens":1,"totalTokens":18,"costUsd":0.02}
JSON
`, map[string]any{
		"peerReview": false, "maxTurnsPerAgent": 1,
		"budget": map[string]any{"maxTokens": 1000, "maxCostUsd": 25, "warnAtPercent": 80},
		"output": map[string]any{"branch": false, "patch": false},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	record := readBudgetRun(t, dir)
	if record.Status != "completed" || record.StopReason != "" || record.Usage == nil ||
		record.Usage.Records != 1 || record.Usage.TotalTokens != 18 || record.Usage.UnknownTokenRecords != 0 {
		t.Errorf("unexpected run.json usage for usage-file protocol: %+v usage=%+v", record, record.Usage)
	}
	records := readUsageRecords(t, dir)
	if len(records) != 1 {
		t.Fatalf("usage records: %+v", records)
	}
	r := records[0]
	if r.Agent != "agent-1" || r.Turn != 1 || r.Model != "other-model" || r.Source != "usage-file" ||
		r.InputTokens == nil || *r.InputTokens != 10 || r.OutputTokens == nil || *r.OutputTokens != 5 ||
		r.CacheReadTokens == nil || *r.CacheReadTokens != 2 || r.CacheWriteTokens == nil || *r.CacheWriteTokens != 1 ||
		r.TotalTokens == nil || *r.TotalTokens != 18 || r.CostUSD == nil || *r.CostUSD < 0.019999 || *r.CostUSD > 0.020001 {
		t.Errorf("unexpected usage-file record: %+v", r)
	}
}

// Reaching warnAtPercent writes one board warning; repeated checks inside the
// cooldown must not spam the board.
func TestBudgetWarningAppearsOnBoardWithCooldown(t *testing.T) {
	f := setup(t)
	agent := writeFakePi(t, f, `
if [ "$NEIL_AGENT" = agent-2 ]; then
  if [ ! -d "$NEIL_RUN/turns/$NEIL_AGENT/t2" ]; then
    neil msg send agent-1 "wake for another turn" >&2
  fi
  exit 0
fi
if [ -d "$NEIL_RUN/turns/$NEIL_AGENT/t2" ]; then
  printf '%s\n' '{"type":"message_end","message":{"role":"assistant","model":"fake-model","usage":{"input":1,"output":1,"cacheRead":0,"cacheWrite":0,"cost":{"total":0.01}}}}'
else
  printf '%s\n' '{"type":"message_end","message":{"role":"assistant","model":"fake-model","usage":{"input":50,"output":30,"cacheRead":0,"cacheWrite":0,"cost":{"total":0.10}}}}'
fi
`)
	dir, output, err := f.run("", map[string]any{
		"peerReview": true, "maxAgents": 2, "maxTurnsPerAgent": 2, "agent": agent,
		"budget": map[string]any{"maxTokens": 100, "maxCostUsd": 25, "warnAtPercent": 80},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	record := readBudgetRun(t, dir)
	if record.Status != "completed" || record.StopReason != "" {
		t.Errorf("warning run should complete without exhaustion: %+v", record)
	}
	notes := boardNotes(t, dir)
	warnings := []store.Note{}
	for _, n := range notes {
		if n.Type == "OBSERVED" && strings.HasPrefix(n.Text, "Budget warning:") {
			warnings = append(warnings, n)
		}
	}
	if len(warnings) != 1 {
		t.Fatalf("expected exactly one cooldown-limited board warning, got %d: %+v", len(warnings), warnings)
	}
	if warnings[0].Slot != "system" || warnings[0].Account != "system" || !strings.Contains(warnings[0].Text, "80%") {
		t.Errorf("unexpected warning note: %+v", warnings[0])
	}
	records := readUsageRecords(t, dir)
	summary := store.SummarizeUsage(records)
	if summary.TotalTokens != 82 || summary.UnknownTokenRecords == 0 {
		t.Errorf("unexpected usage totals for warning run: %+v records=%+v", summary, records)
	}
}

// Exhausting the budget on the final turn still records the explicit policy
// stop reason in run.json even when no next turn was queued.
func TestBudgetExhaustionAtFinalTurnRecordsStopReason(t *testing.T) {
	f := setup(t)
	agent := writeFakePi(t, f, `
printf '%s\n' '{"type":"message_end","message":{"role":"assistant","model":"final-model","usage":{"input":100,"output":50,"cacheRead":0,"cacheWrite":0,"cost":{"total":0.4}}}}'
`)
	dir, output, err := f.run("", map[string]any{
		"peerReview": false, "maxTurnsPerAgent": 1, "agent": agent,
		"budget": map[string]any{"maxTokens": 100, "maxCostUsd": 25, "warnAtPercent": 80},
		"output": map[string]any{"branch": false, "patch": false},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	record := readBudgetRun(t, dir)
	if record.Status != "completed" || record.Error != "" || record.Turns != 1 {
		t.Errorf("unexpected final-turn run record: %+v", record)
	}
	if !strings.Contains(strings.ToLower(record.StopReason), "maxtokens") {
		t.Errorf("final-turn exhaustion did not record stopReason: %+v", record)
	}
	if record.Budget == nil || !record.Budget.Exhausted || !strings.Contains(strings.ToLower(record.Budget.Reason), "maxtokens") {
		t.Errorf("final-turn run.json budget summary missing exhaustion: %+v", record.Budget)
	}
	records := readUsageRecords(t, dir)
	if len(records) != 1 || records[0].TotalTokens == nil || *records[0].TotalTokens != 150 || records[0].Source != "pi-json" {
		t.Errorf("unexpected final-turn usage: %+v", records)
	}
}
