package dashboard

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	maxLiveEdits          = 40
	maxLiveCheckouts      = 64
	maxLiveDiffBytes      = 24 << 10
	maxLiveUntrackedBytes = 64 << 10
)

var liveCheckoutPattern = regexp.MustCompile(`^agent-[0-9]+$`)

// codeLiveEdit is one uncommitted working-tree file change, aggregated across
// agent checkouts into a single repository log (no per-agent attribution).
type codeLiveEdit struct {
	Path      string    `json:"path"`
	Status    string    `json:"status,omitempty"`
	Additions int       `json:"additions,omitempty"`
	Deletions int       `json:"deletions,omitempty"`
	Binary    bool      `json:"binary,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
	Diff      string    `json:"diff,omitempty"`
}

func safeLivePath(rel string) bool {
	if rel == "" || len(rel) > maxCodePathLen || strings.HasPrefix(rel, "/") || strings.Contains(rel, "\\") ||
		strings.ContainsRune(rel, 0) || !utf8.ValidString(rel) {
		return false
	}
	clean := path.Clean(rel)
	if clean != rel || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return false
	}
	return true
}

func liveFileInfo(root, rel string) (string, os.FileInfo, bool) {
	if !safeLivePath(rel) {
		return "", nil, false
	}
	parts := strings.Split(rel, "/")
	current := root
	var info os.FileInfo
	for i, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", nil, false
		}
		current = filepath.Join(current, part)
		stat, err := os.Lstat(current)
		if err != nil || stat.Mode()&os.ModeSymlink != 0 {
			return "", nil, false
		}
		if i < len(parts)-1 && !stat.IsDir() {
			return "", nil, false
		}
		info = stat
	}
	return current, info, true
}

func liveEditedAt(root, rel string) time.Time {
	_, info, ok := liveFileInfo(root, rel)
	if ok && info != nil {
		return info.ModTime().UTC()
	}
	_, parentInfo, parentOK := liveFileInfo(root, path.Dir(rel))
	if parentOK && parentInfo != nil && parentInfo.IsDir() {
		return parentInfo.ModTime().UTC()
	}
	return time.Time{}
}

func readLiveUntracked(root, rel string) ([]byte, bool, os.FileInfo, bool) {
	full, info, ok := liveFileInfo(root, rel)
	if !ok || !info.Mode().IsRegular() {
		return nil, false, nil, false
	}
	f, err := os.OpenFile(full, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false, nil, false
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() {
		return nil, false, nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxLiveUntrackedBytes+1))
	if err != nil {
		return nil, false, nil, false
	}
	truncated := len(data) > maxLiveUntrackedBytes
	if truncated {
		data = data[:maxLiveUntrackedBytes]
	}
	return data, truncated, stat, true
}

func addedFileDiff(rel string, data []byte) (string, int, bool) {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	count := len(lines)
	header := fmt.Sprintf("diff --git a/%s b/%s\nnew file mode 100644\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", rel, rel, rel, count)
	var out strings.Builder
	out.WriteString(header)
	truncated := false
	for _, line := range lines {
		part := "+" + line + "\n"
		if out.Len()+len(part) > maxLiveDiffBytes {
			truncated = true
			break
		}
		out.WriteString(part)
	}
	return out.String(), count, truncated
}

func liveEditsForCheckout(checkout string) ([]codeLiveEdit, bool) {
	gitDir := filepath.Join(checkout, ".git")
	stat, err := os.Lstat(gitDir)
	if err != nil || stat.Mode()&os.ModeSymlink != 0 || !stat.IsDir() {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	truncated := false
	var edits []codeLiveEdit

	statusOut, statusCut, statusCode, err := runGitAt(ctx, gitDir, checkout, maxCodeLogBytes,
		"diff", "HEAD", "--name-status", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", "--")
	if err != nil || statusCode != 0 {
		return nil, false
	}
	numOut, numCut, numCode, err := runGitAt(ctx, gitDir, checkout, maxCodeLogBytes,
		"diff", "HEAD", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", "--")
	if err != nil || numCode != 0 {
		return nil, false
	}
	files, cut := parseFileChanges(statusOut, numOut, maxLiveEdits, statusCut, numCut)
	truncated = truncated || cut
	seen := make(map[string]bool)
	for _, file := range files {
		if !safeLivePath(file.Path) {
			truncated = true
			continue
		}
		diff, diffCut, diffCode, diffErr := runGitAt(ctx, gitDir, checkout, maxLiveDiffBytes,
			"diff", "HEAD", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--unified=3", "--", file.Path)
		if diffErr != nil || diffCode != 0 {
			truncated = true
			continue
		}
		if diffCut {
			truncated = true
		}
		seen[file.Path] = true
		edits = append(edits, codeLiveEdit{
			Path: file.Path, Status: file.Status, Additions: file.Additions, Deletions: file.Deletions,
			Binary: file.Binary, UpdatedAt: liveEditedAt(checkout, file.Path), Diff: string(diff),
		})
	}

	untrackedOut, untrackedCut, untrackedCode, untrackedErr := runGitAt(ctx, gitDir, checkout, maxCodeLogBytes,
		"ls-files", "--others", "--exclude-standard", "-z", "--")
	if untrackedErr == nil && untrackedCode == 0 {
		if untrackedCut {
			truncated = true
		}
		for _, raw := range bytes.Split(untrackedOut, []byte{0}) {
			if len(raw) == 0 {
				continue
			}
			rel := string(raw)
			if !safeLivePath(rel) || seen[rel] {
				truncated = true
				continue
			}
			if len(edits) >= maxLiveEdits {
				truncated = true
				break
			}
			data, dataCut, info, ok := readLiveUntracked(checkout, rel)
			if !ok {
				continue
			}
			if dataCut {
				truncated = true
			}
			binary := bytes.IndexByte(data, 0) >= 0
			edit := codeLiveEdit{
				Path: rel, Status: "A", Binary: binary, UpdatedAt: info.ModTime().UTC(),
			}
			if !binary {
				diff, count, diffCut := addedFileDiff(rel, data)
				edit.Additions, edit.Diff = count, diff
				if diffCut || dataCut {
					truncated = true
				}
			}
			edits = append(edits, edit)
		}
	}
	return edits, truncated
}

// collectLiveEdits aggregates uncommitted working-tree changes from agent
// checkouts into one newest-first file log. No per-agent attribution is kept.
func collectLiveEdits(r runFiles) ([]codeLiveEdit, bool) {
	agents, err := r.dirs("agents")
	if err != nil || len(agents) == 0 {
		return nil, false
	}
	truncated := false
	all := make([]codeLiveEdit, 0)
	checkouts := 0
	for _, agent := range agents {
		if !agent.IsDir() || !liveCheckoutPattern.MatchString(agent.Name()) {
			continue
		}
		checkout, err := r.path([]string{"agents", agent.Name(), "checkout"})
		if err != nil {
			continue
		}
		if checkouts >= maxLiveCheckouts {
			truncated = true
			break
		}
		checkouts++
		edits, cut := liveEditsForCheckout(checkout)
		truncated = truncated || cut
		all = append(all, edits...)
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].UpdatedAt.Equal(all[j].UpdatedAt) {
			return all[i].UpdatedAt.After(all[j].UpdatedAt)
		}
		return all[i].Path < all[j].Path
	})
	latest := make(map[string]codeLiveEdit)
	for _, edit := range all {
		if existing, ok := latest[edit.Path]; !ok || edit.UpdatedAt.After(existing.UpdatedAt) {
			latest[edit.Path] = edit
		}
	}
	merged := make([]codeLiveEdit, 0, len(latest))
	for _, edit := range latest {
		merged = append(merged, edit)
	}
	sort.Slice(merged, func(i, j int) bool {
		if !merged[i].UpdatedAt.Equal(merged[j].UpdatedAt) {
			return merged[i].UpdatedAt.After(merged[j].UpdatedAt)
		}
		return merged[i].Path < merged[j].Path
	})
	if len(merged) > maxLiveEdits {
		merged = merged[:maxLiveEdits]
		truncated = true
	}
	if len(merged) == 0 {
		return nil, truncated
	}
	return merged, truncated
}
