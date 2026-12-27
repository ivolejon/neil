package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ivolejon/neil/internal/gitutil"
)

// resolveBuildCacheDir validates an explicit trusted cross-run cache root,
// scopes it per canonical repository path, and creates a private directory.
// It is opt-in: an empty setting keeps the historical run-local behavior.
func resolveBuildCacheDir(repo, runDir, configured string) (string, error) {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return "", nil
	}
	if configured == "~" || strings.HasPrefix(configured, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve buildCacheDir home: %w", err)
		}
		configured = filepath.Join(home, strings.TrimPrefix(configured, "~/"))
	}
	if !filepath.IsAbs(configured) {
		return "", fmt.Errorf("buildCacheDir must be an absolute path or start with ~/")
	}
	root := filepath.Clean(configured)
	canonicalRoot, err := canonicalPathAllowMissing(root)
	if err != nil {
		return "", fmt.Errorf("resolve buildCacheDir: %w", err)
	}
	root = canonicalRoot
	if isWithinPath(root, repo) {
		return "", fmt.Errorf("buildCacheDir must be outside the target repository")
	}
	if runDir != "" {
		canonicalRun, err := canonicalPathAllowMissing(runDir)
		if err != nil {
			return "", fmt.Errorf("resolve run directory for buildCacheDir: %w", err)
		}
		if isWithinPath(root, canonicalRun) {
			return "", fmt.Errorf("buildCacheDir must be outside the run directory")
		}
	}
	canonicalRepo := repo
	if resolved, err := filepath.EvalSymlinks(repo); err == nil {
		canonicalRepo = resolved
	}
	if isWithinPath(root, canonicalRepo) {
		return "", fmt.Errorf("buildCacheDir must be outside the target repository")
	}
	if info, err := os.Stat(root); err == nil {
		if !info.IsDir() {
			return "", fmt.Errorf("buildCacheDir %s must be a directory", root)
		}
		if info.Mode().Perm()&0o022 != 0 {
			return "", fmt.Errorf("buildCacheDir %s must not be group or world writable", root)
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("inspect buildCacheDir: %w", err)
	}
	identity := repositoryCacheIdentity(repo, canonicalRepo)
	sum := sha256.Sum256([]byte(identity))
	scope := filepath.Join(root, hex.EncodeToString(sum[:8]))
	if info, err := os.Lstat(scope); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", fmt.Errorf("buildCacheDir scope %s must be a real directory", scope)
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("inspect buildCacheDir scope: %w", err)
	}
	if err := os.MkdirAll(scope, 0o700); err != nil {
		return "", fmt.Errorf("create buildCacheDir scope: %w", err)
	}
	if err := os.Chmod(scope, 0o700); err != nil {
		return "", fmt.Errorf("secure buildCacheDir scope: %w", err)
	}
	return scope, nil
}

// repositoryCacheIdentity scopes a cross-run cache to one repository, not one
// checkout path. Local clones that share the same canonical origin share the
// cache; unrelated repositories never do. Remote credentials are hashed but
// never written to disk.
func repositoryCacheIdentity(repo, canonicalRepo string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := gitutil.Run(ctx, repo, "config", "--get", "remote.origin.url")
	if err != nil {
		return filepath.Clean(canonicalRepo)
	}
	origin := strings.TrimSpace(out)
	if origin == "" {
		return filepath.Clean(canonicalRepo)
	}
	if strings.Contains(origin, "://") || strings.HasPrefix(origin, "git@") || strings.Contains(origin, ":") && strings.Contains(origin, "@") {
		return origin
	}
	local := origin
	if !filepath.IsAbs(local) {
		local = filepath.Join(repo, local)
	}
	if resolved, err := filepath.EvalSymlinks(local); err == nil {
		local = resolved
	}
	return filepath.Clean(local)
}

// canonicalPathAllowMissing resolves symlinks in the longest existing prefix
// of path so a configured cache root cannot point into the repository through
// an existing symlink.
func canonicalPathAllowMissing(path string) (string, error) {
	path = filepath.Clean(path)
	current := path
	var tail []string
	for {
		info, err := os.Lstat(current)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				resolved, resolveErr := filepath.EvalSymlinks(current)
				if resolveErr != nil {
					return "", resolveErr
				}
				current = resolved
			} else if resolved, resolveErr := filepath.EvalSymlinks(current); resolveErr == nil {
				current = resolved
			}
			break
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		tail = append([]string{filepath.Base(current)}, tail...)
		current = parent
	}
	for _, part := range tail {
		current = filepath.Join(current, part)
	}
	return filepath.Clean(current), nil
}

func isWithinPath(path, parent string) bool {
	if path == "" || parent == "" {
		return false
	}
	path, parent = filepath.Clean(path), filepath.Clean(parent)
	rel, err := filepath.Rel(parent, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
