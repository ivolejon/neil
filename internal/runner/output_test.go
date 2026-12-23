package runner_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/gitutil"
)

var legacyPatchOnly = map[string]any{"branch": false, "patch": true}

const landChanges = adapterFunctions + `
make_branch team-work landed.txt
printf 'follow-up\n' >> landed.txt
git add landed.txt
git commit -qm 'follow-up'
git push -q origin team-work
neil merge team-work
neil retire --reason 'done'
`

func assertAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("expected %s to be absent, got %v", path, err)
	}
}

func assertNoArtifacts(t *testing.T, dir, output string, m metrics) {
	t.Helper()
	assertAbsent(t, filepath.Join(dir, "implementation.patch"))
	if m.ResultBranch != "" || m.PatchPath != "" || strings.Contains(output, "\nBranch: ") || strings.Contains(output, "\nPatch: ") {
		t.Errorf("reported an unexpected artifact: %+v\n%s", m, output)
	}
}

func TestDefaultResultBranchPreservesDirtyTarget(t *testing.T) {
	f := setup(t)
	f.git("add", "greeting.txt")
	f.write(filepath.Join(f.repo, "greeting.txt"), "another unstaged edit\n", 0600)
	f.write(filepath.Join(f.repo, "untracked.txt"), "untouched untracked file\n", 0600)
	f.write(filepath.Join(f.repo, ".git", "FETCH_HEAD"), "existing FETCH_HEAD\n", 0600)
	f.git("update-ref", "refs/remotes/origin/kept", f.base)
	f.git("update-ref", "refs/tags/kept", f.base)
	f.git("config", "fetch.prune", "true")
	f.git("config", "fetch.pruneTags", "true")
	f.git("config", "fetch.writeCommitGraph", "true")
	protected := []string{".git/HEAD", ".git/index", ".git/FETCH_HEAD", "greeting.txt", "untracked.txt"}
	contents := make(map[string]string)
	for _, name := range protected {
		contents[name] = read(t, f.repo, name)
	}
	otherRefs := f.git("for-each-ref", "--format=%(refname) %(objectname)")

	dir, output, err := f.run(landChanges+`
make_branch team-only team-only.txt
`, map[string]any{"peerReview": false})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	m := readMetrics(t, dir)
	branch := "chore/" + filepath.Base(dir)
	ref := "refs/heads/" + branch
	team := filepath.Join(dir, "shared", "team.git")
	head, err := gitutil.Run(context.Background(), team, "rev-parse", "refs/heads/main")
	if err != nil || m.Main != strings.TrimSpace(head) || m.Main == f.base || f.git("rev-parse", ref) != m.Main {
		t.Fatalf("wrong local result: %+v, team head %q (%v)", m, head, err)
	}
	if m.OutputVersion != 1 || m.ResultBranch != branch || m.PatchPath != "" || m.Status != "completed" || m.Error != "" || m.FinishedAt.IsZero() || m.AgentsUsed != 1 || m.Turns != 1 {
		t.Errorf("unexpected result metadata: %+v", m)
	}
	contains(t, output, "Branch: "+branch+"\n", "Main: "+m.Main, "Review:", "git -C ", "Dashboard:", "neil dashboard ")
	if strings.Contains(output, "\nPatch: ") {
		t.Errorf("unexpected patch report: %s", output)
	}
	contains(t, f.git("show", ref+":landed.txt"), "agent-1", "follow-up")
	contains(t, f.git("log", "--format=%s", f.base+".."+ref), "follow-up")
	onlyInTeam, err := gitutil.Run(context.Background(), team, "rev-parse", "refs/heads/team-only")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gitutil.Run(context.Background(), f.repo, "cat-file", "-e", strings.TrimSpace(onlyInTeam)); err == nil {
		t.Error("an unmerged team commit was imported")
	}
	assertAbsent(t, filepath.Join(dir, "implementation.patch"))
	assertAbsent(t, filepath.Join(f.repo, "landed.txt"))
	assertAbsent(t, filepath.Join(f.repo, ".git", "objects", "info", "commit-graph"))
	for _, name := range protected {
		if read(t, f.repo, name) != contents[name] {
			t.Errorf("target %s changed", name)
		}
	}
	if f.git("rev-parse", "HEAD") != f.base {
		t.Fatal("original HEAD changed")
	}
	refs := "\n" + f.git("for-each-ref", "--format=%(refname) %(objectname)") + "\n"
	if got := strings.TrimSpace(strings.Replace(refs, "\n"+ref+" "+m.Main+"\n", "\n", 1)); got != otherRefs {
		t.Errorf("other refs changed: before %q, after %q", otherRefs, got)
	}
}

func TestResultBranchTemplateAndNoChange(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(":", map[string]any{"peerReview": false, "output": map[string]any{"branch": "build/agent-dashboard-{runId}", "patch": false}})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, output)
	}
	branch := "build/agent-dashboard-" + filepath.Base(dir)
	m := readMetrics(t, dir)
	if m.Status != "completed" || m.Main != f.base || m.ResultBranch != branch || m.PatchPath != "" || f.git("rev-parse", "refs/heads/"+branch) != f.base {
		t.Fatalf("unexpected result: %+v", m)
	}
	assertAbsent(t, filepath.Join(dir, "implementation.patch"))
	contains(t, output, "Branch: "+branch+"\n")
}

func TestExplicitPatchOnly(t *testing.T) {
	for _, absolute := range []bool{false, true} {
		name := "relative"
		if absolute {
			name = "absolute"
		}
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			destination := filepath.Join(f.dir, "absolute.patch")
			configured := destination
			if !absolute {
				configured = "./artifacts/neil.patch"
				destination = filepath.Join(f.git("rev-parse", "--show-toplevel"), configured)
				if err := os.Mkdir(filepath.Dir(destination), 0700); err != nil {
					t.Fatal(err)
				}
			}
			dir, output, err := f.run(landChanges, map[string]any{"peerReview": false, "output": map[string]any{"branch": false, "patch": configured}})
			if err != nil {
				t.Fatalf("run: %v\n%s", err, output)
			}
			m := readMetrics(t, dir)
			if m.Status != "completed" || m.Main == f.base || m.PatchPath != destination || m.ResultBranch != "" || strings.Contains(output, "\nBranch: ") {
				t.Fatalf("unexpected result: %+v\n%s", m, output)
			}
			contains(t, output, "Patch: "+destination+"\n")
			contains(t, read(t, filepath.Dir(destination), filepath.Base(destination)), "+++ b/landed.txt", "+follow-up")
			assertAbsent(t, filepath.Join(dir, "implementation.patch"))
			if strings.Contains(f.git("for-each-ref", "--format=%(refname)", "refs/heads"), "\n") {
				t.Fatal("unexpected result branch")
			}
		})
	}
}

func TestDisableAllOutput(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(":", map[string]any{"peerReview": false, "output": map[string]any{"branch": false, "patch": false}})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, output)
	}
	assertNoArtifacts(t, dir, output, readMetrics(t, dir))
	f.sourceUntouched()
}

func TestInterruptedRunKeepsExplicitPatchButNoBranch(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	progress := progressFunc(func(line string) {
		if strings.Contains(line, "Finished agent-1 turn 1") {
			cancel()
		}
	})
	dir, output, err := f.runContext(ctx, landChanges, map[string]any{"peerReview": false, "output": map[string]any{"patch": true}}, progress)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected interruption, got %v\n%s", err, output)
	}
	m := readMetrics(t, dir)
	patch := filepath.Join(dir, "implementation.patch")
	if m.Status != "failed" || m.Main == f.base || m.ResultBranch != "" || m.PatchPath != patch || strings.Contains(output, "\nBranch: ") {
		t.Fatalf("unexpected result: %+v\n%s", m, output)
	}
	contains(t, output, "Patch: "+patch+"\n")
	contains(t, read(t, dir, "implementation.patch"), "+++ b/landed.txt", "+follow-up")
	f.sourceUntouched()
}

func TestBothOutputsSucceed(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(landChanges, map[string]any{"peerReview": false, "output": map[string]any{"patch": true}})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, output)
	}
	m := readMetrics(t, dir)
	branch := "chore/" + filepath.Base(dir)
	patch := filepath.Join(dir, "implementation.patch")
	if m.Status != "completed" || m.ResultBranch != branch || m.PatchPath != patch || m.Main != f.git("rev-parse", "refs/heads/"+branch) {
		t.Errorf("unexpected result: %+v", m)
	}
	contains(t, output, "Branch: "+branch+"\n", "Patch: "+patch+"\n")
	contains(t, read(t, dir, "implementation.patch"), "+++ b/landed.txt", "+follow-up")
}

func TestPatchCollisionPreventsResultBranch(t *testing.T) {
	f := setup(t)
	patch := filepath.Join(f.repo, "kept.patch")
	f.write(patch, "keep this existing content\n", 0600)
	dir, output, err := f.run(landChanges, map[string]any{"peerReview": false, "output": map[string]any{"patch": "kept.patch"}})
	if err == nil {
		t.Fatalf("expected export failure\n%s", output)
	}
	contains(t, err.Error(), "export kept.patch", "file exists")
	m := readMetrics(t, dir)
	if m.Status != "failed" || m.Main == f.base || m.Turns != 1 {
		t.Errorf("unexpected result: %+v", m)
	}
	assertNoArtifacts(t, dir, output, m)
	if read(t, f.repo, "kept.patch") != "keep this existing content\n" {
		t.Error("existing patch was modified")
	}
	if paths, err := filepath.Glob(filepath.Join(f.repo, ".implementation-*.patch")); err != nil || len(paths) != 0 {
		t.Errorf("left partial patch files: %v (%v)", paths, err)
	}
	if strings.Contains(f.git("for-each-ref", "--format=%(refname)", "refs/heads"), "\n") {
		t.Fatal("unexpected result branch")
	}
}

func TestBranchCollisionPreservesExistingRefAndKeepsPatch(t *testing.T) {
	f := setup(t)
	f.git("branch", "feat/keep", f.base)
	dir, output, err := f.run(landChanges, map[string]any{"peerReview": false, "output": map[string]any{"branch": "feat/keep", "patch": true}})
	if err == nil {
		t.Fatalf("expected branch collision\n%s", output)
	}
	team := filepath.Join(dir, "shared", "team.git")
	contains(t, err.Error(), `publish branch "feat/keep"`, "must not already exist", team)
	m := readMetrics(t, dir)
	patch := filepath.Join(dir, "implementation.patch")
	if m.Status != "failed" || m.Error == "" || m.ResultBranch != "" || m.PatchPath != patch || m.Main == f.base || f.git("rev-parse", "refs/heads/feat/keep") != f.base {
		t.Fatalf("unexpected result: %+v", m)
	}
	contains(t, read(t, dir, "implementation.patch"), "+++ b/landed.txt")
	contains(t, output, "Patch: "+patch+"\n")
	if strings.Contains(output, "\nBranch: ") {
		t.Errorf("reported a branch after collision: %s", output)
	}
}

func TestResultRefCannotMatchUnbornLinkedWorktree(t *testing.T) {
	for _, unborn := range []bool{false, true} {
		name := "checked-out"
		if unborn {
			name = "unborn"
		}
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			other := filepath.Join(f.dir, "other worktree")
			branch := "feat/checked-out"
			ref := "refs/heads/" + branch
			if unborn {
				f.git("worktree", "add", "--detach", other, f.base)
				f.git("-C", other, "symbolic-ref", "HEAD", ref)
			} else {
				f.git("worktree", "add", "-b", branch, other, f.base)
			}
			dir, output, err := f.run(landChanges, map[string]any{"peerReview": false, "output": map[string]any{"branch": branch}})
			if err == nil {
				t.Fatalf("expected branch rejection\n%s", output)
			}
			contains(t, err.Error(), "branch is checked out (or unborn)")
			m := readMetrics(t, dir)
			assertNoArtifacts(t, dir, output, m)
			if m.Status != "failed" || m.Main == f.base || f.git("-C", other, "symbolic-ref", "HEAD") != ref {
				t.Fatalf("unexpected result: %+v", m)
			}
			found := f.git("for-each-ref", "--format=%(objectname)", ref)
			if (unborn && found != "") || (!unborn && found != f.base) {
				t.Errorf("result ref was modified: %s", found)
			}
		})
	}
}

func TestDanglingSymbolicRefIsNotOverwritten(t *testing.T) {
	f := setup(t)
	f.git("symbolic-ref", "refs/heads/feat/existing", "refs/heads/absent")
	dir, output, err := f.run(":", map[string]any{"peerReview": false, "output": map[string]any{"branch": "feat/existing"}})
	if err == nil {
		t.Fatalf("expected branch collision\n%s", output)
	}
	contains(t, err.Error(), "branch already exists as a symbolic ref")
	assertNoArtifacts(t, dir, output, readMetrics(t, dir))
	if f.git("symbolic-ref", "refs/heads/feat/existing") != "refs/heads/absent" {
		t.Fatal("symbolic branch changed")
	}
}

func TestInvalidGitBranchNameStopsBeforeRunning(t *testing.T) {
	for _, branch := range []string{"fix/bad..name-{runId}", "fix/name.lock", "fix/foo//bar", "fix/bad name"} {
		t.Run(branch, func(t *testing.T) {
			f := setup(t)
			dir, output, err := f.run("exit 23", map[string]any{"peerReview": false, "output": map[string]any{"branch": branch}})
			if err == nil || !strings.Contains(err.Error(), "invalid output.branch") || dir != "" || output != "" {
				t.Fatalf("expected validation before any turn: dir=%q, %v\n%s", dir, err, output)
			}
			f.sourceUntouched()
		})
	}
}

func TestBlockedRunMetadataDoesNotPublishResultBranch(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(`
neil retire --reason "done"
rm "$NEIL_RUN/run.json"
mkdir "$NEIL_RUN/run.json"
`, map[string]any{"peerReview": false})
	if err == nil || !strings.Contains(err.Error(), "prepare run metadata") {
		t.Fatalf("expected metadata failure, got %v\n%s", err, output)
	}
	if strings.Contains(output, "\nBranch: ") {
		t.Errorf("reported a branch despite blocked metadata: %s", output)
	}
	if strings.Contains(f.git("for-each-ref", "--format=%(refname)", "refs/heads"), "\n") {
		t.Fatal("unexpected result branch after blocked metadata")
	}
	if info, statErr := os.Lstat(filepath.Join(dir, "run.json")); statErr != nil || !info.IsDir() {
		t.Fatalf("blocked run.json is no longer a directory: %v %v\n%s", info, statErr, output)
	}
	f.sourceUntouched()
}
