package integration

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ivolejon/neil/internal/gitutil"
	"github.com/ivolejon/neil/internal/sandbox"
	"github.com/ivolejon/neil/internal/store"
)

// MergeResult describes one completed merge so callers such as the finish
// command can publish an accurate patch summary and phase timings.
type MergeResult struct {
	Summary     string
	Commit      string
	Files       []string
	DurationMs  int64
	CheckMs     int64
	CheckCached bool
}

// Merge integrates an approved branch and returns its human-readable result.
func Merge(runDir, cwd, slot, account, branch string, peerReview bool, checks string) (string, error) {
	result, err := MergeWithResult(runDir, cwd, slot, account, branch, peerReview, checks)
	return result.Summary, err
}

// MergeWithResult is Merge with structured details about the committed tree.
func MergeWithResult(runDir, cwd, slot, account, branch string, peerReview bool, checks string) (MergeResult, error) {
	return MergeWithResultContext(context.Background(), runDir, cwd, slot, account, branch, peerReview, checks)
}

// MergeWithResultContext is MergeWithResult bound to a caller context so a
// background auto-merge stops promptly when its run is cancelled.
func MergeWithResultContext(parentCtx context.Context, runDir, cwd, slot, account, branch string, peerReview bool, checks string) (MergeResult, error) {
	return mergeWithResult(parentCtx, runDir, cwd, slot, account, branch, peerReview, checks, "", nil)
}

// MergeWithResultWithCache is MergeWithResultContext with the resolved,
// repository-scoped build cache directory exposed to checks via
// NEIL_BUILD_CACHE_DIR.
func MergeWithResultWithCache(parentCtx context.Context, runDir, cwd, slot, account, branch string, peerReview bool, checks, cacheDir string) (MergeResult, error) {
	return mergeWithResult(parentCtx, runDir, cwd, slot, account, branch, peerReview, checks, cacheDir, nil)
}

// MergeWithResultWithSandbox additionally runs configured checks inside the
// sandbox container when a sandbox runtime is provided.
func MergeWithResultWithSandbox(parentCtx context.Context, runDir, cwd, slot, account, branch string, peerReview bool, checks, cacheDir string, sb *sandbox.Runtime) (MergeResult, error) {
	return mergeWithResult(parentCtx, runDir, cwd, slot, account, branch, peerReview, checks, cacheDir, sb)
}

func mergeWithResult(parentCtx context.Context, runDir, cwd, slot, account, branch string, peerReview bool, checks, cacheDir string, sb *sandbox.Runtime) (MergeResult, error) {
	mergeStarted := time.Now()
	var result MergeResult
	runDir, err := filepath.Abs(runDir)
	if err != nil {
		return result, err
	}
	head, err := remoteHead(cwd, branch)
	if err != nil {
		return result, err
	}
	err = store.WithLockTimeout(runDir, "merge", 2*time.Minute, func() error {
		currentHead, err := remoteHead(cwd, branch)
		if err != nil {
			return err
		}
		if currentHead != head {
			return fmt.Errorf("branch %s moved while waiting for the merge lock; retry", branch)
		}
		if peerReview {
			events, err := readEvents(runDir)
			if err != nil {
				return err
			}
			if _, err := approvedRequest(events, branch, head); err != nil {
				return err
			}
		}
		checkout, err := os.MkdirTemp(runDir, "merge-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(checkout)

		if parentCtx == nil {
			parentCtx = context.Background()
		}
		ctx, cancel := context.WithTimeout(parentCtx, 6*time.Minute)
		defer cancel()
		team := store.RunPaths(runDir).TeamGit
		if _, err := gitutil.Run(ctx, runDir, "clone", "--quiet", "--branch", "main", "--", team, checkout); err != nil {
			return err
		}
		for _, cfg := range [][2]string{{"user.name", account}, {"user.email", account + "@neil.local"}, {"commit.gpgsign", "false"}} {
			if _, err := gitutil.Run(ctx, checkout, "config", cfg[0], cfg[1]); err != nil {
				return err
			}
		}
		mainBefore, err := gitutil.Run(ctx, checkout, "rev-parse", "HEAD")
		if err != nil {
			return err
		}
		mainBefore = strings.TrimSpace(mainBefore)
		ref := "refs/heads/" + branch
		if _, err := gitutil.Run(ctx, checkout, "fetch", "--quiet", "origin", ref); err != nil {
			return err
		}
		fetched, err := gitutil.Run(ctx, checkout, "rev-parse", "FETCH_HEAD")
		if err != nil {
			return err
		}
		if strings.TrimSpace(fetched) != head {
			return fmt.Errorf("branch %s moved while preparing the merge; retry", branch)
		}
		// Use the checked object ID, not a mutable branch name. The checkout
		// contains exactly the candidate that will be tested and pushed.
		if _, err := gitutil.Run(ctx, checkout, "merge", "--no-edit", head); err != nil {
			return fmt.Errorf("merge conflict for %s: %s", branch, diagnostic(err.Error()))
		}
		commit, err := gitutil.Run(ctx, checkout, "rev-parse", "HEAD")
		if err != nil {
			return err
		}
		commit = strings.TrimSpace(commit)
		filesOutput, err := gitutil.Run(ctx, checkout, "diff", "--name-only", mainBefore, commit, "--")
		if err != nil {
			return fmt.Errorf("read merged files for %s: %w", branch, err)
		}
		var files []string
		for _, line := range strings.Split(filesOutput, "\n") {
			if path := strings.TrimSpace(line); path != "" {
				files = append(files, path)
			}
		}
		treeOutput, err := gitutil.Run(ctx, checkout, "rev-parse", commit+"^{tree}")
		if err != nil {
			return fmt.Errorf("read merged tree for %s: %w", branch, err)
		}
		tree := strings.TrimSpace(treeOutput)
		checks = strings.TrimSpace(checks)
		var checkOutput string
		if checks != "" {
			cached, cacheErr := store.FindPassingCheck(runDir, tree, checks)
			if cacheErr != nil {
				return fmt.Errorf("read check cache for %s: %w", branch, cacheErr)
			}
			if cached != nil {
				result.CheckCached = true
				checkOutput = "checks passed (reused exact-tree result)"
			} else {
				checkStarted := time.Now()
				checkOutput, err = runChecksWithSandbox(ctx, sb, checkout, checks, cacheDir)
				result.CheckMs = time.Since(checkStarted).Milliseconds()
				if err != nil {
					return fmt.Errorf("checks failed for %s: %s", branch, diagnostic(err.Error()))
				}
				if err := store.AppendPassingCheck(runDir, store.CheckResult{Tree: tree, Head: commit, Agent: account, Checks: checks}); err != nil {
					return fmt.Errorf("record check result for %s: %w", branch, err)
				}
			}
		}
		// A reviewer may withdraw an approval during checks. Re-read under
		// the reviews lock and hold it through the push and merge event.
		if err := store.WithLock(runDir, "reviews", func() error {
			events, err := readEvents(runDir)
			if err != nil {
				return err
			}
			currentHead, err := remoteHead(checkout, branch)
			if err != nil {
				return err
			}
			if currentHead != head {
				return fmt.Errorf("branch %s head changed during merge; retry", branch)
			}
			var req event
			if peerReview {
				req, err = approvedRequest(events, branch, head)
				if err != nil {
					return err
				}
			}
			if _, err := gitutil.Run(ctx, checkout, "push", "--quiet", "--", team, commit+":refs/heads/main"); err != nil {
				return fmt.Errorf("could not advance main for %s: %s", branch, diagnostic(err.Error()))
			}
			if err := appendEvent(runDir, events, event{Kind: "merged", RequestID: req.ID, Branch: branch, Head: head, Commit: commit, MergedBySlot: slot, MergedByAccount: account}); err != nil {
				return err
			}
			if actor, ok := store.ActorFromIdentity(slot, account); ok {
				payload := map[string]any{
					"branch": branch, "commit": commit,
					"durationMs": time.Since(mergeStarted).Milliseconds(),
					"checkMs":    result.CheckMs,
				}
				if req.ID != "" {
					payload["reviewId"] = req.ID
				}
				if result.CheckCached {
					payload["checkCached"] = true
				}
				if _, err := store.AppendEvent(runDir, actor, "merge.completed", payload); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		result.Summary = fmt.Sprintf("merged %s (%s) into main", branch, commit)
		if checkOutput != "" {
			result.Summary += "\n" + checkOutput
		}
		result.Commit, result.Files = commit, files
		result.DurationMs = time.Since(mergeStarted).Milliseconds()
		return nil
	})
	return result, err
}

func diagnostic(s string) string {
	const limit = 2000
	if len(s) > limit {
		return s[len(s)-limit:]
	}
	return s
}

// BuildCacheEnv returns the environment entry exposing a resolved build cache
// directory to checks.
func BuildCacheEnv(cacheDir string) []string {
	return buildCacheEnv(cacheDir)
}

func buildCacheEnv(cacheDir string) []string {
	if strings.TrimSpace(cacheDir) == "" {
		return nil
	}
	return []string{"NEIL_BUILD_CACHE_DIR=" + cacheDir}
}

// RunChecks executes the configured check with the same bounded process-group
// semantics used by merge so agents can record an authoritative result.
func RunChecks(ctx context.Context, dir, checks string) (string, error) {
	return runChecks(ctx, dir, checks)
}

// RunChecksWithCache is RunChecks with NEIL_BUILD_CACHE_DIR set for the check.
func RunChecksWithCache(ctx context.Context, dir, checks, cacheDir string) (string, error) {
	return runChecks(ctx, dir, checks, buildCacheEnv(cacheDir)...)
}

// RunChecksWithSandbox runs the configured check inside the sandbox container
// when sb is non-nil, otherwise locally with the build cache exposed.
func RunChecksWithSandbox(ctx context.Context, sb *sandbox.Runtime, dir, checks, cacheDir string) (string, error) {
	return runChecksWithSandbox(ctx, sb, dir, checks, cacheDir)
}

func runChecksWithSandbox(ctx context.Context, sb *sandbox.Runtime, dir, checks, cacheDir string) (string, error) {
	if sb == nil {
		return runChecks(ctx, dir, checks, buildCacheEnv(cacheDir)...)
	}
	if checks == "" {
		return "", nil
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	output, err := sb.RunChecks(checkCtx, dir, checks, cacheDir)
	if err != nil {
		if checkCtx.Err() != nil {
			err = checkCtx.Err()
		}
		return "", fmt.Errorf("%w\n%s", err, diagnostic(strings.TrimSpace(output)))
	}
	return strings.TrimSpace(output), nil
}

// Keep checks in the worker's process group so the runner can kill their
// descendants too if the worker exceeds its turn timeout.
func runChecks(ctx context.Context, dir, checks string, extraEnv ...string) (string, error) {
	if checks == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", checks)
	cmd.Dir = dir
	baseEnv := gitutil.Env()
	filtered := baseEnv[:0]
	for _, entry := range baseEnv {
		if strings.HasPrefix(entry, "NEIL_BUILD_CACHE_DIR=") {
			continue
		}
		filtered = append(filtered, entry)
	}
	cmd.Env = append(filtered, "PWD="+dir)
	cmd.Env = append(cmd.Env, extraEnv...)
	cmd.WaitDelay = time.Second
	var stdout, stderr checkBuffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return "", fmt.Errorf("%w\n%s", err, diagnostic(strings.TrimSpace(stdout.buf.String()+"\n"+stderr.buf.String())))
	}
	return strings.TrimSpace(stdout.buf.String()), nil
}

type checkBuffer struct{ buf bytes.Buffer }

func (b *checkBuffer) Write(p []byte) (int, error) {
	const limit = 16 << 20
	if len(p) > limit-b.buf.Len() {
		return 0, fmt.Errorf("check output exceeded %d bytes", limit)
	}
	return b.buf.Write(p)
}
