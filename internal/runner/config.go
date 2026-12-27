package runner

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ivolejon/neil/internal/sandbox"
)

type config struct {
	InitialAgents, MaxAgents, MaxTurnsPerAgent, ClaimTTL int
	PartitionInitialAgents                               *bool
	// SkillAgents is a separate active-agent cap for opt-in specialist
	// skills. It never consumes or changes the regular team's maxAgents.
	SkillAgents                      int
	Agent                            []string
	Timeout, RunTimeout, WakeStagger time.Duration
	Checks                           string
	BuildCacheDir                    string
	buildCacheDir                    string
	Sandbox                          sandbox.Config
	sandboxRuntime                   *sandbox.Runtime
	PeerReview                       bool
	Output                           outputConfig
	Skills                           skillSettings
	Hooks                            []hookConfig
	Budget                           budgetConfig
	Wake                             wakeConfig
	Review                           reviewConfig
}

// reviewConfig stores explicit review overrides. Nil means the default
// applies: wakeIdle and autoMerge default to true and autoReviewer defaults to
// peerReview. Keeping overrides optional preserves zero-value defaults.
type reviewConfig struct {
	WakeIdle     *bool
	AutoReviewer *bool
	AutoMerge    *bool
}

func (c config) wakeIdleEnabled() bool {
	if c.Review.WakeIdle != nil {
		return *c.Review.WakeIdle
	}
	return true
}

func (c config) autoReviewerEnabled() bool {
	if c.Review.AutoReviewer != nil {
		return *c.Review.AutoReviewer
	}
	return c.PeerReview
}

func (c config) autoMergeEnabled() bool {
	if c.Review.AutoMerge != nil {
		return *c.Review.AutoMerge
	}
	return true
}

func (c config) partitionInitialAgentsEnabled() bool {
	if c.PartitionInitialAgents != nil {
		return *c.PartitionInitialAgents
	}
	return true
}

func parseConfig(data []byte) (config, error) {
	var c config
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return c, fmt.Errorf("invalid config JSON: %w", err)
	}
	fields, _ := value.(map[string]any)
	for _, migration := range []struct{ field, message string }{
		{"workers", "set maxAgents to the concurrent active-agent limit and initialAgents if you want more than one agent to start"},
		{"maxTurnsPerSlot", "use maxTurnsPerAgent instead"},
		{"roles", "use maxAgents and agent instead"},
	} {
		if _, present := fields[migration.field]; present {
			return c, fmt.Errorf("%s is no longer supported; %s", migration.field, migration.message)
		}
	}
	integer := func(name string, fallback, min, max int) (int, error) {
		v := fields[name]
		if v == nil {
			v = float64(fallback)
		}
		if n, ok := v.(float64); ok && n == math.Trunc(n) && n >= float64(min) && n <= float64(max) {
			return int(n), nil
		}
		return 0, fmt.Errorf("%s must be an integer from %d to %d", name, min, max)
	}
	var err error
	if c.MaxAgents, err = integer("maxAgents", 10, 1, 256); err != nil {
		return c, err
	}
	if c.SkillAgents, err = integer("skillAgents", 2, 0, 256); err != nil {
		return c, err
	}
	args, _ := fields["agent"].([]any)
	argError := fmt.Errorf("agent must be a command and arguments as a JSON array")
	for _, v := range args {
		arg, ok := v.(string)
		if !ok || strings.ContainsRune(arg, '\x00') {
			return c, argError
		}
		c.Agent = append(c.Agent, arg)
	}
	if len(c.Agent) == 0 || c.Agent[0] == "" || c.Agent[0] == "{prompt}" {
		return c, argError
	}
	timeout, err := integer("timeoutSeconds", 3600, 1, 86400)
	if err != nil {
		return c, err
	}
	c.Timeout = time.Duration(timeout) * time.Second
	if c.MaxTurnsPerAgent, err = integer("maxTurnsPerAgent", 4, 1, 1000); err != nil {
		return c, err
	}
	runTimeout, err := integer("runTimeoutSeconds", 3600, 1, 86400)
	if err != nil {
		return c, err
	}
	c.RunTimeout = time.Duration(runTimeout) * time.Second
	if v := fields["wakeStaggerSeconds"]; v != nil {
		n, ok := v.(float64)
		if !ok || n < 0 || n > 86400 {
			return c, fmt.Errorf("wakeStaggerSeconds must be a number from 0 to 86400")
		}
		c.WakeStagger = time.Duration(n * float64(time.Second))
	}
	if c.ClaimTTL, err = integer("claimTtlSeconds", 3600, 1, 86400); err != nil {
		return c, err
	}
	if v := fields["checks"]; v != nil {
		var ok bool
		if c.Checks, ok = v.(string); !ok || strings.ContainsRune(c.Checks, '\x00') {
			return c, fmt.Errorf("checks must be a string")
		}
	}
	if v := fields["buildCacheDir"]; v != nil {
		var ok bool
		if c.BuildCacheDir, ok = v.(string); !ok || strings.ContainsRune(c.BuildCacheDir, '\x00') {
			return c, fmt.Errorf("buildCacheDir must be a string")
		}
	}
	if v, present := fields["sandbox"]; present && v != nil {
		c.Sandbox, err = sandbox.Parse(v)
		if err != nil {
			return c, err
		}
	}
	c.PeerReview = true
	if v := fields["peerReview"]; v != nil {
		var ok bool
		if c.PeerReview, ok = v.(bool); !ok {
			return c, fmt.Errorf("peerReview must be a boolean")
		}
	}
	if c.PeerReview && c.MaxAgents < 2 {
		return c, fmt.Errorf("maxAgents must be at least 2 when peerReview is enabled; increase maxAgents or set peerReview to false")
	}
	// Start with one agent and let it recruit for genuinely parallel work. A
	// second agent from the start mostly duplicates onboarding and inventory
	// on small tasks. Peer review still works on demand: a review request
	// recruits a dedicated reviewer when no idle peer can take it.
	if c.InitialAgents, err = integer("initialAgents", 1, 1, c.MaxAgents); err != nil {
		return c, err
	}
	if v := fields["partitionInitialAgents"]; v != nil {
		b, ok := v.(bool)
		if !ok {
			return c, fmt.Errorf("partitionInitialAgents must be a boolean")
		}
		c.PartitionInitialAgents = &b
	}
	if v, present := fields["review"]; present && v != nil {
		if c.Review, err = parseReviewConfig(v); err != nil {
			return c, err
		}
	}
	c.Skills, c.Hooks, c.Budget, c.Wake, err = parseRuntimeConfig(fields)
	if err != nil {
		return c, err
	}
	for i := range c.Skills.Entries {
		entry := &c.Skills.Entries[i]
		if entry.Builtin != "tester" {
			continue
		}
		// An explicit skill timeout also bounds each specialist turn. Without
		// one, specialist turns use the normal configured turn timeout.
		if entry.TurnTimeout == 0 {
			if entry.TimeoutSet {
				entry.TurnTimeout = entry.Timeout
			} else {
				entry.TurnTimeout = c.Timeout
			}
		}
	}
	c.Output, err = parseOutput(fields)
	return c, err
}

func parseReviewConfig(value any) (reviewConfig, error) {
	var c reviewConfig
	obj, ok := value.(map[string]any)
	if !ok {
		return c, fmt.Errorf("review must be an object")
	}
	for key := range obj {
		switch key {
		case "wakeIdle", "autoReviewer", "autoMerge":
		default:
			return c, fmt.Errorf("unsupported review field %q", key)
		}
	}
	if v, present := obj["wakeIdle"]; present {
		b, ok := v.(bool)
		if !ok {
			return c, fmt.Errorf("review.wakeIdle must be a boolean")
		}
		c.WakeIdle = &b
	}
	if v, present := obj["autoReviewer"]; present {
		b, ok := v.(bool)
		if !ok {
			return c, fmt.Errorf("review.autoReviewer must be a boolean")
		}
		c.AutoReviewer = &b
	}
	if v, present := obj["autoMerge"]; present {
		b, ok := v.(bool)
		if !ok {
			return c, fmt.Errorf("review.autoMerge must be a boolean")
		}
		c.AutoMerge = &b
	}
	return c, nil
}
