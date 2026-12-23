package runner

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

// UsageMeta is the per-turn identity stamped onto usage parsed from an
// adapter. The runner supplies it so adapter output cannot spoof another
// agent or turn.
type UsageMeta struct {
	Agent string
	Turn  int
	At    string
}

const (
	usageSourcePiJSON  = "pi-json"
	usageSourceFile    = "usage-file"
	usageSourceUnknown = "unknown"
	usageModelUnknown  = "unknown"
)

var usageSourcePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

func int64Pointer(value int64) *int64       { return &value }
func float64Pointer(value float64) *float64 { return &value }

func nonNegativeInt64(value *int64) *int64 {
	if value == nil || *value < 0 {
		return nil
	}
	v := *value
	return &v
}

func nonNegativeFloat64(value *float64) *float64 {
	if value == nil || math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 {
		return nil
	}
	v := *value
	return &v
}

func cleanUsageModel(model string) string {
	model = strings.TrimSpace(model)
	if model == "" || len(model) > 128 || strings.IndexFunc(model, func(r rune) bool {
		return r < 0x20 || r == 0x7f
	}) >= 0 {
		return usageModelUnknown
	}
	return model
}

func cleanUsageSource(source, fallback string) string {
	source = strings.TrimSpace(source)
	if source == "" || !usageSourcePattern.MatchString(source) {
		return fallback
	}
	return source
}

func cleanUsageAt(at string) string {
	at = strings.TrimSpace(at)
	if at == "" {
		return ""
	}
	if _, err := time.Parse(time.RFC3339Nano, at); err != nil {
		return ""
	}
	return at
}

func stampUsageRecord(record store.UsageRecord, meta UsageMeta, source string) store.UsageRecord {
	if meta.Agent != "" {
		record.Agent = meta.Agent
		record.Slot = meta.Agent
		record.Account = meta.Agent
	}
	if meta.Turn > 0 {
		record.Turn = meta.Turn
	}
	if meta.At != "" {
		record.At = meta.At
	} else {
		record.At = cleanUsageAt(record.At)
	}
	if source != "" {
		record.Source = source
	} else {
		record.Source = cleanUsageSource(record.Source, usageSourceFile)
	}
	record.Model = cleanUsageModel(record.Model)
	return record
}

func decodeJSONValue(data []byte) (any, bool) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, false
	}
	return value, true
}

func asObject(value any) (map[string]any, bool) {
	obj, ok := value.(map[string]any)
	return obj, ok
}

func asInt64(value any) *int64 {
	switch v := value.(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return nonNegativeInt64(&n)
		}
		f, err := v.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f != math.Trunc(f) || f > math.MaxInt64 {
			return nil
		}
		n := int64(f)
		return &n
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v != math.Trunc(v) || v > math.MaxInt64 {
			return nil
		}
		n := int64(v)
		return &n
	case int64:
		return nonNegativeInt64(&v)
	default:
		return nil
	}
}

func asFloat64(value any) *float64 {
	switch v := value.(type) {
	case json.Number:
		f, err := v.Float64()
		if err != nil {
			return nil
		}
		return nonNegativeFloat64(&f)
	case float64:
		return nonNegativeFloat64(&v)
	default:
		return nil
	}
}

func firstValue(obj map[string]any, keys ...string) (any, bool) {
	for _, key := range keys {
		if value, present := obj[key]; present {
			return value, true
		}
	}
	return nil, false
}

func parsePiCost(value any) *float64 {
	switch v := value.(type) {
	case map[string]any:
		if total, present := firstValue(v, "total", "costUsd"); present {
			return asFloat64(total)
		}
		return nil
	default:
		return asFloat64(v)
	}
}

// applyPiUsageFields maps Pi's usage shape (input/output/cacheRead/cacheWrite/
// totalTokens/cost.total), and the equivalent flat camelCase schema aliases,
// onto a UsageRecord. Only present fields are set; missing fields stay nil so
// they remain unknown rather than becoming zero.
func applyPiUsageFields(record *store.UsageRecord, obj map[string]any) {
	if value, present := firstValue(obj, "inputTokens", "input"); present {
		record.InputTokens = asInt64(value)
	}
	if value, present := firstValue(obj, "outputTokens", "output"); present {
		record.OutputTokens = asInt64(value)
	}
	if value, present := firstValue(obj, "cacheReadTokens", "cacheRead"); present {
		record.CacheReadTokens = asInt64(value)
	}
	if value, present := firstValue(obj, "cacheWriteTokens", "cacheWrite"); present {
		record.CacheWriteTokens = asInt64(value)
	}
	if value, present := firstValue(obj, "totalTokens"); present {
		record.TotalTokens = asInt64(value)
	}
	if value, present := firstValue(obj, "costUsd"); present {
		record.CostUSD = asFloat64(value)
	}
	if value, present := firstValue(obj, "cost"); present {
		if cost := parsePiCost(value); cost != nil {
			record.CostUSD = cost
		}
	}
}

func parseTimestampMillis(value any) int64 {
	switch v := value.(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		if f, err := v.Float64(); err == nil && f > 0 && f == math.Trunc(f) && f <= math.MaxInt64 {
			return int64(f)
		}
	case float64:
		if v > 0 && v == math.Trunc(v) && v <= math.MaxInt64 {
			return int64(v)
		}
	case int64:
		return v
	}
	return 0
}

// ParsePiJSONUsage reads Pi's --mode json event stream (JSONL) and extracts
// authoritative assistant message_end usage plus compaction summary usage.
// Streaming message_update records repeat cumulative usage and are ignored so
// they cannot be double-counted. Non-JSON lines are skipped because stdout may
// contain adapter noise, but no usage is invented when none is reported.
func ParsePiJSONUsage(stdout []byte, meta UsageMeta) []store.UsageRecord {
	records := make([]store.UsageRecord, 0)
	lastModel := usageModelUnknown
	for _, raw := range bytes.Split(stdout, []byte{'\n'}) {
		line := bytes.TrimSuffix(raw, []byte{'\r'})
		value, ok := decodeJSONValue(line)
		if !ok {
			continue
		}
		event, ok := asObject(value)
		if !ok {
			continue
		}
		typ, _ := event["type"].(string)
		switch typ {
		case "message_end":
			message, ok := asObject(event["message"])
			if !ok {
				continue
			}
			role, _ := message["role"].(string)
			if role != "assistant" {
				continue
			}
			usageValue, present := message["usage"]
			if !present || usageValue == nil {
				continue
			}
			usage, ok := asObject(usageValue)
			if !ok {
				continue
			}
			model := usageModelUnknown
			if rawModel, ok := message["model"].(string); ok {
				model = cleanUsageModel(rawModel)
			}
			record := store.UsageRecord{Model: model, Source: usageSourcePiJSON}
			applyPiUsageFields(&record, usage)
			if meta.At == "" {
				if millis := parseTimestampMillis(message["timestamp"]); millis > 0 {
					record.At = time.UnixMilli(millis).UTC().Format(dateFormat)
				}
			}
			record = stampUsageRecord(record, meta, usageSourcePiJSON)
			records = append(records, record)
			lastModel = record.Model
		case "compaction_end":
			result, ok := asObject(event["result"])
			if !ok {
				continue
			}
			usageValue, present := result["usage"]
			if !present || usageValue == nil {
				continue
			}
			usage, ok := asObject(usageValue)
			if !ok {
				continue
			}
			record := store.UsageRecord{Model: lastModel, Source: usageSourcePiJSON}
			applyPiUsageFields(&record, usage)
			record = stampUsageRecord(record, meta, usageSourcePiJSON)
			records = append(records, record)
		}
	}
	return records
}

func parseUsageFileObject(obj map[string]any, meta UsageMeta) (store.UsageRecord, bool) {
	record := store.UsageRecord{}
	recognized := false
	for _, key := range []string{
		"inputTokens", "input", "outputTokens", "output",
		"cacheReadTokens", "cacheRead", "cacheWriteTokens", "cacheWrite",
		"totalTokens", "costUsd", "cost", "usage",
	} {
		if _, present := obj[key]; present {
			recognized = true
			break
		}
	}
	for _, key := range []string{"model", "source", "agent", "slot", "account", "turn", "at"} {
		if _, present := obj[key]; present {
			recognized = true
			break
		}
	}
	if !recognized {
		return store.UsageRecord{}, false
	}
	if value, ok := obj["at"].(string); ok {
		record.At = value
	}
	if value, ok := obj["agent"].(string); ok {
		record.Agent = value
	}
	if value, ok := obj["slot"].(string); ok {
		record.Slot = value
	}
	if value, ok := obj["account"].(string); ok {
		record.Account = value
	}
	if value, ok := obj["model"].(string); ok {
		record.Model = value
	}
	if value, ok := obj["source"].(string); ok {
		record.Source = value
	}
	if value, present := obj["turn"]; present {
		if turn := asInt64(value); turn != nil && *turn > 0 && *turn <= math.MaxInt32 {
			record.Turn = int(*turn)
		}
	}
	applyPiUsageFields(&record, obj)
	if nestedValue, present := obj["usage"]; present {
		if nested, ok := asObject(nestedValue); ok {
			applyPiUsageFields(&record, nested)
		}
	}
	return stampUsageRecord(record, meta, ""), true
}

func parseUsageFileValue(value any, meta UsageMeta) []store.UsageRecord {
	switch v := value.(type) {
	case map[string]any:
		if record, ok := parseUsageFileObject(v, meta); ok {
			return []store.UsageRecord{record}
		}
	case []any:
		records := make([]store.UsageRecord, 0, len(v))
		for _, element := range v {
			if obj, ok := asObject(element); ok {
				if record, ok := parseUsageFileObject(obj, meta); ok {
					records = append(records, record)
				}
			}
		}
		return records
	}
	return nil
}

// ParseUsageFile reads the optional NEIL_USAGE_FILE protocol. It accepts one
// JSON object, a JSON array of objects, or JSON Lines objects. Records may use
// the shared UsageRecord field names or Pi-style fields (either flat, such as
// input/output/cacheRead/cacheWrite/totalTokens/cost, or nested under usage).
// The default source is usage-file; missing numeric fields stay unknown.
func ParseUsageFile(data []byte, meta UsageMeta) []store.UsageRecord {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil
	}
	if value, ok := decodeJSONValue(trimmed); ok {
		return parseUsageFileValue(value, meta)
	}
	records := make([]store.UsageRecord, 0)
	for _, raw := range bytes.Split(data, []byte{'\n'}) {
		line := bytes.TrimSuffix(raw, []byte{'\r'})
		value, ok := decodeJSONValue(line)
		if !ok {
			continue
		}
		records = append(records, parseUsageFileValue(value, meta)...)
	}
	return records
}

// piJSONMode reports whether agentArgs invoke Pi in JSON event-stream mode.
func piJSONMode(agentArgs []string) bool {
	if len(agentArgs) == 0 || filepath.Base(agentArgs[0]) != "pi" {
		return false
	}
	for i := 1; i < len(agentArgs); i++ {
		arg := agentArgs[i]
		if arg == "--" || arg == "{prompt}" {
			break
		}
		switch {
		case arg == "--mode":
			if i+1 < len(agentArgs) {
				if agentArgs[i+1] == "json" {
					return true
				}
				i++
			}
		case arg == "--mode=json":
			return true
		}
	}
	return false
}

func sumKnownInt64(left, right *int64) *int64 {
	if left == nil || right == nil {
		return nil
	}
	return int64Pointer(*left + *right)
}

func sumKnownFloat64(left, right *float64) *float64 {
	if left == nil || right == nil {
		return nil
	}
	return float64Pointer(*left + *right)
}

// aggregateUsageByModel combines multiple reported records for the same model
// into one per-turn record. A metric stays unknown unless every contributing
// record reported it, so aggregation never fills a missing value with zero.
func aggregateUsageByModel(records []store.UsageRecord) []store.UsageRecord {
	order := make([]string, 0, len(records))
	merged := make(map[string]*store.UsageRecord, len(records))
	for _, record := range records {
		model := cleanUsageModel(record.Model)
		record.Model = model
		current, ok := merged[model]
		if !ok {
			copy := record
			merged[model] = &copy
			order = append(order, model)
			continue
		}
		current.InputTokens = sumKnownInt64(current.InputTokens, record.InputTokens)
		current.OutputTokens = sumKnownInt64(current.OutputTokens, record.OutputTokens)
		current.CacheReadTokens = sumKnownInt64(current.CacheReadTokens, record.CacheReadTokens)
		current.CacheWriteTokens = sumKnownInt64(current.CacheWriteTokens, record.CacheWriteTokens)
		current.TotalTokens = sumKnownInt64(current.TotalTokens, record.TotalTokens)
		current.CostUSD = sumKnownFloat64(current.CostUSD, record.CostUSD)
		if current.At == "" {
			current.At = record.At
		}
		if current.Agent == "" {
			current.Agent = record.Agent
		}
		if current.Turn == 0 {
			current.Turn = record.Turn
		}
		if current.Source == "" {
			current.Source = record.Source
		}
	}
	out := make([]store.UsageRecord, 0, len(order))
	for _, model := range order {
		out = append(out, *merged[model])
	}
	return out
}

func unknownUsageRecord(meta UsageMeta) store.UsageRecord {
	return store.UsageRecord{
		At:      meta.At,
		Agent:   meta.Agent,
		Slot:    meta.Agent,
		Account: meta.Agent,
		Turn:    meta.Turn,
		Model:   usageModelUnknown,
		Source:  usageSourceUnknown,
	}
}

// CollectAdapterUsage selects the adapter usage source for one completed turn
// and returns per-model records. Pi JSON mode is read from stdout; otherwise
// (or when Pi emitted no usage) the optional NEIL_USAGE_FILE is read. When no
// usage is available, one explicit source=unknown record is returned so the
// missing usage is never interpreted as zero.
func CollectAdapterUsage(agentArgs []string, stdout []byte, usageFile string, meta UsageMeta) []store.UsageRecord {
	var records []store.UsageRecord
	if piJSONMode(agentArgs) {
		records = ParsePiJSONUsage(stdout, meta)
	}
	if len(records) == 0 && usageFile != "" {
		if data, err := os.ReadFile(usageFile); err == nil {
			records = ParseUsageFile(data, meta)
		}
	}
	if len(records) == 0 {
		return []store.UsageRecord{unknownUsageRecord(meta)}
	}
	return aggregateUsageByModel(records)
}
