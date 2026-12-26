package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/cli"
	"github.com/ivolejon/neil/internal/gitutil"
	"github.com/ivolejon/neil/internal/store"
)

func TestCheckCommandRunsOnceAndCachesExactTree(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "."},
		{"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "base"},
	} {
		if _, err := gitutil.Run(context.Background(), repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	runDir := filepath.Join(t.TempDir(), "run")
	if _, err := store.EnsureSharedLayout(runDir); err != nil {
		t.Fatal(err)
	}
	countPath := filepath.Join(t.TempDir(), "check-count")
	cacheEnvPath := filepath.Join(t.TempDir(), "check-cache-env")
	checks := `printf '%s' "$NEIL_BUILD_CACHE_DIR" > '` + cacheEnvPath + `'; printf x >> '` + countPath + `'; test -f file.txt`
	if err := os.WriteFile(filepath.Join(runDir, "run.json"), []byte(`{"initialAgents":1,"maxAgents":2,"peerReview":false,"checks":`+quoteJSON(checks)+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.OnboardAgent(runDir, "agent-1"); err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(t.TempDir(), "cache")
	env := map[string]string{"NEIL_RUN": runDir, "NEIL_AGENT": "agent-1", "NEIL_BUILD_CACHE_DIR": cacheDir}
	invoke := func() (string, error) {
		return cli.Main([]string{"check"}, func(key string) string { return env[key] }, repo)
	}
	if err := os.WriteFile(filepath.Join(repo, "untracked.txt"), []byte("dirty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(); err == nil || !strings.Contains(err.Error(), "clean working tree") {
		t.Fatalf("dirty check error = %v", err)
	}
	if err := os.Remove(filepath.Join(repo, "untracked.txt")); err != nil {
		t.Fatal(err)
	}
	out, err := invoke()
	if err != nil || !strings.Contains(out, "check passed for tree") {
		t.Fatalf("first check = %q, %v", out, err)
	}
	out, err = invoke()
	if err != nil || !strings.Contains(out, "check already passed for tree") {
		t.Fatalf("cached check = %q, %v", out, err)
	}
	if data, err := os.ReadFile(countPath); err != nil || string(data) != "x" {
		t.Fatalf("check count = %q, %v", data, err)
	}
	if data, err := os.ReadFile(cacheEnvPath); err != nil || string(data) != cacheDir {
		t.Fatalf("check cache env = %q, %v; want %q", data, err, cacheDir)
	}
}

func quoteJSON(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range value {
		switch r {
		case '\\', '"':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
