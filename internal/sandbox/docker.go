package sandbox

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	proxyPort        = 3128
	containerEnvFile = "container.env"
	checkOutputLimit = 16 << 20
)

// Runtime executes adapters and checks in Docker containers for one run.
type Runtime struct {
	cfg       Config
	runDir    string
	repo      string
	version   string
	dockerBin string
	hash      string
	mounts    []Mount
	env       map[string]string

	proxyToken      string
	ownsAllowlist   bool
	desktop         string // Docker Desktop build in use, empty on the Linux baseline
	desktopVerified bool   // true only for a build in verifiedDesktopBuilds
	reopened        bool   // host CLI reconstructed this runtime from run.json
}

// NewRuntime validates the sandbox configuration against the host, verifies
// that Docker and the image are usable, and returns the runtime. A nil runtime
// means sandboxing is off.
func NewRuntime(ctx context.Context, cfg Config, runDir, repo, version string, logf func(string, ...any)) (*Runtime, error) {
	if !cfg.Enabled() {
		return nil, nil
	}
	if platformSupport(runtime.GOOS, cfg.Network).supported {
		return newRuntime(ctx, cfg, runDir, repo, version, logf, false)
	}
	if desktopCandidate(runtime.GOOS, runtime.GOARCH, cfg.Network) {
		return newRuntime(ctx, cfg, runDir, repo, version, logf, true)
	}
	return nil, unsupportedPlatform(cfg.Network)
}

// newRuntime is also exercised by platform-independent tests with a fake CLI.
func newRuntime(ctx context.Context, cfg Config, runDir, repo, version string, logf func(string, ...any), desktop bool) (*Runtime, error) {
	mounts, err := cfg.Resolve(runDir, repo)
	if err != nil {
		return nil, err
	}
	env, err := cfg.ResolveEnv(os.LookupEnv)
	if err != nil {
		return nil, err
	}
	bin, err := exec.LookPath("docker")
	if err != nil {
		return nil, fmt.Errorf("sandbox.mode \"docker\" requires the docker CLI on PATH: %w", err)
	}
	r := &Runtime{cfg: cfg, runDir: runDir, repo: repo, version: version, dockerBin: bin, mounts: mounts, env: env}
	absRun, err := filepath.Abs(runDir)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(absRun))
	r.hash = hex.EncodeToString(sum[:4])
	probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := r.docker(probeCtx, "version", "--format", "{{.Server.Version}}"); err != nil {
		return nil, fmt.Errorf("sandbox.mode \"docker\" requires a reachable Docker daemon: %w", err)
	}
	var desktopBuild string
	desktopVerified := false
	if desktop {
		build, err := r.daemonDesktopBuild(probeCtx)
		if err != nil {
			return nil, err
		}
		desktopVerified = isVerifiedDesktopBuild(build)
		if !desktopVerified && !cfg.AllowUnverifiedDesktop {
			return nil, unverifiedDesktopError(build)
		}
		desktopBuild = build
	}
	inspectCtx, inspectCancel := context.WithTimeout(ctx, 30*time.Second)
	defer inspectCancel()
	info, err := r.docker(inspectCtx, "image", "inspect", "--format", "{{.Os}}|{{.Architecture}}", cfg.Image)
	if err != nil {
		return nil, fmt.Errorf("sandbox image %q is not available locally; pull it first (Neil never pulls images): %w: %s", cfg.Image, err, strings.TrimSpace(info))
	}
	osArch := strings.Split(strings.TrimSpace(info), "|")
	if len(osArch) != 2 || osArch[0] != "linux" || osArch[1] != runtime.GOARCH {
		return nil, fmt.Errorf("sandbox image %q must be a linux/%s image for this host, got %q", cfg.Image, runtime.GOARCH, strings.TrimSpace(info))
	}
	if err := r.probeImage(ctx); err != nil {
		return nil, err
	}
	if desktop {
		if err := r.verifyDesktopLocks(ctx); err != nil {
			return nil, err
		}
		r.desktop = desktopBuild
		r.desktopVerified = desktopVerified
	}
	r.cleanupOrphans(ctx, logf)
	return r, nil
}

// NewChecksRuntime constructs the host-side check runtime from run.json.
// A Darwin CLI must not reuse an old Linux-only or failed sandbox record.
func NewChecksRuntime(record Record, runDir string) (*Runtime, error) {
	cfg := Config{Mode: record.Mode, Image: record.Image, Network: record.Network,
		CPUs: record.CPUs, MemoryMB: record.MemoryMB, PidsLimit: record.PidsLimit, AllowHosts: record.AllowHosts}
	if !cfg.Enabled() {
		return nil, nil
	}
	r := &Runtime{cfg: cfg, runDir: runDir, reopened: true}
	if runtime.GOOS != "linux" || record.DockerDesktop != "" || record.LockProtocol != "" {
		if err := r.validateDesktopRecord(record); err != nil {
			return nil, err
		}
	} else if !platformSupport(runtime.GOOS, cfg.Network).supported {
		return nil, unsupportedPlatform(cfg.Network)
	}
	absRun, err := filepath.Abs(runDir)
	if err != nil {
		absRun = runDir
	}
	sum := sha256.Sum256([]byte(absRun))
	r.hash = hex.EncodeToString(sum[:4])
	if bin, err := exec.LookPath("docker"); err == nil {
		r.dockerBin = bin
	}
	return r, nil
}

func (r *Runtime) proxyName() string { return "neil-" + r.hash + "-proxy" }
func (r *Runtime) networkName() string {
	return "neil-" + r.hash + "-net"
}

func (r *Runtime) containerName(kind string) string {
	return "neil-" + r.hash + "-" + sanitizeName(kind) + "-" + randomHex(4)
}

func sanitizeName(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "x"
	}
	return b.String()
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "00000000"
	}
	return hex.EncodeToString(buf)
}

// docker runs the docker CLI with a bounded output buffer.
func (r *Runtime) docker(ctx context.Context, args ...string) (string, error) {
	if r.dockerBin == "" {
		return "", errors.New("docker CLI is not available on PATH")
	}
	cmd := exec.CommandContext(ctx, r.dockerBin, args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	return out.String(), err
}

func (r *Runtime) probeImage(ctx context.Context) error {
	probeCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	script := `command -v git >/dev/null 2>&1 || { echo "missing git" >&2; exit 41; }; command -v neil >/dev/null 2>&1 || { echo "missing neil" >&2; exit 42; }; neil --version`
	args := []string{
		"run", "--rm", "--network", "none", "--read-only",
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--pids-limit", "64", "--memory", "256m", "--cpus", "1",
		"--tmpfs", "/tmp:rw,exec,nosuid,size=64m,mode=1777",
		r.cfg.Image, "/bin/sh", "-c", script,
	}
	cmd := exec.CommandContext(probeCtx, r.dockerBin, args...)
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	output := strings.TrimSpace(out.String())
	if err != nil {
		return fmt.Errorf("sandbox image %q failed its probe (it must provide /bin/sh, git and neil): %v: %s", r.cfg.Image, err, output)
	}
	lines := strings.Split(output, "\n")
	actual := strings.TrimSpace(lines[len(lines)-1])
	expected := "neil " + strings.TrimSpace(r.version)
	if actual != expected {
		return fmt.Errorf("sandbox image %q provides %q, expected %q; install the matching neil build in the image", r.cfg.Image, actual, expected)
	}
	return nil
}

// cleanupOrphans removes containers and networks from this or earlier Neil
// runs whose run directory no longer exists. Best effort by design.
func (r *Runtime) cleanupOrphans(ctx context.Context, logf func(string, ...any)) {
	if r.dockerBin == "" || ctx.Err() != nil {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if out, err := r.docker(cleanupCtx, "ps", "-aq", "--filter", "label=neil.managed=true", "--format", `{{.ID}} {{.Label "neil.rundir"}}`); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			id, dir, _ := strings.Cut(strings.TrimSpace(line), " ")
			if id == "" {
				continue
			}
			if _, err := os.Stat(dir); err == nil && filepath.Clean(dir) != filepath.Clean(r.runDir) {
				continue
			}
			if _, err := r.docker(cleanupCtx, "rm", "-f", id); err != nil && logf != nil {
				logf("Sandbox: could not remove stale container %s: %v\n", id, err)
			}
		}
	}
	if out, err := r.docker(cleanupCtx, "network", "ls", "-q", "--filter", "label=neil.managed=true"); err == nil {
		for _, id := range strings.Fields(out) {
			dir, err := r.docker(cleanupCtx, "network", "inspect", "--format", `{{index .Labels "neil.rundir"}}`, id)
			if err != nil {
				continue
			}
			dir = strings.TrimSpace(dir)
			if _, err := os.Stat(dir); err == nil && filepath.Clean(dir) != filepath.Clean(r.runDir) {
				continue
			}
			if _, err := r.docker(cleanupCtx, "network", "rm", id); err != nil && logf != nil {
				logf("Sandbox: could not remove stale network %s: %v\n", id, err)
			}
		}
	}
}

// StartForRun prepares the per-run allowlist network and proxy when needed.
func (r *Runtime) StartForRun(ctx context.Context) error {
	if r == nil || !r.cfg.Enabled() || r.cfg.Network != "allowlist" {
		return nil
	}
	if _, err := r.startAllowlist(ctx); err != nil {
		return err
	}
	r.ownsAllowlist = true
	return nil
}

// Close removes any allowlist proxy and network owned by this runtime.
func (r *Runtime) Close() {
	if r == nil || !r.ownsAllowlist {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r.stopAllowlist(ctx)
	r.ownsAllowlist = false
}

func (r *Runtime) startAllowlist(ctx context.Context) (created bool, err error) {
	if r.dockerBin == "" {
		return false, errors.New("docker CLI is not available on PATH")
	}
	shared := filepath.Join(r.runDir, "shared")
	netDir := filepath.Join(shared, "sandbox-net")
	if err := os.MkdirAll(netDir, 0o700); err != nil {
		return false, err
	}
	configPath := filepath.Join(netDir, "proxy.json")
	logPath := filepath.Join(shared, "sandbox-network.jsonl")
	if existing, err := ReadProxyConfig(configPath); err == nil && existing.Token != "" {
		r.proxyToken = existing.Token
	} else if r.proxyToken == "" {
		r.proxyToken = randomHex(16)
	}
	cfg := ProxyConfig{Listen: fmt.Sprintf(":%d", proxyPort), LogPath: logPath, Token: r.proxyToken, AllowHosts: r.cfg.AllowHosts}
	if err := WriteProxyConfig(configPath, cfg); err != nil {
		return false, err
	}
	netCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := r.docker(netCtx, "network", "inspect", r.networkName()); err != nil {
		if out, err := r.docker(netCtx, "network", "create", "--internal",
			"--label", "neil.managed=true", "--label", "neil.rundir="+r.runDir, r.networkName()); err != nil {
			return false, fmt.Errorf("create sandbox network: %v: %s", err, strings.TrimSpace(out))
		}
	}
	if state, err := r.docker(netCtx, "inspect", "--format", "{{.State.Running}}", r.proxyName()); err == nil && strings.TrimSpace(state) == "true" {
		return false, nil
	}
	_, _ = r.docker(netCtx, "rm", "-f", r.proxyName())
	args := []string{
		"run", "-d", "--rm", "--name", r.proxyName(),
		"--label", "neil.managed=true", "--label", "neil.rundir=" + r.runDir, "--label", "neil.run=" + filepath.Base(r.runDir),
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"--read-only", "--tmpfs", "/tmp:rw,exec,nosuid,size=64m,mode=1777",
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--pids-limit", "128", "--memory", "256m", "--cpus", "1",
		"--network", r.networkName(),
		"--mount", "type=bind,src=" + r.runDir + ",dst=" + r.runDir,
		"-w", r.runDir, r.cfg.Image,
		"neil", "sandbox-proxy", "--config", configPath,
	}
	if out, err := r.docker(netCtx, args...); err != nil {
		return false, fmt.Errorf("start sandbox proxy: %v: %s", err, strings.TrimSpace(out))
	}
	if out, err := r.docker(netCtx, "network", "connect", "bridge", r.proxyName()); err != nil && !strings.Contains(strings.ToLower(out), "already exists") {
		_ = r.stopAllowlist(netCtx)
		return false, fmt.Errorf("connect sandbox proxy to bridge network: %v: %s", err, strings.TrimSpace(out))
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		logs, _ := r.docker(netCtx, "logs", r.proxyName())
		if strings.Contains(logs, "sandbox-proxy listening") {
			return true, nil
		}
		state, stateErr := r.docker(netCtx, "inspect", "--format", "{{.State.Running}}", r.proxyName())
		if stateErr == nil && strings.TrimSpace(state) != "true" {
			_ = r.stopAllowlist(netCtx)
			return false, fmt.Errorf("sandbox proxy exited before listening: %s", strings.TrimSpace(logs))
		}
		if time.Now().After(deadline) {
			_ = r.stopAllowlist(netCtx)
			return false, fmt.Errorf("sandbox proxy did not start listening in time: %s", strings.TrimSpace(logs))
		}
		select {
		case <-ctx.Done():
			_ = r.stopAllowlist(netCtx)
			return false, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (r *Runtime) stopAllowlist(ctx context.Context) error {
	if r.dockerBin == "" {
		return nil
	}
	_, _ = r.docker(ctx, "rm", "-f", r.proxyName())
	_, _ = r.docker(ctx, "network", "rm", r.networkName())
	return nil
}

func (r *Runtime) containerNetwork() string {
	if r.cfg.Network == "allowlist" {
		return r.networkName()
	}
	return r.cfg.Network
}

func (r *Runtime) proxyEnv(agent string) []string {
	if r.cfg.Network != "allowlist" {
		return nil
	}
	if r.proxyToken == "" {
		if existing, err := ReadProxyConfig(filepath.Join(r.runDir, "shared", "sandbox-net", "proxy.json")); err == nil {
			r.proxyToken = existing.Token
		}
	}
	u := url.URL{Scheme: "http", User: url.UserPassword(agent, r.proxyToken), Host: fmt.Sprintf("%s:%d", r.proxyName(), proxyPort)}
	value := u.String()
	return []string{"HTTP_PROXY=" + value, "HTTPS_PROXY=" + value, "http_proxy=" + value, "https_proxy=" + value, "NO_PROXY=localhost,127.0.0.1"}
}

type runSpec struct {
	name        string
	agent       string
	turn        string
	extraLabels []string
	workdir     string
	interactive bool
	command     []string
}

func (r *Runtime) mountArgs(cacheDir string) ([]string, error) {
	mount := func(src, dst string, readonly bool) (string, error) {
		if strings.ContainsAny(src, ",\r\n") || strings.ContainsAny(dst, ",\r\n") {
			return "", fmt.Errorf("sandbox mount path %q must not contain commas or newlines", src)
		}
		value := "type=bind,src=" + src + ",dst=" + dst
		if readonly {
			value += ",readonly"
		}
		return value, nil
	}
	var args []string
	add := func(src, dst string, readonly bool) error {
		value, err := mount(src, dst, readonly)
		if err != nil {
			return err
		}
		args = append(args, "--mount", value)
		return nil
	}
	if err := add(r.runDir, r.runDir, false); err != nil {
		return nil, err
	}
	if cacheDir != "" {
		if err := add(cacheDir, cacheDir, false); err != nil {
			return nil, err
		}
	}
	for _, m := range r.mounts {
		if err := add(m.Host, m.Container, true); err != nil {
			return nil, err
		}
	}
	return args, nil
}

func (r *Runtime) baseArgs(spec runSpec, cacheDir, envFile string) ([]string, error) {
	args := []string{
		"run", "--rm", "--init", "--name", spec.name,
		"--label", "neil.managed=true",
		"--label", "neil.rundir=" + r.runDir,
		"--label", "neil.run=" + filepath.Base(r.runDir),
	}
	if spec.agent != "" {
		args = append(args, "--label", "neil.agent="+spec.agent)
	}
	if spec.turn != "" {
		args = append(args, "--label", "neil.turn="+spec.turn)
	}
	for _, label := range spec.extraLabels {
		args = append(args, "--label", label)
	}
	args = append(args,
		"--user", fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()),
		"--read-only",
		"--tmpfs", "/tmp:rw,exec,nosuid,size=256m,mode=1777",
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--pids-limit", strconv.Itoa(r.cfg.PidsLimit),
		"--memory", strconv.Itoa(r.cfg.MemoryMB)+"m",
		"--cpus", strconv.Itoa(r.cfg.CPUs),
		"--network", r.containerNetwork(),
	)
	mounts, err := r.mountArgs(cacheDir)
	if err != nil {
		return nil, err
	}
	args = append(args, mounts...)
	if envFile != "" {
		if strings.ContainsAny(envFile, ",\r\n") {
			return nil, fmt.Errorf("sandbox env file path %q must not contain commas or newlines", envFile)
		}
		args = append(args, "--env-file", envFile)
	}
	if spec.interactive {
		args = append(args, "-i")
	}
	if spec.workdir != "" {
		args = append(args, "-w", spec.workdir)
	}
	args = append(args, r.cfg.Image)
	args = append(args, spec.command...)
	return args, nil
}

func writeEnvFile(path string, env []string) error {
	var b strings.Builder
	for _, entry := range env {
		if strings.ContainsAny(entry, "\r\n") {
			return fmt.Errorf("sandbox environment entry contains a newline")
		}
		b.WriteString(entry)
		b.WriteByte('\n')
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

func (r *Runtime) adapterEnv(agent, logDir, buildCacheDir string) []string {
	env := []string{"HOME=/tmp"}
	for _, name := range []string{"LANG", "LC_ALL", "TERM", "TZ"} {
		if value, ok := os.LookupEnv(name); ok && value != "" && !strings.ContainsAny(value, "\r\n") {
			env = append(env, name+"="+value)
		}
	}
	names := make([]string, 0, len(r.env))
	for name := range r.env {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		env = append(env, name+"="+r.env[name])
	}
	env = append(env,
		"NEIL_RUN="+r.runDir,
		"NEIL_AGENT="+agent,
		"NEIL_USAGE_FILE="+filepath.Join(logDir, "usage-report.json"),
		"NEIL_SANDBOX_INNER=1",
	)
	if buildCacheDir != "" {
		env = append(env, "NEIL_BUILD_CACHE_DIR="+buildCacheDir)
	}
	env = append(env, r.proxyEnv(agent)...)
	return env
}

func (r *Runtime) killContainer(name string) {
	if r.dockerBin == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, _ = r.docker(ctx, "rm", "-f", name)
}

// RunAdapter executes one agent turn inside a container. Its signature and
// error shape mirror the host adapter runner: prompt.md, stdout.txt and
// stderr.txt are written under logDir, and the adapter's status code becomes
// the turn failure.
func (r *Runtime) RunAdapter(ctx context.Context, args []string, timeout time.Duration, cwd, runDir, binDir, agent, prompt, logDir, buildCacheDir string) error {
	if len(args) == 0 || args[0] == "" {
		return errors.New("adapter command is empty")
	}
	promptPath := filepath.Join(logDir, "prompt.md")
	if err := os.WriteFile(promptPath, []byte(prompt), 0o600); err != nil {
		return err
	}
	stdout, err := os.OpenFile(filepath.Join(logDir, "stdout.txt"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer stdout.Close()
	stderrPath := filepath.Join(logDir, "stderr.txt")
	stderr, err := os.OpenFile(stderrPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer stderr.Close()
	failure := func(err error) error {
		return fmt.Errorf("%s: %w (see %s)", agent, err, stderrPath)
	}
	if ctx.Err() != nil {
		return failure(context.Cause(ctx))
	}
	command := append([]string(nil), args...)
	takesArg := false
	for i, arg := range command {
		if arg == "{prompt}" {
			takesArg = true
			command[i] = prompt
		}
	}
	name := r.containerName(agent)
	envFile := filepath.Join(logDir, containerEnvFile)
	if err := writeEnvFile(envFile, r.adapterEnv(agent, logDir, buildCacheDir)); err != nil {
		return failure(err)
	}
	defer os.Remove(envFile)
	dockerArgs, err := r.baseArgs(runSpec{
		name: name, agent: agent, workdir: cwd, interactive: !takesArg, command: command,
	}, buildCacheDir, envFile)
	if err != nil {
		return failure(err)
	}
	cmd := exec.Command(r.dockerBin, dockerArgs...)
	cmd.Dir = runDir
	if !takesArg {
		stdin, err := os.Open(promptPath)
		if err != nil {
			return failure(err)
		}
		defer stdin.Close()
		cmd.Stdin = stdin
	}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return failure(err)
	}
	killGroup := func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() >= 0 {
				return failure(fmt.Errorf("exited with %d", exit.ExitCode()))
			}
			return failure(err)
		}
		return nil
	case <-timer.C:
		killGroup()
		r.killContainer(name)
		<-done
		return failure(errors.New("timed out"))
	case <-ctx.Done():
		killGroup()
		r.killContainer(name)
		<-done
		return failure(context.Cause(ctx))
	}
}

// limitedBuffer bounds captured output like the local check runner.
type limitedBuffer struct {
	buf bytes.Buffer
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if len(p) > checkOutputLimit-b.buf.Len() {
		return 0, fmt.Errorf("check output exceeded %d bytes", checkOutputLimit)
	}
	return b.buf.Write(p)
}

// RunChecks executes the configured checks command inside a container with
// the run directory and build cache mounted at identical absolute paths. It
// returns the combined bounded output and the raw execution error.
func (r *Runtime) RunChecks(ctx context.Context, dir, checks, cacheDir string) (string, error) {
	if checks == "" {
		return "", nil
	}
	if r == nil || !r.cfg.Enabled() {
		return "", errors.New("sandbox runtime is not configured")
	}
	if r.dockerBin == "" {
		bin, err := exec.LookPath("docker")
		if err != nil {
			return "", fmt.Errorf("sandbox.mode \"docker\" requires the docker CLI on PATH: %w", err)
		}
		r.dockerBin = bin
	}
	if r.desktop != "" {
		var err error
		dir, err = r.desktopWorkdir(dir)
		if err != nil {
			return "", err
		}
		if r.reopened {
			probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			actual, err := r.daemonDesktopBuild(probeCtx)
			cancel()
			if err != nil {
				return "", err
			}
			if actual != r.desktop {
				return "", fmt.Errorf("sandbox run was recorded with Docker Desktop %q, but the daemon reports %q", r.desktop, actual)
			}
		}
	}
	if r.cfg.Network == "allowlist" && !r.ownsAllowlist {
		created, err := r.startAllowlist(ctx)
		if err != nil {
			return "", err
		}
		if created {
			defer func() {
				cleanupCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				_ = r.stopAllowlist(cleanupCtx)
			}()
		}
	}
	name := r.containerName("check")
	env := []string{"HOME=/tmp", "PWD=" + dir}
	for _, key := range []string{"LANG", "LC_ALL", "TERM", "TZ"} {
		if value, ok := os.LookupEnv(key); ok && value != "" && !strings.ContainsAny(value, "\r\n") {
			env = append(env, key+"="+value)
		}
	}
	if cacheDir != "" {
		env = append(env, "NEIL_BUILD_CACHE_DIR="+cacheDir)
	}
	env = append(env, r.proxyEnv("checks")...)
	envFile, err := os.CreateTemp(r.runDir, ".sandbox-check-*.env")
	if err != nil {
		return "", err
	}
	envPath := envFile.Name()
	envFile.Close()
	defer os.Remove(envPath)
	if err := writeEnvFile(envPath, env); err != nil {
		return "", err
	}
	dockerArgs, err := r.baseArgs(runSpec{
		name: name, extraLabels: []string{"neil.kind=check"}, workdir: dir,
		command: []string{"/bin/sh", "-c", checks},
	}, cacheDir, envPath)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(r.dockerBin, dockerArgs...)
	var stdout, stderr limitedBuffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	killGroup := func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var runErr error
	select {
	case runErr = <-done:
	case <-ctx.Done():
		killGroup()
		r.killContainer(name)
		<-done
		runErr = ctx.Err()
	}
	if runErr != nil && ctx.Err() != nil {
		runErr = ctx.Err()
	}
	combined := strings.TrimSpace(stdout.buf.String() + "\n" + stderr.buf.String())
	return combined, runErr
}

// BlockedCount returns the number of recorded blocked network attempts for a
// run, reading shared/sandbox-network.jsonl when present.
func BlockedCount(runDir string) int {
	path := filepath.Join(runDir, "shared", "sandbox-network.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	count := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}
