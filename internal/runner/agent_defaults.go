package runner

import (
	"path/filepath"
	"strings"
)

// inheritPiAgentDefaults makes Pi workers use the Pi session that launched
// Neil unless the configured agent command already chooses a model or thinking
// level explicitly. It also selects Pi's JSON output mode so the runner can
// read authoritative usage unless the config explicitly chooses another mode.
func inheritPiAgentDefaults(args []string, getenv func(string) string) []string {
	if len(args) == 0 || filepath.Base(args[0]) != "pi" {
		return args
	}
	modelSet, thinkingSet, modeSet := false, false, false
	for _, arg := range args[1:] {
		if arg == "--" {
			break
		}
		switch {
		case arg == "--model" || strings.HasPrefix(arg, "--model="):
			modelSet = true
		case arg == "--thinking" || strings.HasPrefix(arg, "--thinking="):
			thinkingSet = true
		case arg == "--mode" || strings.HasPrefix(arg, "--mode="):
			modeSet = true
		}
	}
	var defaults []string
	if model := strings.TrimSpace(getenv("PI_MODEL")); model != "" && !modelSet {
		if provider := strings.TrimSpace(getenv("PI_PROVIDER")); provider != "" && !strings.Contains(model, "/") {
			model = provider + "/" + model
		}
		defaults = append(defaults, "--model", model)
	}
	if level := strings.TrimSpace(getenv("PI_REASONING_LEVEL")); level != "" && !thinkingSet {
		defaults = append(defaults, "--thinking", level)
	}
	if !modeSet {
		defaults = append(defaults, "--mode", "json")
	}
	if len(defaults) == 0 {
		return args
	}
	insert := len(args)
	for i, arg := range args {
		if i > 0 && (arg == "--" || arg == "{prompt}") {
			insert = i
			break
		}
	}
	out := make([]string, 0, len(args)+len(defaults))
	out = append(out, args[:insert]...)
	out = append(out, defaults...)
	out = append(out, args[insert:]...)
	return out
}
