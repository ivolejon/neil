package onboarding

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ivolejon/neil/internal/gitutil"
	"github.com/ivolejon/neil/internal/harness"
)

func statusLine(out io.Writer, level, name, detail string) {
	fmt.Fprintf(out, "[%-4s] %-26s %s\n", level, name, detail)
}

// Doctor reports the local prerequisites and useful project context.
func Doctor(args []string, getenv func(string) string, out io.Writer, cwd string) error {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(out, "Usage: neil doctor")
		return nil
	}
	if len(args) > 0 {
		return fmt.Errorf("doctor takes no arguments")
	}
	fmt.Fprintln(out, "Neil doctor")
	if path, err := exec.LookPath("neil"); err == nil {
		statusLine(out, "ok", "neil on PATH", path)
	} else {
		statusLine(out, "warn", "neil on PATH", "not found; current binary:")
		if exe, err := os.Executable(); err == nil {
			fmt.Fprintf(out, "       %s\n", exe)
		}
	}
	gitPath, gitErr := exec.LookPath("git")
	if gitErr == nil {
		statusLine(out, "ok", "git", gitPath)
	} else {
		statusLine(out, "fail", "git", "not found on PATH")
		return fmt.Errorf("git is required")
	}
	ctx := context.Background()
	repo := cwd
	root, err := gitutil.Run(ctx, cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		statusLine(out, "warn", "repository", "not a Git repository (run from a project checkout)")
	} else {
		root = strings.TrimSpace(root)
		repo = root
		statusLine(out, "ok", "repository", repo)
		if _, err := gitutil.Run(ctx, repo, "rev-parse", "--verify", "HEAD^{commit}"); err != nil {
			statusLine(out, "fail", "commit", "repository has no commits")
		} else {
			statusLine(out, "ok", "commit", "HEAD is available")
		}
		if dirty, err := gitutil.Run(ctx, repo, "status", "--porcelain"); err == nil {
			if strings.TrimSpace(dirty) != "" {
				statusLine(out, "warn", "working tree", "has uncommitted changes; Neil uses committed HEAD")
			} else {
				statusLine(out, "ok", "working tree", "clean")
			}
		}
	}
	if piPath, err := exec.LookPath("pi"); err == nil {
		model := ""
		if p, m := getenv("PI_PROVIDER"), getenv("PI_MODEL"); p != "" || m != "" {
			if p == "" {
				p = "default"
			}
			model = fmt.Sprintf(" (current Pi model: %s/%s)", p, m)
		}
		statusLine(out, "ok", "pi adapter", piPath+model)
	} else {
		statusLine(out, "warn", "pi adapter", "pi not found on PATH; configure another non-interactive agent in the Neil config")
	}
	if checks := DetectChecks(repo); checks != "" {
		statusLine(out, "ok", "detected checks", checks)
	} else {
		statusLine(out, "warn", "detected checks", "none detected; set checks in the Neil config")
	}
	if config := findConfig(repo, getenv, cwd); config != "" {
		if _, err := os.Stat(config); err == nil {
			statusLine(out, "ok", "config", config)
		} else {
			statusLine(out, "warn", "config", config+" (not found)")
		}
	} else {
		statusLine(out, "warn", "config", "none found; a temporary default config will be used")
	}
	statusLine(out, "info", "harnesses", "")
	for _, integration := range harness.Status(getenv) {
		detail := integration.Path
		if integration.Installed {
			statusLine(out, "ok", "  "+integration.Name, detail)
		} else {
			statusLine(out, "warn", "  "+integration.Name, detail+" (missing)")
		}
	}
	fmt.Fprintln(out, "Run 'neil install' to install harness integrations.")
	return nil
}

func absPath(cwd, value string) string {
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	return filepath.Join(cwd, value)
}
