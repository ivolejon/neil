package onboarding

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ivolejon/neil/internal/gitutil"
)

// Quickstart guides a user through choosing a repository, prompt, and checks command.
func Quickstart(ctx context.Context, args []string, in io.Reader, out io.Writer, executable, cwd, version string, getenv func(string) string) error {
	if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(out, "Usage: neil quickstart [repo]")
		return nil
	}
	if len(args) > 1 {
		return errors.New("usage: neil quickstart [repo]")
	}
	repo := cwd
	if len(args) == 1 {
		repo = absPath(cwd, args[0])
	}
	root, err := gitutil.Run(ctx, repo, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("not a Git repository: %w", err)
	}
	repo = strings.TrimSpace(root)
	if _, err := gitutil.Run(ctx, repo, "rev-parse", "--verify", "HEAD^{commit}"); err != nil {
		return errors.New("the repository needs at least one commit")
	}
	reader := bufio.NewReader(in)
	fmt.Fprintf(out, "Neil quickstart\nRepository: %s\n\nWhat should Neil do? (finish with an empty line)\n", repo)
	var lines []string
	for {
		line, readErr := reader.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if len(lines) > 0 {
				break
			}
			if readErr != nil {
				return errors.New("no prompt entered")
			}
			continue
		}
		lines = append(lines, line)
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return readErr
		}
	}
	prompt := strings.Join(lines, "\n")
	detected := DetectChecks(repo)
	label := detected
	if label == "" {
		label = "none"
	}
	fmt.Fprintf(out, "Checks command [%s] (empty keeps it, '-' disables): ", label)
	answer, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	answer = strings.TrimSpace(answer)
	checks := detected
	switch answer {
	case "":
	case "-":
		checks = ""
	default:
		checks = answer
	}
	if checks == "" {
		fmt.Fprintln(out, "\nStarting Neil with no automatic checks.")
	} else {
		fmt.Fprintf(out, "\nStarting Neil with checks: %s\n", checks)
	}
	return runPrepared(ctx, repo, prompt, "", "", &checks, out, executable, cwd, version, getenv)
}
