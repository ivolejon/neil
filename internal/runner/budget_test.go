package runner

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

func writeUsage(t *testing.T, dir string, records ...store.UsageRecord) {
	t.Helper()
	for _, r := range records {
		if _, err := store.AppendUsage(dir, r); err != nil {
			t.Fatalf("AppendUsage: %v", err)
		}
	}
}

func int64p(v int64) *int64       { return &v }
func float64p(v float64) *float64 { return &v }

func TestBudgetPolicyWarningCooldownAndUnknown(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC)
	policy := newBudgetPolicy(store.BudgetLimits{MaxTokens: 1000, MaxCostUSD: 25, WarnAtPercent: 80})
	policy.now = func() time.Time { return now }

	writeUsage(t, dir,
		store.UsageRecord{Agent: "agent-1", Turn: 1, TotalTokens: int64p(800), CostUSD: float64p(1), Source: "pi-json"},
		store.UsageRecord{Agent: "agent-2", Turn: 1, Source: "unknown"},
	)
	e, err := policy.check(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Warn || e.Exhausted || e.Percent != 80 || e.Summary.UnknownTokenRecords != 1 {
		t.Fatalf("unexpected evaluation: %+v", e)
	}
	notes, err := store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	if err != nil || len(notes) != 1 {
		t.Fatalf("expected one board warning, got %+v (%v)", notes, err)
	}
	if notes[0].Type != "OBSERVED" || !strings.HasPrefix(notes[0].Text, "Budget warning:") || !strings.Contains(notes[0].Text, "80%") || !strings.Contains(notes[0].Text, "unknown") {
		t.Errorf("unexpected warning note: %+v", notes[0])
	}
	if len([]rune(notes[0].Text)) > 100 {
		t.Errorf("warning exceeds board gist cap: %q", notes[0].Text)
	}

	// Same warning within the cooldown must not create another board note.
	now = now.Add(30 * time.Second)
	writeUsage(t, dir, store.UsageRecord{Agent: "agent-2", Turn: 2, TotalTokens: int64p(100), Source: "pi-json"})
	if _, err := policy.check(dir); err != nil {
		t.Fatal(err)
	}
	notes, _ = store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	if len(notes) != 1 {
		t.Fatalf("cooldown violated: %+v", notes)
	}

	// After the cooldown a new warning is allowed.
	now = now.Add(31 * time.Second)
	writeUsage(t, dir, store.UsageRecord{Agent: "agent-2", Turn: 3, TotalTokens: int64p(100), Source: "pi-json"})
	if _, err := policy.check(dir); err != nil {
		t.Fatal(err)
	}
	notes, _ = store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	if len(notes) != 2 {
		t.Fatalf("expected warning after cooldown, got %+v", notes)
	}
}

func TestBudgetPolicyExhaustionReason(t *testing.T) {
	dir := t.TempDir()
	policy := newBudgetPolicy(store.BudgetLimits{MaxTokens: 1000, MaxCostUSD: 25, WarnAtPercent: 80})
	writeUsage(t, dir,
		store.UsageRecord{Agent: "agent-1", Turn: 1, TotalTokens: int64p(600), CostUSD: float64p(10), Source: "pi-json"},
		store.UsageRecord{Agent: "agent-1", Turn: 2, TotalTokens: int64p(400), CostUSD: float64p(5), Source: "pi-json"},
	)
	e, err := policy.evaluate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Exhausted || !e.Warn || !strings.Contains(e.Reason, "maxTokens") || e.Summary.CostUSD != 15 {
		t.Fatalf("unexpected exhaustion evaluation: %+v", e)
	}
}

func TestBudgetPolicyDisabledAndUnknownOnly(t *testing.T) {
	dir := t.TempDir()
	if (newBudgetPolicy(store.BudgetLimits{})).enabled() {
		t.Fatal("empty limits must be disabled")
	}
	writeUsage(t, dir, store.UsageRecord{Agent: "agent-1", Turn: 1, Source: "unknown"})
	policy := newBudgetPolicy(store.BudgetLimits{MaxTokens: 1000, MaxCostUSD: 5})
	e, err := policy.check(dir)
	if err != nil {
		t.Fatal(err)
	}
	if e.Warn || e.Exhausted || e.Summary.TotalTokens != 0 || e.Summary.UnknownTokenRecords != 1 {
		t.Fatalf("unknown usage must not be treated as zero spend: %+v", e)
	}
	// The unknown record is still durable JSON with no numeric fields.
	raw, err := json.Marshal(e.Summary)
	if err != nil || !strings.Contains(string(raw), `"unknownTokenRecords":1`) {
		t.Fatalf("unexpected summary JSON: %s (%v)", raw, err)
	}
}
