package runner

import (
	"path/filepath"
	"strings"
)

// inheritPiAgentDefaults makes Pi workers use the Pi session that launched
// Neil unless the configured agent command already chooses a model or thinking
// level explicitly.
func inheritPiAgentDefaults(args []string, getenv func(string) string) []string {
	if len(args) == 0 || filepath.Base(args[0]) != "pi" {
		return args
	}
	modelSet, thinkingSet := false, false
	for _, arg := range args[1:] {
		if arg == "--" {
			break
		}
		switch {
		case arg == "--model" || strings.HasPrefix(arg, "--model="):
			modelSet = true
		case arg == "--thinking" || strings.HasPrefix(arg, "--thinking="):
			thinkingSet = true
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
