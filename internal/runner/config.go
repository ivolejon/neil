package runner

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
)

type config struct {
	Workers, MaxAgents, MaxTurns, ClaimTTL int
	Agent                                  []string
	Timeout, RunTimeout, WakeStagger       time.Duration
	Checks                                 string
	PeerReview                             bool
}

func parseConfig(data []byte) (config, error) {
	var c config
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return c, fmt.Errorf("invalid config JSON: %w", err)
	}
	fields, _ := value.(map[string]any)
	if _, present := fields["roles"]; present {
		return c, fmt.Errorf("roles is no longer supported; use workers and agent")
	}
	integer := func(name string, fallback, min, max int) (int, error) {
		v := fields[name]
		if v == nil {
			v = float64(fallback)
		}
		if n, ok := v.(float64); ok && n == math.Trunc(n) && n >= float64(min) && n <= float64(max) {
			return int(n), nil
		}
		if name == "maxAgents" {
			return 0, fmt.Errorf("maxAgents must be an integer from workers to 10000")
		}
		return 0, fmt.Errorf("%s must be an integer from %d to %d", name, min, max)
	}
	var err error
	if c.Workers, err = integer("workers", 0, 1, 256); err != nil {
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
	timeout, err := integer("timeoutSeconds", 300, 1, 86400)
	if err != nil {
		return c, err
	}
	c.Timeout = time.Duration(timeout) * time.Second
	if c.MaxTurns, err = integer("maxTurnsPerSlot", 4, 1, 1000); err != nil {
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
	if c.MaxAgents, err = integer("maxAgents", c.Workers*c.MaxTurns, c.Workers, 10000); err != nil {
		return c, err
	}
	if v := fields["checks"]; v != nil {
		var ok bool
		if c.Checks, ok = v.(string); !ok || strings.ContainsRune(c.Checks, '\x00') {
			return c, fmt.Errorf("checks must be a string")
		}
	}
	c.PeerReview = true
	if v := fields["peerReview"]; v != nil {
		var ok bool
		if c.PeerReview, ok = v.(bool); !ok {
			return c, fmt.Errorf("peerReview must be a boolean")
		}
	}
	return c, nil
}
