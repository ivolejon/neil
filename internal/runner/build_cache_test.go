package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/gitutil"
)

func TestBuildCacheConfigAndResolution(t *testing.T) {
	cfg, err := parseConfig([]byte(`{"agent":["test"],"buildCacheDir":"/tmp/neil-cache"}`))
	if err != nil || cfg.BuildCacheDir != "/tmp/neil-cache" {
		t.Fatalf("buildCacheDir config = %q, %v", cfg.BuildCacheDir, err)
	}
	if _, err := parseConfig([]byte(`{"agent":["test"],"buildCacheDir":123}`)); err == nil || !strings.Contains(err.Error(), "buildCacheDir must be a string") {
		t.Fatalf("invalid buildCacheDir error = %v", err)
	}
	if _, err := parseConfig([]byte(`{"agent":["test"],"buildCacheDir":"a\u0000b"}`)); err == nil || !strings.Contains(err.Error(), "buildCacheDir must be a string") {
		t.Fatalf("NUL buildCacheDir error = %v", err)
	}

	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	runDir := filepath.Join(base, "run")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveBuildCacheDir(repo, runDir, ""); err != nil || got != "" {
		t.Fatalf("empty cache dir = %q, %v", got, err)
	}
	alias := filepath.Join(base, "run-alias")
	if err := os.Symlink(runDir, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveBuildCacheDir(repo, alias, filepath.Join(runDir, "cache")); err == nil {
		t.Fatal("accepted a cache inside a symlinked run directory")
	}
	for _, bad := range []string{"relative/cache", filepath.Join(repo, "cache"), filepath.Join(runDir, "cache")} {
		if _, err := resolveBuildCacheDir(repo, runDir, bad); err == nil {
			t.Fatalf("unsafe buildCacheDir %q accepted", bad)
		}
	}
	root := filepath.Join(base, "cache")
	scoped, err := resolveBuildCacheDir(repo, runDir, root)
	if err != nil {
		t.Fatal(err)
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(scoped, canonicalRoot+string(filepath.Separator)) {
		t.Fatalf("scope %q is not under root %q", scoped, canonicalRoot)
	}
	info, err := os.Stat(scoped)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("scope dir mode = %v, %v", info, err)
	}
	again, err := resolveBuildCacheDir(repo, runDir, root)
	if err != nil || again != scoped {
		t.Fatalf("same repo scope changed: %q vs %q, %v", scoped, again, err)
	}
	otherRepo := filepath.Join(base, "other-repo")
	if err := os.MkdirAll(otherRepo, 0o700); err != nil {
		t.Fatal(err)
	}
	other, err := resolveBuildCacheDir(otherRepo, runDir, root)
	if err != nil || other == scoped {
		t.Fatalf("different repo reused scope: %q vs %q, %v", scoped, other, err)
	}
	// Two clones with the same canonical origin share one cross-run scope.
	for _, dir := range []string{repo, otherRepo} {
		if _, err := gitutil.Run(context.Background(), dir, "init", "-q"); err != nil {
			t.Fatal(err)
		}
		if _, err := gitutil.Run(context.Background(), dir, "remote", "add", "origin", filepath.Join(base, "upstream.git")); err != nil {
			t.Fatal(err)
		}
	}
	shared1, err := resolveBuildCacheDir(repo, runDir, root)
	if err != nil {
		t.Fatal(err)
	}
	shared2, err := resolveBuildCacheDir(otherRepo, runDir, root)
	if err != nil {
		t.Fatal(err)
	}
	if shared1 != shared2 {
		t.Fatalf("clones with same origin split cache scope: %q vs %q", shared1, shared2)
	}
	// A symlinked root that resolves into the repository is rejected.
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	rootLink := filepath.Join(base, "root-inside-repo")
	if err := os.Symlink(repo, rootLink); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveBuildCacheDir(repo, runDir, rootLink); err == nil {
		t.Fatal("buildCacheDir symlink into repository accepted")
	}
	// A group/world-writable cache root is rejected.
	unsafeRoot := filepath.Join(base, "world-writable")
	if err := os.Mkdir(unsafeRoot, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unsafeRoot, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveBuildCacheDir(repo, runDir, unsafeRoot); err == nil || !strings.Contains(err.Error(), "group or world writable") {
		t.Fatalf("world-writable root error = %v", err)
	}
	root2 := filepath.Join(base, "cache-symlink")
	scoped2, err := resolveBuildCacheDir(repo, runDir, root2)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(scoped2); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(base, "real-cache")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, scoped2); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveBuildCacheDir(repo, runDir, root2); err == nil {
		t.Fatal("symlinked scope directory accepted")
	}
}
