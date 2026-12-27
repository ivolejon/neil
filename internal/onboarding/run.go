// Package onboarding implements beginner-friendly top-level workflow commands.
package onboarding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ivolejon/neil/internal/runner"
)

const RunUsage = `Usage:
  neil [--repo <path>] [--config <file>] [--file <task.md>] [--check <command>] <prompt>
  neil run <repo> <task.md> <config.json>
  neil run <repo> <prompt>
  neil run <prompt>`

type promptOptions struct {
	repo          string
	config        string
	taskFile      string
	checkOverride *string
	prompt        string
}

func parsePromptArgs(args []string, cwd string) (promptOptions, error) {
	opts := promptOptions{repo: cwd}
	var positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--help", "-h":
			return opts, nil
		case "--repo", "--config", "--file", "--check":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("%s requires a value", arg)
			}
			i++
			value := args[i]
			switch arg {
			case "--repo":
				opts.repo = value
			case "--config":
				opts.config = value
			case "--file":
				opts.taskFile = value
			case "--check":
				v := value
				opts.checkOverride = &v
			}
		default:
			if strings.HasPrefix(arg, "-") && arg != "-" {
				return opts, fmt.Errorf("unknown option %s", arg)
			}
			positional = append(positional, arg)
		}
	}
	if opts.taskFile != "" && len(positional) > 0 {
		return opts, errors.New("use either a prompt or --file, not both")
	}
	if opts.taskFile == "" {
		opts.prompt = strings.TrimSpace(strings.Join(positional, " "))
		if opts.prompt == "" {
			return opts, errors.New("prompt is required; run 'neil --help' for usage")
		}
	}
	if !filepath.IsAbs(opts.repo) {
		opts.repo = filepath.Join(cwd, opts.repo)
	}
	opts.repo = filepath.Clean(opts.repo)
	return opts, nil
}

func writeGeneratedConfig(dir, checks string) (string, error) {
	agent := []string{"pi", "--print", "--no-session", "--no-approve", "--no-extensions", "--no-skills", "--", "{prompt}"}
	config := map[string]any{"agent": agent, "peerReview": true}
	if checks != "" {
		config["checks"] = checks
	}
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, append(data, '\n'), 0600); err != nil {
		return "", err
	}
	return path, nil
}

func runPrepared(ctx context.Context, repo, prompt, taskFile, configPath string, checkOverride *string, out io.Writer, executable, cwd, version string, getenv func(string) string) error {
	dir, err := os.MkdirTemp("", "neil-task-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if taskFile == "" {
		taskFile = filepath.Join(dir, "task.md")
		if err := os.WriteFile(taskFile, []byte(strings.TrimSpace(prompt)+"\n"), 0600); err != nil {
			return err
		}
	}
	if configPath == "" {
		if found := findConfig(repo, getenv, cwd); found != "" {
			configPath = found
		} else {
			checks := DetectChecks(repo)
			if checkOverride != nil {
				checks = *checkOverride
			}
			configPath, err = writeGeneratedConfig(dir, checks)
			if err != nil {
				return err
			}
			if checks != "" {
				fmt.Fprintf(out, "No Neil config found; using a temporary Pi config with checks %q.\n", checks)
			} else {
				fmt.Fprintln(out, "No Neil config found; using a temporary Pi config with no automatic checks.")
			}
		}
	} else if checkOverride != nil {
		return fmt.Errorf("--check cannot be combined with an existing config; edit %s instead", configPath)
	}
	if !filepath.IsAbs(configPath) {
		configPath = filepath.Join(cwd, configPath)
	}
	if !filepath.IsAbs(taskFile) {
		taskFile = filepath.Join(cwd, taskFile)
	}
	if _, err := os.Stat(taskFile); err != nil {
		return fmt.Errorf("read task file: %w", err)
	}
	if _, err := os.Stat(configPath); err != nil {
		return fmt.Errorf("read config file: %w", err)
	}
	output := &runOutput{out: out, executable: executable}
	return runner.Run(ctx, []string{repo, taskFile, configPath}, output, executable, version)
}

// RunPrompt implements the natural-language CLI entry point.
func RunPrompt(ctx context.Context, args []string, out io.Writer, executable, cwd, version string, getenv func(string) string) error {
	opts, err := parsePromptArgs(args, cwd)
	if err != nil {
		return err
	}
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(out, RunUsage)
		return nil
	}
	var taskFile string
	if opts.taskFile != "" {
		taskFile = opts.taskFile
		if !filepath.IsAbs(taskFile) {
			taskFile = filepath.Join(cwd, taskFile)
		}
	}
	configPath := opts.config
	if configPath != "" {
		if !filepath.IsAbs(configPath) {
			configPath = filepath.Join(cwd, configPath)
		}
		if opts.checkOverride != nil {
			return errors.New("--check cannot be combined with --config; edit the config file instead")
		}
	}
	return runPrepared(ctx, opts.repo, opts.prompt, taskFile, configPath, opts.checkOverride, out, executable, cwd, version, getenv)
}
