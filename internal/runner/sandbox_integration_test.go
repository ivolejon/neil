package runner_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const runnerFakeDocker = `#!/bin/bash
set -eu
log() { printf '%s\n' "$*" >> "$CAPTURE_DIR/calls.log"; }
log "$@"
case "${1:-}" in
version)
  if [[ "$*" == *".Server.Platform.Name"* ]]; then echo 'Docker Desktop 4.93.0 (240920)'; else echo 29.0; fi
  exit 0;;
info) echo '["name=rootless"]'; exit 0;;
image) echo "linux|${FAKE_ARCH:-amd64}"; exit 0;;
ps) exit 0;;
network)
  case "${2:-}" in
  inspect) exit 1;;
  ls) exit 0;;
  create) echo netid; exit 0;;
  connect) exit 0;;
  rm) exit 0;;
  esac; exit 0;;
logs) echo "sandbox-proxy listening on :3128"; exit 0;;
inspect) if [ -f "$CAPTURE_DIR/proxy.started" ]; then echo true; exit 0; else exit 1; fi;;
rm) exit 0;;
run) ;;
*) exit 0;;
esac
shift
envfile=""; workdir=""; interactive=0; detached=0
while [ $# -gt 0 ]; do
  case "$1" in
    --rm|--init|--read-only) shift;;
    -i) interactive=1; shift;;
    -d) detached=1; shift;;
    --name|--label|--user|--tmpfs|--cap-drop|--security-opt|--pids-limit|--memory|--cpus|--network|--mount) shift 2;;
    --env-file) envfile="$2"; shift 2;;
    -w) workdir="$2"; shift 2;;
    *) break;;
  esac
done
image="$1"; shift
if [ "${1:-}" = "/bin/sh" ] && [ "${2:-}" = "-c" ] && [[ "${3:-}" == *"neil --version"* ]]; then
  echo "neil test"
  exit 0
fi
if [ "$detached" = 1 ]; then touch "$CAPTURE_DIR/proxy.started"; echo proxyid; exit 0; fi
if [ -n "$envfile" ]; then cp "$envfile" "$CAPTURE_DIR/last.env"; fi
envs=()
if [ -n "$envfile" ]; then
  while IFS= read -r line; do envs+=("$line"); done < "$envfile"
fi
cd "${workdir:-$PWD}"
exec env -i "${envs[@]}" PATH="${FAKE_PATH:-$PATH}" GORACE="${GORACE:-}" "$@"
`

func installFakeDocker(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	capture := filepath.Join(dir, "capture")
	bin := filepath.Join(dir, "bin")
	neilBin := filepath.Join(dir, "neil-bin")
	for _, d := range []string{capture, bin, neilBin} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(runnerFakeDocker), 0o700); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, filepath.Join(neilBin, "neil")); err != nil {
		t.Fatal(err)
	}
	arch := "amd64"
	if out, err := exec.Command("uname", "-m").Output(); err == nil {
		switch strings.TrimSpace(string(out)) {
		case "aarch64", "arm64":
			arch = "arm64"
		}
	}
	t.Setenv("CAPTURE_DIR", capture)
	t.Setenv("FAKE_ARCH", arch)
	t.Setenv("FAKE_PATH", neilBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return capture
}

func TestSandboxedAgentTurnAndInnerCLI(t *testing.T) {
	f := setup(t)
	capture := installFakeDocker(t)
	t.Setenv("HOST_SECRET", "must-not-leak")
	t.Setenv("MODEL_KEY", "key-123")
	dir, output, err := f.run(adapterFunctions+`
test "$NEIL_SANDBOX_INNER" = 1
test "$HOME" = /tmp
test -z "${HOST_SECRET:-}"
test "$MODEL_KEY" = key-123
make_branch single/work single.txt
neil check
neil merge single/work
neil retire --reason "single merged"
`, map[string]any{
		"maxAgents": 1, "maxTurnsPerAgent": 1, "peerReview": false, "output": legacyPatchOnly,
		"sandbox": map[string]any{"mode": "docker", "image": "ghcr.io/me/dev:test", "network": "none", "env": []string{"MODEL_KEY"}},
	})
	if !supportsSandboxFixtureHost() {
		assertSandboxRejected(t, capture, err)
		return
	}
	if err != nil {
		t.Fatalf("sandboxed run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	f.sourceUntouched()
	if got := read(t, dir, "implementation.patch"); !strings.Contains(got, "single.txt") {
		t.Fatalf("patch missing merged file:\n%s", got)
	}
	var record struct {
		Sandbox *struct {
			Mode             string `json:"mode"`
			Image            string `json:"image"`
			Network          string `json:"network"`
			BoundaryVerified bool   `json:"boundaryVerified"`
			NetworkVerified  bool   `json:"networkVerified"`
		} `json:"sandbox"`
		Status string `json:"status"`
	}
	data := []byte(read(t, dir, "run.json"))
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	if record.Status != "completed" || record.Sandbox == nil || record.Sandbox.Mode != "docker" || record.Sandbox.Image != "ghcr.io/me/dev:test" || record.Sandbox.Network != "none" || !record.Sandbox.BoundaryVerified || !record.Sandbox.NetworkVerified {
		t.Fatalf("unexpected sandbox record: %+v", record)
	}
	calls := read(t, capture, "calls.log")
	if !strings.Contains(calls, "--read-only") || !strings.Contains(calls, "--cap-drop ALL") || !strings.Contains(calls, "--security-opt no-new-privileges") || !strings.Contains(calls, "src="+dir+",dst="+dir) {
		t.Fatalf("docker run missing hardening or run mount:\n%s", calls)
	}
	envFile := read(t, capture, "last.env")
	for _, want := range []string{"NEIL_SANDBOX_INNER=1", "NEIL_RUN=" + dir, "NEIL_AGENT=agent-1", "MODEL_KEY=key-123", "HOME=/tmp"} {
		if !strings.Contains(envFile, want) {
			t.Errorf("container env missing %q:\n%s", want, envFile)
		}
	}
	if strings.Contains(envFile, "HOST_SECRET") || strings.Contains(envFile, "must-not-leak") {
		t.Fatalf("host secret leaked into container env:\n%s", envFile)
	}
	if strings.Contains(envFile, "PATH=") {
		t.Fatalf("host PATH leaked into container env:\n%s", envFile)
	}
}

func supportsSandboxFixtureHost() bool {
	return runtime.GOOS == "linux" || runtime.GOOS == "darwin" && runtime.GOARCH == "arm64"
}

func assertSandboxRejected(t *testing.T, capture string, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "not verified") {
		t.Fatalf("expected fail-closed platform error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(capture, "calls.log")); !os.IsNotExist(err) {
		t.Fatalf("unsupported sandbox should not contact Docker: %v", err)
	}
}

func TestSandboxTurnTimeoutFailsRunWithoutFallback(t *testing.T) {
	f := setup(t)
	capture := installFakeDocker(t)
	_, output, err := f.run(`
printf 'started\n' >&2
sleep 5
`, map[string]any{
		"maxAgents": 1, "maxTurnsPerAgent": 1, "peerReview": false, "timeoutSeconds": 1,
		"sandbox": map[string]any{"mode": "docker", "image": "img", "network": "none"},
	})
	if !supportsSandboxFixtureHost() {
		assertSandboxRejected(t, capture, err)
		return
	}
	if err == nil {
		t.Fatalf("expected timeout failure, output:\n%s", output)
	}
	if !strings.Contains(output, "timed out") && !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout diagnostic, err=%v output:\n%s", err, output)
	}
	// The fake docker reports the timeout through docker run, never by
	// silently executing the adapter locally on the host.
	if strings.Contains(output, "No such file") {
		t.Fatalf("unexpected local fallback error:\n%s", output)
	}
}
