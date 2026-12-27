package integration

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/sandbox"
)

const integrationFakeDocker = `#!/bin/bash
set -eu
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
envs=()
if [ -n "$envfile" ]; then
  cat "$envfile" > "$CAPTURE_DIR/last.env"
  while IFS= read -r line; do envs+=("$line"); done < "$envfile"
fi
cd "${workdir:-$PWD}"
env -i "${envs[@]}" PATH="${FAKE_PATH:-$PATH}" "$@"
`

func TestRunChecksWithSandboxUsesContainer(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(integrationFakeDocker), 0o700); err != nil {
		t.Fatal(err)
	}
	capture := t.TempDir()
	t.Setenv("CAPTURE_DIR", capture)
	t.Setenv("FAKE_PATH", os.Getenv("PATH"))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	runDir := t.TempDir()
	work := filepath.Join(runDir, "merge-checkout")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	rt := sandbox.NewChecksRuntime(sandbox.Config{
		Mode: "docker", Image: "img", Network: "none", CPUs: 1, MemoryMB: 256, PidsLimit: 64,
	}, runDir)
	if runtime.GOOS != "linux" {
		if rt != nil {
			t.Fatal("unexpected checks runtime on unsupported platform")
		}
		return // the CLI tests assert that a rejected runtime cannot fall back to host checks
	}
	if rt == nil {
		t.Fatal("expected a checks runtime")
	}
	out, err := RunChecksWithSandbox(context.Background(), rt, work, `pwd; echo cache=$NEIL_BUILD_CACHE_DIR`, "/cache/here")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, work) || !strings.Contains(out, "cache=/cache/here") {
		t.Fatalf("unexpected output %q", out)
	}
	envFile, err := os.ReadFile(filepath.Join(capture, "last.env"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(envFile), "HOME=/tmp") || !strings.Contains(string(envFile), "PWD="+work) {
		t.Fatalf("check env = %s", envFile)
	}
	if _, err := RunChecksWithSandbox(context.Background(), rt, work, "echo failure >&2; exit 4", ""); err == nil || !strings.Contains(err.Error(), "exit status 4") || !strings.Contains(err.Error(), "failure") {
		t.Fatalf("failing sandboxed check = %v", err)
	}
}
