package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/ivolejon/neil/internal/cli"
	"github.com/ivolejon/neil/internal/dashboard"
	"github.com/ivolejon/neil/internal/dashboard/webassets"
	"github.com/ivolejon/neil/internal/harness"
	"github.com/ivolejon/neil/internal/runner"
)

func main() {
	os.Exit(execute(os.Args[1:]))
}

func execute(args []string) int {
	var err error
	switch {
	case len(args) > 0 && args[0] == "run":
		switch {
		case len(args) == 2 && (args[1] == "--help" || args[1] == "-h"):
			fmt.Println("Usage: neil run <repo> <task.md> <config.json>")
			return 0
		case len(args) != 4:
			fmt.Fprintln(os.Stderr, "Usage: neil run <repo> <task.md> <config.json>")
			return 2
		}
		var executable string
		executable, err = os.Executable()
		if err == nil {
			ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			err = runner.Run(ctx, args[1:], os.Stdout, executable)
		}
	case len(args) > 0 && args[0] == "install":
		var result string
		result, err = harness.Install(args[1:], os.Getenv, os.Stdin, os.Stdout, harness.IsTerminal(os.Stdin))
		if err == nil && result != "" {
			fmt.Println(result)
		}
	case len(args) > 0 && args[0] == "dashboard":
		const usage = "Usage: neil dashboard <run-directory>"
		switch {
		case len(args) == 2 && (args[1] == "--help" || args[1] == "-h"):
			fmt.Println(usage)
			return 0
		case len(args) != 2:
			fmt.Fprintln(os.Stderr, usage)
			return 2
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		err = dashboard.Serve(ctx, args[1], os.Stdout, webassets.FS)
	default:
		var cwd string
		cwd, err = os.Getwd()
		if err == nil {
			var result string
			result, err = cli.Main(args, os.Getenv, cwd)
			if err == nil && result != "" {
				fmt.Println(result)
			}
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "neil: %v\n", err)
		return 1
	}
	return 0
}
