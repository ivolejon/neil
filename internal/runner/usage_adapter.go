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

// piUsageParser preserves the last assistant model for compaction usage.
// Streaming message_update records repeat cumulative usage, so only final
// assistant messages and compaction results contribute usage.
type piUsageParser struct {
	lastModel string
}

type piLineInfo struct {
	kind string
	role string
}

func (p *piUsageParser) parseLine(line []byte, meta UsageMeta) (store.UsageRecord, bool) {
	record, ok, _ := p.parseLineWithInfo(line, meta)
	return record, ok
}

func (p *piUsageParser) parseLineWithInfo(line []byte, meta UsageMeta) (store.UsageRecord, bool, piLineInfo) {
	value, ok := decodeJSONValue(line)
	if !ok {
		return store.UsageRecord{}, false, piLineInfo{}
	}
	event, _ := asObject(value)
	info := piLineInfo{}
	info.kind, _ = event["type"].(string)
	if message, ok := asObject(event["message"]); ok {
		info.role, _ = message["role"].(string)
	}
	var usage map[string]any
	var model string
	switch event["type"] {
	case "message_end":
		message, _ := asObject(event["message"])
		if message["role"] != "assistant" {
			return store.UsageRecord{}, false, info
		}
		usage, ok = asObject(message["usage"])
		model, _ = message["model"].(string)
	case "compaction_end":
		result, _ := asObject(event["result"])
		usage, ok = asObject(result["usage"])
		model = p.lastModel
	default:
		return store.UsageRecord{}, false, info
	}
	if !ok {
		return store.UsageRecord{}, false, info
	}
	record := store.UsageRecord{Model: model}
	applyPiUsageFields(&record, usage)
	record = stampUsageRecord(record, meta, usageSourcePiJSON)
	p.lastModel = record.Model
	return record, true, info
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

// collectUsageFile reads the optional end-of-turn report. If no adapter usage
// is available, record an explicit unknown instead of reporting zero.
func collectUsageFile(usageFile string, meta UsageMeta) []store.UsageRecord {
	if data, err := os.ReadFile(usageFile); err == nil {
		if records := ParseUsageFile(data, meta); len(records) > 0 {
			return aggregateUsageByModel(records)
		}
	}
	return []store.UsageRecord{unknownUsageRecord(meta)}
}
