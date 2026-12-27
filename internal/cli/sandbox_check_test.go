package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/cli"
	"github.com/ivolejon/neil/internal/gitutil"
	"github.com/ivolejon/neil/internal/store"
)

const cliFakeDocker = `#!/bin/bash
set -eu
log() { printf '%s\n' "$*" >> "$CAPTURE_DIR/calls.log"; }
log "$@"
case "${1:-}" in
version) echo 29.0; exit 0;;
run) ;;
*) exit 0;;
esac
shift
envfile=""; workdir=""
while [ $# -gt 0 ]; do
  case "$1" in
    --rm|--init|--read-only) shift;;
    --name|--label|--user|--tmpfs|--cap-drop|--security-opt|--pids-limit|--memory|--cpus|--network|--mount) shift 2;;
    --env-file) envfile="$2"; shift 2;;
    -w) workdir="$2"; shift 2;;
    *) break;;
  esac
done
image="$1"; shift
if [ -n "$envfile" ]; then cat "$envfile" > "$CAPTURE_DIR/last.env"; fi
envs=()
if [ -n "$envfile" ]; then
  while IFS= read -r line; do envs+=("$line"); done < "$envfile"
fi
cd "${workdir:-$PWD}"
env -i "${envs[@]}" PATH="${FAKE_PATH:-$PATH}" "$@"
`

func TestHostCLIWrapsChecksInRecordedSandboxUnlessInner(t *testing.T) {
	capture := t.TempDir()
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(cliFakeDocker), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CAPTURE_DIR", capture)
	t.Setenv("FAKE_PATH", os.Getenv("PATH"))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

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
	prepare := func() string {
		runDir := filepath.Join(t.TempDir(), "run")
		if _, err := store.EnsureSharedLayout(runDir); err != nil {
			t.Fatal(err)
		}
		config := `{"initialAgents":1,"maxAgents":2,"peerReview":false,"checks":"test -f file.txt",
			"sandbox":{"mode":"docker","image":"img","network":"none","cpus":1,"memoryMb":256,"pidsLimit":64}}`
		if err := os.WriteFile(filepath.Join(runDir, "run.json"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := store.OnboardAgent(runDir, "agent-1"); err != nil {
			t.Fatal(err)
		}
		return runDir
	}

	// Host-side check must run inside the sandbox recorded in run.json.
	runDir := prepare()
	env := map[string]string{"NEIL_RUN": runDir, "NEIL_AGENT": "agent-1"}
	out, err := cli.Main([]string{"check"}, func(key string) string { return env[key] }, repo)
	if runtime.GOOS != "linux" {
		if err == nil || !strings.Contains(err.Error(), "only verified on Linux") {
			t.Fatalf("host must reject sandboxed check, got %q, %v", out, err)
		}
		if _, err := os.Stat(filepath.Join(capture, "calls.log")); !os.IsNotExist(err) {
			t.Fatalf("unsupported sandbox should not contact Docker: %v", err)
		}
	} else {
		if err != nil || !strings.Contains(out, "check passed for tree") {
			t.Fatalf("sandboxed check = %q, %v", out, err)
		}
		calls, err := os.ReadFile(filepath.Join(capture, "calls.log"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(calls), "--network none") || !strings.Contains(string(calls), "--read-only") || !strings.Contains(string(calls), "--cap-drop ALL") {
			t.Fatalf("host check did not use hardening flags:\n%s", calls)
		}
		envFile, _ := os.ReadFile(filepath.Join(capture, "last.env"))
		if strings.Contains(string(envFile), "NEIL_SANDBOX_INNER") {
			t.Fatalf("host check env must not mark an inner agent turn:\n%s", envFile)
		}
	}

	// Inside the container (NEIL_SANDBOX_INNER=1) checks run natively and
	// must not spawn another Docker container.
	runDir = prepare()
	os.Remove(filepath.Join(capture, "calls.log"))
	env = map[string]string{"NEIL_RUN": runDir, "NEIL_AGENT": "agent-1", "NEIL_SANDBOX_INNER": "1"}
	out, err = cli.Main([]string{"check"}, func(key string) string { return env[key] }, repo)
	if err != nil || !strings.Contains(out, "check passed for tree") {
		t.Fatalf("inner check = %q, %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(capture, "calls.log")); !os.IsNotExist(err) {
		data, _ := os.ReadFile(filepath.Join(capture, "calls.log"))
		t.Fatalf("inner check must not call docker:\n%s", data)
	}
}
