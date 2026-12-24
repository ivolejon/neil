package runner

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

// Runtime configuration is strictly opt-in: when skills and hooks are absent
// the runner keeps its historical behaviour and never starts the skill loop.
// All four top-level objects are optional and unknown fields are rejected so a
// typo cannot silently disable a hook.

var runtimeNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

var runtimeEventKinds = map[string]bool{
	"run": true, "turn": true, "board": true, "message": true,
	"review": true, "merge": true, "recruit": true, "retire": true,
}

type skillSettings struct {
	Entries []skillConfig
}

type skillConfig struct {
	Name           string
	Events         []string
	Interval       time.Duration
	Command        []string
	Builtin        string
	Timeout        time.Duration
	TimeoutSet     bool
	MaxOutputBytes int
	Threshold      time.Duration
	Cooldown       time.Duration
	MaxActions     int
	// Tester builtin options. MaxTurns/JudgeTurns bound each specialist
	// agent's own turn budget; TurnTimeout bounds one specialist turn.
	MaxTurns    int
	Judge       bool
	JudgeTurns  int
	TurnTimeout time.Duration
}

type livenessDefaults struct {
	interval   time.Duration
	threshold  time.Duration
	maxActions int
}

var livenessBuiltins = map[string]livenessDefaults{
	"deadline":         {interval: time.Second, threshold: time.Minute, maxActions: 1},
	"publish_nudge":    {maxActions: 3},
	"idle_watchdog":    {interval: 5 * time.Second, threshold: 2 * time.Minute, maxActions: 3},
	"silence_watchdog": {interval: 5 * time.Second, threshold: 2 * time.Minute, maxActions: 3},
	"progress_digest":  {interval: time.Minute, maxActions: 20},
}

type hookConfig struct {
	Name           string
	Events         []string
	Command        []string
	Timeout        time.Duration
	MaxOutputBytes int
}

type budgetConfig struct {
	MaxCycles      int
	MaxHookRuns    int
	MaxActions     int
	MaxOutputBytes int
	Timeout        time.Duration
	// Token and cost limits are an explicit run policy. Zero disables the
	// corresponding limit; missing usage is unknown and never counted as zero.
	MaxTokens     int64
	MaxCostUSD    float64
	WarnAtPercent float64
}

type wakeConfig struct {
	Ticker time.Duration
	Events []string
	// Ramp and backoff are opt-in scheduling safeguards. Their zero values
	// preserve the historical start order and fail-fast adapter behaviour.
	MaxStagger         time.Duration
	RampAgentThreshold int
	Backoff            time.Duration
}

func defaultBudgetConfig() budgetConfig {
	return budgetConfig{MaxCycles: 10000, MaxHookRuns: 200, MaxActions: 1000, MaxOutputBytes: 65536, Timeout: 5 * time.Second, WarnAtPercent: 80}
}

func defaultWakeConfig() wakeConfig {
	return wakeConfig{Ticker: 250 * time.Millisecond, RampAgentThreshold: 16}
}

// wakeRampSpacing returns the extra delay between launches caused by the
// configured ramp. Small teams at or below the threshold get none.
func (c config) wakeRampSpacing(active int) time.Duration {
	return wakeRampDelay(active, c.Wake.RampAgentThreshold, c.MaxAgents, c.Wake.MaxStagger)
}

// wakeBackoffDelay returns the exponential delay before the next adapter
// attempt. It is zero when backoff is disabled.
func (c config) wakeBackoff(attempt int) time.Duration {
	return backoffDelay(c.Wake.Backoff, attempt)
}

// skillsEnabled reports whether the runner should start the skill loop. Hooks
// alone are enough to opt in; budget and wake alone are inert.
func (c config) skillsEnabled() bool {
	return len(c.Skills.Entries) > 0 || len(c.Hooks) > 0
}

func parseRuntimeConfig(fields map[string]any) (skillSettings, []hookConfig, budgetConfig, wakeConfig, error) {
	var skills skillSettings
	var hooks []hookConfig
	budget := defaultBudgetConfig()
	wake := defaultWakeConfig()

	if v, present := fields["budget"]; present && v != nil {
		obj, ok := v.(map[string]any)
		if !ok {
			return skills, hooks, budget, wake, fmt.Errorf("budget must be an object")
		}
		for key := range obj {
			switch key {
			case "maxSkillCycles", "maxHookRuns", "maxActions", "maxOutputBytes", "timeoutSeconds",
				"maxTokens", "maxCostUsd", "warnAtPercent":
			default:
				return skills, hooks, budget, wake, fmt.Errorf("unsupported budget field %q", key)
			}
		}
		var err error
		if budget.MaxCycles, err = runtimeInteger(obj, "maxSkillCycles", budget.MaxCycles, 1, 1_000_000, "budget."); err != nil {
			return skills, hooks, budget, wake, err
		}
		if budget.MaxHookRuns, err = runtimeInteger(obj, "maxHookRuns", budget.MaxHookRuns, 1, 1_000_000, "budget."); err != nil {
			return skills, hooks, budget, wake, err
		}
		if budget.MaxActions, err = runtimeInteger(obj, "maxActions", budget.MaxActions, 1, 1_000_000, "budget."); err != nil {
			return skills, hooks, budget, wake, err
		}
		if budget.MaxOutputBytes, err = runtimeInteger(obj, "maxOutputBytes", budget.MaxOutputBytes, 256, 16<<20, "budget."); err != nil {
			return skills, hooks, budget, wake, err
		}
		if budget.Timeout, err = runtimeSeconds(obj, "timeoutSeconds", budget.Timeout, 0.01, 3600, "budget."); err != nil {
			return skills, hooks, budget, wake, err
		}
		if budget.MaxTokens, err = runtimeInt64(obj, "maxTokens", budget.MaxTokens, 0, 1_000_000_000_000, "budget."); err != nil {
			return skills, hooks, budget, wake, err
		}
		if budget.MaxCostUSD, err = runtimeNumber(obj, "maxCostUsd", budget.MaxCostUSD, 0, 1_000_000_000, "budget."); err != nil {
			return skills, hooks, budget, wake, err
		}
		if budget.WarnAtPercent, err = runtimeNumber(obj, "warnAtPercent", budget.WarnAtPercent, 0, 100, "budget."); err != nil {
			return skills, hooks, budget, wake, err
		}
	}

	if v, present := fields["wake"]; present && v != nil {
		obj, ok := v.(map[string]any)
		if !ok {
			return skills, hooks, budget, wake, fmt.Errorf("wake must be an object")
		}
		for key := range obj {
			switch key {
			case "tickerSeconds", "events", "maxStaggerSeconds", "rampAgentThreshold", "backoffSeconds":
			default:
				return skills, hooks, budget, wake, fmt.Errorf("unsupported wake field %q", key)
			}
		}
		var err error
		if wake.Ticker, err = runtimeSeconds(obj, "tickerSeconds", wake.Ticker, 0.001, 3600, "wake."); err != nil {
			return skills, hooks, budget, wake, err
		}
		if wake.Events, err = parseRuntimeEvents(obj["events"], "wake.events"); err != nil {
			return skills, hooks, budget, wake, err
		}
		if wake.MaxStagger, err = runtimeSeconds(obj, "maxStaggerSeconds", wake.MaxStagger, 0, 86400, "wake."); err != nil {
			return skills, hooks, budget, wake, err
		}
		if wake.RampAgentThreshold, err = runtimeInteger(obj, "rampAgentThreshold", wake.RampAgentThreshold, 1, 256, "wake."); err != nil {
			return skills, hooks, budget, wake, err
		}
		if wake.Backoff, err = runtimeSeconds(obj, "backoffSeconds", wake.Backoff, 0, 86400, "wake."); err != nil {
			return skills, hooks, budget, wake, err
		}
	}

	seen := make(map[string]bool)
	seenLiveness := make(map[string]bool)
	seenTester := false
	if v, present := fields["skills"]; present && v != nil {
		entries, ok := v.([]any)
		if !ok {
			return skills, hooks, budget, wake, fmt.Errorf("skills must be an array")
		}
		for i, raw := range entries {
			path := fmt.Sprintf("skills[%d]", i)
			obj, ok := raw.(map[string]any)
			if !ok {
				return skills, hooks, budget, wake, fmt.Errorf("%s must be an object", path)
			}
			for key := range obj {
				switch key {
				case "name", "events", "intervalSeconds", "command", "builtin", "timeoutSeconds", "maxOutputBytes",
					"thresholdSeconds", "cooldownSeconds", "maxActions",
					"maxTurns", "judge", "judgeTurns", "turnTimeoutSeconds":
				default:
					return skills, hooks, budget, wake, fmt.Errorf("unsupported field %s.%s", path, key)
				}
			}
			entry, err := parseSkillEntry(obj, path, budget, seen)
			if err != nil {
				return skills, hooks, budget, wake, err
			}
			if _, isLiveness := livenessBuiltins[entry.Builtin]; isLiveness {
				if seenLiveness[entry.Builtin] {
					return skills, hooks, budget, wake, fmt.Errorf("%s.builtin %q is duplicated", path, entry.Builtin)
				}
				seenLiveness[entry.Builtin] = true
			}
			if entry.Builtin == "tester" {
				if seenTester {
					return skills, hooks, budget, wake, fmt.Errorf("%s.builtin %q is duplicated", path, entry.Builtin)
				}
				seenTester = true
			}
			skills.Entries = append(skills.Entries, entry)
		}
	}

	if v, present := fields["hooks"]; present && v != nil {
		entries, ok := v.([]any)
		if !ok {
			return skills, hooks, budget, wake, fmt.Errorf("hooks must be an array")
		}
		for i, raw := range entries {
			path := fmt.Sprintf("hooks[%d]", i)
			obj, ok := raw.(map[string]any)
			if !ok {
				return skills, hooks, budget, wake, fmt.Errorf("%s must be an object", path)
			}
			for key := range obj {
				switch key {
				case "name", "events", "command", "timeoutSeconds", "maxOutputBytes":
				default:
					return skills, hooks, budget, wake, fmt.Errorf("unsupported field %s.%s", path, key)
				}
			}
			entry, err := parseHookEntry(obj, path, budget, seen)
			if err != nil {
				return skills, hooks, budget, wake, err
			}
			hooks = append(hooks, entry)
		}
	}

	return skills, hooks, budget, wake, nil
}

// validateRuntimeName keeps skill and hook identities in their own lowercase
// namespace: a name cannot match an agent-N identity or the system identity.
func validateRuntimeName(name string) error {
	if name == "system" || strings.HasPrefix(name, "agent-") || !runtimeNamePattern.MatchString(name) {
		return fmt.Errorf("must match %s and must not imitate an agent or system identity", runtimeNamePattern)
	}
	return nil
}

func parseSkillEntry(obj map[string]any, path string, budget budgetConfig, seen map[string]bool) (skillConfig, error) {
	entry := skillConfig{Timeout: budget.Timeout, MaxOutputBytes: budget.MaxOutputBytes}
	name, ok := obj["name"].(string)
	if !ok {
		return entry, fmt.Errorf("%s.name must match %s", path, runtimeNamePattern)
	}
	if err := validateRuntimeName(name); err != nil {
		return entry, fmt.Errorf("%s.name %w", path, err)
	}
	if seen[name] {
		return entry, fmt.Errorf("%s.name %q is duplicated", path, name)
	}
	seen[name] = true
	entry.Name = name
	var err error
	if entry.Events, err = parseRuntimeEvents(obj["events"], path+".events"); err != nil {
		return entry, err
	}
	_, hasCommand := obj["command"]
	_, hasBuiltin := obj["builtin"]
	switch {
	case hasCommand && hasBuiltin:
		return entry, fmt.Errorf("%s must set either command or builtin, not both", path)
	case hasCommand:
		if entry.Command, err = parseRuntimeCommand(obj["command"], path+".command"); err != nil {
			return entry, err
		}
	case hasBuiltin:
		entry.Builtin, _ = obj["builtin"].(string)
		if _, isLiveness := livenessBuiltins[entry.Builtin]; !isLiveness && entry.Builtin != "log" && entry.Builtin != "tester" {
			return entry, fmt.Errorf("%s.builtin must be log, tester, deadline, publish_nudge, idle_watchdog, silence_watchdog, or progress_digest", path)
		}
	default:
		return entry, fmt.Errorf("%s requires command or builtin", path)
	}
	if err := parseSkillTiming(obj, path, &entry); err != nil {
		return entry, err
	}
	entry.TimeoutSet = obj["timeoutSeconds"] != nil
	if entry.Timeout, err = runtimeSeconds(obj, "timeoutSeconds", entry.Timeout, 0.01, 3600, path+"."); err != nil {
		return entry, err
	}
	if entry.Builtin == "tester" {
		if entry.MaxTurns, err = runtimeInteger(obj, "maxTurns", 1, 1, 100, path+"."); err != nil {
			return entry, err
		}
		if v := obj["judge"]; v != nil {
			b, ok := v.(bool)
			if !ok {
				return entry, fmt.Errorf("%sjudge must be a boolean", path+".")
			}
			entry.Judge = b
		}
		entry.JudgeTurns = entry.MaxTurns
		if obj["judgeTurns"] != nil {
			if !entry.Judge {
				return entry, fmt.Errorf("%sjudgeTurns requires judge: true", path+".")
			}
			if entry.JudgeTurns, err = runtimeInteger(obj, "judgeTurns", entry.JudgeTurns, 1, 100, path+"."); err != nil {
				return entry, err
			}
		}
		if entry.TurnTimeout, err = runtimeSeconds(obj, "turnTimeoutSeconds", 0, 0.01, 86400, path+"."); err != nil {
			return entry, err
		}
		// A tester with neither an interval nor explicit events checks once at
		// run start instead of silently never firing.
		if entry.Interval == 0 && len(entry.Events) == 0 {
			entry.Events = []string{"run.started"}
		}
	} else {
		for _, key := range []string{"maxTurns", "judge", "judgeTurns", "turnTimeoutSeconds"} {
			if obj[key] != nil {
				return entry, fmt.Errorf("%s%s is only supported for the tester builtin", path+".", key)
			}
		}
	}
	if entry.MaxOutputBytes, err = runtimeInteger(obj, "maxOutputBytes", entry.MaxOutputBytes, 256, 16<<20, path+"."); err != nil {
		return entry, err
	}
	return entry, nil
}

func parseSkillTiming(obj map[string]any, path string, entry *skillConfig) error {
	defaults, isLiveness := livenessBuiltins[entry.Builtin]
	prefix := path + "."
	minInterval, maxInterval := 0.0, 86400.0
	if isLiveness {
		if obj["events"] != nil {
			return fmt.Errorf("%sevents cannot override liveness skill triggers", prefix)
		}
		if defaults.interval > 0 {
			minInterval = 0.001
		} else {
			maxInterval = 0 // publish_nudge reacts to completed turns, not ticks.
		}
	}
	var err error
	if entry.Interval, err = runtimeSeconds(obj, "intervalSeconds", defaults.interval, minInterval, maxInterval, prefix); err != nil {
		return err
	}
	if defaults.threshold > 0 {
		if entry.Threshold, err = runtimeSeconds(obj, "thresholdSeconds", defaults.threshold, 0.001, 86400, prefix); err != nil {
			return err
		}
	} else if obj["thresholdSeconds"] != nil {
		return fmt.Errorf("%sthresholdSeconds is only supported for deadline and watchdog skills", prefix)
	}
	if !isLiveness {
		for _, key := range []string{"cooldownSeconds", "maxActions"} {
			if obj[key] != nil {
				return fmt.Errorf("%s%s is only supported for liveness skills", prefix, key)
			}
		}
		return nil
	}
	if entry.Cooldown, err = runtimeSeconds(obj, "cooldownSeconds", time.Minute, 0.001, 86400, prefix); err != nil {
		return err
	}
	entry.MaxActions, err = runtimeInteger(obj, "maxActions", defaults.maxActions, 1, 1_000_000, prefix)
	return err
}

func parseHookEntry(obj map[string]any, path string, budget budgetConfig, seen map[string]bool) (hookConfig, error) {
	entry := hookConfig{Timeout: budget.Timeout, MaxOutputBytes: budget.MaxOutputBytes}
	name, ok := obj["name"].(string)
	if !ok {
		return entry, fmt.Errorf("%s.name must match %s", path, runtimeNamePattern)
	}
	if err := validateRuntimeName(name); err != nil {
		return entry, fmt.Errorf("%s.name %w", path, err)
	}
	if seen[name] {
		return entry, fmt.Errorf("%s.name %q is duplicated", path, name)
	}
	seen[name] = true
	entry.Name = name
	var err error
	if entry.Events, err = parseRuntimeEvents(obj["events"], path+".events"); err != nil {
		return entry, err
	}
	command, present := obj["command"]
	if !present {
		return entry, fmt.Errorf("%s.command is required", path)
	}
	if entry.Command, err = parseRuntimeCommand(command, path+".command"); err != nil {
		return entry, err
	}
	if entry.Timeout, err = runtimeSeconds(obj, "timeoutSeconds", entry.Timeout, 0.01, 3600, path+"."); err != nil {
		return entry, err
	}
	if entry.MaxOutputBytes, err = runtimeInteger(obj, "maxOutputBytes", entry.MaxOutputBytes, 256, 16<<20, path+"."); err != nil {
		return entry, err
	}
	return entry, nil
}

func parseRuntimeEvents(v any, path string) ([]string, error) {
	if v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an array of event kinds", path)
	}
	seen := make(map[string]bool)
	var events []string
	for _, raw := range list {
		kind, ok := raw.(string)
		if !ok || !validRuntimeEventFilter(kind) {
			return nil, fmt.Errorf("%s contains invalid event kind %v", path, raw)
		}
		if !seen[kind] {
			seen[kind] = true
			events = append(events, kind)
		}
	}
	if len(list) == 0 {
		return nil, nil
	}
	return events, nil
}

// validRuntimeEventFilter accepts a domain namespace (for example "turn") or
// an exact event type in a domain namespace (for example "turn.finished").
// Internal action/hook/skill namespaces stay unsubscribable so hooks cannot
// trigger themselves.
func validRuntimeEventFilter(filter string) bool {
	if runtimeEventKinds[filter] {
		return true
	}
	namespace, _, ok := strings.Cut(filter, ".")
	return ok && runtimeEventKinds[namespace] && store.ValidEventFilter(filter)
}

func parseRuntimeCommand(v any, path string) ([]string, error) {
	list, ok := v.([]any)
	if !ok || len(list) == 0 {
		return nil, fmt.Errorf("%s must be a nonempty command array", path)
	}
	args := make([]string, 0, len(list))
	for _, raw := range list {
		arg, ok := raw.(string)
		if !ok || containsNUL(arg) {
			return nil, fmt.Errorf("%s must contain only strings without NUL", path)
		}
		args = append(args, arg)
	}
	if args[0] == "" {
		return nil, fmt.Errorf("%s must not have an empty program", path)
	}
	return args, nil
}

func containsNUL(s string) bool {
	for _, r := range s {
		if r == 0 {
			return true
		}
	}
	return false
}

func runtimeInteger(obj map[string]any, name string, fallback, min, max int, prefix string) (int, error) {
	v, present := obj[name]
	if !present || v == nil {
		return fallback, nil
	}
	n, ok := v.(float64)
	if !ok || n != math.Trunc(n) || n < float64(min) || n > float64(max) {
		return 0, fmt.Errorf("%s%s must be an integer from %d to %d", prefix, name, min, max)
	}
	return int(n), nil
}

func runtimeInt64(obj map[string]any, name string, fallback int64, min, max int64, prefix string) (int64, error) {
	v, present := obj[name]
	if !present || v == nil {
		return fallback, nil
	}
	n, ok := v.(float64)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) || n < float64(min) || n > float64(max) {
		return 0, fmt.Errorf("%s%s must be an integer from %d to %d", prefix, name, min, max)
	}
	return int64(n), nil
}

func runtimeNumber(obj map[string]any, name string, fallback, min, max float64, prefix string) (float64, error) {
	v, present := obj[name]
	if !present || v == nil {
		return fallback, nil
	}
	n, ok := v.(float64)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < min || n > max {
		return 0, fmt.Errorf("%s%s must be a number from %g to %g", prefix, name, min, max)
	}
	return n, nil
}

func runtimeSeconds(obj map[string]any, name string, fallback time.Duration, min, max float64, prefix string) (time.Duration, error) {
	v, present := obj[name]
	if !present || v == nil {
		return fallback, nil
	}
	n, ok := v.(float64)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < min || n > max {
		return 0, fmt.Errorf("%s%s must be a number from %g to %g", prefix, name, min, max)
	}
	return time.Duration(n * float64(time.Second)), nil
}
