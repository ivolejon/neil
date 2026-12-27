package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ivolejon/neil/internal/gitutil"
	"github.com/ivolejon/neil/internal/store"
)

const realDockerVersion = "sandbox-boundary-test"

// TestRealDockerBoundary runs the production path against an actual Docker
// daemon. A failed probe is a failed test, not a skip.
func TestRealDockerBoundary(t *testing.T) {
	if os.Getenv("NEIL_DOCKER_TEST") != "1" {
		t.Skip("set NEIL_DOCKER_TEST=1 to run real Docker sandbox tests")
	}
	base := os.Getenv("NEIL_DOCKER_TEST_BASE")
	if base == "" {
		base = "golang:1.23.12-bookworm" // includes git, curl, and flock
	}
	if !imagePattern.MatchString(base) {
		t.Fatal("NEIL_DOCKER_TEST_BASE must be a Docker image reference")
	}
	contextDir := t.TempDir()
	buildNeil := func(goos, name string) {
		t.Helper()
		cmd := exec.Command("go", "build", "-ldflags", "-X main.version="+realDockerVersion, "-o", filepath.Join(contextDir, name), "../../cmd/neil")
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build Neil for %s/%s: %v\n%s", goos, runtime.GOARCH, err, out)
		}
	}
	buildNeil("linux", "neil-linux")
	worker := exec.Command("go", "test", "-c", "-o", filepath.Join(contextDir, "lock-worker"), ".")
	worker.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0")
	if out, err := worker.CombinedOutput(); err != nil {
		t.Fatalf("build Linux lock worker: %v\n%s", err, out)
	}
	writeRealFixture(t, filepath.Join(contextDir, "Dockerfile"), "FROM "+base+"\nCOPY neil-linux /usr/local/bin/neil\nCOPY lock-worker /usr/local/bin/lock-worker\nRUN command -v git && command -v curl && command -v flock\n")
	tag := "neil-sandbox-test:" + randomHex(4)
	dockerReal(t, 3*time.Minute, "build", "-q", "--platform", "linux/"+runtime.GOARCH, "-t", tag, contextDir)
	t.Cleanup(func() { dockerReal(t, 30*time.Second, "image", "rm", tag) })
	buildNeil(runtime.GOOS, "neil")
	t.Setenv("MODEL_TOKEN", "test-token")
	t.Setenv("HOST_ONLY_SECRET", "test-host-env")
	t.Setenv("NEIL_HOST_ONLY", "test-host-neil-env")
	repo := t.TempDir()
	hostSecret := filepath.Join(repo, "host-secret.txt")
	writeRealFixture(t, hostSecret, "test-host-file\n")
	cfg := Config{Mode: "docker", Image: tag, Network: "none", CPUs: 1, MemoryMB: 256, PidsLimit: 64, Env: []string{"MODEL_TOKEN"}}

	t.Run("doctor", func(t *testing.T) {
		data, err := json.Marshal(map[string]any{"sandbox": cfg})
		if err != nil {
			t.Fatal(err)
		}
		configPath := filepath.Join(repo, "neil.json")
		writeRealFixture(t, configPath, string(data))
		cmd := exec.Command(filepath.Join(contextDir, "neil"), "doctor")
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "NEIL_CONFIG="+configPath)
		out, err := cmd.CombinedOutput()
		t.Logf("%s", out)
		for _, want := range []string{"linux/" + runtime.GOARCH, "git and matching neil found"} {
			if err != nil || !strings.Contains(string(out), want) || strings.Contains(string(out), "[fail]") {
				t.Fatalf("doctor missing %q: %v", want, err)
			}
		}
	})

	t.Run("paths", func(t *testing.T) {
		type mountPath struct{ name, root string }
		paths := []mountPath{{"TMPDIR", os.TempDir()}}
		if runtime.GOOS == "darwin" {
			paths = append(paths, mountPath{"tmp", "/tmp"}, mountPath{"private-tmp", "/private/tmp"})
		}
		for _, path := range paths {
			t.Run(path.name, func(t *testing.T) {
				runDir, err := os.MkdirTemp(path.root, "neil-boundary-")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.RemoveAll(runDir) })
				t.Logf("same-path mount: %s", runDir)
				rt := realDockerRuntime(t, cfg, runDir, repo)
				t.Run("mount-and-ownership", func(t *testing.T) {
					writeRealFixture(t, filepath.Join(runDir, "host-marker"), "host\n")
					check := fmt.Sprintf(`set -eu
 test "$(pwd -P)" = %q
 test "$(cat host-marker)" = host
 test "$(id -u):$(id -g)" = %s
 umask 077; echo guest > guest-marker`, runDir, fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()))
					checkRealDocker(t, rt, runDir, check, "")
					assertRealOwner(t, filepath.Join(runDir, "guest-marker"))
				})
				t.Run("locks", func(t *testing.T) {
					if rt.desktop != "" {
						testRealDockerDirectoryLocks(t, rt)
					} else {
						testRealDockerFlock(t, rt)
					}
				})
			})
		}
	})

	t.Run("agent-and-checks", func(t *testing.T) {
		runDir, cacheDir := t.TempDir(), t.TempDir()
		rt := realDockerRuntime(t, cfg, runDir, repo)
		paths, err := store.EnsureSharedLayout(runDir)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.OnboardAgent(runDir, "agent-1"); err != nil {
			t.Fatal(err)
		}
		checkout := filepath.Join(runDir, "agents", "agent-1", "checkout")
		baseRepo := t.TempDir()
		git := func(dir string, args ...string) string {
			t.Helper()
			out, err := gitutil.Run(context.Background(), dir, args...)
			if err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
			return out
		}
		git(baseRepo, "init", "-q", "-b", "main")
		git(baseRepo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "base", "--allow-empty")
		git(runDir, "clone", "-q", "--bare", baseRepo, paths.TeamGit)
		git(runDir, "clone", "-q", paths.TeamGit, checkout)
		git(checkout, "config", "user.name", "agent-1")
		git(checkout, "config", "user.email", "agent-1@example.invalid")
		git(checkout, "config", "commit.gpgsign", "false")
		isolation := fmt.Sprintf(`test ! -e %q; test -z "${HOST_ONLY_SECRET+x}${NEIL_HOST_ONLY+x}"; test ! -S /var/run/docker.sock`, hostSecret)
		checks := "set -eu; " + isolation + `; test -s agent.txt; test "$(uname -s)" = Linux; test -n "$NEIL_BUILD_CACHE_DIR"; printf '%s\n' "$PWD" >> "$NEIL_BUILD_CACHE_DIR/checks"`
		data, err := json.Marshal(map[string]any{"sandbox": rt.Record(), "checks": checks, "initialAgents": 1, "peerReview": false})
		if err != nil {
			t.Fatal(err)
		}
		writeRealFixture(t, filepath.Join(runDir, "run.json"), string(data))
		script := "set -eu; " + isolation + `
 test "$MODEL_TOKEN" = test-token
 test "$NEIL_SANDBOX_INNER" = 1
 test "$NEIL_AGENT" = agent-1
 test "$(pwd -P)" = "$NEIL_RUN/agents/agent-1/checkout"
 git status --porcelain
 git checkout -qb agent-1/work
 umask 077; echo agent > agent.txt
 echo run > "$NEIL_RUN/agent-marker"
 git add agent.txt
 git commit -qm agent
 neil check
 # Change the tree so merge must run checks, rather than reuse neil check.
 echo merged >> agent.txt
 git commit -qam merge
 git push -q origin agent-1/work
 neil merge agent-1/work`
		logDir := realTurnDir(t, runDir)
		if err := rt.RunAdapter(context.Background(), []string{"/bin/sh", "-c", script}, 30*time.Second, checkout, runDir, "", "agent-1", "prompt", logDir, cacheDir); err != nil {
			t.Fatalf("agent: %v\nstdout: %s\nstderr: %s", err, mustRead(t, filepath.Join(logDir, "stdout.txt")), mustRead(t, filepath.Join(logDir, "stderr.txt")))
		}
		t.Logf("%s", mustRead(t, filepath.Join(logDir, "stdout.txt")))
		assertRealOwner(t, filepath.Join(checkout, "agent.txt"))
		assertRealOwner(t, filepath.Join(runDir, "agent-marker"))
		if got := git(paths.TeamGit, "show", "main:agent.txt"); !strings.Contains(got, "merged") {
			t.Fatalf("agent merge did not update main: %q", got)
		}
		// A different tree prevents the host CLI from reusing a passing check
		// written by the guest. The wrapper must actually run a container.
		writeRealFixture(t, filepath.Join(checkout, "host-check.txt"), "host checkout\n")
		git(checkout, "add", "host-check.txt")
		git(checkout, "commit", "-qm", "host check")
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, filepath.Join(contextDir, "neil"), "check")
		cmd.Dir = checkout
		cmd.Env = append(os.Environ(), "NEIL_RUN="+runDir, "NEIL_AGENT=agent-1", "NEIL_BUILD_CACHE_DIR="+cacheDir, "NEIL_SANDBOX_INNER=")
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "check passed for tree") {
			t.Fatalf("host CLI check: %v\n%s", err, out)
		}
		pathsChecked := strings.Fields(string(mustRead(t, filepath.Join(cacheDir, "checks"))))
		if len(pathsChecked) != 3 || pathsChecked[0] != checkout || !strings.HasPrefix(pathsChecked[1], filepath.Join(runDir, "merge-")) || pathsChecked[2] != checkout {
			t.Fatalf("expected inner check, inner merge check, and host-dispatched check: %q", pathsChecked)
		}
	})

	t.Run("network", func(t *testing.T) { testRealDockerNetwork(t, cfg, repo) })
	t.Run("cleanup", func(t *testing.T) {
		rt := realDockerRuntime(t, cfg, t.TempDir(), repo)
		for _, mode := range []string{"timeout", "cancel"} {
			t.Run(mode, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				logDir := realTurnDir(t, rt.runDir)
				marker := filepath.Join(logDir, "started")
				timeout := 5 * time.Second
				if mode == "cancel" {
					timeout = 30 * time.Second
				}
				done := make(chan error, 1)
				go func() {
					done <- rt.RunAdapter(ctx, []string{"/bin/sh", "-c", `touch "$1" && exec sleep 60`, "sh", marker}, timeout, rt.runDir, rt.runDir, "", "agent-1", "prompt", logDir, "")
				}()
				if mode == "cancel" {
					started := waitForRealFile(marker, 10*time.Second)
					cancel()
					if err := <-done; !started || !errors.Is(err, context.Canceled) {
						t.Fatalf("cancel: started=%v, err=%v", started, err)
					}
				} else if err := <-done; err == nil || !strings.Contains(err.Error(), "timed out") || !waitForRealFile(marker, 0) {
					t.Fatalf("expected a started container to time out: %v", err)
				}
				assertNoRealContainers(t, rt.runDir)
			})
		}
	})
}

func testRealDockerFlock(t *testing.T, rt *Runtime) {
	lock := filepath.Join(store.RunPaths(rt.runDir).Locks, "boundary.lock")
	guestTry := fmt.Sprintf("flock -n -E 42 %q true", lock)
	if err := store.WithLock(rt.runDir, "boundary", func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		out, err := rt.RunChecks(ctx, rt.runDir, guestTry, "")
		var status *exec.ExitError
		if !errors.As(err, &status) || status.ExitCode() != 42 {
			return fmt.Errorf("guest did not observe the host lock (wanted exit 42): %v %s", err, out)
		}
		return nil
	}); err != nil {
		t.Error(err)
	}
	checkRealDocker(t, rt, rt.runDir, guestTry, "") // guest can acquire after release

	ready, release := filepath.Join(rt.runDir, "lock-ready"), filepath.Join(rt.runDir, "lock-release")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		out, err := rt.RunChecks(ctx, rt.runDir, fmt.Sprintf(`flock %q sh -c 'touch "$1"; while [ ! -e "$2" ]; do sleep 0.05; done' sh %q %q`, lock, ready, release), "")
		if err != nil {
			err = fmt.Errorf("guest lock holder: %w: %s", err, out)
		}
		done <- err
	}()
	if !waitForRealFile(ready, 10*time.Second) {
		cancel()
		t.Fatalf("guest never acquired the lock: %v", <-done)
	}
	if err := store.WithLockTimeout(rt.runDir, "boundary", 300*time.Millisecond, func() error { return nil }); err == nil || !strings.Contains(err.Error(), "timed out waiting for boundary lock") {
		t.Errorf("host did not observe the guest lock: %v", err)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		cancel()
		<-done
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := store.WithLockTimeout(rt.runDir, "boundary", time.Second, func() error { return nil }); err != nil {
		t.Fatalf("host could not acquire after guest released: %v", err)
	}
}

func testRealDockerNetwork(t *testing.T, cfg Config, repo string) {
	const host = "example.com"
	// Use a positive control on ordinary bridge networking and the same IP in
	// the negative cases, so a DNS or remote service outage cannot pass them.
	ip := dockerReal(t, 20*time.Second, "run", "--rm", "--network", "bridge", cfg.Image, "curl", "-qfsS", "--noproxy", "*", "--ipv4", "--max-time", "10", "-o", "/dev/null", "-w", "%{remote_ip}", "https://"+host)
	if net.ParseIP(ip) == nil {
		t.Fatalf("bridge positive control did not return an IP: %q", ip)
	}
	direct := fmt.Sprintf(`curl -qfsS --noproxy '*' --max-time 5 --resolve %s:443:%s -o /dev/null https://%s`, host, ip, host)
	for _, network := range []string{"none", "allowlist"} {
		t.Run(network, func(t *testing.T) {
			cfg.Network = network
			if network == "allowlist" {
				cfg.AllowHosts = []string{host}
			}
			rt := realDockerRuntime(t, cfg, t.TempDir(), repo)
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			if err := rt.StartForRun(ctx); err != nil {
				t.Fatal(err)
			}
			defer func() {
				rt.Close()
				assertNoRealContainers(t, rt.runDir)
				if out := dockerReal(t, 10*time.Second, "network", "ls", "-q", "--filter", "label=neil.rundir="+rt.runDir); out != "" {
					t.Errorf("network not removed: %s", out)
				}
			}()
			if out, err := rt.RunChecks(ctx, rt.runDir, direct, ""); err == nil {
				t.Errorf("direct internet egress succeeded with %s: %s", network, out)
			} else if code := exitCode(err); code != 7 && code != 28 {
				t.Errorf("expected curl connection failure/timeout, got %v: %s", err, out)
			}
			if out, err := rt.RunChecks(ctx, rt.runDir, `timeout 5 getent ahostsv4 `+host, ""); err == nil {
				t.Errorf("external DNS resolved directly with %s: %s", network, out)
			} else if code := exitCode(err); code != 2 && code != 124 {
				t.Errorf("expected external DNS failure/timeout, got %v: %s", err, out)
			}
			if network == "none" {
				return
			}
			if out := dockerReal(t, 10*time.Second, "network", "inspect", "--format", "{{.Internal}}", rt.networkName()); out != "true" {
				t.Errorf("allowlist network is not internal: %q", out)
			}
			checkRealDocker(t, rt, rt.runDir, `curl -qfsS --max-time 15 -o /dev/null https://`+host, "")
			out, err := rt.RunChecks(ctx, rt.runDir, `curl -qfsS --max-time 10 -o /dev/null -w 'connect=%{http_connect}\n' https://blocked.invalid`, "")
			if err == nil || !strings.Contains(out, "connect=403") {
				t.Errorf("expected proxy CONNECT denial (403): %v %s", err, out)
			}
			for _, entry := range readBlocked(t, filepath.Join(rt.runDir, "shared", "sandbox-network.jsonl")) {
				if entry.Host == "blocked.invalid" && entry.Agent == "checks" && entry.Reason == "host not allowlisted" {
					t.Logf("proxy logged denial: %+v", entry)
					return
				}
			}
			t.Error("no matching denial recorded in sandbox-network.jsonl")
		})
	}
}

func realDockerRuntime(t *testing.T, cfg Config, runDir, repo string) *Runtime {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	rt, err := NewRuntime(ctx, cfg, runDir, repo, realDockerVersion, nil)
	if err != nil {
		t.Fatalf("sandbox runtime: %v", err)
	}
	return rt
}

func dockerReal(t *testing.T, timeout time.Duration, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func checkRealDocker(t *testing.T, rt *Runtime, dir, check, cache string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if out, err := rt.RunChecks(ctx, dir, check, cache); err != nil {
		t.Fatalf("container check %q: %v\n%s", check, err, out)
	}
}

func assertNoRealContainers(t *testing.T, runDir string) {
	t.Helper()
	if out := dockerReal(t, 10*time.Second, "ps", "-a", "-q", "--filter", "label=neil.run="+filepath.Base(runDir)); out != "" {
		dockerReal(t, 20*time.Second, append([]string{"rm", "-f"}, strings.Fields(out)...)...)
		t.Errorf("containers left behind: %s", out)
	}
}

func realTurnDir(t *testing.T, runDir string) string {
	t.Helper()
	path, err := os.MkdirTemp(runDir, "turn-")
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func writeRealFixture(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertRealOwner(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	owner := info.Sys().(*syscall.Stat_t)
	t.Logf("host ownership of %s: %d:%d %v", filepath.Base(path), owner.Uid, owner.Gid, info.Mode().Perm())
	if int(owner.Uid) != os.Getuid() || info.Mode().Perm() != 0o600 {
		t.Errorf("unexpected host owner or permissions: %d:%d %v", owner.Uid, owner.Gid, info.Mode().Perm())
	}
	if runtime.GOOS == "darwin" { // macOS inherits the file's group from its parent.
		parent, err := os.Stat(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if want := parent.Sys().(*syscall.Stat_t).Gid; owner.Gid != want {
			t.Errorf("unexpected host group: got %d, want parent group %d", owner.Gid, want)
		}
	}
}

func waitForRealFile(path string, duration time.Duration) bool {
	deadline := time.Now().Add(duration)
	for {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func exitCode(err error) int {
	var status *exec.ExitError
	if errors.As(err, &status) {
		return status.ExitCode()
	}
	return -1
}
