package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ivolejon/neil/internal/gitutil"
)

// The code view is an explicit opt-in projection of committed Git objects in
// the run's own bare team repository. It never reads working-tree files,
// prompts, process output, or anything outside shared/team.git.
const (
	maxCodeCommits         = 64
	maxBranchCommits       = 32
	maxCodeBranches        = 24
	maxCodeFiles           = 200
	maxCommitFiles         = 80
	maxCodeDiffBytes       = 256 << 10
	maxCodeBranchDiffBytes = 64 << 10
	maxCodeLogBytes        = 512 << 10
	maxCodeRefsBytes       = 128 << 10
	maxCodePathLen         = 300
	maxCodeSubjectLen      = 200
	maxCodeAuthorLen       = 80
)

var (
	codeBasePattern  = regexp.MustCompile(`^[0-9a-fA-F]{4,64}$`)
	codeShaPattern   = regexp.MustCompile(`^[0-9a-fA-F]{40,64}$`)
	codeBranchNameRe = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]{0,199}$`)
)

type codeView struct {
	Available     bool              `json:"available"`
	Reason        string            `json:"reason,omitempty"`
	Base          string            `json:"base,omitempty"`
	Head          string            `json:"head,omitempty"`
	Branch        string            `json:"branch,omitempty"`
	Truncated     bool              `json:"truncated,omitempty"`
	Diff          string            `json:"diff,omitempty"`
	Files         []codeFile        `json:"files,omitempty"`
	Commits       []codeCommit      `json:"commits,omitempty"`
	Contributors  []codeContributor `json:"contributors,omitempty"`
	Branches      []codeBranch      `json:"branches,omitempty"`
	LiveEdits     []codeLiveEdit    `json:"liveEdits,omitempty"`
	LiveTruncated bool              `json:"liveTruncated,omitempty"`
}

type codeFile struct {
	Path      string `json:"path"`
	Status    string `json:"status,omitempty"`
	Additions int    `json:"additions,omitempty"`
	Deletions int    `json:"deletions,omitempty"`
	Binary    bool   `json:"binary,omitempty"`
}

type codeCommit struct {
	Sha     string     `json:"sha"`
	Subject string     `json:"subject"`
	Author  string     `json:"author"`
	At      time.Time  `json:"at"`
	Merge   bool       `json:"merge,omitempty"`
	Files   []codeFile `json:"files,omitempty"`
}

type codeContributor struct {
	Name    string   `json:"name"`
	Commits int      `json:"commits"`
	Files   []string `json:"files,omitempty"`
}

type codeBranch struct {
	Name         string       `json:"name"`
	Head         string       `json:"head"`
	Main         bool         `json:"main,omitempty"`
	Merged       bool         `json:"merged,omitempty"`
	Commits      []codeCommit `json:"commits,omitempty"`
	Files        []codeFile   `json:"files,omitempty"`
	Diff         string       `json:"diff,omitempty"`
	Contributors []string     `json:"contributors,omitempty"`
}

func codeUnavailable(reason string) *codeView {
	return &codeView{Available: false, Reason: reason}
}

// collectCodeView projects committed history from shared/team.git only. Any
// unsafe path, missing object or Git failure yields a safe unavailable view
// instead of failing the whole snapshot.
func collectCodeView(r runFiles, run runRecord) *codeView {
	baseInput := strings.TrimSpace(run.Base)
	if !codeBasePattern.MatchString(baseInput) {
		return codeUnavailable("Run metadata has no usable base commit.")
	}
	team, err := r.path([]string{"shared", "team.git"})
	if err != nil {
		return codeUnavailable("No committed team repository is available for this run.")
	}
	if !safeTeamRepoLayout(team) {
		return codeUnavailable("Team repository contains unsupported links.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	base, ok := resolveGitCommit(ctx, team, strings.ToLower(baseInput)+"^{commit}")
	if !ok {
		return codeUnavailable("Base commit is not present in the run's committed team repository.")
	}
	main, ok := resolveGitCommit(ctx, team, "refs/heads/main^{commit}")
	if !ok {
		return codeUnavailable("Team branch is not present in the run's committed team repository.")
	}
	v := &codeView{Available: true, Base: base, Head: main}
	if branch := boundedTestText(run.ResultBranch, 120); branch != "" {
		v.Branch = branch
	}
	commits, truncated, err := listCommitRange(ctx, team, base, main, maxCodeCommits, true)
	if err != nil {
		return codeUnavailable("Could not read committed history from the team repository.")
	}
	if truncated {
		v.Truncated = true
	}
	v.Commits = commits
	files, truncated, err := diffFilesRange(ctx, team, base, main)
	if err != nil {
		return codeUnavailable("Could not read committed changes from the team repository.")
	}
	if truncated {
		v.Truncated = true
	}
	v.Files = files
	v.Contributors = codeContributors(commits)
	diff, truncated, err := committedDiff(ctx, team, base, main)
	if err != nil {
		return codeUnavailable("Could not read the committed diff from the team repository.")
	}
	if truncated {
		v.Truncated = true
	}
	v.Diff = diff
	branches, truncated, err := listCodeBranches(ctx, team, base, main)
	if err != nil {
		return codeUnavailable("Could not read committed branches from the team repository.")
	}
	if truncated {
		v.Truncated = true
	}
	v.Branches = branches
	v.LiveEdits, v.LiveTruncated = collectLiveEdits(r)
	if v.LiveTruncated {
		v.Truncated = true
	}
	return v
}

// runGit executes only read-only local Git commands against the validated bare
// team repository, with inherited Git environment and external diff disabled.
// Standard output is bounded; a truncated result is reported instead of being
// allowed to grow without limit.
func runGit(parent context.Context, dir string, limit int, args ...string) ([]byte, bool, int, error) {
	return runGitAt(parent, dir, "", limit, args...)
}

func runGitAt(parent context.Context, gitDir, workTree string, limit int, args ...string) ([]byte, bool, int, error) {
	if limit <= 0 {
		limit = 4096
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	gitDir = filepath.Clean(gitDir)
	if abs, err := filepath.Abs(gitDir); err == nil {
		gitDir = abs
	}
	cmdArgs := []string{
		"--no-pager", "--git-dir=" + gitDir,
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false",
	}
	if workTree != "" {
		workTree = filepath.Clean(workTree)
		if abs, err := filepath.Abs(workTree); err == nil {
			workTree = abs
		}
		cmdArgs = append(cmdArgs, "--work-tree="+workTree)
	}
	cmdArgs = append(cmdArgs, args...)
	cmd := exec.CommandContext(ctx, "git", cmdArgs...)
	cmd.Dir = gitDir
	if workTree != "" {
		cmd.Dir = workTree
	}
	cmd.Env = append(gitutil.Env(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_ATTR_NOSYSTEM=1", "GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_PAGER=cat", "LC_ALL=C",
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, -1, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, false, -1, err
	}
	var buf bytes.Buffer
	chunk := make([]byte, 32*1024)
	truncated := false
	stopped := false
	for {
		n, readErr := stdout.Read(chunk)
		if n > 0 {
			if buf.Len() < limit {
				remaining := limit - buf.Len()
				if n <= remaining {
					_, _ = buf.Write(chunk[:n])
				} else {
					_, _ = buf.Write(chunk[:remaining])
					truncated = true
				}
			} else {
				truncated = true
			}
			if truncated && !stopped {
				stopped = true
				cancel()
			}
		}
		if readErr != nil {
			break
		}
	}
	waitErr := cmd.Wait()
	code := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}
	if truncated {
		// Git is stopped once the bounded output is exceeded; the truncated
		// prefix is still valid projection data.
		return buf.Bytes(), true, 0, nil
	}
	if ctx.Err() != nil {
		return buf.Bytes(), false, code, ctx.Err()
	}
	return buf.Bytes(), false, code, nil
}

var errUnsafeTeamRepo = errors.New("unsafe team repository layout")

// safeTeamRepoLayout rejects symlinks, alternate object stores and Git
// worktree indirection in the bare team repository before Git reads it.
func safeTeamRepoLayout(team string) bool {
	top, err := os.ReadDir(team)
	if err != nil {
		return false
	}
	for _, entry := range top {
		if entry.Type()&os.ModeSymlink != 0 {
			return false
		}
		switch entry.Name() {
		case "commondir", "gitdir":
			return false
		}
	}
	for _, dir := range []string{"objects", "refs"} {
		info, err := os.Lstat(filepath.Join(team, dir))
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return false
		}
	}
	for _, name := range []string{"HEAD", "packed-refs", "config"} {
		info, err := os.Lstat(filepath.Join(team, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	// Alternates would let Git read objects from outside the run's repository.
	for _, name := range []string{"alternates", "http-alternates"} {
		if _, err := os.Lstat(filepath.Join(team, "objects", "info", name)); err == nil {
			return false
		} else if !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	objects, err := os.ReadDir(filepath.Join(team, "objects"))
	if err != nil {
		return false
	}
	for _, entry := range objects {
		if entry.Type()&os.ModeSymlink != 0 {
			return false
		}
	}
	for _, sub := range []string{"refs", filepath.Join("objects", "info"), filepath.Join("objects", "pack")} {
		root := filepath.Join(team, sub)
		info, err := os.Lstat(root)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return false
		}
		err = filepath.WalkDir(root, func(_ string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return errUnsafeTeamRepo
			}
			return nil
		})
		if err != nil {
			return false
		}
	}
	return true
}

func resolveGitCommit(ctx context.Context, team, rev string) (string, bool) {
	out, truncated, code, err := runGit(ctx, team, 4096, "rev-parse", "--verify", "--quiet", rev)
	if err != nil || truncated || code != 0 {
		return "", false
	}
	sha := strings.ToLower(strings.TrimSpace(string(out)))
	if !codeShaPattern.MatchString(sha) {
		return "", false
	}
	return sha, true
}

func safeBranchName(name string) bool {
	if !codeBranchNameRe.MatchString(name) || strings.Contains(name, "..") || strings.Contains(name, "//") || strings.HasSuffix(name, ".") {
		return false
	}
	return true
}

func safeCommitFileStatus(code string) string {
	if code == "" {
		return "M"
	}
	switch code[0] {
	case 'A':
		return "A"
	case 'D':
		return "D"
	default:
		return "M"
	}
}

func listCommitRange(ctx context.Context, team, from, to string, limit int, withFiles bool) ([]codeCommit, bool, error) {
	if limit <= 0 {
		return nil, false, nil
	}
	countOut, countTrunc, code, err := runGit(ctx, team, 4096, "rev-list", "--count", from+".."+to)
	if err != nil {
		return nil, false, err
	}
	if countTrunc || code != 0 {
		return nil, false, errors.New("git rev-list failed")
	}
	total, _ := strconv.Atoi(strings.TrimSpace(string(countOut)))
	truncated := total > limit
	out, cut, code, err := runGit(ctx, team, maxCodeLogBytes,
		"log", "-z", "--reverse", "--no-color",
		"--format=%H%x00%P%x00%an%x00%aI%x00%s",
		"--max-count="+strconv.Itoa(limit), from+".."+to)
	if err != nil {
		return nil, false, err
	}
	if code != 0 {
		return nil, false, errors.New("git log failed")
	}
	if cut {
		truncated = true
	}
	fields := bytes.Split(out, []byte{0})
	commits := make([]codeCommit, 0, limit)
	for i := 0; i+4 < len(fields); i += 5 {
		sha := strings.ToLower(strings.TrimSpace(string(fields[i])))
		if !codeShaPattern.MatchString(sha) {
			truncated = true
			break
		}
		parents := strings.Fields(string(fields[i+1]))
		author := boundedTestText(string(fields[i+2]), maxCodeAuthorLen)
		if author == "" {
			author = "unknown"
		}
		atText := strings.TrimSpace(string(fields[i+3]))
		at, parseErr := time.Parse(time.RFC3339, atText)
		if parseErr != nil {
			at, _ = time.Parse(time.RFC3339Nano, atText)
		}
		subject := boundedTestText(string(fields[i+4]), maxCodeSubjectLen)
		commit := codeCommit{
			Sha: sha, Subject: subject, Author: author,
			At: at.UTC(), Merge: len(parents) > 1,
		}
		if withFiles {
			files, cut, err := commitFiles(ctx, team, sha)
			if err != nil {
				return nil, false, err
			}
			if cut {
				truncated = true
			}
			commit.Files = files
		}
		commits = append(commits, commit)
	}
	return commits, truncated, nil
}

func parseFileChanges(statusOut, numOut []byte, limit int, statusTrunc, numTrunc bool) ([]codeFile, bool) {
	truncated := statusTrunc || numTrunc
	statuses := make(map[string]string)
	order := make([]string, 0)
	parts := bytes.Split(statusOut, []byte{0})
	for i := 0; i+1 < len(parts); i += 2 {
		path := string(parts[i+1])
		if path == "" {
			continue
		}
		if _, exists := statuses[path]; !exists {
			order = append(order, path)
		}
		statuses[path] = safeCommitFileStatus(strings.TrimSpace(string(parts[i])))
	}
	type stat struct {
		additions, deletions int
		binary               bool
	}
	stats := make(map[string]stat)
	for _, record := range bytes.Split(numOut, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		first := bytes.IndexByte(record, '\t')
		if first < 0 {
			truncated = true
			continue
		}
		second := bytes.IndexByte(record[first+1:], '\t')
		if second < 0 {
			truncated = true
			continue
		}
		second += first + 1
		path := string(record[second+1:])
		if path == "" {
			continue
		}
		if _, ok := statuses[path]; !ok {
			statuses[path] = "M"
			order = append(order, path)
		}
		addText, delText := string(record[:first]), string(record[first+1:second])
		if addText == "-" || delText == "-" {
			stats[path] = stat{binary: true}
			continue
		}
		add, _ := strconv.Atoi(addText)
		del, _ := strconv.Atoi(delText)
		stats[path] = stat{additions: add, deletions: del}
	}
	sort.Strings(order)
	if len(order) > limit {
		order = order[:limit]
		truncated = true
	}
	files := make([]codeFile, 0, len(order))
	for _, path := range order {
		st := stats[path]
		files = append(files, codeFile{
			Path: boundedTestText(path, maxCodePathLen), Status: statuses[path],
			Additions: st.additions, Deletions: st.deletions, Binary: st.binary,
		})
	}
	return files, truncated
}

func diffFilesRange(ctx context.Context, team, from, to string) ([]codeFile, bool, error) {
	statusOut, statusTrunc, statusCode, err := runGit(ctx, team, maxCodeLogBytes,
		"diff", "--name-status", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", from, to, "--")
	if err != nil {
		return nil, false, err
	}
	if statusCode != 0 {
		return nil, false, errors.New("git diff --name-status failed")
	}
	numOut, numTrunc, numCode, err := runGit(ctx, team, maxCodeLogBytes,
		"diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", from, to, "--")
	if err != nil {
		return nil, false, err
	}
	if numCode != 0 {
		return nil, false, errors.New("git diff --numstat failed")
	}
	files, truncated := parseFileChanges(statusOut, numOut, maxCodeFiles, statusTrunc, numTrunc)
	return files, truncated, nil
}

func commitFiles(ctx context.Context, team, sha string) ([]codeFile, bool, error) {
	statusOut, statusTrunc, statusCode, err := runGit(ctx, team, maxCodeLogBytes,
		"show", "--format=", "--name-status", "-r", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-notes", "--first-parent", sha, "--")
	if err != nil {
		return nil, false, err
	}
	if statusCode != 0 {
		return nil, false, errors.New("git show --name-status failed")
	}
	numOut, numTrunc, numCode, err := runGit(ctx, team, maxCodeLogBytes,
		"show", "--format=", "--numstat", "-r", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-notes", "--first-parent", sha, "--")
	if err != nil {
		return nil, false, err
	}
	if numCode != 0 {
		return nil, false, errors.New("git show --numstat failed")
	}
	files, truncated := parseFileChanges(statusOut, numOut, maxCommitFiles, statusTrunc, numTrunc)
	return files, truncated, nil
}

func committedDiff(ctx context.Context, team, from, to string) (string, bool, error) {
	return committedDiffLimited(ctx, team, from, to, maxCodeDiffBytes)
}

func committedDiffLimited(ctx context.Context, team, from, to string, limit int) (string, bool, error) {
	out, truncated, code, err := runGit(ctx, team, limit,
		"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--unified=3", from, to, "--")
	if err != nil {
		return "", false, err
	}
	if code != 0 {
		return "", false, errors.New("git diff failed")
	}
	return string(out), truncated, nil
}

func codeContributors(commits []codeCommit) []codeContributor {
	type aggregate struct {
		commits int
		files   map[string]bool
	}
	byAuthor := make(map[string]*aggregate)
	for _, commit := range commits {
		name := commit.Author
		if name == "" {
			continue
		}
		entry := byAuthor[name]
		if entry == nil {
			entry = &aggregate{files: make(map[string]bool)}
			byAuthor[name] = entry
		}
		entry.commits++
		for _, file := range commit.Files {
			if file.Path != "" {
				entry.files[file.Path] = true
			}
		}
	}
	names := make([]string, 0, len(byAuthor))
	for name := range byAuthor {
		names = append(names, name)
	}
	sort.Strings(names)
	contributors := make([]codeContributor, 0, len(names))
	for _, name := range names {
		entry := byAuthor[name]
		files := make([]string, 0, len(entry.files))
		for path := range entry.files {
			files = append(files, path)
		}
		sort.Strings(files)
		if len(files) > maxCodeFiles {
			files = files[:maxCodeFiles]
		}
		contributors = append(contributors, codeContributor{Name: name, Commits: entry.commits, Files: files})
	}
	return contributors
}

func branchContributors(commits []codeCommit) []string {
	seen := make(map[string]bool)
	for _, commit := range commits {
		if commit.Author != "" {
			seen[commit.Author] = true
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func isAncestor(ctx context.Context, team, ancestor, descendant string) bool {
	_, truncated, code, err := runGit(ctx, team, 4096, "merge-base", "--is-ancestor", ancestor, descendant)
	return err == nil && !truncated && code == 0
}

func listCodeBranches(ctx context.Context, team, base, main string) ([]codeBranch, bool, error) {
	refsOut, refsTrunc, code, err := runGit(ctx, team, maxCodeRefsBytes,
		"for-each-ref", "--format=%(refname)%00%(objectname)%00%(objecttype)", "refs/heads")
	if err != nil {
		return nil, false, err
	}
	if code != 0 {
		return nil, false, errors.New("git for-each-ref failed")
	}
	type refEntry struct{ name, sha string }
	var entries []refEntry
	seen := make(map[string]bool)
	for _, line := range strings.Split(string(refsOut), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\x00")
		if len(parts) < 3 || !strings.HasPrefix(parts[0], "refs/heads/") || parts[2] != "commit" {
			continue
		}
		name := strings.TrimPrefix(parts[0], "refs/heads/")
		sha := strings.ToLower(strings.TrimSpace(parts[1]))
		if !safeBranchName(name) || !codeShaPattern.MatchString(sha) || seen[name] {
			continue
		}
		seen[name] = true
		entries = append(entries, refEntry{name: name, sha: sha})
	}
	truncated := refsTrunc
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].name == "main" && entries[j].name != "main" {
			return true
		}
		if entries[j].name == "main" && entries[i].name != "main" {
			return false
		}
		return entries[i].name < entries[j].name
	})
	if len(entries) > maxCodeBranches {
		// Keep main first and cap the rest.
		entries = entries[:maxCodeBranches]
		truncated = true
	}
	branches := make([]codeBranch, 0, len(entries))
	for _, entry := range entries {
		commits, cut, err := listCommitRange(ctx, team, base, entry.sha, maxBranchCommits, false)
		if err != nil {
			if entry.name == "main" {
				return nil, false, err
			}
			truncated = true
			continue
		}
		if cut {
			truncated = true
		}
		files, fcut, err := diffFilesRange(ctx, team, base, entry.sha)
		if err != nil {
			if entry.name == "main" {
				return nil, false, err
			}
			truncated = true
			continue
		}
		if fcut {
			truncated = true
		}
		branch := codeBranch{
			Name: entry.name, Head: entry.sha,
			Main:    entry.name == "main",
			Merged:  entry.name == "main" || isAncestor(ctx, team, entry.sha, main),
			Commits: commits, Files: files, Contributors: branchContributors(commits),
		}
		if !branch.Main && !branch.Merged {
			// Active branches are the live code surface before merge. Keep each
			// branch diff bounded; root main diff is still the final result.
			diff, cut, diffErr := committedDiffLimited(ctx, team, base, entry.sha, maxCodeBranchDiffBytes)
			if diffErr != nil {
				truncated = true
			} else {
				branch.Diff = diff
				if cut {
					truncated = true
				}
			}
		}
		branches = append(branches, branch)
	}
	return branches, truncated, nil
}

// Event payload helpers are intentionally tiny so only scalar safe metadata
// from the runtime event log can enter the dashboard projection.
func jsonStringField(raw map[string]json.RawMessage, key string) string {
	value, ok := raw[key]
	if !ok {
		return ""
	}
	var text string
	if err := json.Unmarshal(value, &text); err != nil {
		var number json.Number
		dec := json.NewDecoder(bytes.NewReader(value))
		dec.UseNumber()
		if err := dec.Decode(&number); err != nil {
			return ""
		}
		return number.String()
	}
	return boundedTestText(text, 120)
}

func appendField(parts []string, name, value string) []string {
	if value == "" {
		return parts
	}
	return append(parts, name+"="+value)
}
