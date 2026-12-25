package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func testGit(t *testing.T, dir, date, author string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME="+author, "GIT_AUTHOR_EMAIL="+author+"@neil.local",
		"GIT_COMMITTER_NAME="+author, "GIT_COMMITTER_EMAIL="+author+"@neil.local",
		"GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

// makeCodeFixture builds a run directory whose committed shared/team.git has
// base..main with an agent commit and a merge commit, plus one unmerged branch.
func makeCodeFixture(t *testing.T) (dir, base, main string) {
	t.Helper()
	work := t.TempDir()
	t0 := "2026-02-01T10:00:01Z"
	t1 := "2026-02-01T10:00:02Z"
	t2 := "2026-02-01T10:00:03Z"
	t3 := "2026-02-01T10:00:04Z"
	testGit(t, work, t0, "base", "init", "-q", "-b", "main")
	testGit(t, work, t0, "base", "config", "commit.gpgsign", "false")
	writeTestFile(t, filepath.Join(work, "base.txt"), "base\n")
	testGit(t, work, t0, "base", "add", ".")
	testGit(t, work, t0, "base", "commit", "-qm", "base commit")
	base = testGit(t, work, t0, "base", "rev-parse", "HEAD")

	testGit(t, work, t1, "agent-1", "checkout", "-qb", "feat/agent-1")
	writeTestFile(t, filepath.Join(work, "agent1.txt"), "PRIVATE_COMMITTED_CONTENT\n")
	testGit(t, work, t1, "agent-1", "add", ".")
	testGit(t, work, t1, "agent-1", "commit", "-qm", "agent-1 work")

	testGit(t, work, t2, "agent-2", "checkout", "-qb", "feat/agent-2", base)
	writeTestFile(t, filepath.Join(work, "agent2.txt"), "PRIVATE_UNMERGED_BRANCH_CONTENT\n")
	testGit(t, work, t2, "agent-2", "add", ".")
	testGit(t, work, t2, "agent-2", "commit", "-qm", "agent-2 pending work")

	testGit(t, work, t3, "agent-2", "checkout", "-q", "main")
	testGit(t, work, t3, "agent-2", "merge", "--no-ff", "--no-edit", "feat/agent-1")
	main = testGit(t, work, t3, "agent-2", "rev-parse", "HEAD")

	dir = t.TempDir()
	team := filepath.Join(dir, "shared", "team.git")
	if err := os.MkdirAll(filepath.Dir(team), 0700); err != nil {
		t.Fatal(err)
	}
	testGit(t, filepath.Dir(team), t0, "base", "init", "--bare", "-q", team)
	testGit(t, team, t0, "base", "symbolic-ref", "HEAD", "refs/heads/main")
	testGit(t, work, t0, "base", "push", "--quiet", team,
		"main:refs/heads/main",
		"feat/agent-1:refs/heads/feat/agent-1",
		"feat/agent-2:refs/heads/feat/agent-2")

	writeTestFile(t, filepath.Join(dir, "run.json"),
		`{"base":"`+base+`","main":"`+main+`","initialAgents":1,"maxAgents":4,"agentsUsed":2,"status":"completed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:10Z","resultBranch":"feat/result","repo":"/PRIVATE_REPO","patchPath":"/PRIVATE_PATCH"}`)
	// Uncommitted working-tree files and process output exist outside team.git
	// and must never be consulted by the code view.
	writeTestFile(t, filepath.Join(dir, "agents", "agent-1", "checkout", "agent1.txt"), "PRIVATE_UNCOMMITTED_FILE\n")
	writeTestFile(t, filepath.Join(dir, "turns", "agent-1", "t1", "prompt.md"), "PRIVATE_PROMPT\n")
	writeTestFile(t, filepath.Join(dir, "turns", "agent-1", "t1", "stdout.txt"), "PRIVATE_STDOUT\n")
	return dir, base, main
}

func TestCodeViewRequiresShowCodeFlag(t *testing.T) {
	dir, _, _ := makeCodeFixture(t)
	run := runFiles(dir)
	hidden, err := run.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(hidden)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, forbidden := range []string{`"code"`, "PRIVATE_COMMITTED_CONTENT", "PRIVATE_UNMERGED_BRANCH_CONTENT", "agent1.txt", "agent2.txt", "agent-1 work", "PRIVATE_UNCOMMITTED", "PRIVATE_PROMPT", "PRIVATE_STDOUT", "PRIVATE_REPO", "PRIVATE_PATCH"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("flag-off snapshot leaked %q: %s", forbidden, text)
		}
	}
	if hidden.Code != nil {
		t.Fatalf("flag-off snapshot has code: %+v", hidden.Code)
	}
}

func TestCodeViewProjectsCommittedHistoryAndDiff(t *testing.T) {
	dir, base, main := makeCodeFixture(t)
	s, err := runFiles(dir).snapshotWithOptions(snapshotOptions{ShowCode: true})
	if err != nil {
		t.Fatal(err)
	}
	code := s.Code
	if code == nil || !code.Available {
		t.Fatalf("code view unavailable: %+v", code)
	}
	if code.Base != base || code.Head != main || code.Branch != "feat/result" {
		t.Errorf("code metadata = %+v, want base=%s head=%s branch=feat/result", code, base, main)
	}
	if len(code.Commits) != 2 {
		t.Fatalf("commits = %+v, want agent commit + merge commit", code.Commits)
	}
	agentCommit, mergeCommit := code.Commits[0], code.Commits[1]
	if agentCommit.Author != "agent-1" || agentCommit.Subject != "agent-1 work" || agentCommit.Merge || agentCommit.At.Format(time.RFC3339) != "2026-02-01T10:00:02Z" {
		t.Errorf("unexpected agent commit: %+v", agentCommit)
	}
	if len(agentCommit.Files) != 1 || agentCommit.Files[0].Path != "agent1.txt" || agentCommit.Files[0].Status != "A" || agentCommit.Files[0].Additions != 1 {
		t.Errorf("unexpected agent commit files: %+v", agentCommit.Files)
	}
	if mergeCommit.Author != "agent-2" || !mergeCommit.Merge || mergeCommit.Subject != "Merge branch 'feat/agent-1'" || mergeCommit.At.Format(time.RFC3339) != "2026-02-01T10:00:04Z" {
		t.Errorf("unexpected merge commit: %+v", mergeCommit)
	}
	if len(code.Files) != 1 || code.Files[0].Path != "agent1.txt" || code.Files[0].Status != "A" {
		t.Errorf("unexpected result files: %+v", code.Files)
	}
	if !strings.Contains(code.Diff, "PRIVATE_COMMITTED_CONTENT") || !strings.Contains(code.Diff, "diff --git a/agent1.txt b/agent1.txt") {
		t.Errorf("missing committed diff: %q", code.Diff)
	}
	if strings.Contains(code.Diff, "PRIVATE_UNMERGED_BRANCH_CONTENT") || strings.Contains(code.Diff, "PRIVATE_UNCOMMITTED") || strings.Contains(code.Diff, "PRIVATE_PROMPT") || strings.Contains(code.Diff, "PRIVATE_STDOUT") {
		t.Errorf("result diff included non-result content: %q", code.Diff)
	}
	if len(code.Contributors) != 2 {
		t.Fatalf("contributors = %+v", code.Contributors)
	}
	contributors := map[string]codeContributor{}
	for _, c := range code.Contributors {
		contributors[c.Name] = c
	}
	if contributors["agent-1"].Commits != 1 || contributors["agent-2"].Commits != 1 || len(contributors["agent-1"].Files) != 1 {
		t.Errorf("unexpected contributors: %+v", code.Contributors)
	}
	branches := map[string]codeBranch{}
	for _, branch := range code.Branches {
		branches[branch.Name] = branch
	}
	if len(branches) != 3 {
		t.Fatalf("branches = %+v", code.Branches)
	}
	if mainBranch := branches["main"]; !mainBranch.Main || !mainBranch.Merged || mainBranch.Head != main || len(mainBranch.Commits) != 2 || len(mainBranch.Files) != 1 {
		t.Errorf("unexpected main branch: %+v", mainBranch)
	}
	if merged := branches["feat/agent-1"]; merged.Main || !merged.Merged || len(merged.Contributors) != 1 || merged.Contributors[0] != "agent-1" || len(merged.Files) != 1 {
		t.Errorf("unexpected merged branch: %+v", merged)
	}
	if pending := branches["feat/agent-2"]; pending.Main || pending.Merged || len(pending.Commits) != 1 || len(pending.Files) != 1 || pending.Files[0].Path != "agent2.txt" {
		t.Errorf("unexpected unmerged branch: %+v", pending)
	} else if !strings.Contains(pending.Diff, "PRIVATE_UNMERGED_BRANCH_CONTENT") || !strings.Contains(pending.Diff, "agent2.txt") {
		t.Errorf("missing live unmerged branch diff: %+v", pending)
	}
	for _, branch := range code.Branches {
		if branch.Main && branch.Diff != "" {
			t.Errorf("main branch duplicated the root diff: %+v", branch)
		}
	}
	body, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, want := range []string{`"code":{"available":true`, `"branch":"feat/result"`, `"path":"agent1.txt"`, `"author":"agent-1"`, `"name":"feat/agent-2"`, `"merge":true`, `PRIVATE_COMMITTED_CONTENT`} {
		if !strings.Contains(text, want) {
			t.Errorf("opt-in snapshot missing %q: %s", want, text)
		}
	}
	for _, forbidden := range []string{"PRIVATE_UNCOMMITTED", "PRIVATE_PROMPT", "PRIVATE_STDOUT", "PRIVATE_REPO", "PRIVATE_PATCH"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("opt-in snapshot leaked %q: %s", forbidden, text)
		}
	}
}

func TestCodeViewLiveEditsFromCheckout(t *testing.T) {
	dir, _, _ := makeCodeFixture(t)
	team := filepath.Join(dir, "shared", "team.git")
	checkout := filepath.Join(dir, "agents", "agent-1", "checkout")
	if err := os.RemoveAll(checkout); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(checkout), 0700); err != nil {
		t.Fatal(err)
	}
	testGit(t, filepath.Dir(checkout), "2026-02-01T10:00:06Z", "agent-1", "clone", "-q", team, checkout)
	writeTestFile(t, filepath.Join(checkout, "base.txt"), "LIVE_TRACKED_CHANGE\n")
	writeTestFile(t, filepath.Join(checkout, "new_live.txt"), "LIVE_UNTRACKED_CODE\n")
	secret := filepath.Join(dir, "PRIVATE_SECRET_OUTSIDE")
	writeTestFile(t, secret, "PRIVATE_SECRET\n")
	if err := os.Symlink(secret, filepath.Join(checkout, "link.txt")); err != nil {
		t.Fatal(err)
	}
	hidden, err := runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if hidden.Code != nil {
		t.Fatalf("flag-off snapshot exposed live edits: %+v", hidden.Code)
	}
	s, err := runFiles(dir).snapshotWithOptions(snapshotOptions{ShowCode: true})
	if err != nil {
		t.Fatal(err)
	}
	if s.Code == nil || !s.Code.Available {
		t.Fatalf("code view unavailable: %+v", s.Code)
	}
	byPath := make(map[string]codeLiveEdit)
	for _, edit := range s.Code.LiveEdits {
		byPath[edit.Path] = edit
	}
	tracked, ok := byPath["base.txt"]
	if !ok || tracked.Status != "M" || !strings.Contains(tracked.Diff, "+LIVE_TRACKED_CHANGE") || tracked.UpdatedAt.IsZero() {
		t.Errorf("missing live tracked edit: %+v", tracked)
	}
	added, ok := byPath["new_live.txt"]
	if !ok || added.Status != "A" || added.Additions != 1 || !strings.Contains(added.Diff, "+LIVE_UNTRACKED_CODE") {
		t.Errorf("missing live untracked edit: %+v", added)
	}
	if _, ok := byPath["link.txt"]; ok {
		t.Errorf("live edit followed symlink: %+v", byPath["link.txt"])
	}
	body, _ := json.Marshal(s)
	if strings.Contains(string(body), "PRIVATE_SECRET") {
		t.Errorf("live edit exposed outside symlink target: %s", body)
	}
}

func TestCodeViewSymlinkAndPathSafety(t *testing.T) {
	t.Run("symlinked team repository is not followed", func(t *testing.T) {
		fixture, base, main := makeCodeFixture(t)
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, "run.json"),
			`{"base":"`+base+`","main":"`+main+`","initialAgents":1,"maxAgents":2,"agentsUsed":1,"status":"completed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:10Z"}`)
		if err := os.MkdirAll(filepath.Join(dir, "shared"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(fixture, "shared", "team.git"), filepath.Join(dir, "shared", "team.git")); err != nil {
			t.Fatal(err)
		}
		s, err := runFiles(dir).snapshotWithOptions(snapshotOptions{ShowCode: true})
		if err != nil {
			t.Fatal(err)
		}
		if s.Code == nil || s.Code.Available || s.Code.Reason == "" {
			t.Fatalf("symlinked team repository was used: %+v", s.Code)
		}
		body, _ := json.Marshal(s)
		if strings.Contains(string(body), "PRIVATE_COMMITTED_CONTENT") || strings.Contains(string(body), fixture) {
			t.Errorf("symlink snapshot leaked repository data: %s", body)
		}
	})
	t.Run("malicious base option text is rejected", func(t *testing.T) {
		fixture, _, _ := makeCodeFixture(t)
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, "run.json"),
			`{"base":"--upload-pack=/bin/sh","initialAgents":1,"maxAgents":2,"agentsUsed":1,"status":"completed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:10Z"}`)
		if err := os.MkdirAll(filepath.Join(dir, "shared"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(fixture, "shared", "team.git"), filepath.Join(dir, "shared", "team.git")); err != nil {
			t.Fatal(err)
		}
		s, err := runFiles(dir).snapshotWithOptions(snapshotOptions{ShowCode: true})
		if err != nil {
			t.Fatal(err)
		}
		if s.Code == nil || s.Code.Available {
			t.Fatalf("malicious base was accepted: %+v", s.Code)
		}
	})
	t.Run("symlinked ref inside team repository is rejected", func(t *testing.T) {
		fixture, base, main := makeCodeFixture(t)
		outside := filepath.Join(t.TempDir(), "outside")
		writeTestFile(t, outside, main+"\n")
		if err := os.Symlink(outside, filepath.Join(fixture, "shared", "team.git", "refs", "heads", "extra")); err != nil {
			t.Fatal(err)
		}
		s, err := runFiles(fixture).snapshotWithOptions(snapshotOptions{ShowCode: true})
		if err != nil {
			t.Fatal(err)
		}
		if s.Code == nil || s.Code.Available {
			t.Fatalf("symlinked ref was accepted: %+v", s.Code)
		}
		_ = base
		body, _ := json.Marshal(s)
		if strings.Contains(string(body), "PRIVATE_COMMITTED_CONTENT") {
			t.Errorf("symlinked ref snapshot leaked code: %s", body)
		}
	})
	t.Run("symlinked objects dir is rejected", func(t *testing.T) {
		fixture, _, _ := makeCodeFixture(t)
		objects := filepath.Join(fixture, "shared", "team.git", "objects")
		moved := filepath.Join(t.TempDir(), "objects")
		if err := os.Rename(objects, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(moved, objects); err != nil {
			t.Fatal(err)
		}
		s, err := runFiles(fixture).snapshotWithOptions(snapshotOptions{ShowCode: true})
		if err != nil {
			t.Fatal(err)
		}
		if s.Code == nil || s.Code.Available {
			t.Fatalf("symlinked objects dir was accepted: %+v", s.Code)
		}
		body, _ := json.Marshal(s)
		if strings.Contains(string(body), "PRIVATE_COMMITTED_CONTENT") {
			t.Errorf("symlinked objects snapshot leaked code: %s", body)
		}
	})
	t.Run("alternates file is rejected", func(t *testing.T) {
		fixture, _, _ := makeCodeFixture(t)
		writeTestFile(t, filepath.Join(fixture, "shared", "team.git", "objects", "info", "alternates"), "/tmp/other\n")
		s, err := runFiles(fixture).snapshotWithOptions(snapshotOptions{ShowCode: true})
		if err != nil {
			t.Fatal(err)
		}
		if s.Code == nil || s.Code.Available {
			t.Fatalf("alternates file was accepted: %+v", s.Code)
		}
	})
	t.Run("http-alternates file is rejected", func(t *testing.T) {
		fixture, _, _ := makeCodeFixture(t)
		writeTestFile(t, filepath.Join(fixture, "shared", "team.git", "objects", "info", "http-alternates"), "https://example.invalid/objects\n")
		s, err := runFiles(fixture).snapshotWithOptions(snapshotOptions{ShowCode: true})
		if err != nil {
			t.Fatal(err)
		}
		if s.Code == nil || s.Code.Available {
			t.Fatalf("http-alternates file was accepted: %+v", s.Code)
		}
	})
	t.Run("symlinked control file is rejected", func(t *testing.T) {
		fixture, _, main := makeCodeFixture(t)
		outside := filepath.Join(t.TempDir(), "head")
		writeTestFile(t, outside, main+"\n")
		head := filepath.Join(fixture, "shared", "team.git", "HEAD")
		if err := os.Remove(head); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, head); err != nil {
			t.Fatal(err)
		}
		s, err := runFiles(fixture).snapshotWithOptions(snapshotOptions{ShowCode: true})
		if err != nil {
			t.Fatal(err)
		}
		if s.Code == nil || s.Code.Available {
			t.Fatalf("symlinked control file was accepted: %+v", s.Code)
		}
	})
	t.Run("missing team repository stays unavailable", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, "run.json"),
			`{"base":"`+strings.Repeat("a", 40)+`","initialAgents":1,"maxAgents":2,"agentsUsed":1,"status":"completed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:10Z"}`)
		s, err := runFiles(dir).snapshotWithOptions(snapshotOptions{ShowCode: true})
		if err != nil {
			t.Fatal(err)
		}
		if s.Code == nil || s.Code.Available || s.Code.Reason == "" {
			t.Fatalf("missing team repo should be unavailable: %+v", s.Code)
		}
	})
}

func codeAPIBody(t *testing.T, dir string, opts Options, handlerFn func(runFiles, string, map[string]asset, Options) http.Handler) (string, http.Header, int) {
	t.Helper()
	pages := map[string]asset{
		"/":          {name: "index.html", contentType: "text/html; charset=utf-8", data: []byte("static index")},
		"/app.js":    {name: "app.js", contentType: "text/javascript; charset=utf-8", data: []byte("static js")},
		"/style.css": {name: "style.css", contentType: "text/css; charset=utf-8", data: []byte("static css")},
	}
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:12345/api/run", nil)
	req.Host = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	handlerFn(runFiles(dir), "127.0.0.1:12345", pages, opts).ServeHTTP(rec, req)
	return rec.Body.String(), rec.Header(), rec.Code
}

func TestCodeAPIRespectsFlagAndSecurityHeaders(t *testing.T) {
	dir, _, _ := makeCodeFixture(t)
	off, headers, status := codeAPIBody(t, dir, Options{}, handlerWithOptions)
	if status != http.StatusOK || strings.Contains(off, `"code"`) || strings.Contains(off, "PRIVATE_COMMITTED_CONTENT") ||
		strings.Contains(off, "PRIVATE_UNCOMMITTED") || strings.Contains(off, "PRIVATE_PROMPT") || strings.Contains(off, "PRIVATE_STDOUT") {
		t.Fatalf("flag-off API leaked code: status=%d body=%s", status, off)
	}
	if headers.Get("Content-Security-Policy") == "" || headers.Get("X-Content-Type-Options") != "nosniff" || headers.Get("Cache-Control") != "no-store" {
		t.Errorf("security headers changed: %v", headers)
	}
	// The legacy handler entry point must remain flag-off by default.
	pages := map[string]asset{"/": {name: "index.html", contentType: "text/html; charset=utf-8", data: []byte("static index")}}
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:12345/api/run", nil)
	req.Host = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	handler(runFiles(dir), "127.0.0.1:12345", pages).ServeHTTP(rec, req)
	if legacy := rec.Body.String(); strings.Contains(legacy, `"code"`) || strings.Contains(legacy, "PRIVATE_COMMITTED_CONTENT") {
		t.Fatalf("default handler exposed code: %s", legacy)
	}
	on, _, status := codeAPIBody(t, dir, Options{ShowCode: true}, handlerWithOptions)
	if status != http.StatusOK || !strings.Contains(on, `"code":{"available":true`) || !strings.Contains(on, "PRIVATE_COMMITTED_CONTENT") {
		t.Fatalf("opt-in API missing code view: status=%d body=%s", status, on)
	}
	if strings.Contains(on, "PRIVATE_UNCOMMITTED") || strings.Contains(on, "PRIVATE_PROMPT") || strings.Contains(on, "PRIVATE_STDOUT") || strings.Contains(on, "PRIVATE_REPO") {
		t.Fatalf("opt-in API leaked non-committed data: %s", on)
	}
}

func TestCodeAPIStaticAssetsDoNotContainRunCode(t *testing.T) {
	dir, _, _ := makeCodeFixture(t)
	assets := fstest.MapFS{
		"index.html": {Data: []byte("<!doctype html><title>static</title>")},
		"app.js":     {Data: []byte("'use strict';")},
		"style.css":  {Data: []byte("body { color: inherit; }")},
	}
	pages := map[string]asset{
		"/":          {name: "index.html", contentType: "text/html; charset=utf-8", data: assets["index.html"].Data},
		"/app.js":    {name: "app.js", contentType: "text/javascript; charset=utf-8", data: assets["app.js"].Data},
		"/style.css": {name: "style.css", contentType: "text/css; charset=utf-8", data: assets["style.css"].Data},
	}
	for _, show := range []bool{false, true} {
		for _, path := range []string{"/", "/app.js", "/style.css"} {
			req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:12345"+path, nil)
			req.Host = "127.0.0.1:12345"
			rec := httptest.NewRecorder()
			handlerWithOptions(runFiles(dir), "127.0.0.1:12345", pages, Options{ShowCode: show}).ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("asset %s status %d", path, rec.Code)
			}
			body := rec.Body.String()
			if strings.Contains(body, "PRIVATE_COMMITTED_CONTENT") || strings.Contains(body, "agent1.txt") || strings.Contains(body, `"code"`) {
				t.Errorf("static asset %s leaked run code: %s", path, body)
			}
		}
	}
}

func TestCodeViewBoundsLargeCommittedDiff(t *testing.T) {
	dir, _, _ := makeCodeFixture(t)
	// Add a large committed file to team main in an isolated work clone, then
	// point the fixture's team main at it. Only committed objects are used.
	work := t.TempDir()
	team := filepath.Join(dir, "shared", "team.git")
	testGit(t, work, "2026-02-01T10:00:01Z", "agent-1", "clone", "--quiet", team, work)
	testGit(t, work, "2026-02-01T10:00:05Z", "agent-1", "checkout", "-q", "main")
	writeTestFile(t, filepath.Join(work, "large.txt"), strings.Repeat("PRIVATE_LARGE_DIFF_LINE\n", 20000))
	testGit(t, work, "2026-02-01T10:00:05Z", "agent-1", "add", "large.txt")
	testGit(t, work, "2026-02-01T10:00:05Z", "agent-1", "commit", "-qm", "large committed change")
	testGit(t, work, "2026-02-01T10:00:05Z", "agent-1", "push", "--quiet", "origin", "main:refs/heads/main")
	s, err := runFiles(dir).snapshotWithOptions(snapshotOptions{ShowCode: true})
	if err != nil {
		t.Fatal(err)
	}
	if s.Code == nil || !s.Code.Available || !s.Code.Truncated {
		t.Fatalf("large diff was not truncated: %+v", s.Code)
	}
	if len(s.Code.Diff) > maxCodeDiffBytes {
		t.Errorf("diff bytes = %d, want <= %d", len(s.Code.Diff), maxCodeDiffBytes)
	}
	if !strings.Contains(s.Code.Diff, "PRIVATE_LARGE_DIFF_LINE") {
		t.Errorf("truncated diff missing committed prefix")
	}
	body, err := json.Marshal(s)
	if err != nil || !json.Valid(body) {
		t.Fatalf("truncated snapshot JSON invalid: %v", err)
	}
}
