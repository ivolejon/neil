package runner

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ivolejon/neil/internal/store"
)

// UsageMeta identifies the turn that adapter usage belongs to.
type UsageMeta struct {
	Agent string
	Turn  int
	At    string
}

// piUsage mirrors Pi's provider-reported usage object. Pointers preserve the
// difference between an explicit zero and a value the adapter did not report.
type piUsage struct {
	Input      *int64 `json:"input"`
	Output     *int64 `json:"output"`
	CacheRead  *int64 `json:"cacheRead"`
	CacheWrite *int64 `json:"cacheWrite"`
	Total      *int64 `json:"totalTokens"`
	Cost       *struct {
		Input      *float64 `json:"input"`
		Output     *float64 `json:"output"`
		CacheRead  *float64 `json:"cacheRead"`
		CacheWrite *float64 `json:"cacheWrite"`
		Total      *float64 `json:"total"`
	} `json:"cost"`
}

type piUsageEnvelope struct {
	Model         string   `json:"model"`
	ResponseModel string   `json:"responseModel"`
	Usage         *piUsage `json:"usage"`
}

// CollectAdapterUsage extracts usage for one turn. Pi's JSON stream is
// authoritative when the agent command runs Pi in JSON mode; otherwise (or
// when the stream carried no usage) the optional NEIL_USAGE_FILE protocol is
// read. If neither source reports usage, one explicit source=unknown record is
// returned so missing data is never mistaken for zero spend.
func CollectAdapterUsage(agentArgs []string, stdout []byte, usageFile string, meta UsageMeta) []store.UsageRecord {
	var records []store.UsageRecord
	if piJSONMode(agentArgs) {
		records = append(records, parsePiJSONUsage(stdout, meta)...)
	}
	if len(records) == 0 && usageFile != "" {
		if data, err := os.ReadFile(usageFile); err == nil {
			records = append(records, parseUsageFile(data, meta)...)
		}
	}
	if len(records) == 0 {
		records = []store.UsageRecord{unknownUsage(meta)}
	}
	return records
}

func unknownUsage(meta UsageMeta) store.UsageRecord {
	return store.UsageRecord{
		At: meta.At, Agent: meta.Agent, Slot: meta.Agent, Account: meta.Agent,
		Turn: meta.Turn, Model: "unknown", Source: "unknown",
	}
}

func piJSONMode(args []string) bool {
	if len(args) == 0 || filepath.Base(args[0]) != "pi" {
		return false
	}
	mode := ""
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || arg == "{prompt}" {
			break
		}
		switch {
		case arg == "--mode":
			if i+1 < len(args) {
				mode = args[i+1]
				i++
			}
		case strings.HasPrefix(arg, "--mode="):
			mode = strings.TrimPrefix(arg, "--mode=")
		}
	}
	return mode == "json"
}

func parsePiJSONUsage(stdout []byte, meta UsageMeta) []store.UsageRecord {
	type message struct {
		Role          string   `json:"role"`
		Model         string   `json:"model"`
		ResponseModel string   `json:"responseModel"`
		Usage         *piUsage `json:"usage"`
	}
	type event struct {
		Type    string   `json:"type"`
		Message *message `json:"message"`
	}
	// Aggregate per model across the turn's authoritative message_end events.
	type accumulator struct {
		model                                       string
		messages                                    int
		input, output, cacheRead, cacheWrite, total *int64
		cost                                        *float64
		inputSet, outputSet                         bool
		cacheReadSet, cacheWriteSet                 bool
		totalSet, costSet                           bool
	}
	accumulators := map[string]*accumulator{}
	var order []string
	add := func(model string, usage *piUsage) {
		if usage == nil {
			return
		}
		// A usage object with no numeric fields at all is not reportable usage.
		if usage.Input == nil && usage.Output == nil && usage.CacheRead == nil && usage.CacheWrite == nil && usage.Total == nil && usage.Cost == nil {
			return
		}
		model = strings.TrimSpace(model)
		if model == "" {
			model = "unknown"
		}
		acc := accumulators[model]
		if acc == nil {
			acc = &accumulator{model: model, inputSet: true, outputSet: true, cacheReadSet: true, cacheWriteSet: true, totalSet: true, costSet: true}
			accumulators[model] = acc
			order = append(order, model)
		}
		acc.messages++
		addInt := func(sum **int64, present *bool, value *int64) {
			if value == nil {
				*present = false
				return
			}
			if !*present {
				return
			}
			if *sum == nil {
				v := *value
				*sum = &v
			} else {
				v := **sum + *value
				*sum = &v
			}
		}
		addInt(&acc.input, &acc.inputSet, usage.Input)
		addInt(&acc.output, &acc.outputSet, usage.Output)
		addInt(&acc.cacheRead, &acc.cacheReadSet, usage.CacheRead)
		addInt(&acc.cacheWrite, &acc.cacheWriteSet, usage.CacheWrite)
		addInt(&acc.total, &acc.totalSet, usage.Total)

		var cost *float64
		if usage.Cost != nil {
			if usage.Cost.Total != nil {
				cost = usage.Cost.Total
			} else if usage.Cost.Input != nil || usage.Cost.Output != nil || usage.Cost.CacheRead != nil || usage.Cost.CacheWrite != nil {
				sum := 0.0
				for _, v := range []*float64{usage.Cost.Input, usage.Cost.Output, usage.Cost.CacheRead, usage.Cost.CacheWrite} {
					if v != nil {
						sum += *v
					}
				}
				cost = &sum
			}
		}
		if cost == nil {
			acc.costSet = false
		} else if acc.costSet {
			if acc.cost == nil {
				v := *cost
				acc.cost = &v
			} else {
				v := *acc.cost + *cost
				acc.cost = &v
			}
		}
	}

	for _, line := range bytes.Split(stdout, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var e event
		if err := json.Unmarshal(line, &e); err != nil || e.Type != "message_end" || e.Message == nil {
			continue
		}
		if e.Message.Role != "assistant" && e.Message.Role != "" {
			continue
		}
		model := e.Message.Model
		if strings.TrimSpace(model) == "" {
			model = e.Message.ResponseModel
		}
		add(model, e.Message.Usage)
	}

	records := make([]store.UsageRecord, 0, len(order))
	for _, model := range order {
		acc := accumulators[model]
		record := store.UsageRecord{
			At: meta.At, Agent: meta.Agent, Slot: meta.Agent, Account: meta.Agent,
			Turn: meta.Turn, Model: acc.model, Source: "pi-json",
		}
		if acc.inputSet {
			record.InputTokens = acc.input
		}
		if acc.outputSet {
			record.OutputTokens = acc.output
		}
		if acc.cacheReadSet {
			record.CacheReadTokens = acc.cacheRead
		}
		if acc.cacheWriteSet {
			record.CacheWriteTokens = acc.cacheWrite
		}
		if acc.totalSet {
			record.TotalTokens = acc.total
		}
		if acc.costSet {
			record.CostUSD = acc.cost
		}
		// If component fields were summed but total was absent everywhere,
		// leave TotalTokens nil and let store derive it from the components.
		records = append(records, record)
	}
	return records
}

func parseUsageFile(data []byte, meta UsageMeta) []store.UsageRecord {
	var rawRecords []json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var raw json.RawMessage
		err := dec.Decode(&raw)
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 {
			continue
		}
		if raw[0] == '[' {
			var list []json.RawMessage
			if json.Unmarshal(raw, &list) == nil {
				rawRecords = append(rawRecords, list...)
			}
			continue
		}
		rawRecords = append(rawRecords, raw)
	}

	var records []store.UsageRecord
	for _, raw := range rawRecords {
		var env piUsageEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			continue
		}
		var direct store.UsageRecord
		if err := json.Unmarshal(raw, &direct); err != nil {
			continue
		}
		model := direct.Model
		if model == "" {
			model = env.Model
		}
		if model == "" {
			model = env.ResponseModel
		}
		usage := env.Usage
		if usage == nil && (direct.InputTokens != nil || direct.OutputTokens != nil || direct.CacheReadTokens != nil || direct.CacheWriteTokens != nil || direct.TotalTokens != nil) {
			usage = &piUsage{
				Input: direct.InputTokens, Output: direct.OutputTokens,
				CacheRead: direct.CacheReadTokens, CacheWrite: direct.CacheWriteTokens,
				Total: direct.TotalTokens,
			}
		}
		record := store.UsageRecord{
			At: meta.At, Agent: meta.Agent, Slot: meta.Agent, Account: meta.Agent,
			Turn: meta.Turn, Model: model,
			InputTokens: direct.InputTokens, OutputTokens: direct.OutputTokens,
			CacheReadTokens: direct.CacheReadTokens, CacheWriteTokens: direct.CacheWriteTokens,
			TotalTokens: direct.TotalTokens, CostUSD: direct.CostUSD,
		}
		if usage != nil {
			if record.InputTokens == nil {
				record.InputTokens = usage.Input
			}
			if record.OutputTokens == nil {
				record.OutputTokens = usage.Output
			}
			if record.CacheReadTokens == nil {
				record.CacheReadTokens = usage.CacheRead
			}
			if record.CacheWriteTokens == nil {
				record.CacheWriteTokens = usage.CacheWrite
			}
			if record.TotalTokens == nil {
				record.TotalTokens = usage.Total
			}
			if record.CostUSD == nil && usage.Cost != nil {
				if usage.Cost.Total != nil {
					record.CostUSD = usage.Cost.Total
				} else if usage.Cost.Input != nil || usage.Cost.Output != nil || usage.Cost.CacheRead != nil || usage.Cost.CacheWrite != nil {
					sum := 0.0
					for _, v := range []*float64{usage.Cost.Input, usage.Cost.Output, usage.Cost.CacheRead, usage.Cost.CacheWrite} {
						if v != nil {
							sum += *v
						}
					}
					record.CostUSD = &sum
				}
			}
		}
		// Records with no numeric usage at all are still retained as explicit
		// unknown records rather than silently dropped.
		if record.Model == "" {
			record.Model = "unknown"
		}
		source := direct.Source
		if source == "" {
			source = "usage-file"
		}
		record.Source = source
		records = append(records, record)
	}
	return records
}
