package runner

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ivolejon/neil/internal/gitutil"
)

const (
	maxPreloadFiles      = 8
	maxPreloadFileBytes  = 8 * 1024
	maxPreloadTotalBytes = 16 * 1024
)

var (
	taskURLPattern = regexp.MustCompile(`https?://\S+`)
	taskPathToken  = regexp.MustCompile(`[A-Za-z0-9._-]+(?:/[A-Za-z0-9._-]+)+|[A-Za-z0-9_-]+\.[A-Za-z0-9]{1,8}`)
)

// extractTaskFilePaths finds safe relative file-path candidates in the task
// text. Existence and file type are validated later against the team tree.
func extractTaskFilePaths(task string) []string {
	task = taskURLPattern.ReplaceAllString(task, " ")
	seen := make(map[string]bool)
	var paths []string
	for _, loc := range taskPathToken.FindAllStringIndex(task, -1) {
		if loc[0] > 0 {
			prev := task[loc[0]-1]
			if prev == '/' || prev == '\\' || prev == '.' {
				continue
			}
		}
		raw := task[loc[0]:loc[1]]
		candidate := strings.Trim(raw, "`'\"()[]{};:")
		candidate = strings.TrimPrefix(candidate, "./")
		candidate = strings.TrimRight(candidate, ".,;:")
		if candidate == "" || len(candidate) > 200 || strings.ContainsAny(candidate, "\\:~*?<>|") {
			continue
		}
		cleaned := path.Clean(candidate)
		if cleaned == "." || strings.HasPrefix(cleaned, "../") || cleaned == ".." || strings.HasPrefix(cleaned, "/") {
			continue
		}
		if cleaned == ".git" || strings.HasPrefix(cleaned, ".git/") || strings.Contains(cleaned, "/.git/") {
			continue
		}
		if seen[cleaned] {
			continue
		}
		seen[cleaned] = true
		paths = append(paths, cleaned)
		if len(paths) >= maxPreloadFiles*2 {
			break
		}
	}
	return paths
}

// buildPreloadedFilesContext reads bounded contents of task-named files from
// the exact team main commit so the author can act without burning shell rounds
// re-reading them. Missing, binary or oversized files are skipped.
func buildPreloadedFilesContext(ctx context.Context, team, head, task string) string {
	candidates := extractTaskFilePaths(task)
	if len(candidates) == 0 || team == "" || head == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var b strings.Builder
	added, total := 0, 0
	for _, candidate := range candidates {
		if added >= maxPreloadFiles {
			break
		}
		content, truncated, err := gitutil.RunLimited(ctx, team, maxPreloadFileBytes+1, "show", head+":"+candidate)
		if err != nil || truncated || len(content) > maxPreloadFileBytes || !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
			continue
		}
		content = strings.TrimRight(content, "\n")
		entry := fmt.Sprintf("### %s\n\n%s\n\n", candidate, content)
		if total+len(entry) > maxPreloadTotalBytes {
			continue
		}
		b.WriteString(entry)
		total += len(entry)
		added++
	}
	if added == 0 {
		return ""
	}
	return fmt.Sprintf("\n## Preloaded files from team main\n\nThese files are already read from team main; use them directly without spending shell rounds re-reading unchanged files. Open them yourself only if you changed them or the task needs more context.\n\n%s", b.String())
}
