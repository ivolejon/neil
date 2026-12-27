package sandbox

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRealDockerBoundary exercises the real Docker isolation boundary. It is
// opt-in with NEIL_DOCKER_TEST=1 because it needs a reachable Docker daemon
// and either a cached or pullable base image. It is never part of the default
// go test ./... suite.
func TestRealDockerBoundary(t *testing.T) {
	if os.Getenv("NEIL_DOCKER_TEST") != "1" {
		t.Skip("set NEIL_DOCKER_TEST=1 to run real Docker sandbox tests")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Fatal("NEIL_DOCKER_TEST=1 requires the docker CLI on PATH")
	}
	base := os.Getenv("NEIL_DOCKER_TEST_BASE")
	if base == "" {
		base = "alpine:3.20"
	}
	contextDir := t.TempDir()
	dockerfile := `FROM ` + base + `
RUN apk add --no-cache git >/dev/null
RUN printf '#!/bin/sh\ncase "$1" in --version|version|-v) echo "neil test";; *) echo "fake neil";; esac\n' > /usr/local/bin/neil && chmod +x /usr/local/bin/neil
COPY adapter /usr/local/bin/adapter
RUN chmod +x /usr/local/bin/adapter
`
	if err := os.WriteFile(filepath.Join(contextDir, "Dockerfile"), []byte(dockerfile), 0o600); err != nil {
		t.Fatal(err)
	}
	adapter := "#!/bin/sh\nset -eu\nenv > env.txt\nprintf 'token=%s\\n' \"${MODEL_TOKEN:-missing}\" >> env.txt\n"
	if err := os.WriteFile(filepath.Join(contextDir, "adapter"), []byte(adapter), 0o700); err != nil {
		t.Fatal(err)
	}
	tag := "neil-sandbox-test:" + randomHex(4)
	buildCtx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(buildCtx, "docker", "build", "-q", "-t", tag, contextDir).CombinedOutput(); err != nil {
		t.Fatalf("build sandbox test image: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = exec.CommandContext(cleanupCtx, "docker", "rmi", "-f", tag).Run()
	})

	t.Setenv("MODEL_TOKEN", "secret-model-token")
	runDir := t.TempDir()
	checkout := filepath.Join(runDir, "agents", "agent-1", "checkout")
	logDir := filepath.Join(runDir, "turns", "agent-1", "t1")
	for _, d := range []string{checkout, logDir, filepath.Join(runDir, "shared")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	hostSecret := filepath.Join(t.TempDir(), "host-secret.txt")
	if err := os.WriteFile(hostSecret, []byte("host-only\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Mode: "docker", Image: tag, Network: "none", CPUs: 1, MemoryMB: 256, PidsLimit: 64,
		Env: []string{"MODEL_TOKEN"},
	}
	rt, err := NewRuntime(context.Background(), cfg, runDir, t.TempDir(), "test", nil)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	// Adapter runs isolated: explicit env arrives, host filesystem does not.
	adapterScript := `#!/bin/sh
set -eu
env > env.txt
test ! -e "` + hostSecret + `"
test -z "${HOST_ONLY_SECRET:-}"
exit 0
`
	adapterPath := filepath.Join(logDir, "adapter.sh")
	if err := os.WriteFile(adapterPath, []byte(adapterScript), 0o700); err != nil {
		t.Fatal(err)
	}
	// The adapter script itself must be inside the run directory so the
	// container can execute it; use the mounted checkout instead.
	if err := os.Rename(adapterPath, filepath.Join(checkout, "adapter.sh")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOST_ONLY_SECRET", "host-secret-value")
	if err := rt.RunAdapter(context.Background(), []string{"/bin/sh", filepath.Join(checkout, "adapter.sh")}, 20*time.Second, checkout, runDir, "", "agent-1", "prompt", logDir, ""); err != nil {
		stderr := string(mustRead(t, filepath.Join(logDir, "stderr.txt")))
		t.Fatalf("sandboxed adapter: %v\n%s", err, stderr)
	}
	envDump := string(mustRead(t, filepath.Join(checkout, "env.txt")))
	if !strings.Contains(envDump, "MODEL_TOKEN=secret-model-token") {
		t.Fatalf("explicit env missing inside container:\n%s", envDump)
	}
	if strings.Contains(envDump, "HOST_ONLY_SECRET") || strings.Contains(envDump, "host-secret-value") {
		t.Fatalf("host env leaked into container:\n%s", envDump)
	}

	// Checks run in the container, cannot see unmounted host files, and can
	// write to the mounted build cache.
	cacheDir := t.TempDir()
	if err := os.Chmod(cacheDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.RunChecks(context.Background(), checkout, `test ! -e "`+hostSecret+`" && echo marker > "$NEIL_BUILD_CACHE_DIR/marker"`, cacheDir); err != nil {
		t.Fatalf("sandboxed check: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "marker")); err != nil {
		t.Fatalf("build cache not shared with container: %v", err)
	}
	// No network route to the outer world.
	if out, err := rt.RunChecks(context.Background(), checkout, `wget -T 2 -q -O /dev/null http://1.1.1.1`, ""); err == nil {
		t.Fatalf("network none allowed egress:\n%s", out)
	}

	// A timed-out turn removes its container instead of leaving it running.
	timeoutLog := filepath.Join(runDir, "turns", "agent-1", "t2")
	if err := os.MkdirAll(timeoutLog, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := rt.RunAdapter(context.Background(), []string{"/bin/sleep", "30"}, 500*time.Millisecond, checkout, runDir, "", "agent-1", "prompt", timeoutLog, ""); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("timeout error = %v", err)
	}
	psCtx, psCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer psCancel()
	out, err := exec.CommandContext(psCtx, "docker", "ps", "-aq", "--filter", "label=neil.run="+filepath.Base(runDir)).Output()
	if err != nil {
		t.Fatalf("docker ps: %v", err)
	}
	if strings.TrimSpace(string(out)) != "" {
		t.Fatalf("containers left behind after timeout: %s", out)
	}
}
