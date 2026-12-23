package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ivolejon/neil/internal/gitutil"
)

const runIDToken = "{runId}"

type outputConfig struct {
	branchTemplate      string
	patchPath           string
	legacyPatch         bool
	pullRequest         string
	pullRequestExplicit bool
}

func parseOutput(fields map[string]any) (outputConfig, error) {
	c := outputConfig{branchTemplate: "chore/" + runIDToken, pullRequest: "draft"}
	value, present := fields["output"]
	if !present {
		return c, nil
	}
	output, ok := value.(map[string]any)
	if !ok {
		return c, errors.New("output must be an object")
	}
	for key := range output {
		if key != "branch" && key != "patch" && key != "pullRequest" {
			return c, fmt.Errorf("unsupported output field %q", key)
		}
	}
	if value, present := output["branch"]; present {
		switch v := value.(type) {
		case string:
			if strings.ContainsAny(strings.ReplaceAll(v, runIDToken, ""), "{}") {
				return c, errors.New("output.branch supports only the {runId} placeholder")
			}
			typ, description, separated := strings.Cut(v, "/")
			if !separated || typ == "" || description == "" || strings.ContainsRune(v, '\x00') || strings.IndexFunc(typ, func(r rune) bool {
				return r < 'a' || r > 'z'
			}) >= 0 {
				return c, errors.New("output.branch must be <type>/<description> with a lowercase type (a-z)")
			}
			c.branchTemplate = v
		case bool:
			if v {
				return c, errors.New("output.branch must be a branch template or false")
			}
			c.branchTemplate = ""
		default:
			return c, errors.New("output.branch must be a branch template or false")
		}
	}
	if value, present := output["patch"]; present {
		switch v := value.(type) {
		case string:
			if v == "" || strings.ContainsRune(v, '\x00') {
				return c, errors.New("output.patch must be a nonempty path or a boolean")
			}
			c.patchPath = v
		case bool:
			c.legacyPatch = v
		default:
			return c, errors.New("output.patch must be a nonempty path or a boolean")
		}
	}
	if value, present := output["pullRequest"]; present {
		c.pullRequestExplicit = true
		switch v := value.(type) {
		case bool:
			if v {
				c.pullRequest = "draft"
			} else {
				c.pullRequest = ""
			}
		case string:
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "draft":
				c.pullRequest = "draft"
			case "ready", "open":
				c.pullRequest = "ready"
			case "none", "off", "false":
				c.pullRequest = ""
			default:
				return c, errors.New("output.pullRequest must be \"draft\", \"ready\" or false")
			}
		default:
			return c, errors.New("output.pullRequest must be \"draft\", \"ready\" or false")
		}
	}
	return c, nil
}

type runOutput struct {
	branch, patch, pullRequest string
}

func (c outputConfig) resolve(ctx context.Context, repo, dir string) (runOutput, error) {
	var output runOutput
	if c.branchTemplate != "" {
		output.branch = strings.ReplaceAll(c.branchTemplate, runIDToken, filepath.Base(dir))
		if _, err := gitutil.Run(ctx, repo, "check-ref-format", "refs/heads/"+output.branch); err != nil {
			return output, fmt.Errorf("invalid output.branch %q: %w", output.branch, err)
		}
	}
	if output.branch == "" && c.pullRequest != "" {
		if c.pullRequestExplicit {
			return output, errors.New("output.pullRequest requires an output branch")
		}
		// An explicitly disabled branch turns off the default draft PR too.
		output.pullRequest = ""
	} else {
		output.pullRequest = c.pullRequest
	}
	if c.legacyPatch {
		output.patch = filepath.Join(dir, "implementation.patch")
	} else if c.patchPath != "" {
		output.patch = c.patchPath
		if !filepath.IsAbs(output.patch) {
			output.patch = filepath.Join(repo, output.patch)
		}
		output.patch = filepath.Clean(output.patch)
	}
	return output, nil
}

func savePatch(ctx context.Context, team, patch, base, head string) error {
	tmp, err := os.CreateTemp(filepath.Dir(patch), ".implementation-*.patch")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Close(); err != nil {
		return err
	}
	if _, err := gitutil.Run(ctx, team, "diff", "--binary", "--full-index", "--no-ext-diff", "--no-textconv", "--output="+name, base, head, "--"); err != nil {
		return err
	}
	// Link the completed file into place atomically, without replacing an
	// existing destination (including a dangling symlink).
	return os.Link(name, patch)
}

func publishBranch(ctx, runCtx context.Context, repo, team, branch, head string) error {
	ref := "refs/heads/" + branch
	if err := context.Cause(runCtx); err != nil {
		return err
	}
	// No destination refspec: fetch just the objects needed for the exact
	// team tip, without touching any refs, FETCH_HEAD, or the working tree.
	if _, err := gitutil.RunLocal(ctx, repo, "fetch", "--quiet", "--no-tags", "--refmap=", "--no-write-fetch-head",
		"--no-recurse-submodules", "--no-auto-maintenance", "--no-write-commit-graph", "--no-prune", "--no-prune-tags", "--", team, head); err != nil {
		return fmt.Errorf("import team commit %s: %w", head, err)
	}
	worktrees, err := gitutil.Run(ctx, repo, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return err
	}
	for _, field := range strings.Split(worktrees, "\x00") {
		if field == "branch "+ref {
			return errors.New("branch is checked out (or unborn) in a target worktree")
		}
	}
	// update-ref treats a dangling symbolic ref as absent even with
	// --no-deref, so explicitly reject symbolic refs before the CAS.
	if _, err := gitutil.Run(ctx, repo, "symbolic-ref", "--quiet", "--no-recurse", ref); err == nil {
		return errors.New("branch already exists as a symbolic ref")
	} else {
		var status *exec.ExitError
		if !errors.As(err, &status) || status.ExitCode() != 1 {
			return err
		}
	}
	if err := context.Cause(runCtx); err != nil {
		return err
	}
	// An empty old value is Git's compare-and-create operation: a competing
	// normal ref creation cannot be overwritten.
	if _, err := gitutil.Run(ctx, repo, "update-ref", "--no-deref", "-m", "neil: publish result", ref, head, ""); err != nil {
		return fmt.Errorf("create local ref (must not already exist): %w", err)
	}
	return nil
}

// rollbackBranch removes only the unpublished result ref we just created. If
// another process moved it, checked it out, or replaced it with a symbolic ref,
// leave it untouched and report why cleanup could not be completed.
func rollbackBranch(ctx context.Context, repo, branch, head string) error {
	ref := "refs/heads/" + branch
	if _, err := gitutil.Run(ctx, repo, "symbolic-ref", "--quiet", "--no-recurse", ref); err == nil {
		return errors.New("branch is now a symbolic ref")
	} else {
		var status *exec.ExitError
		if !errors.As(err, &status) || status.ExitCode() != 1 {
			return err
		}
	}
	worktrees, err := gitutil.Run(ctx, repo, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return err
	}
	for _, field := range strings.Split(worktrees, "\x00") {
		if field == "branch "+ref {
			return errors.New("branch is checked out in a target worktree")
		}
	}
	if _, err := gitutil.Run(ctx, repo, "update-ref", "--no-deref", "-d", ref, head); err != nil {
		return fmt.Errorf("remove local ref (must still point at %s): %w", head, err)
	}
	return nil
}
