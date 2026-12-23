// Package gitutil invokes Git without inherited repository overrides or hooks.
package gitutil

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Env returns the current environment without inherited Git settings.
func Env() []string {
	env := os.Environ()
	filtered := env[:0]
	for _, entry := range env {
		if !strings.HasPrefix(entry, "GIT_") {
			filtered = append(filtered, entry)
		}
	}
	return filtered
}

// Run returns Git's stdout, or an error including its diagnostics.
func Run(ctx context.Context, dir string, args ...string) (string, error) {
	return run(ctx, dir, Env(), args...)
}

// RunLocal permits only Git's local-file transport, even if Git config has
// remote URL rewrites or an inherited environment would allow more protocols.
func RunLocal(ctx context.Context, dir string, args ...string) (string, error) {
	env := append(Env(), "GIT_ALLOW_PROTOCOL=file", "GIT_NO_LAZY_FETCH=1")
	return run(ctx, dir, env, args...)
}

func run(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = dir
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return string(stdout), context.Cause(ctx)
		}
		return string(stdout), fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, strings.TrimSpace(string(stdout)+"\n"+stderr.String()))
	}
	return string(stdout), nil
}
