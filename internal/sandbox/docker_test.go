package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

const fakeDockerScript = `#!/bin/bash
set -eu
log() { printf '%s\n' "$*" >> "$CAPTURE_DIR/calls.log"; }
log "$@"
case "${1:-}" in
version)
  if [[ "$*" == *".Server.Platform.Name"* ]]; then echo "${FAKE_DESKTOP_BUILD:-other}"; else echo 29.0; fi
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
  echo "neil ${FAKE_NEIL_VERSION:-test}"
  exit 0
fi
if [ "$detached" = 1 ]; then touch "$CAPTURE_DIR/proxy.started"; echo proxyid; exit 0; fi
printf '%s\n' "$image" > "$CAPTURE_DIR/last.image"
if [ -n "$envfile" ]; then cp "$envfile" "$CAPTURE_DIR/last.env"; fi
envs=()
if [ -n "$envfile" ]; then
  while IFS= read -r line; do envs+=("$line"); done < "$envfile"
fi
cd "${workdir:-$PWD}"
if [ "${1:-}" = "/bin/sh" ] && [ "${2:-}" = "-c" ]; then
  if [[ "${FAKE_LOCK_PROBE_FAIL:-}" == 1 && "$3" == *'test -f shared/locks/'* ]]; then exit 70; fi
  env -i "${envs[@]}" PATH="${FAKE_PATH:-$PATH}" sh -c "$3"
else
  env -i "${envs[@]}" PATH="${FAKE_PATH:-$PATH}" GORACE="${GORACE:-}" "$@"
fi
`

type fakeDockerEnv struct {
	t       *testing.T
	capture string
	bin     string
	script  string
}

func newFakeDocker(t *testing.T) fakeDockerEnv {
	t.Helper()
	dir := t.TempDir()
	capture := filepath.Join(dir, "capture")
	if err := os.MkdirAll(capture, 0o700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "docker")
	if err := os.WriteFile(script, []byte(fakeDockerScript), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CAPTURE_DIR", capture)
	t.Setenv("PATH", filepath.Dir(script)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_ARCH", archName())
	t.Setenv("FAKE_NEIL_VERSION", "test")
	t.Setenv("FAKE_PATH", os.Getenv("PATH"))
	return fakeDockerEnv{t: t, capture: capture, bin: script, script: script}
}

func archName() string {
	out, err := exec.Command("uname", "-m").Output()
	if err != nil {
		return "amd64"
	}
	switch strings.TrimSpace(string(out)) {
	case "x86_64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return strings.TrimSpace(string(out))
	}
}

func (f fakeDockerEnv) read(name string) string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.capture, name))
	if err != nil {
		return ""
	}
	return string(data)
}

func (f fakeDockerEnv) calls() string { return f.read("calls.log") }

func TestNewRuntimeProbesAndCleanup(t *testing.T) {
	f := newFakeDocker(t)
	configDir := t.TempDir()
	runDir := t.TempDir()
	repo := t.TempDir()
	cfg := Config{
		Mode: "docker", Image: "ghcr.io/me/dev@sha256:abc", Network: "none",
		CPUs: 2, MemoryMB: 1024, PidsLimit: 256,
		ReadOnlyMounts: []Mount{{Host: configDir, Container: "/config"}},
	}
	rt, err := newRuntime(context.Background(), cfg, runDir, repo, "test", nil, false)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	if rt == nil {
		t.Fatal("nil runtime")
	}
	if !strings.Contains(f.calls(), "image inspect") || !strings.Contains(f.calls(), "version --format") {
		t.Fatalf("expected probes, calls:\n%s", f.calls())
	}
	// Version mismatch fails closed.
	t.Setenv("FAKE_NEIL_VERSION", "other")
	if _, err := newRuntime(context.Background(), cfg, runDir, repo, "test", nil, false); err == nil || !strings.Contains(err.Error(), "provides \"neil other\"") {
		t.Fatalf("version mismatch error = %v", err)
	}
	t.Setenv("FAKE_NEIL_VERSION", "test")
	// Wrong architecture fails closed.
	t.Setenv("FAKE_ARCH", "arm64-other")
	if _, err := newRuntime(context.Background(), cfg, runDir, repo, "test", nil, false); err == nil || !strings.Contains(err.Error(), "linux/") {
		t.Fatalf("arch mismatch error = %v", err)
	}
	t.Setenv("FAKE_ARCH", archName())
}

func TestNewRuntimeMissingSandboxEnv(t *testing.T) {
	newFakeDocker(t)
	cfg := Config{Mode: "docker", Image: "img", Network: "none", CPUs: 1, MemoryMB: 128, PidsLimit: 16, Env: []string{"NEIL_TEST_UNSET_VAR"}}
	os.Unsetenv("NEIL_TEST_UNSET_VAR")
	if _, err := newRuntime(context.Background(), cfg, t.TempDir(), t.TempDir(), "test", nil, false); err == nil || !strings.Contains(err.Error(), "NEIL_TEST_UNSET_VAR is not set") {
		t.Fatalf("missing env error = %v", err)
	}
}

func TestUnsupportedPlatformFailsClosed(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("Linux is supported")
	}
	f := newFakeDocker(t)
	for _, network := range []string{"none", "allowlist", "bridge"} {
		cfg := Config{Mode: "docker", Image: "img", Network: network}
		if !desktopCandidate(runtime.GOOS, runtime.GOARCH, network) {
			if rt, err := NewRuntime(context.Background(), cfg, "", "", "test", nil); rt != nil || err == nil || !strings.Contains(err.Error(), "not verified") {
				t.Fatalf("NewRuntime for %s: %v, %v", network, rt, err)
			}
		}
		if rt, err := NewChecksRuntime(*cfg.Record(), ""); rt != nil || err == nil {
			t.Fatalf("NewChecksRuntime allowed unverified run %s: %v, %v", network, rt, err)
		}
	}
	if f.calls() != "" {
		t.Fatalf("unsupported sandbox contacted Docker: %s", f.calls())
	}
}

func TestDesktopRuntimeChecksBuildAndSharedLockBeforeVerification(t *testing.T) {
	f := newFakeDocker(t)
	cfg := Config{Mode: "docker", Image: "img", Network: "allowlist", CPUs: 1, MemoryMB: 128, PidsLimit: 16}
	runDir, repo := t.TempDir(), t.TempDir()
	if rt, err := newRuntime(context.Background(), cfg, runDir, repo, "test", nil, true); rt != nil || err == nil || !strings.Contains(err.Error(), "requires a verified Docker Desktop build") {
		t.Fatalf("unverified Docker Desktop result: %v, %v", rt, err)
	}
	if strings.Contains(f.calls(), "image inspect") || strings.Contains(f.calls(), "\nrun ") {
		t.Fatalf("unverified Docker Desktop should not start containers: %s", f.calls())
	}
	verified := verifiedDesktopBuilds[0]
	t.Setenv("FAKE_DESKTOP_BUILD", verified)
	rt, err := newRuntime(context.Background(), cfg, runDir, repo, "test", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if record := rt.Record(); !record.BoundaryVerified || !record.NetworkVerified || !record.DockerDesktopVerified || record.LockProtocol == "" || record.DockerDesktop != verified {
		t.Fatalf("unexpected runtime record: %+v", record)
	}
	if strings.Contains(f.calls(), "network create") || strings.Count(f.calls(), "--network none") != 3 {
		t.Fatalf("preflight should run two lock probes and the image probe without egress: %s", f.calls())
	}
	t.Setenv("FAKE_LOCK_PROBE_FAIL", "1")
	if rt, err := newRuntime(context.Background(), cfg, t.TempDir(), repo, "test", nil, true); rt != nil || err == nil || !strings.Contains(err.Error(), "failed the shared lock probe") {
		t.Fatalf("failed Desktop lock probe should not return a runtime: %v, %v", rt, err)
	}
}

func TestVerifiedDesktopBuildList(t *testing.T) {
	if !isVerifiedDesktopBuild("Docker Desktop 4.93.0 (240920)") {
		t.Fatal("4.93.0 (240920) must be a verified Desktop build")
	}
	for _, build := range []string{"", "Docker Desktop 4.94.0 (1)", "Docker Desktop 4.93.0", "docker desktop 4.93.0 (240920)"} {
		if isVerifiedDesktopBuild(build) {
			t.Errorf("expected %q to be unverified", build)
		}
	}
}

func TestUnverifiedDesktopOptInProbesButRecordsUnverified(t *testing.T) {
	f := newFakeDocker(t)
	build := "Docker Desktop 4.94.0 (999999)"
	t.Setenv("FAKE_DESKTOP_BUILD", build)
	cfg := Config{Mode: "docker", Image: "img", Network: "none", CPUs: 1, MemoryMB: 128, PidsLimit: 16}
	runDir, repo := t.TempDir(), t.TempDir()
	if rt, err := newRuntime(context.Background(), cfg, runDir, repo, "test", nil, true); rt != nil || err == nil || !strings.Contains(err.Error(), "allowUnverifiedDesktop") {
		t.Fatalf("unverified build without opt-in: %v, %v", rt, err)
	}
	cfg.AllowUnverifiedDesktop = true
	rt, err := newRuntime(context.Background(), cfg, runDir, repo, "test", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	record := rt.Record()
	if record.BoundaryVerified || record.NetworkVerified || record.DockerDesktopVerified || record.DockerDesktop != build || record.LockProtocol != store.DirectoryLockProtocol {
		t.Fatalf("unexpected unverified record: %+v", record)
	}
	if !strings.Contains(f.calls(), "image inspect") || strings.Count(f.calls(), "--network none") != 3 {
		t.Fatalf("unverified opt-in must still run image and lock probes: %s", f.calls())
	}
}

func TestBaseArgsHardeningAndMounts(t *testing.T) {
	f := newFakeDocker(t)
	runDir := t.TempDir()
	cfg := Config{Mode: "docker", Image: "img", Network: "bridge", CPUs: 3, MemoryMB: 2048, PidsLimit: 128}
	rt := &Runtime{cfg: cfg, runDir: runDir, dockerBin: f.bin, mounts: []Mount{{Host: "/host/config", Container: "/config"}}}
	args, err := rt.baseArgs(runSpec{name: "neil-x", agent: "agent-1", turn: "2", workdir: runDir, interactive: true, command: []string{"pi", "--print"}}, "/cache/dir", "/env/file")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"run --rm --init --name neil-x",
		"--label neil.managed=true", "--label neil.rundir=" + runDir, "--label neil.agent=agent-1", "--label neil.turn=2",
		"--user ", "--read-only", "--tmpfs /tmp:rw,exec,nosuid,size=256m,mode=1777",
		"--cap-drop ALL", "--security-opt no-new-privileges", "--pids-limit 128", "--memory 2048m", "--cpus 3",
		"--network bridge",
		"--mount type=bind,src=" + runDir + ",dst=" + runDir,
		"--mount type=bind,src=/cache/dir,dst=/cache/dir",
		"--mount type=bind,src=/host/config,dst=/config,readonly",
		"--env-file /env/file", "-i", "-w " + runDir,
		"img pi --print",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("args missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "docker.sock") {
		t.Fatalf("args must never mount a docker socket: %s", joined)
	}
	if _, err := rt.baseArgs(runSpec{name: "x", command: []string{"true"}}, "/cache,comma", ""); err == nil || !strings.Contains(err.Error(), "comma") {
		t.Fatalf("comma path error = %v", err)
	}
}

func TestRunAdapterContainerEnvStdinAndPrompt(t *testing.T) {
	f := newFakeDocker(t)
	t.Setenv("HOST_SECRET", "do-not-leak")
	t.Setenv("MODEL_KEY", "key-123")
	runDir := t.TempDir()
	binDir := t.TempDir()
	if err := os.Symlink("/bin/true", filepath.Join(binDir, "neil")); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Mode: "docker", Image: "img", Network: "none", CPUs: 1, MemoryMB: 512, PidsLimit: 64, Env: []string{"MODEL_KEY"}}
	rt := &Runtime{cfg: cfg, runDir: runDir, dockerBin: f.bin, env: map[string]string{"MODEL_KEY": "key-123"}}
	logDir := filepath.Join(runDir, "turns", "agent-1", "t1")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Adapter that records stdin and env, then exits 7 to check error mapping.
	agent := filepath.Join(runDir, "fake-agent")
	script := "#!/bin/sh\ncat > " + filepath.Join(logDir, "seen-prompt") + "\nenv > " + filepath.Join(logDir, "seen-env") + "\nexit 7\n"
	if err := os.WriteFile(agent, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	err := rt.RunAdapter(context.Background(), []string{agent}, 5*time.Second, runDir, runDir, binDir, "agent-1", "hello prompt", logDir, "/tmp/cache")
	if err == nil || !strings.Contains(err.Error(), "exited with 7") {
		t.Fatalf("RunAdapter error = %v", err)
	}
	if got := string(mustRead(t, filepath.Join(logDir, "seen-prompt"))); got != "hello prompt" {
		t.Fatalf("stdin prompt = %q", got)
	}
	seen := string(mustRead(t, filepath.Join(logDir, "seen-env")))
	envFile := f.read("last.env")
	for _, want := range []string{"HOME=/tmp", "NEIL_SANDBOX_INNER=1", "NEIL_RUN=" + runDir, "NEIL_AGENT=agent-1", "NEIL_BUILD_CACHE_DIR=/tmp/cache", "MODEL_KEY=key-123"} {
		if !strings.Contains(envFile, want) {
			t.Errorf("env file missing %q:\n%s", want, envFile)
		}
	}
	if strings.Contains(envFile, "HOST_SECRET") || strings.Contains(seen, "HOST_SECRET") {
		t.Fatalf("host secret leaked into container env:\n%s", envFile)
	}
	if strings.Contains(envFile, "PATH=") {
		t.Fatalf("host PATH must not be passed into the container:\n%s", envFile)
	}
	if _, err := os.Stat(filepath.Join(logDir, "container.env")); !os.IsNotExist(err) {
		t.Fatalf("container.env should be removed after the turn: %v", err)
	}
	if !strings.Contains(f.calls(), "run --rm --init") {
		t.Fatalf("expected docker run invocation:\n%s", f.calls())
	}
}

func TestRunAdapterPromptArgumentAndTimeout(t *testing.T) {
	f := newFakeDocker(t)
	runDir := t.TempDir()
	cfg := Config{Mode: "docker", Image: "img", Network: "none", CPUs: 1, MemoryMB: 512, PidsLimit: 64}
	rt := &Runtime{cfg: cfg, runDir: runDir, dockerBin: f.bin}
	logDir := filepath.Join(runDir, "turn")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := rt.RunAdapter(context.Background(), []string{"/bin/echo", "{prompt}"}, 5*time.Second, runDir, runDir, "", "agent-1", "arg prompt", logDir, ""); err != nil {
		t.Fatalf("RunAdapter: %v", err)
	}
	stdout := string(mustRead(t, filepath.Join(logDir, "stdout.txt")))
	if !strings.Contains(stdout, "arg prompt\n") {
		t.Fatalf("prompt argument not substituted, stdout=%q", stdout)
	}
	if strings.Contains(" "+f.calls()+" ", " -i ") {
		t.Fatalf("prompt argument mode must not attach stdin:\n%s", f.calls())
	}

	err := rt.RunAdapter(context.Background(), []string{"/bin/sleep", "30"}, 100*time.Millisecond, runDir, runDir, "", "agent-2", "x", logDir, "")
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("timeout error = %v", err)
	}
	if !strings.Contains(f.calls(), "rm -f") {
		t.Fatalf("timeout must remove the container:\n%s", f.calls())
	}
}

func TestRunChecksContainer(t *testing.T) {
	f := newFakeDocker(t)
	runDir := t.TempDir()
	work := filepath.Join(runDir, "checkout")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Mode: "docker", Image: "img", Network: "none", CPUs: 1, MemoryMB: 512, PidsLimit: 64}
	rt := &Runtime{cfg: cfg, runDir: runDir, dockerBin: f.bin}
	output, err := rt.RunChecks(context.Background(), work, `pwd && test "$NEIL_BUILD_CACHE_DIR" = /cache/x && echo ok`, "/cache/x")
	if err != nil {
		t.Fatalf("RunChecks: %v (output %q)", err, output)
	}
	if !strings.Contains(output, work) || !strings.Contains(output, "ok") {
		t.Fatalf("unexpected output %q", output)
	}
	envFile := f.read("last.env")
	for _, want := range []string{"HOME=/tmp", "PWD=" + work, "NEIL_BUILD_CACHE_DIR=/cache/x"} {
		if !strings.Contains(envFile, want) {
			t.Errorf("check env missing %q:\n%s", want, envFile)
		}
	}
	if strings.Contains(envFile, "NEIL_SANDBOX_INNER") {
		t.Errorf("check env should not mark an inner agent turn:\n%s", envFile)
	}
	if !strings.Contains(f.calls(), "--mount type=bind,src=/cache/x,dst=/cache/x") {
		t.Fatalf("build cache not mounted:\n%s", f.calls())
	}
	if _, err := rt.RunChecks(context.Background(), work, "echo boom >&2; exit 3", ""); err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("failing check error = %v", err)
	}
	if temp, _ := filepath.Glob(filepath.Join(runDir, ".sandbox-check-*.env")); len(temp) != 0 {
		t.Fatalf("temporary env files left behind: %v", temp)
	}
}

func TestAllowlistStartsProxyAndInjectsEnv(t *testing.T) {
	f := newFakeDocker(t)
	runDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(runDir, "shared"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Mode: "docker", Image: "img", Network: "allowlist", AllowHosts: []string{"api.anthropic.com"},
		CPUs: 1, MemoryMB: 512, PidsLimit: 64,
	}
	rt := &Runtime{cfg: cfg, runDir: runDir, dockerBin: f.bin}
	if err := rt.StartForRun(context.Background()); err != nil {
		t.Fatalf("StartForRun: %v", err)
	}
	defer rt.Close()
	proxyCfg, err := ReadProxyConfig(filepath.Join(runDir, "shared", "sandbox-net", "proxy.json"))
	if err != nil || proxyCfg.Token == "" || len(proxyCfg.AllowHosts) != 1 {
		t.Fatalf("proxy config = %+v, %v", proxyCfg, err)
	}
	if !strings.Contains(f.calls(), "network create --internal") || !strings.Contains(f.calls(), "network connect bridge") {
		t.Fatalf("allowlist network not created/connected:\n%s", f.calls())
	}
	if !strings.Contains(f.calls(), "sandbox-proxy --config") {
		t.Fatalf("proxy container not started:\n%s", f.calls())
	}
	env := rt.adapterEnv("agent-1", filepath.Join(runDir, "turn"), "")
	found := ""
	for _, entry := range env {
		if strings.HasPrefix(entry, "HTTPS_PROXY=") {
			found = entry
		}
	}
	if !strings.Contains(found, "agent-1:"+proxyCfg.Token+"@") || !strings.Contains(found, ":"+itoa(proxyPort)) {
		t.Fatalf("HTTPS_PROXY = %q", found)
	}
	rt.Close()
	if !strings.Contains(f.calls(), "network rm") {
		t.Fatalf("Close must remove the proxy network:\n%s", f.calls())
	}
}

func TestBlockedCount(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "shared"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "shared", "sandbox-network.jsonl")
	if err := os.WriteFile(path, []byte("{\"a\":1}\n{\"b\":2}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := BlockedCount(dir); got != 2 {
		t.Fatalf("BlockedCount = %d, want 2", got)
	}
	if got := BlockedCount(t.TempDir()); got != 0 {
		t.Fatalf("BlockedCount missing = %d", got)
	}
}

func itoa(n int) string {
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}
