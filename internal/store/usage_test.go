package store

import (
	"math"
	"strings"
	"testing"
)

func int64ptr(v int64) *int64       { return &v }
func float64ptr(v float64) *float64 { return &v }

func TestUsageRecordPreservesUnknownAndZero(t *testing.T) {
	dir := eventFixture(t)
	zero := int64(0)
	records := []UsageRecord{
		{Agent: "agent-1", Turn: 1, Model: "p/m", InputTokens: int64ptr(100), OutputTokens: int64ptr(20), CostUSD: float64ptr(0), Source: "usage-file"},
		{Agent: "agent-1", Turn: 2, Model: "p/m", TotalTokens: &zero, CostUSD: float64ptr(0), Source: "pi-json"},
		{Agent: "agent-2", Turn: 1, Source: "unknown"},
	}
	for _, r := range records {
		if _, err := AppendUsage(dir, r); err != nil {
			t.Fatalf("AppendUsage(%+v): %v", r, err)
		}
	}
	got, err := ReadUsage(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d usage records, want 3", len(got))
	}
	if got[0].TotalTokens == nil || *got[0].TotalTokens != 120 {
		t.Errorf("component tokens should resolve to total 120: %+v", got[0])
	}
	if got[0].CostUSD == nil || *got[0].CostUSD != 0 {
		t.Errorf("reported zero cost must stay known zero: %+v", got[0])
	}
	if got[1].TotalTokens == nil || *got[1].TotalTokens != 0 {
		t.Errorf("reported zero tokens must stay known zero: %+v", got[1])
	}
	if got[2].TotalTokens != nil || got[2].CostUSD != nil {
		t.Errorf("unreported usage must stay unknown: %+v", got[2])
	}
	if got[2].Agent != "agent-2" || got[2].Slot != "agent-2" || got[2].Account != "agent-2" {
		t.Errorf("slot/account should default to the agent: %+v", got[2])
	}
	if got[2].Model != "unknown" || got[2].Source != "unknown" {
		t.Errorf("missing model/source should normalize to unknown: %+v", got[2])
	}

	summary := SummarizeUsage(got)
	if summary.Records != 3 || summary.TotalTokens != 120 || summary.CostUSD != 0 {
		t.Errorf("unexpected summary: %+v", summary)
	}
	if summary.KnownTokenRecords != 2 || summary.UnknownTokenRecords != 1 || summary.KnownCostRecords != 2 || summary.UnknownCostRecords != 1 {
		t.Errorf("unknown coverage lost: %+v", summary)
	}
}

func TestUsageValidationAndMissingLog(t *testing.T) {
	dir := eventFixture(t)
	if records, err := ReadUsage(dir); err != nil || len(records) != 0 {
		t.Fatalf("missing usage log should read empty: %+v, %v", records, err)
	}
	nan := math.NaN()
	bad := []UsageRecord{
		{Agent: "worker1", Turn: 1},
		{Agent: "agent-1", Turn: 0},
		{Agent: "agent-1", Turn: 1, InputTokens: int64ptr(-1)},
		{Agent: "agent-1", Turn: 1, CostUSD: &nan},
		{Agent: "agent-1", Turn: 1, CostUSD: float64ptr(-0.01)},
		{Agent: "agent-1", Turn: 1, Source: "Bad Source"},
		{Agent: "agent-1", Turn: 1, At: "not-a-time"},
	}
	for _, r := range bad {
		if _, err := AppendUsage(dir, r); err == nil {
			t.Errorf("AppendUsage(%+v) succeeded, want rejection", r)
		}
	}
}

func TestEvaluateBudgetPercentWarningAndExhaustion(t *testing.T) {
	summary := SummarizeUsage([]UsageRecord{
		{Agent: "agent-1", Turn: 1, TotalTokens: int64ptr(800), CostUSD: float64ptr(5), Source: "pi-json"},
		{Agent: "agent-1", Turn: 2, TotalTokens: int64ptr(200), Source: "pi-json"},
	})
	limits := BudgetLimits{MaxTokens: 1000, MaxCostUSD: 25, WarnAtPercent: 80}
	e := EvaluateBudget(limits, summary)
	if e.Percent != 100 || !e.Exhausted || !e.Warn {
		t.Fatalf("expected exhausted+warn at 100%%: %+v", e)
	}
	if !strings.Contains(e.Reason, "maxTokens") || !strings.Contains(e.Warning, "Budget warning") {
		t.Errorf("missing clear reason/warning: %+v", e)
	}

	// 80% exactly reaches the default warning threshold but is not exhausted.
	near := SummarizeUsage([]UsageRecord{{Agent: "agent-1", Turn: 1, TotalTokens: int64ptr(800), Source: "pi-json"}})
	e = EvaluateBudget(BudgetLimits{MaxTokens: 1000}, near)
	if e.Warn != true || e.Exhausted || e.Percent != 80 || !strings.Contains(e.Warning, "80%") {
		t.Errorf("expected 80%% warning without exhaustion: %+v", e)
	}

	// Cost percentage participates in the same threshold.
	costNear := SummarizeUsage([]UsageRecord{{Agent: "agent-1", Turn: 1, TotalTokens: int64ptr(10), CostUSD: float64ptr(20), Source: "pi-json"}})
	e = EvaluateBudget(BudgetLimits{MaxTokens: 1000, MaxCostUSD: 25, WarnAtPercent: 80}, costNear)
	if !e.Warn || e.Exhausted || e.CostPercent != 80 || !strings.Contains(e.Warning, "cost") {
		t.Errorf("expected cost warning: %+v", e)
	}

	// Unknown usage is not zero spend and cannot trigger a limit by itself,
	// but it stays visible in the summary.
	unknown := SummarizeUsage([]UsageRecord{{Agent: "agent-1", Turn: 1, Source: "unknown"}})
	e = EvaluateBudget(BudgetLimits{MaxTokens: 1000, MaxCostUSD: 25}, unknown)
	if e.Warn || e.Exhausted || e.Summary.UnknownTokenRecords != 1 || e.Summary.UnknownCostRecords != 1 {
		t.Errorf("unknown usage must stay unknown and not look like zero spend: %+v", e)
	}
	if e.Summary.TotalTokens != 0 || e.Summary.CostUSD != 0 {
		t.Errorf("known totals should contain only known values: %+v", e.Summary)
	}

	// No configured limits is inert.
	e = EvaluateBudget(BudgetLimits{}, summary)
	if e.Warn || e.Exhausted || e.Percent != 0 {
		t.Errorf("unconfigured budget should be inert: %+v", e)
	}
}
