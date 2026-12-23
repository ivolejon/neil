package store

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// UsageRecord is one line in shared/usage.jsonl. A record describes reported
// usage for one agent, turn and model. Numeric fields are pointers so a
// missing value stays unknown: it is never decoded as a reported zero. Zero
// is a valid reported value and remains distinguishable from absence.
type UsageRecord struct {
	At               string   `json:"at,omitempty"`
	Agent            string   `json:"agent"`
	Slot             string   `json:"slot,omitempty"`
	Account          string   `json:"account,omitempty"`
	Turn             int      `json:"turn"`
	Model            string   `json:"model,omitempty"`
	InputTokens      *int64   `json:"inputTokens,omitempty"`
	OutputTokens     *int64   `json:"outputTokens,omitempty"`
	CacheReadTokens  *int64   `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens *int64   `json:"cacheWriteTokens,omitempty"`
	TotalTokens      *int64   `json:"totalTokens,omitempty"`
	CostUSD          *float64 `json:"costUsd,omitempty"`
	Source           string   `json:"source,omitempty"`
}

const DefaultWarnAtPercent = 80

var (
	usageModelPattern  = regexp.MustCompile(`^[^\x00-\x1f\x7f]{1,128}$`)
	usageSourcePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
)

// resolveUsageTotal fills TotalTokens from the token breakdown when a source
// reported component counts but omitted an explicit total. If no token field
// is present the total stays nil (unknown).
func resolveUsageTotal(r *UsageRecord) {
	if r.TotalTokens != nil {
		return
	}
	var total int64
	known := false
	for _, value := range []*int64{r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens} {
		if value != nil {
			total += *value
			known = true
		}
	}
	if known {
		r.TotalTokens = &total
	}
}

// NormalizeUsageRecord validates a record and fills optional defaults. It
// preserves unknown token/cost values instead of substituting zero.
func NormalizeUsageRecord(r *UsageRecord) error {
	if r.Agent == "" {
		r.Agent = r.Account
	}
	if r.Agent == "" {
		r.Agent = r.Slot
	}
	if !ValidAgentID(r.Agent) {
		return fmt.Errorf("usage agent must be a canonical agent-N identity")
	}
	if r.Slot == "" {
		r.Slot = r.Agent
	}
	if r.Account == "" {
		r.Account = r.Agent
	}
	if !ValidAgentID(r.Slot) || !ValidAgentID(r.Account) {
		return fmt.Errorf("usage slot and account must be canonical agent-N identities")
	}
	if r.Turn < 1 {
		return errors.New("usage turn must be positive")
	}
	if r.Model == "" {
		r.Model = "unknown"
	}
	if !usageModelPattern.MatchString(r.Model) {
		return errors.New("usage model is invalid")
	}
	if r.Source == "" {
		r.Source = "unknown"
	}
	if !usageSourcePattern.MatchString(r.Source) {
		return errors.New("usage source is invalid")
	}
	if r.At == "" {
		r.At = timestamp(time.Now())
	} else if _, err := time.Parse(time.RFC3339Nano, r.At); err != nil {
		return errors.New("usage timestamp is invalid")
	}
	for name, value := range map[string]*int64{
		"inputTokens": r.InputTokens, "outputTokens": r.OutputTokens,
		"cacheReadTokens": r.CacheReadTokens, "cacheWriteTokens": r.CacheWriteTokens,
		"totalTokens": r.TotalTokens,
	} {
		if value != nil && *value < 0 {
			return fmt.Errorf("usage %s must not be negative", name)
		}
	}
	if r.CostUSD != nil && (math.IsNaN(*r.CostUSD) || math.IsInf(*r.CostUSD, 0) || *r.CostUSD < 0) {
		return errors.New("usage costUsd must be a finite non-negative number")
	}
	if utf8.RuneCountInString(r.Agent) > 64 {
		return errors.New("usage agent is too long")
	}
	resolveUsageTotal(r)
	return nil
}

// AppendUsage validates and atomically appends one usage record to
// shared/usage.jsonl under the usage writer lock.
func AppendUsage(dir string, r UsageRecord) (UsageRecord, error) {
	if err := NormalizeUsageRecord(&r); err != nil {
		return UsageRecord{}, fmt.Errorf("invalid usage record: %w", err)
	}
	err := WithLock(dir, "usage", func() error {
		return AppendJSONL(RunPaths(dir).Usage, r)
	})
	if err != nil {
		return UsageRecord{}, err
	}
	return r, nil
}

// ReadUsage reads shared/usage.jsonl. A missing file means no usage was
// reported (for example an old run) and returns an empty slice without error.
func ReadUsage(dir string) ([]UsageRecord, error) {
	records, err := ReadJSONL[UsageRecord](RunPaths(dir).Usage)
	if err != nil {
		return nil, err
	}
	for i := range records {
		resolveUsageTotal(&records[i])
	}
	return records, nil
}

// UsageSummary aggregates known usage while keeping unknown usage explicit.
// UnknownCount fields count records where that metric was not reported; the
// numeric totals contain only known values.
type UsageSummary struct {
	Records             int     `json:"records"`
	TotalTokens         int64   `json:"totalTokens"`
	CostUSD             float64 `json:"costUsd"`
	KnownTokenRecords   int     `json:"knownTokenRecords"`
	UnknownTokenRecords int     `json:"unknownTokenRecords"`
	KnownCostRecords    int     `json:"knownCostRecords"`
	UnknownCostRecords  int     `json:"unknownCostRecords"`
}

// Add merges one record into the summary without turning unknown into zero.
func (s *UsageSummary) Add(r UsageRecord) {
	s.Records++
	resolveUsageTotal(&r)
	if r.TotalTokens != nil {
		s.TotalTokens += *r.TotalTokens
		s.KnownTokenRecords++
	} else {
		s.UnknownTokenRecords++
	}
	if r.CostUSD != nil {
		s.CostUSD += *r.CostUSD
		s.KnownCostRecords++
	} else {
		s.UnknownCostRecords++
	}
}

// SummarizeUsage aggregates records and reports known and unknown coverage.
func SummarizeUsage(records []UsageRecord) UsageSummary {
	var s UsageSummary
	for _, r := range records {
		s.Add(r)
	}
	return s
}

// BudgetLimits are the run-level usage limits. Zero values mean unset, except
// WarnAtPercent where zero uses DefaultWarnAtPercent.
type BudgetLimits struct {
	MaxTokens     int64   `json:"maxTokens,omitempty"`
	MaxCostUSD    float64 `json:"maxCostUsd,omitempty"`
	WarnAtPercent float64 `json:"warnAtPercent,omitempty"`
}

// BudgetEvaluation is the pure result of comparing known usage with limits.
type BudgetEvaluation struct {
	Summary      UsageSummary `json:"summary"`
	TokenPercent float64      `json:"tokenPercent"`
	CostPercent  float64      `json:"costPercent"`
	Percent      float64      `json:"percent"`
	Warn         bool         `json:"warn"`
	Warning      string       `json:"warning,omitempty"`
	Exhausted    bool         `json:"exhausted"`
	Reason       string       `json:"reason,omitempty"`
}

// EvaluateBudget compares summed known usage against configured limits.
// Unknown usage never counts as zero spend and is exposed through Summary.
func EvaluateBudget(limits BudgetLimits, summary UsageSummary) BudgetEvaluation {
	e := BudgetEvaluation{Summary: summary}
	warnAt := limits.WarnAtPercent
	if warnAt <= 0 {
		warnAt = DefaultWarnAtPercent
	}
	var reasons, warnings []string
	if limits.MaxTokens > 0 {
		e.TokenPercent = float64(summary.TotalTokens) / float64(limits.MaxTokens) * 100
		if e.TokenPercent > e.Percent {
			e.Percent = e.TokenPercent
		}
		if summary.TotalTokens >= limits.MaxTokens {
			reasons = append(reasons, fmt.Sprintf("maxTokens budget exhausted (%d/%d tokens)", summary.TotalTokens, limits.MaxTokens))
		}
		if e.TokenPercent >= warnAt {
			warnings = append(warnings, fmt.Sprintf("tokens %.0f%% (%d/%d)", e.TokenPercent, summary.TotalTokens, limits.MaxTokens))
		}
	}
	if limits.MaxCostUSD > 0 {
		e.CostPercent = summary.CostUSD / limits.MaxCostUSD * 100
		if e.CostPercent > e.Percent {
			e.Percent = e.CostPercent
		}
		if summary.CostUSD >= limits.MaxCostUSD {
			reasons = append(reasons, fmt.Sprintf("maxCostUsd budget exhausted ($%.2f/$%.2f)", summary.CostUSD, limits.MaxCostUSD))
		}
		if e.CostPercent >= warnAt {
			warnings = append(warnings, fmt.Sprintf("cost $%.2f %.0f%% ($%.2f/$%.2f)", summary.CostUSD, e.CostPercent, summary.CostUSD, limits.MaxCostUSD))
		}
	}
	if len(reasons) > 0 {
		e.Exhausted = true
		e.Reason = strings.Join(reasons, "; ")
	}
	if len(warnings) > 0 {
		e.Warn = true
		e.Warning = "Budget warning: " + strings.Join(warnings, "; ")
	}
	return e
}
