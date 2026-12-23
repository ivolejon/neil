package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

func usageInt64Ptr(value int64) *int64       { return &value }
func usageFloat64Ptr(value float64) *float64 { return &value }

func usageMeta() UsageMeta {
	return UsageMeta{Agent: "agent-2", Turn: 3, At: "2026-02-01T10:00:00.000Z"}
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
	records := ParsePiJSONUsage([]byte(stdout), meta)
	if len(records) != 3 {
		t.Fatalf("got %d records, want 3: %+v", len(records), records)
	}
	first := records[0]
	if first.Agent != "agent-1" || first.Turn != 2 || first.Model != "p/m1" || first.Source != "pi-json" {
		t.Errorf("unexpected first identity: %+v", first)
	}
	wantAt := time.UnixMilli(1733234402000).UTC().Format("2006-01-02T15:04:05.000Z")
	if first.At != wantAt {
		t.Errorf("At = %q, want %q", first.At, wantAt)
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

	// Collected usage is aggregated per model; known zero cache values survive.
	collected := CollectAdapterUsage([]string{"pi", "--mode", "json", "--", "{prompt}"}, []byte(stdout), "", meta)
	if len(collected) != 1 {
		t.Fatalf("collected %d records, want 1: %+v", len(collected), collected)
	}
	total := collected[0]
	if total.Agent != "agent-1" || total.Turn != 2 || total.Model != "p/m1" || total.Source != "pi-json" {
		t.Errorf("unexpected collected identity: %+v", total)
	}
	if total.InputTokens == nil || *total.InputTokens != 180 ||
		total.OutputTokens == nil || *total.OutputTokens != 35 ||
		total.CacheReadTokens == nil || *total.CacheReadTokens != 5 ||
		total.CacheWriteTokens == nil || *total.CacheWriteTokens != 3 ||
		total.TotalTokens == nil || *total.TotalTokens != 223 ||
		total.CostUSD == nil || *total.CostUSD < 0.659 || *total.CostUSD > 0.661 {
		t.Errorf("unexpected aggregated usage: %+v", total)
	}
}

func TestParsePiJSONUsageMissingFieldsStayUnknown(t *testing.T) {
	stdout := strings.Join([]string{
		`{"type":"message_end","message":{"role":"assistant","model":"m","timestamp":1733234402000,"usage":{"input":10,"output":2,"totalTokens":12,"cost":{"total":0.02}}}}`,
		`{"type":"message_end","message":{"role":"assistant","model":"m","timestamp":1733234403000,"usage":{"input":5,"output":1,"totalTokens":6}}}`,
	}, "\n")
	records := ParsePiJSONUsage([]byte(stdout), usageMeta())
	if len(records) != 2 {
		t.Fatalf("got %d records, want 2", len(records))
	}
	if records[1].CostUSD != nil {
		t.Errorf("missing cost must stay unknown, got %v", *records[1].CostUSD)
	}
	if records[1].CacheReadTokens != nil || records[1].CacheWriteTokens != nil {
		t.Errorf("missing cache fields must stay unknown: %+v", records[1])
	}
	collected := CollectAdapterUsage([]string{"/usr/local/bin/pi", "--mode=json", "--", "{prompt}"}, []byte(stdout), "", usageMeta())
	if len(collected) != 1 {
		t.Fatalf("got %d collected records, want 1: %+v", len(collected), collected)
	}
	got := collected[0]
	if got.InputTokens == nil || *got.InputTokens != 15 || got.OutputTokens == nil || *got.OutputTokens != 3 || got.TotalTokens == nil || *got.TotalTokens != 18 {
		t.Errorf("known fields should aggregate: %+v", got)
	}
	// One contributor omitted cost. The aggregate must not treat that as zero.
	if got.CostUSD != nil {
		t.Errorf("partially unknown cost must stay unknown, got %v", *got.CostUSD)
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
			records := ParsePiJSONUsage([]byte(stdout), meta)
			if len(records) != 0 {
				t.Fatalf("ParsePiJSONUsage returned %+v, want no records", records)
			}
			collected := CollectAdapterUsage([]string{"pi", "--mode", "json"}, []byte(stdout), "", meta)
			if len(collected) != 1 {
				t.Fatalf("CollectAdapterUsage returned %+v, want one unknown record", collected)
			}
			got := collected[0]
			if got.Agent != meta.Agent || got.Slot != meta.Agent || got.Account != meta.Agent || got.Turn != meta.Turn || got.At != meta.At || got.Model != "unknown" || got.Source != "unknown" {
				t.Errorf("unexpected unknown record identity: %+v", got)
			}
			if got.InputTokens != nil || got.OutputTokens != nil || got.CacheReadTokens != nil ||
				got.CacheWriteTokens != nil || got.TotalTokens != nil || got.CostUSD != nil {
				t.Errorf("unknown record must not contain zero-valued metrics: %+v", got)
			}
			if err := store.NormalizeUsageRecord(&got); err != nil {
				t.Errorf("unknown record does not normalize: %v", err)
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
	collected := CollectAdapterUsage([]string{"pi", "--mode", "json"}, []byte(stdout), "", usageMeta())
	if len(collected) != 2 {
		t.Fatalf("got %d records, want 2: %+v", len(collected), collected)
	}
	if collected[0].Model != "m1" || collected[0].TotalTokens == nil || *collected[0].TotalTokens != 40 {
		t.Errorf("first model aggregate = %+v", collected[0])
	}
	if collected[1].Model != "m2" || collected[1].TotalTokens == nil || *collected[1].TotalTokens != 20 {
		t.Errorf("second model aggregate = %+v", collected[1])
	}
	for _, record := range collected {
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

func TestCollectAdapterUsageFileProtocolAndPiSelection(t *testing.T) {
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

	// A non-Pi adapter (or Pi print mode) reports usage via NEIL_USAGE_FILE.
	for _, args := range [][]string{
		{"claude", "--print", "{prompt}"},
		{"pi", "--print", "--", "{prompt}"},
		{"pi", "--mode", "text", "--", "{prompt}"},
	} {
		records := CollectAdapterUsage(args, nil, usageFile, meta)
		if len(records) != 2 {
			t.Fatalf("args %v: got %d records, want 2: %+v", args, len(records), records)
		}
		m1 := records[0]
		if m1.Source != "usage-file" || m1.Model != "m1" ||
			m1.InputTokens == nil || *m1.InputTokens != 15 ||
			m1.OutputTokens == nil || *m1.OutputTokens != 3 {
			t.Errorf("args %v: unexpected m1 aggregate: %+v", args, m1)
		}
		// One m1 record omitted costUsd; the aggregate must stay unknown.
		if m1.CostUSD != nil {
			t.Errorf("args %v: partially unknown cost became %v", args, *m1.CostUSD)
		}
		m2 := records[1]
		if m2.Model != "m2" || m2.TotalTokens == nil || *m2.TotalTokens != 10 || m2.CostUSD == nil || *m2.CostUSD != 0.1 {
			t.Errorf("args %v: unexpected m2 aggregate: %+v", args, m2)
		}
		for _, record := range records {
			if err := store.NormalizeUsageRecord(&record); err != nil {
				t.Errorf("args %v: record does not normalize: %+v (%v)", args, record, err)
			}
		}
	}

	// Pi JSON mode stdout wins over a usage file so usage is not double-counted.
	piStdout := []byte(`{"type":"message_end","message":{"role":"assistant","model":"pi-model","usage":{"input":42,"output":8,"totalTokens":50,"cost":{"total":0.5}}}}`)
	records := CollectAdapterUsage([]string{"pi", "--mode", "json", "--", "{prompt}"}, piStdout, usageFile, meta)
	if len(records) != 1 || records[0].Model != "pi-model" || records[0].Source != "pi-json" || records[0].TotalTokens == nil || *records[0].TotalTokens != 50 {
		t.Fatalf("Pi stdout should be preferred, got %+v", records)
	}

	// If Pi JSON mode emitted no usage, fall back to the usage file.
	records = CollectAdapterUsage([]string{"pi", "--mode=json", "--", "{prompt}"}, []byte(`{"type":"agent_settled","aborted":true}`), usageFile, meta)
	if len(records) != 2 || records[0].Model != "m1" || records[0].Source != "usage-file" {
		t.Fatalf("expected file fallback, got %+v", records)
	}

	// Missing or unreadable usage stays unknown.
	records = CollectAdapterUsage([]string{"claude", "--print"}, nil, filepath.Join(t.TempDir(), "absent.jsonl"), meta)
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
