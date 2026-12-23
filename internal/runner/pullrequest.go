package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	"github.com/ivolejon/neil/internal/gitutil"
)

var pullRequestURLPattern = regexp.MustCompile(`https?://[^\s]+/pull/[0-9]+`)

func originRemote(ctx context.Context, repo string) (string, bool, error) {
	remotes, err := gitutil.Run(ctx, repo, "remote")
	if err != nil {
		return "", false, err
	}
	found := false
	for _, name := range strings.Fields(remotes) {
		if name == "origin" {
			found = true
			break
		}
	}
	if !found {
		return "", false, nil
	}
	url, err := gitutil.Run(ctx, repo, "remote", "get-url", "origin")
	if err != nil {
		return "", false, err
	}
	url = strings.TrimSpace(url)
	return url, url != "", nil
}

func targetBaseBranch(ctx context.Context, repo string) (string, error) {
	if out, err := gitutil.Run(ctx, repo, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		if branch := strings.TrimSpace(out); branch != "" {
			return branch, nil
		}
	}
	if out, err := gitutil.Run(ctx, repo, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		branch := strings.TrimSpace(out)
		branch = strings.TrimPrefix(branch, "origin/")
		if branch != "" {
			return branch, nil
		}
	}
	return "", errors.New("cannot determine the target base branch")
}

func pullRequestTitle(task, branch string) string {
	for _, line := range strings.Split(task, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "# "))
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > 72 {
			return string(runes[:71]) + "…"
		}
		return line
	}
	return branch
}

func pullRequestBody(dir, branch, base, checks string, agents, turns int, task string) string {
	var b strings.Builder
	b.WriteString("_Automated pull request created by Neil._\n\n")
	fmt.Fprintf(&b, "- Run: `%s`\n", dir)
	fmt.Fprintf(&b, "- Base commit: `%s`\n", base)
	fmt.Fprintf(&b, "- Branch: `%s`\n", branch)
	if checks == "" {
		b.WriteString("- Checks: none configured\n")
	} else {
		fmt.Fprintf(&b, "- Checks: `%s`\n", strings.ReplaceAll(checks, "`", "'"))
	}
	fmt.Fprintf(&b, "- Agents: %d\n", agents)
	fmt.Fprintf(&b, "- Turns: %d\n", turns)
	task = strings.TrimSpace(task)
	if task != "" {
		runes := []rune(task)
		if len(runes) > 6000 {
			task = string(runes[:5999]) + "…"
		}
		b.WriteString("\n## Task\n\n")
		b.WriteString(task)
		b.WriteByte('\n')
	}
	return b.String()
}

func runPullRequestCommand(ctx context.Context, repo string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = repo
	cmd.Env = append(gitutil.Env(), "GH_PROMPT_DISABLED=1", "NO_COLOR=1")
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(output.String())
		if message != "" {
			return "", fmt.Errorf("gh %s: %w: %s", strings.Join(args[:2], " "), err, message)
		}
		return "", fmt.Errorf("gh %s: %w", strings.Join(args[:2], " "), err)
	}
	return output.String(), nil
}

// createPullRequest pushes the result branch to origin and opens a GitHub pull
// request. On failure, any remote branch created here is removed best-effort.
func createPullRequest(ctx context.Context, repo, branch, base, title, body, mode string) (string, error) {
	remoteBranch, err := gitutil.Run(ctx, repo, "ls-remote", "--heads", "origin", "refs/heads/"+branch)
	if err != nil {
		return "", fmt.Errorf("check remote branch: %w", err)
	}
	if strings.TrimSpace(remoteBranch) != "" {
		return "", fmt.Errorf("remote branch %q already exists", branch)
	}
	if _, err := gitutil.Run(ctx, repo, "push", "--quiet", "--no-verify", "origin", "refs/heads/"+branch+":refs/heads/"+branch); err != nil {
		return "", fmt.Errorf("push result branch: %w", err)
	}
	args := []string{"pr", "create", "--base", base, "--head", branch, "--title", title, "--body", body}
	if mode == "draft" {
		args = append(args, "--draft")
	}
	output, err := runPullRequestCommand(ctx, repo, args...)
	if err != nil {
		_, _ = gitutil.Run(ctx, repo, "push", "--quiet", "--no-verify", "origin", ":refs/heads/"+branch)
		return "", err
	}
	match := pullRequestURLPattern.FindString(output)
	if match == "" {
		return "", fmt.Errorf("gh pr create did not return a pull request URL: %s", strings.TrimSpace(output))
	}
	return match, nil
}
