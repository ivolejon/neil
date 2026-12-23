package runner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ivolejon/neil/internal/gitutil"
)

func testGitRepo(t *testing.T) (repo, base string) {
	t.Helper()
	ctx := context.Background()
	repo = t.TempDir()
	if _, err := gitutil.Run(ctx, repo, "init", "--quiet"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "base.txt"), []byte("base\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"add", "base.txt"},
		{"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "base"},
	} {
		if _, err := gitutil.Run(ctx, repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	out, err := gitutil.Run(ctx, repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return repo, strings.TrimSpace(out)
}

func TestFinalizeRollsBackBranchWhenFinalMetadataWriteFails(t *testing.T) {
	ctx := context.Background()
	repo, base := testGitRepo(t)
	team := filepath.Join(t.TempDir(), "team.git")
	if _, err := gitutil.Run(ctx, repo, "init", "--bare", "--quiet", team); err != nil {
		t.Fatal(err)
	}
	if _, err := gitutil.Run(ctx, team, "fetch", "--quiet", repo, base+":refs/heads/main"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	record := &runRecord{
		Repo: repo, Base: base, InitialAgents: 1, MaxAgents: 2, Status: "running",
		StartedAt: time.Now().UTC().Format(dateFormat), TurnsByAgent: map[string]int{},
	}
	var output bytes.Buffer
	writes := 0
	writeMetadata := func(path string, value any) error {
		writes++
		if writes == 2 {
			return errors.New("simulated disk full")
		}
		return writeJSON(path, value)
	}
	branch := "feat/rolled-back"
	err := finalizeRunWith(ctx, ctx, &progress{out: &output}, dir, team, runOutput{branch: branch}, record, nil, "", nil, writeMetadata, publishBranch, rollbackBranch)
	if err == nil || !strings.Contains(err.Error(), "finalize run.json") || !strings.Contains(err.Error(), "simulated disk full") {
		t.Fatalf("expected final metadata error, got %v\n%s", err, output.String())
	}
	if writes != 2 || record.ResultBranch != "" || strings.Contains(output.String(), "Branch:") {
		t.Fatalf("branch was reported without final metadata: writes=%d record=%+v output=%s", writes, record, output.String())
	}
	if _, err := gitutil.Run(ctx, repo, "rev-parse", "--verify", "refs/heads/"+branch); err == nil {
		t.Fatal("failed metadata publication left the result branch behind")
	}
}

func TestFinalizeDoesNotPublishBranchWhenMetadataDestinationIsBlocked(t *testing.T) {
	ctx := context.Background()
	repo, base := testGitRepo(t)
	team := filepath.Join(t.TempDir(), "team.git")
	if _, err := gitutil.Run(ctx, repo, "init", "--bare", "--quiet", team); err != nil {
		t.Fatal(err)
	}
	if _, err := gitutil.Run(ctx, team, "fetch", "--quiet", repo, base+":refs/heads/main"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "run.json"), 0700); err != nil {
		t.Fatal(err)
	}
	record := &runRecord{
		Repo: repo, Base: base, InitialAgents: 1, MaxAgents: 2, Status: "running",
		StartedAt: time.Now().UTC().Format(dateFormat), TurnsByAgent: map[string]int{},
	}
	var output bytes.Buffer
	branch := "feat/blocked-metadata"
	err := finalizeRunWith(ctx, ctx, &progress{out: &output}, dir, team, runOutput{branch: branch}, record, nil, "", nil, writeJSON, publishBranch, rollbackBranch)
	if err == nil || !strings.Contains(err.Error(), "prepare run metadata") {
		t.Fatalf("expected preparation error, got %v\n%s", err, output.String())
	}
	if record.ResultBranch != "" || strings.Contains(output.String(), "Branch:") {
		t.Fatalf("reported branch despite blocked metadata: %+v\n%s", record, output.String())
	}
	if _, err := gitutil.Run(ctx, repo, "rev-parse", "--verify", "refs/heads/"+branch); err == nil {
		t.Fatal("blocked metadata still published the result branch")
	}
}

func TestRollbackBranchLeavesMovedOrCheckedOutRefsAlone(t *testing.T) {
	ctx := context.Background()
	repo, base := testGitRepo(t)
	if _, err := gitutil.Run(ctx, repo, "branch", "feat/moved", base); err != nil {
		t.Fatal(err)
	}
	if err := rollbackBranch(ctx, repo, "feat/moved", strings.Repeat("1", 40)); err == nil {
		t.Fatal("rollback removed a ref whose value did not match")
	}
	if out, err := gitutil.Run(ctx, repo, "rev-parse", "--verify", "refs/heads/feat/moved"); err != nil || strings.TrimSpace(out) != base {
		t.Fatalf("moved ref was changed: %q %v", out, err)
	}
	if _, err := gitutil.Run(ctx, repo, "switch", "-q", "-c", "feat/checked-out"); err != nil {
		t.Fatal(err)
	}
	if err := rollbackBranch(ctx, repo, "feat/checked-out", base); err == nil || !strings.Contains(err.Error(), "checked out") {
		t.Fatalf("rollback removed a checked-out branch: %v", err)
	}
	if out, err := gitutil.Run(ctx, repo, "rev-parse", "--verify", "refs/heads/feat/checked-out"); err != nil || strings.TrimSpace(out) != base {
		t.Fatalf("checked-out ref was changed: %q %v", out, err)
	}
}

func TestFinalizeOutputHasNoBranchWhenRollbackIsRefused(t *testing.T) {
	ctx := context.Background()
	repo, base := testGitRepo(t)
	team := filepath.Join(t.TempDir(), "team.git")
	if _, err := gitutil.Run(ctx, repo, "init", "--bare", "--quiet", team); err != nil {
		t.Fatal(err)
	}
	if _, err := gitutil.Run(ctx, team, "fetch", "--quiet", repo, base+":refs/heads/main"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	record := &runRecord{
		Repo: repo, Base: base, InitialAgents: 1, MaxAgents: 2, Status: "running",
		StartedAt: time.Now().UTC().Format(dateFormat), TurnsByAgent: map[string]int{},
	}
	var output bytes.Buffer
	writes := 0
	writeMetadata := func(path string, value any) error {
		writes++
		if writes == 2 {
			return errors.New("simulated write failure")
		}
		return writeJSON(path, value)
	}
	rollback := func(context.Context, string, string, string) error { return errors.New("ref was checked out") }
	err := finalizeRunWith(ctx, ctx, &progress{out: &output}, dir, team, runOutput{branch: "feat/still-present"}, record, nil, "", nil, writeMetadata, publishBranch, rollback)
	if err == nil || !strings.Contains(err.Error(), "roll back result branch") {
		t.Fatalf("expected rollback failure, got %v\n%s", err, output.String())
	}
	if strings.Contains(output.String(), "Branch:") {
		t.Fatalf("reported branch on failed metadata: %s", output.String())
	}
	if _, statErr := os.Stat(filepath.Join(dir, "run.json")); statErr != nil {
		t.Fatal(statErr)
	}
}
