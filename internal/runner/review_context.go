package runner

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ivolejon/neil/internal/gitutil"
)

const maxReviewDiffBytes = 12 * 1024

// buildReviewDiffContext preloads a bounded diff from team main to the exact
// review head so reviewers can spend their turns judging and checking instead
// of rediscovering the same diff. Failures simply leave the historical prompt
// without preloaded context.
func buildReviewDiffContext(ctx context.Context, team, main, branch, head string) string {
	if team == "" || main == "" || head == "" || branch == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rangeSpec := main + "..." + head
	diff, truncated, err := gitutil.RunLimited(ctx, team, maxReviewDiffBytes,
		"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--unified=2", rangeSpec, "--")
	if err != nil {
		return ""
	}
	diff = strings.TrimSpace(diff)
	if diff == "" {
		return ""
	}
	stats, _, statErr := gitutil.RunLimited(ctx, team, 4096,
		"diff", "--stat", "--no-color", "--no-ext-diff", "--no-textconv", rangeSpec, "--")
	var b strings.Builder
	if statErr == nil && strings.TrimSpace(stats) != "" {
		b.WriteString(strings.TrimSpace(stats))
		b.WriteString("\n\n")
	}
	b.WriteString(diff)
	if truncated {
		b.WriteString("\n... diff truncated ...")
	}
	return fmt.Sprintf("- Branch: %s\n- Exact head: %s\n- Base: %s\n\n```diff\n%s\n```", branch, head, main, b.String())
}
