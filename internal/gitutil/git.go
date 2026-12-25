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

// RunLimited returns at most limit bytes of stdout and reports whether the
// output was truncated. It is used for bounded preloaded review context.
func RunLimited(ctx context.Context, dir string, limit int, args ...string) (string, bool, error) {
	if limit < 0 {
		limit = 0
	}
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = dir
	cmd.Env = Env()
	stdout := &limitBuffer{limit: limit}
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return stdout.buf.String(), stdout.truncated, context.Cause(ctx)
		}
		return stdout.buf.String(), stdout.truncated, fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, strings.TrimSpace(stdout.buf.String()+"\n"+stderr.String()))
	}
	return stdout.buf.String(), stdout.truncated, nil
}

type limitBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitBuffer) Write(p []byte) (int, error) {
	n := len(p)
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		if n > 0 {
			b.truncated = true
		}
		return n, nil
	}
	if len(p) > remaining {
		p = p[:remaining]
		b.truncated = true
	}
	_, _ = b.buf.Write(p)
	return n, nil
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
