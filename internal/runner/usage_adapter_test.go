package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/store"
)

func usageInt64Ptr(value int64) *int64       { return &value }
func usageFloat64Ptr(value float64) *float64 { return &value }

func usageMeta() UsageMeta {
	return UsageMeta{Agent: "agent-2", Turn: 3, At: "2026-02-01T10:00:00.000Z"}
}

func parsePiUsage(stdout []byte, meta UsageMeta) []store.UsageRecord {
	var records []store.UsageRecord
	var parser piUsageParser
	for _, line := range strings.Split(string(stdout), "\n") {
		if record, ok := parser.parseLine([]byte(line), meta); ok {
			records = append(records, record)
		}
	}
	return records
}

func TestParsePiJSONUsageUsesAuthoritativeMessageEnd(t *testing.T) {
	stdout := strings.Join([]string{
		`{"type":"session","version":3,"id":"s1"}`,
		`{"type":"message_update","usage":{"input":999,"output":999,"totalTokens":1998,"cost":{"total":9.99}},"assistantMessageEvent":{"type":"text_delta","delta":"hi"}}`,
		`{"type":"message_start","message":{"role":"assistant","model":"p/m1"}}`,
		`{"type":"message_end","message":{"role":"assistant","model":"p/m1","timestamp":1733234402000,"usage":{"input":100,"output":20,"cacheRead":5,"cacheWrite":3,"totalTokens":128,"cost":{"input":0.1,"output":0.2,"cacheRead":0.03,"cacheWrite":0.03,"total":0.36}}}}`,
		`{"type":"message_end","message":{"role":"user","content":"hello","timestamp":1733234401000}}`,
		`{"type":"message_end","message":{"role":"toolResult","toolName":"nested","timestamp":1733234402500,"usage":{"input":7,"output":7,"totalTokens":14,"cost":{"total":1}}}}`,
		`{"type":"message_end","message":{"role":"assistant","model":"p/m1","timestamp":1733234403000,"usage":{"input":50,"output":10,"cacheRead":0,"cacheWrite":0,"totalTokens":60,"cost":{"total":0.2}}}}`,
		`{"type":"compaction_end","reason":"threshold","result":{"summary":"s","usage":{"input":30,"output":5,"cacheRead":0,"cacheWrite":0,"totalTokens":35,"cost":{"total":0.1}}}}`,
		`{"type":"agent_settled","aborted":false}`,
	}, "\n")
	meta := UsageMeta{Agent: "agent-1", Turn: 2}
	records := parsePiUsage([]byte(stdout), meta)
	if len(records) != 3 {
		t.Fatalf("got %d records, want 3: %+v", len(records), records)
	}
	first := records[0]
	if first.Agent != "agent-1" || first.Turn != 2 || first.Model != "p/m1" || first.Source != "pi-json" {
		t.Errorf("unexpected first identity: %+v", first)
	}
	if first.At != "" {
		t.Errorf("expected the store to stamp observation time, got %q", first.At)
	}
	if first.InputTokens == nil || *first.InputTokens != 100 ||
		first.OutputTokens == nil || *first.OutputTokens != 20 ||
		first.CacheReadTokens == nil || *first.CacheReadTokens != 5 ||
		first.CacheWriteTokens == nil || *first.CacheWriteTokens != 3 ||
		first.TotalTokens == nil || *first.TotalTokens != 128 ||
		first.CostUSD == nil || *first.CostUSD != 0.36 {
		t.Errorf("unexpected first usage: %+v", first)
	}
	// The streaming message_update and toolResult usage must not be counted.
	for _, record := range records {
		if record.TotalTokens != nil && (*record.TotalTokens == 1998 || *record.TotalTokens == 14) {
			t.Errorf("non-authoritative usage leaked into record: %+v", record)
		}
	}
	// Compaction summary usage inherits the last assistant model.
	last := records[2]
	if last.Model != "p/m1" || last.TotalTokens == nil || *last.TotalTokens != 35 || last.CostUSD == nil || *last.CostUSD != 0.1 {
		t.Errorf("unexpected compaction usage: %+v", last)
	}
	if last.At != "" {
		t.Errorf("record without timestamp should keep empty At, got %q", last.At)
	}
}

func TestParsePiJSONUsageMissingFieldsStayUnknown(t *testing.T) {
	stdout := strings.Join([]string{
		`{"type":"message_end","message":{"role":"assistant","model":"m","timestamp":1733234402000,"usage":{"input":10,"output":2,"totalTokens":12,"cost":{"total":0.02}}}}`,
		`{"type":"message_end","message":{"role":"assistant","model":"m","timestamp":1733234403000,"usage":{"input":5,"output":1,"totalTokens":6}}}`,
	}, "\n")
	records := parsePiUsage([]byte(stdout), usageMeta())
	if len(records) != 2 {
		t.Fatalf("got %d records, want 2", len(records))
	}
	if records[1].CostUSD != nil {
		t.Errorf("missing cost must stay unknown, got %v", *records[1].CostUSD)
	}
	if records[1].CacheReadTokens != nil || records[1].CacheWriteTokens != nil {
		t.Errorf("missing cache fields must stay unknown: %+v", records[1])
	}
	summary := store.SummarizeUsage(records)
	if summary.TotalTokens != 18 || summary.CostUSD != 0.02 || summary.UnknownCostRecords != 1 {
		t.Errorf("summary must keep known spend and unknown coverage: %+v", summary)
	}
}

func TestParsePiJSONUsageNoUsageDoesNotInventZero(t *testing.T) {
	meta := usageMeta()
	for name, stdout := range map[string]string{
		"streaming only": `{"type":"message_update","usage":{"input":100,"output":5,"totalTokens":105,"cost":{"total":0.1}},"assistantMessageEvent":{"type":"text_delta","delta":"x"}}`,
		"missing usage":  `{"type":"message_end","message":{"role":"assistant","model":"m"}}`,
		"non assistant":  `{"type":"message_end","message":{"role":"user","content":"hi"}}`,
		"garbage":        "not json at all\n",
		"empty":          "",
	} {
		t.Run(name, func(t *testing.T) {
			if records := parsePiUsage([]byte(stdout), meta); len(records) != 0 {
				t.Fatalf("Pi usage parser returned %+v, want no records", records)
			}
		})
	}
}

func TestParsePiJSONUsageModelOrderAndMetaOverride(t *testing.T) {
	stdout := strings.Join([]string{
		`{"type":"message_end","message":{"role":"assistant","model":"m1","timestamp":1733234402000,"usage":{"totalTokens":10}}}`,
		`{"type":"message_end","message":{"role":"assistant","model":"m2","timestamp":1733234403000,"usage":{"totalTokens":20}}}`,
		`{"type":"message_end","message":{"role":"assistant","model":"m1","timestamp":1733234404000,"usage":{"totalTokens":30}}}`,
	}, "\n")
	records := parsePiUsage([]byte(stdout), usageMeta())
	if len(records) != 3 {
		t.Fatalf("got %d records, want 3: %+v", len(records), records)
	}
	if records[0].Model != "m1" || records[1].Model != "m2" || records[2].Model != "m1" {
		t.Errorf("expected per-event model order m1, m2, m1, got %+v", records)
	}
	for _, record := range records {
		if record.At != usageMeta().At || record.Agent != "agent-2" || record.Turn != 3 {
			t.Errorf("meta was not stamped: %+v", record)
		}
	}
}

func TestParseUsageFileAcceptsFlatArrayAndJSONL(t *testing.T) {
	meta := usageMeta()
	t.Run("flat object preserves source and zero", func(t *testing.T) {
		data := []byte(`{"model":"p/m","inputTokens":120,"outputTokens":30,"cacheReadTokens":0,"costUsd":0,"source":"custom"}`)
		records := ParseUsageFile(data, meta)
		if len(records) != 1 {
			t.Fatalf("got %d records, want 1: %+v", len(records), records)
		}
		got := records[0]
		if got.Agent != meta.Agent || got.Turn != meta.Turn || got.At != meta.At {
			t.Errorf("meta not stamped: %+v", got)
		}
		if got.Model != "p/m" || got.Source != "custom" {
			t.Errorf("model/source = %q/%q", got.Model, got.Source)
		}
		if got.InputTokens == nil || *got.InputTokens != 120 || got.OutputTokens == nil || *got.OutputTokens != 30 {
			t.Errorf("token fields = %+v", got)
		}
		if got.CacheReadTokens == nil || *got.CacheReadTokens != 0 || got.CostUSD == nil || *got.CostUSD != 0 {
			t.Errorf("reported zero must stay known zero: %+v", got)
		}
		if got.CacheWriteTokens != nil || got.TotalTokens != nil {
			t.Errorf("missing fields must stay nil: %+v", got)
		}
	})

	t.Run("array mixes nested and top-level pi shapes", func(t *testing.T) {
		data := []byte(`[
			{"model":"m1","usage":{"input":100,"output":20,"cacheRead":5,"cacheWrite":1,"totalTokens":126,"cost":{"input":0.1,"total":0.5}}},
			{"model":"m2","input":10,"output":5,"totalTokens":15,"cost":{"total":0.01},"source":"pi-json"}
		]`)
		records := ParseUsageFile(data, meta)
		if len(records) != 2 {
			t.Fatalf("got %d records, want 2: %+v", len(records), records)
		}
		first := records[0]
		if first.Source != "usage-file" || first.Model != "m1" ||
			first.InputTokens == nil || *first.InputTokens != 100 ||
			first.OutputTokens == nil || *first.OutputTokens != 20 ||
			first.CacheReadTokens == nil || *first.CacheReadTokens != 5 ||
			first.CacheWriteTokens == nil || *first.CacheWriteTokens != 1 ||
			first.TotalTokens == nil || *first.TotalTokens != 126 ||
			first.CostUSD == nil || *first.CostUSD != 0.5 {
			t.Errorf("unexpected first record: %+v", first)
		}
		second := records[1]
		if second.Source != "pi-json" || second.Model != "m2" ||
			second.InputTokens == nil || *second.InputTokens != 10 ||
			second.OutputTokens == nil || *second.OutputTokens != 5 ||
			second.TotalTokens == nil || *second.TotalTokens != 15 ||
			second.CostUSD == nil || *second.CostUSD != 0.01 {
			t.Errorf("unexpected second record: %+v", second)
		}
	})

	t.Run("jsonl skips malformed lines and crlf", func(t *testing.T) {
		data := []byte("\r\n" +
			`{"model":"m3","inputTokens":1,"outputTokens":2,"costUsd":0.001}` + "\r\n" +
			"not json\n" +
			`{"model":"m4","usage":{"input":3,"output":4}}` + "\n")
		records := ParseUsageFile(data, meta)
		if len(records) != 2 {
			t.Fatalf("got %d records, want 2: %+v", len(records), records)
		}
		if records[0].Model != "m3" || records[0].CostUSD == nil || *records[0].CostUSD != 0.001 || records[0].Source != "usage-file" {
			t.Errorf("unexpected first JSONL record: %+v", records[0])
		}
		if records[1].Model != "m4" || records[1].InputTokens == nil || *records[1].InputTokens != 3 || records[1].OutputTokens == nil || *records[1].OutputTokens != 4 {
			t.Errorf("unexpected second JSONL record: %+v", records[1])
		}
	})

	t.Run("empty and invalid values", func(t *testing.T) {
		for _, data := range []string{"", "  \n", "{}", "null", "[]", "not json", `{"model":"m","inputTokens":-5,"costUsd":"free"}`} {
			records := ParseUsageFile([]byte(data), meta)
			if data == `{"model":"m","inputTokens":-5,"costUsd":"free"}` {
				if len(records) != 1 || records[0].InputTokens != nil || records[0].CostUSD != nil {
					t.Errorf("negative/non-numeric fields should be unknown: %+v", records)
				}
				continue
			}
			if len(records) != 0 {
				t.Errorf("ParseUsageFile(%q) = %+v, want empty", data, records)
			}
		}
	})
}

func TestParseUsageFilePreservesValidAtAndDropsInvalid(t *testing.T) {
	meta := UsageMeta{Agent: "agent-4", Turn: 1}
	data := []byte(`{"model":"m","totalTokens":1,"at":"2026-02-01T10:05:00.000Z"}` + "\n" +
		`{"model":"m","totalTokens":2,"at":"not-a-time"}`)
	records := ParseUsageFile(data, meta)
	if len(records) != 2 {
		t.Fatalf("got %d records, want 2", len(records))
	}
	if records[0].At != "2026-02-01T10:05:00.000Z" {
		t.Errorf("valid file at lost: %q", records[0].At)
	}
	if records[1].At != "" {
		t.Errorf("invalid file at should be cleared, got %q", records[1].At)
	}
	for _, record := range records {
		if err := store.NormalizeUsageRecord(&record); err != nil {
			t.Errorf("record does not normalize: %+v (%v)", record, err)
		}
	}
}

func TestCollectUsageFile(t *testing.T) {
	meta := usageMeta()
	usageFile := filepath.Join(t.TempDir(), "usage.jsonl")
	fileData := strings.Join([]string{
		`{"model":"m1","inputTokens":10,"outputTokens":2}`,
		`{"model":"m1","inputTokens":5,"outputTokens":1,"costUsd":0.03}`,
		`{"model":"m2","usage":{"input":7,"output":3,"totalTokens":10,"cost":{"total":0.1}}}`,
	}, "\n")
	if err := os.WriteFile(usageFile, []byte(fileData), 0o600); err != nil {
		t.Fatal(err)
	}

	records := collectUsageFile(usageFile, meta)
	if len(records) != 2 {
		t.Fatalf("got %d records, want 2: %+v", len(records), records)
	}
	m1 := records[0]
	if m1.Source != "usage-file" || m1.Model != "m1" ||
		m1.InputTokens == nil || *m1.InputTokens != 15 ||
		m1.OutputTokens == nil || *m1.OutputTokens != 3 || m1.CostUSD != nil {
		t.Errorf("unexpected m1 aggregate: %+v", m1)
	}
	m2 := records[1]
	if m2.Model != "m2" || m2.TotalTokens == nil || *m2.TotalTokens != 10 || m2.CostUSD == nil || *m2.CostUSD != 0.1 {
		t.Errorf("unexpected m2 aggregate: %+v", m2)
	}

	records = collectUsageFile(filepath.Join(t.TempDir(), "absent.jsonl"), meta)
	if len(records) != 1 || records[0].Source != "unknown" || records[0].TotalTokens != nil || records[0].CostUSD != nil {
		t.Fatalf("missing usage file should be unknown, got %+v", records)
	}
}

func TestPiJSONModeDetection(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"pi", "--mode", "json", "--no-session", "--", "{prompt}"}, true},
		{[]string{"/opt/bin/pi", "--mode=json", "--", "{prompt}"}, true},
		{[]string{"pi", "--print", "--mode", "json"}, true},
		{[]string{"pi", "--mode", "text", "--", "{prompt}"}, false},
		{[]string{"pi", "--print", "--no-session", "--", "{prompt}"}, false},
		{[]string{"pi", "--", "--mode", "json"}, false},
		{[]string{"claude", "--mode", "json"}, false},
		{[]string{"pi"}, false},
		{nil, false},
	} {
		if got := piJSONMode(tc.args); got != tc.want {
			t.Errorf("piJSONMode(%v) = %t, want %t", tc.args, got, tc.want)
		}
	}
}

func TestAggregateUsageByModelKnownZeroAndUnknown(t *testing.T) {
	records := aggregateUsageByModel([]store.UsageRecord{
		{Model: "m", InputTokens: usageInt64Ptr(0), CostUSD: usageFloat64Ptr(0), Source: "usage-file"},
		{Model: "m", InputTokens: usageInt64Ptr(0), CostUSD: usageFloat64Ptr(0), Source: "usage-file"},
		{Model: "m2", InputTokens: usageInt64Ptr(2), Source: "usage-file"},
		{Model: "", TotalTokens: usageInt64Ptr(9), Source: "usage-file"},
	})
	if len(records) != 3 {
		t.Fatalf("got %d records, want 3: %+v", len(records), records)
	}
	if records[0].InputTokens == nil || *records[0].InputTokens != 0 || records[0].CostUSD == nil || *records[0].CostUSD != 0 {
		t.Errorf("known zeros must remain known zeros: %+v", records[0])
	}
	if records[1].Model != "m2" || records[1].CostUSD != nil || records[1].OutputTokens != nil {
		t.Errorf("unexpected m2 aggregate: %+v", records[1])
	}
	if records[2].Model != "unknown" || records[2].TotalTokens == nil || *records[2].TotalTokens != 9 {
		t.Errorf("missing model should aggregate under unknown: %+v", records[2])
	}
}
