package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ivolejon/neil/internal/gitutil"
)

func adapterCommand(name, cwd, path string) (string, error) {
	if strings.ContainsRune(name, filepath.Separator) {
		return name, nil
	}
	for _, dir := range strings.Split(path, string(os.PathListSeparator)) {
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(cwd, dir)
		}
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("%s: %w", name, exec.ErrNotFound)
}

func runAdapter(ctx context.Context, args []string, timeout time.Duration, cwd, runDir, binDir, agent, prompt, logDir, buildCacheDir string) error {
	promptPath := filepath.Join(logDir, "prompt.md")
	if err := os.WriteFile(promptPath, []byte(prompt), 0600); err != nil {
		return err
	}
	stdout, err := os.OpenFile(filepath.Join(logDir, "stdout.txt"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer stdout.Close()
	stderrPath := filepath.Join(logDir, "stderr.txt")
	stderr, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer stderr.Close()
	failure := func(err error) error {
		return fmt.Errorf("%s: %w (see %s)", agent, err, stderrPath)
	}
	if ctx.Err() != nil {
		return failure(context.Cause(ctx))
	}
	path := binDir + string(os.PathListSeparator) + os.Getenv("PATH")
	name, err := adapterCommand(args[0], cwd, path)
	if err != nil {
		return failure(err)
	}
	args = append([]string(nil), args[1:]...)
	takesArg := false
	for i, arg := range args {
		if arg == "{prompt}" {
			takesArg = true
			args[i] = prompt
		}
	}
	cmd := exec.Command(name, args...)
	if !takesArg {
		stdin, err := os.Open(promptPath)
		if err != nil {
			return err
		}
		defer stdin.Close()
		cmd.Stdin = stdin
	}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.Dir = cwd
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Avoid carrying legacy identities (or the enclosing run's agent ID) into this run.
	for _, entry := range gitutil.Env() {
		name, _, _ := strings.Cut(entry, "=")
		switch name {
		case "NEIL_RUN", "NEIL_AGENT", "NEIL_SLOT", "NEIL_ACCOUNT", "NEIL_BUILD_CACHE_DIR", "PWD", "PATH":
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	usageFile := filepath.Join(logDir, "usage-report.json")
	cmd.Env = append(cmd.Env, "PWD="+cwd, "NEIL_RUN="+runDir, "NEIL_AGENT="+agent, "PATH="+path, "NEIL_USAGE_FILE="+usageFile)
	if buildCacheDir != "" {
		cmd.Env = append(cmd.Env, "NEIL_BUILD_CACHE_DIR="+buildCacheDir)
	}
	if err := cmd.Start(); err != nil {
		return failure(err)
	}
	killGroup := func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	defer killGroup() // A normally exiting adapter may still have left children behind.
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() >= 0 {
				return failure(fmt.Errorf("exited with %d", exit.ExitCode()))
			}
			return failure(err)
		}
		return nil
	case <-timer.C:
		killGroup()
		<-done
		return failure(errors.New("timed out"))
	case <-ctx.Done():
		killGroup()
		<-done
		return failure(context.Cause(ctx))
	}
}
