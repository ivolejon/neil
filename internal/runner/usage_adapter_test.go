package runner

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ivolejon/neil/internal/store"
)

func TestCollectAdapterUsagePiJSONReadsAuthoritativeMessageEnd(t *testing.T) {
	stdout := []byte(`{"type":"session","version":3}
{"type":"message_update","usage":{"input":1,"output":1,"totalTokens":2,"cost":{"total":0.01}},"assistantMessageEvent":{"type":"text_delta","delta":"hi"}}
{"type":"message_end","message":{"role":"user","content":"hi"}}
{"type":"message_end","message":{"role":"assistant","model":"provider/model-a","usage":{"input":100,"output":20,"cacheRead":5,"cacheWrite":2,"totalTokens":127,"cost":{"input":0.1,"output":0.2,"cacheRead":0.01,"cacheWrite":0.02,"total":0.33}}}}
{"type":"message_end","message":{"role":"assistant","model":"provider/model-a","usage":{"input":50,"output":10,"cacheRead":0,"cacheWrite":0,"totalTokens":60,"cost":{"total":0.15}}}}
{"type":"message_end","message":{"role":"assistant","model":"provider/model-b","usage":{"input":10,"output":2,"totalTokens":12,"cost":{"total":0.01}}}}
`)
	meta := UsageMeta{Agent: "agent-1", Turn: 2, At: "2026-02-01T10:00:00.000Z"}
	got := CollectAdapterUsage([]string{"pi", "--print", "--mode", "json", "--", "{prompt}"}, stdout, "/missing", meta)
	if len(got) != 2 {
		t.Fatalf("got %d usage records, want 2 per-model records: %+v", len(got), got)
	}
	a, b := got[0], got[1]
	if a.Agent != "agent-1" || a.Slot != "agent-1" || a.Account != "agent-1" || a.Turn != 2 || a.At != meta.At || a.Source != "pi-json" || a.Model != "provider/model-a" {
		t.Errorf("unexpected model-a metadata: %+v", a)
	}
	if a.InputTokens == nil || *a.InputTokens != 150 || a.OutputTokens == nil || *a.OutputTokens != 30 ||
		a.CacheReadTokens == nil || *a.CacheReadTokens != 5 || a.CacheWriteTokens == nil || *a.CacheWriteTokens != 2 ||
		a.TotalTokens == nil || *a.TotalTokens != 187 || a.CostUSD == nil || *a.CostUSD != 0.48 {
		t.Errorf("unexpected aggregated model-a usage: %+v", a)
	}
	if b.Model != "provider/model-b" || b.TotalTokens == nil || *b.TotalTokens != 12 || b.CostUSD == nil || *b.CostUSD != 0.01 ||
		b.CacheReadTokens != nil || b.CacheWriteTokens != nil {
		t.Errorf("unexpected model-b usage (missing fields must stay unknown): %+v", b)
	}
}

func TestCollectAdapterUsagePiRequiresJSONModeAndFallsBackToUnknown(t *testing.T) {
	meta := UsageMeta{Agent: "agent-2", Turn: 1, At: "2026-02-01T10:00:00.000Z"}
	stdout := []byte(`{"type":"message_end","message":{"role":"assistant","model":"m","usage":{"input":1,"output":1,"totalTokens":2,"cost":{"total":1}}}}`)
	got := CollectAdapterUsage([]string{"pi", "--print", "--mode", "text", "--", "{prompt}"}, stdout, "", meta)
	if len(got) != 1 || got[0].Source != "unknown" || got[0].TotalTokens != nil || got[0].CostUSD != nil || got[0].Model != "unknown" {
		t.Fatalf("non-JSON Pi output must yield explicit unknown: %+v", got)
	}
	// Message updates and non-assistant messages alone are not usage reports.
	got = CollectAdapterUsage([]string{"pi", "--print", "--mode=json", "--", "{prompt}"}, []byte(`{"type":"message_update","usage":{"input":1,"totalTokens":1}}
{"type":"message_end","message":{"role":"user","content":"hi"}}
`), "", meta)
	if len(got) != 1 || got[0].Source != "unknown" {
		t.Fatalf("non-authoritative events must yield unknown: %+v", got)
	}
}

func TestCollectAdapterUsageFileProtocol(t *testing.T) {
	dir := t.TempDir()
	meta := UsageMeta{Agent: "agent-3", Turn: 4, At: "2026-02-01T10:00:00.000Z"}
	path := filepath.Join(dir, "usage-report.json")
	if err := os.WriteFile(path, []byte(`{"model":"m","inputTokens":7,"outputTokens":3,"costUsd":0.5}
{"model":"m2","usage":{"input":5,"output":1,"cacheRead":2,"cacheWrite":0,"totalTokens":8,"cost":{"total":0.25}}}
`), 0600); err != nil {
		t.Fatal(err)
	}
	got := CollectAdapterUsage([]string{"other-agent"}, nil, path, meta)
	if len(got) != 2 {
		t.Fatalf("got %d file records: %+v", len(got), got)
	}
	if got[0].Agent != "agent-3" || got[0].Turn != 4 || got[0].Source != "usage-file" || got[0].Model != "m" ||
		got[0].InputTokens == nil || *got[0].InputTokens != 7 || got[0].OutputTokens == nil || *got[0].OutputTokens != 3 ||
		got[0].TotalTokens != nil || got[0].CostUSD == nil || *got[0].CostUSD != 0.5 {
		t.Errorf("unexpected direct usage-file record: %+v", got[0])
	}
	if got[1].Model != "m2" || got[1].TotalTokens == nil || *got[1].TotalTokens != 8 || got[1].CostUSD == nil || *got[1].CostUSD != 0.25 ||
		got[1].CacheReadTokens == nil || *got[1].CacheReadTokens != 2 || got[1].CacheWriteTokens == nil || *got[1].CacheWriteTokens != 0 {
		t.Errorf("unexpected nested usage-file record: %+v", got[1])
	}
	// Derived total stays nil in the raw record and is resolved by store.
	normalized := got[0]
	if err := store.NormalizeUsageRecord(&normalized); err != nil || normalized.TotalTokens == nil || *normalized.TotalTokens != 10 {
		t.Errorf("store should derive total from components: %+v, %v", normalized, err)
	}
}

func TestCollectAdapterUsageFileArrayAndMalformedBecomesUnknown(t *testing.T) {
	dir := t.TempDir()
	meta := UsageMeta{Agent: "agent-1", Turn: 1, At: "2026-02-01T10:00:00.000Z"}
	path := filepath.Join(dir, "usage-report.json")
	if err := os.WriteFile(path, []byte(`[{"model":"m","totalTokens":0,"costUsd":0}]`), 0600); err != nil {
		t.Fatal(err)
	}
	got := CollectAdapterUsage([]string{"x"}, nil, path, meta)
	if len(got) != 1 || got[0].TotalTokens == nil || *got[0].TotalTokens != 0 || got[0].CostUSD == nil || *got[0].CostUSD != 0 {
		t.Fatalf("explicit zero usage must stay known: %+v", got)
	}
	if err := os.WriteFile(path, []byte("not json"), 0600); err != nil {
		t.Fatal(err)
	}
	got = CollectAdapterUsage([]string{"x"}, nil, path, meta)
	if len(got) != 1 || got[0].Source != "unknown" || got[0].TotalTokens != nil || got[0].CostUSD != nil {
		t.Fatalf("malformed usage must become explicit unknown: %+v", got)
	}
}
