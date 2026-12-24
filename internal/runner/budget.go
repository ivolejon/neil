package runner

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

const (
	// budgetWarnCooldown limits board-spam when several turns finish near the
	// limit. Exhaustion is reported separately in run.json, not by repeating
	// warning notes.
	budgetWarnCooldown = 60 * time.Second
	budgetWarnMaxRunes = 100
)

// budgetPolicy evaluates run-level usage against configured token/cost limits
// and emits cooldown-limited warnings to the shared board. It is safe for
// concurrent turn completions.
type budgetPolicy struct {
	limits   store.BudgetLimits
	cooldown time.Duration
	now      func() time.Time

	mu       sync.Mutex
	lastWarn time.Time
}

func newBudgetPolicy(limits store.BudgetLimits) *budgetPolicy {
	if limits.WarnAtPercent <= 0 {
		limits.WarnAtPercent = store.DefaultWarnAtPercent
	}
	return &budgetPolicy{limits: limits, cooldown: budgetWarnCooldown, now: time.Now}
}

func (p *budgetPolicy) enabled() bool {
	return p != nil && (p.limits.MaxTokens > 0 || p.limits.MaxCostUSD > 0)
}

// evaluate reads shared/usage.jsonl and compares known usage with the limits.
// Unknown usage stays visible in the evaluation summary and is never treated
// as zero spend.
func (p *budgetPolicy) evaluate(dir string) (store.BudgetEvaluation, error) {
	if p == nil {
		return store.BudgetEvaluation{}, nil
	}
	records, err := store.ReadUsage(dir)
	if err != nil {
		return store.BudgetEvaluation{}, fmt.Errorf("read usage: %w", err)
	}
	return store.EvaluateBudget(p.limits, store.SummarizeUsage(records)), nil
}

// check evaluates the budget and, when the warning threshold is reached,
// appends at most one board warning per cooldown interval. The returned
// evaluation carries Exhausted/Reason for the caller's scheduling decision.
func (p *budgetPolicy) check(dir string) (store.BudgetEvaluation, error) {
	e, err := p.evaluate(dir)
	if err != nil || p == nil || !e.Warn {
		return e, err
	}
	emitted, err := p.maybeWarn(dir, e)
	if err != nil {
		return e, err
	}
	_ = emitted
	return e, nil
}

// checkTurnBudget enforces run-level token/cost limits before a new turn.
func (p *budgetPolicy) checkTurnBudget(dir string) error {
	if !p.enabled() {
		return nil
	}
	evaluation, err := p.check(dir)
	if err != nil {
		return err
	}
	if evaluation.Exhausted {
		return &budgetExhaustedError{reason: "budget exhausted: " + evaluation.Reason}
	}
	return nil
}

func (p *budgetPolicy) maybeWarn(dir string, e store.BudgetEvaluation) (bool, error) {
	if p == nil || !e.Warn {
		return false, nil
	}
	now := p.now()
	p.mu.Lock()
	if !p.lastWarn.IsZero() && now.Sub(p.lastWarn) < p.cooldown {
		p.mu.Unlock()
		return false, nil
	}
	p.lastWarn = now
	p.mu.Unlock()
	note := store.Note{
		Type: "OBSERVED", Text: budgetWarningBoardText(e, p.limits),
		Slot: "system", Account: "system",
	}
	if _, err := store.AppendNote(dir, note); err != nil {
		return false, fmt.Errorf("record budget warning: %w", err)
	}
	return true, nil
}

// budgetWarningBoardText builds a board-safe warning (at most 100 UTF-16 code
// units; the text is ASCII so rune truncation is equivalent).
func budgetWarningBoardText(e store.BudgetEvaluation, limits store.BudgetLimits) string {
	parts := []string{}
	if limits.MaxTokens > 0 {
		parts = append(parts, fmt.Sprintf("tokens %d/%d (%.0f%%)", e.Summary.TotalTokens, limits.MaxTokens, e.TokenPercent))
	}
	if limits.MaxCostUSD > 0 {
		parts = append(parts, fmt.Sprintf("cost $%.2f/$%.2f (%.0f%%)", e.Summary.CostUSD, limits.MaxCostUSD, e.CostPercent))
	}
	unknown := e.Summary.UnknownTokenRecords + e.Summary.UnknownCostRecords
	text := "Budget warning: " + strings.Join(parts, ", ")
	if unknown > 0 {
		if extra := fmt.Sprintf(" (unknown usage: %d)", unknown); len([]rune(text))+len([]rune(extra)) <= budgetWarnMaxRunes {
			text += extra
		}
	}
	runes := []rune(text)
	if len(runes) > budgetWarnMaxRunes {
		text = string(runes[:budgetWarnMaxRunes])
	}
	return text
}
