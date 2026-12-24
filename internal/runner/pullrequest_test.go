package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/gitutil"
)

func fakeGH(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "gh")
	script := `#!/bin/sh
printf '%s\n' "$@" >> "$GH_CALLS"
echo "https://github.com/example/project/pull/42"
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDefaultDraftPullRequest(t *testing.T) {
	f := setup(t)
	bare := filepath.Join(t.TempDir(), "origin.git")
	if out, err := gitutil.Run(context.Background(), filepath.Dir(f.repo), "init", "--bare", "--quiet", bare); err != nil {
		t.Fatal(err, out)
	}
	f.git("remote", "add", "origin", bare)
	calls := filepath.Join(t.TempDir(), "gh-calls")
	t.Setenv("GH_CALLS", calls)
	ghDir := fakeGH(t)
	t.Setenv("PATH", ghDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, output, err := f.run(`neil retire --reason "done"`, map[string]any{"peerReview": false})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	m := readMetrics(t, dir)
	if m.Status != "completed" || m.PullRequestURL != "https://github.com/example/project/pull/42" || m.ResultBranch != "chore/"+filepath.Base(dir) {
		t.Fatalf("unexpected metrics: %+v", m)
	}
	contains(t, output, "Branch: "+m.ResultBranch, "Pull request: "+m.PullRequestURL)
	if _, err := gitutil.Run(context.Background(), bare, "rev-parse", "--verify", "refs/heads/"+m.ResultBranch); err != nil {
		t.Fatalf("result branch was not pushed: %v", err)
	}
	recorded := read(t, filepath.Dir(calls), filepath.Base(calls))
	contains(t, recorded, "pr\ncreate\n", "--draft", "--head\n"+m.ResultBranch, "--base\n"+f.git("symbolic-ref", "--short", "HEAD"), "--title\nAdd a small file")
	if f.git("rev-parse", "HEAD") != f.base || read(t, f.repo, "greeting.txt") != "uncommitted source edit\n" {
		t.Fatal("target working tree or HEAD changed")
	}
}

func TestPullRequestUsesBaseBranchCapturedAtRunStart(t *testing.T) {
	f := setup(t)
	bare := filepath.Join(t.TempDir(), "origin.git")
	if out, err := gitutil.Run(context.Background(), filepath.Dir(f.repo), "init", "--bare", "--quiet", bare); err != nil {
		t.Fatal(err, out)
	}
	f.git("remote", "add", "origin", bare)
	calls := filepath.Join(t.TempDir(), "gh-calls")
	t.Setenv("GH_CALLS", calls)
	ghDir := fakeGH(t)
	t.Setenv("PATH", ghDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("NEIL_TEST_TARGET_REPO", f.repo)
	baseBranch := f.git("symbolic-ref", "--short", "HEAD")
	dir, output, err := f.run(`
repo="$NEIL_TEST_TARGET_REPO"
git -C "$repo" checkout -q -b switched-during-run
neil retire --reason "done"`, map[string]any{"peerReview": false})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	recorded := read(t, filepath.Dir(calls), filepath.Base(calls))
	contains(t, recorded, "--base\n"+baseBranch)
	if strings.Contains(recorded, "switched-during-run") {
		t.Fatalf("pull request used branch checked out at finish time:\n%s", recorded)
	}
}

func TestReadyPullRequestOmitsDraftFlag(t *testing.T) {
	f := setup(t)
	bare := filepath.Join(t.TempDir(), "origin.git")
	if out, err := gitutil.Run(context.Background(), filepath.Dir(f.repo), "init", "--bare", "--quiet", bare); err != nil {
		t.Fatal(err, out)
	}
	f.git("remote", "add", "origin", bare)
	calls := filepath.Join(t.TempDir(), "gh-calls")
	t.Setenv("GH_CALLS", calls)
	ghDir := fakeGH(t)
	t.Setenv("PATH", ghDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, output, err := f.run(`neil retire --reason "done"`, map[string]any{"peerReview": false, "output": map[string]any{"pullRequest": "ready"}})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	if m := readMetrics(t, dir); m.PullRequestURL == "" {
		t.Fatalf("missing PR URL: %+v", m)
	}
	recorded := read(t, filepath.Dir(calls), filepath.Base(calls))
	if strings.Contains(recorded, "--draft") {
		t.Fatalf("ready PR passed --draft:\n%s", recorded)
	}
}

func TestPullRequestCanBeDisabled(t *testing.T) {
	f := setup(t)
	bare := filepath.Join(t.TempDir(), "origin.git")
	if out, err := gitutil.Run(context.Background(), filepath.Dir(f.repo), "init", "--bare", "--quiet", bare); err != nil {
		t.Fatal(err, out)
	}
	f.git("remote", "add", "origin", bare)
	calls := filepath.Join(t.TempDir(), "gh-calls")
	t.Setenv("GH_CALLS", calls)
	ghDir := fakeGH(t)
	t.Setenv("PATH", ghDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, output, err := f.run(`neil retire --reason "done"`, map[string]any{"peerReview": false, "output": map[string]any{"pullRequest": false}})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	m := readMetrics(t, dir)
	if m.PullRequestURL != "" || strings.Contains(output, "Pull request:") {
		t.Fatalf("pull request was created despite false: %+v\n%s", m, output)
	}
	if _, err := os.Stat(calls); !os.IsNotExist(err) {
		t.Fatalf("gh was called despite pullRequest=false: %v", err)
	}
	if m.ResultBranch == "" {
		t.Fatal("local result branch missing")
	}
}

func TestPullRequestFailureRollsBackResultBranch(t *testing.T) {
	f := setup(t)
	bare := filepath.Join(t.TempDir(), "origin.git")
	if out, err := gitutil.Run(context.Background(), filepath.Dir(f.repo), "init", "--bare", "--quiet", bare); err != nil {
		t.Fatal(err, out)
	}
	f.git("remote", "add", "origin", bare)
	ghDir := t.TempDir()
	script := "#!/bin/sh\necho rejected >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(ghDir, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", ghDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, output, err := f.run(`neil retire --reason "done"`, map[string]any{"peerReview": false})
	if err == nil || !strings.Contains(err.Error(), "create pull request") {
		t.Fatalf("expected pull request failure, got %v\n%s", err, output)
	}
	branch := "chore/" + filepath.Base(dir)
	if _, statErr := gitutil.Run(context.Background(), f.repo, "rev-parse", "--verify", "refs/heads/"+branch); statErr == nil {
		t.Fatal("local result branch remained after failed pull request")
	}
	if remote, _ := gitutil.Run(context.Background(), bare, "rev-parse", "--verify", "refs/heads/"+branch); strings.TrimSpace(remote) != "" {
		t.Fatal("remote branch remained after failed pull request")
	}
	if strings.Contains(output, "Branch:") || strings.Contains(output, "Pull request:") {
		t.Fatalf("reported an artifact after failure: %s", output)
	}
}
