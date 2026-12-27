package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/ivolejon/neil/internal/cli"
	"github.com/ivolejon/neil/internal/dashboard"
	"github.com/ivolejon/neil/internal/dashboard/webassets"
	"github.com/ivolejon/neil/internal/harness"
	"github.com/ivolejon/neil/internal/mcp"
	"github.com/ivolejon/neil/internal/onboarding"
	"github.com/ivolejon/neil/internal/runner"
	"github.com/ivolejon/neil/internal/sandbox"
	"github.com/ivolejon/neil/internal/updater"
)

func isAgentCommand(name string) bool {
	switch name {
	case "board", "msg", "claim", "recruit", "retire", "review", "merge", "finish", "check":
		return true
	}
	return false
}

var version = "dev"

func main() {
	os.Exit(execute(os.Args[1:]))
}

// parseDashboardArgs parses "neil dashboard [--show-code|--no-show-code] <run-directory>".
// Code and Git detail is on by default; either flag may appear before or after
// the run directory, at most once.
func parseDashboardArgs(args []string) (dir string, showCode, help, ok bool) {
	showCode = true
	flagSet := false
	for _, arg := range args {
		switch arg {
		case "--help", "-h":
			if len(args) != 1 {
				return "", false, false, false
			}
			return "", false, true, true
		case "--show-code":
			if flagSet {
				return "", false, false, false
			}
			flagSet = true
			showCode = true
		case "--no-show-code":
			if flagSet {
				return "", false, false, false
			}
			flagSet = true
			showCode = false
		default:
			if strings.HasPrefix(arg, "-") || dir != "" {
				return "", false, false, false
			}
			dir = arg
		}
	}
	if dir == "" {
		return "", false, false, false
	}
	return dir, showCode, false, true
}

func execute(args []string) int {
	var err error
	switch {
	case len(args) == 1 && (args[0] == "--version" || args[0] == "-v" || args[0] == "version"):
		fmt.Println("neil " + version)
		return 0
	case len(args) > 0 && args[0] == "run":
		switch {
		case len(args) == 2 && (args[1] == "--help" || args[1] == "-h"):
			fmt.Println(onboarding.RunUsage)
			return 0
		case len(args) != 2 && len(args) != 3 && len(args) != 4:
			fmt.Fprintln(os.Stderr, onboarding.RunUsage)
			return 2
		}
		var executable string
		executable, err = os.Executable()
		if err == nil {
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			if len(args) == 4 {
				err = runner.Run(ctx, args[1:], os.Stdout, executable, version)
			} else {
				var cwd string
				cwd, err = os.Getwd()
				if err == nil {
					promptArgs := args[1:]
					if len(args) == 3 {
						promptArgs = []string{"--repo", args[1], args[2]}
					}
					err = onboarding.RunPrompt(ctx, promptArgs, os.Stdout, executable, cwd, version, os.Getenv)
				}
			}
		}
	case len(args) > 0 && args[0] == "install":
		var result string
		result, err = harness.Install(args[1:], os.Getenv, os.Stdin, os.Stdout, harness.IsTerminal(os.Stdin))
		if err == nil && result != "" {
			fmt.Println(result)
		}
	case len(args) > 0 && args[0] == "update":
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		err = updater.Run(ctx, args[1:], version, os.Stdout)
	case len(args) > 0 && args[0] == "doctor":
		var cwd string
		cwd, err = os.Getwd()
		if err == nil {
			err = onboarding.Doctor(args[1:], os.Getenv, os.Stdout, cwd, version)
		}
	case len(args) > 0 && args[0] == "quickstart":
		var executable, cwd string
		executable, err = os.Executable()
		if err == nil {
			cwd, err = os.Getwd()
		}
		if err == nil {
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			err = onboarding.Quickstart(ctx, args[1:], os.Stdin, os.Stdout, executable, cwd, version, os.Getenv)
		}
	case len(args) > 0 && args[0] == "mcp":
		const usage = "Usage: neil mcp"
		if len(args) > 1 {
			if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
				fmt.Println(usage)
				return 0
			}
			fmt.Fprintln(os.Stderr, usage)
			return 2
		}
		var cwd string
		cwd, err = os.Getwd()
		if err == nil {
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			err = mcp.Serve(ctx, os.Stdin, os.Stdout, version, os.Getenv, cwd)
		}
	case len(args) > 0 && args[0] == "sandbox-proxy":
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		err = sandbox.RunProxy(ctx, args[1:], os.Stdout)
	case len(args) > 0 && args[0] == "dashboard":
		const usage = "Usage: neil dashboard [--show-code|--no-show-code] <run-directory>"
		dir, showCode, help, ok := parseDashboardArgs(args[1:])
		if help {
			fmt.Println(usage)
			return 0
		}
		if !ok {
			fmt.Fprintln(os.Stderr, usage)
			return 2
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		err = dashboard.ServeWithOptions(ctx, dir, os.Stdout, webassets.FS, dashboard.Options{ShowCode: showCode})
	default:
		var cwd string
		cwd, err = os.Getwd()
		if err == nil {
			if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || os.Getenv("NEIL_RUN") != "" || isAgentCommand(args[0]) {
				var result string
				result, err = cli.Main(args, os.Getenv, cwd)
				if err == nil && result != "" {
					fmt.Println(result)
				}
			} else {
				var executable string
				executable, err = os.Executable()
				if err == nil {
					ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
					defer cancel()
					err = onboarding.RunPrompt(ctx, args, os.Stdout, executable, cwd, version, os.Getenv)
				}
			}
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "neil: %v\n", err)
		return 1
	}
	return 0
}
