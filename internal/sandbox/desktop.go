package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

// verifiedDesktopBuilds lists the Docker Desktop server builds that passed the
// macOS boundary verification. Every other build is rejected unless
// sandbox.allowUnverifiedDesktop is set; even then all runtime probes still
// run and run.json records boundaryVerified=false.
var verifiedDesktopBuilds = []string{"Docker Desktop 4.93.0 (240920)"}

func isVerifiedDesktopBuild(name string) bool {
	name = strings.TrimSpace(name)
	for _, build := range verifiedDesktopBuilds {
		if name == build {
			return true
		}
	}
	return false
}

func verifiedDesktopDetail() string { return strings.Join(verifiedDesktopBuilds, ", ") }

func unverifiedDesktopError(build string) error {
	return fmt.Errorf("sandbox requires a verified Docker Desktop build on macOS (%s), got %q; set sandbox.allowUnverifiedDesktop true to run with every runtime probe but unverified boundary flags", verifiedDesktopDetail(), build)
}

func desktopCandidate(goos, arch, network string) bool {
	return goos == "darwin" && arch == "arm64" && (network == "none" || network == "allowlist")
}

func unsupportedPlatform(network string) error {
	return fmt.Errorf("sandbox.mode \"docker\" with network %q is not verified on %s/%s; supported hosts are Linux and the verified Apple Silicon Docker Desktop build (none or allowlist); use sandbox.mode \"off\"", network, runtime.GOOS, runtime.GOARCH)
}

func (r *Runtime) daemonDesktopBuild(ctx context.Context) (string, error) {
	name, err := r.docker(ctx, "version", "--format", "{{.Server.Platform.Name}}")
	if err != nil {
		return "", fmt.Errorf("identify Docker Desktop daemon: %w: %s", err, strings.TrimSpace(name))
	}
	build := strings.TrimSpace(name)
	if build == "" {
		return "", errors.New("Docker Desktop daemon did not report a platform name")
	}
	return build, nil
}

// Record describes the checked runtime rather than inferring Desktop support
// from the Go host. A failed initialization never sets the Desktop flags.
func (r *Runtime) Record() *Record {
	record := r.cfg.Record()
	if r.desktop != "" {
		record.LockProtocol = store.DirectoryLockProtocol
		record.DockerDesktop = r.desktop
		record.DockerDesktopVerified = r.desktopVerified
		record.BoundaryVerified = r.desktopVerified
		record.NetworkVerified = r.desktopVerified
	}
	return record
}

func (r *Runtime) validateDesktopRecord(record Record) error {
	if !desktopCandidate(runtime.GOOS, runtime.GOARCH, record.Network) {
		return unsupportedPlatform(record.Network)
	}
	if record.LockProtocol != store.DirectoryLockProtocol {
		return errors.New("sandbox run has no Docker Desktop lock record; cannot run host-side checks")
	}
	if record.DockerDesktop == "" {
		return errors.New("sandbox run has no recorded Docker Desktop build; cannot run host-side checks")
	}
	verified := isVerifiedDesktopBuild(record.DockerDesktop)
	if record.BoundaryVerified != verified || record.NetworkVerified != verified {
		return fmt.Errorf("sandbox run boundary flags do not match Docker Desktop build %q", record.DockerDesktop)
	}
	ok, err := store.DirectoryLocksEnabled(r.runDir)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("sandbox run is missing its directory locking marker; cannot run host-side checks")
	}
	r.desktop = record.DockerDesktop
	r.desktopVerified = verified
	return nil
}

// macOS getcwd may return /private/var/... even if the run was recorded and
// mounted at /var/.... Docker creates a missing -w path in the container, so
// never use the host alias as-is: map the checkout back into the real mount.
func (r *Runtime) desktopWorkdir(dir string) (string, error) {
	runRoot, err := filepath.EvalSymlinks(r.runDir)
	if err != nil {
		return "", fmt.Errorf("resolve sandbox run directory: %w", err)
	}
	work, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", fmt.Errorf("resolve sandbox check directory: %w", err)
	}
	rel, err := filepath.Rel(runRoot, work)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("sandbox check directory %q is outside the run directory", dir)
	}
	return filepath.Join(r.runDir, rel), nil
}

func (r *Runtime) verifyDesktopLocks(ctx context.Context) error {
	if err := store.EnableDirectoryLocks(r.runDir); err != nil {
		return fmt.Errorf("initialize sandbox directory locks: %w", err)
	}
	if err := r.probeSharedLocks(ctx); err != nil {
		return fmt.Errorf("Docker Desktop run directory %q failed the shared lock probe; check File sharing and TMPDIR: %w", r.runDir, err)
	}
	return nil
}

func (r *Runtime) probeSharedLocks(ctx context.Context) error {
	// Never start the proxy or expose optional mounts, a cache or secrets
	// to the preflight. Use the same sandbox hardening and Docker user.
	probe := *r
	probe.cfg.Network = "none"
	probe.mounts, probe.env = nil, nil
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	name := "sandbox-probe-" + randomHex(8)
	lock := "shared/locks/" + name + ".lock"
	if err := store.WithLockTimeout(probe.runDir, name, 0, func() error {
		// Confirm that the guest sees the exact host lock, cannot create a
		// second one, and can write to this directory (not a permission error).
		script := "set -eu; test -f shared/locks/" + store.DirectoryLockProtocol + "; test -d " + lock +
			"; mkdir " + lock + "-writable; rmdir " + lock + "-writable; if mkdir " + lock + "; then rmdir " + lock + "; exit 70; fi"
		out, err := probe.RunChecks(ctx, probe.runDir, script, "")
		if err != nil {
			return fmt.Errorf("container did not observe the host lock: %w: %s", err, out)
		}
		return nil
	}); err != nil {
		return err
	}

	// Reverse the roles. The guest releases normally after the host has
	// attempted acquisition, then the host confirms it can take the lock.
	ready, release := name+".ready", name+".release"
	readyPath, releasePath := filepath.Join(probe.runDir, ready), filepath.Join(probe.runDir, release)
	defer os.Remove(readyPath)
	defer os.Remove(releasePath)
	childCtx, stopChild := context.WithCancel(ctx)
	defer stopChild()
	done := make(chan error, 1)
	go func() {
		script := "set -eu; mkdir " + lock + "; trap 'rmdir " + lock + "' EXIT; : > " + ready +
			"; until [ -f " + release + " ]; do sleep 0.05; done"
		out, err := probe.RunChecks(childCtx, probe.runDir, script, "")
		if err != nil {
			err = fmt.Errorf("container lock holder: %w: %s", err, out)
		}
		done <- err
	}()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(readyPath); err == nil {
			break
		}
		select {
		case err := <-done:
			return fmt.Errorf("container did not establish its lock: %v", err)
		case <-ctx.Done():
			stopChild()
			return errors.Join(ctx.Err(), <-done)
		case <-ticker.C:
		}
	}
	err := store.WithLockTimeout(probe.runDir, name, 100*time.Millisecond, func() error {
		return errors.New("host acquired the lock while the container held it")
	})
	if releaseErr := os.WriteFile(releasePath, nil, 0o600); releaseErr != nil {
		stopChild()
		return errors.Join(err, releaseErr, <-done)
	}
	if holderErr := <-done; holderErr != nil {
		return holderErr
	}
	if !errors.Is(err, store.ErrDirectoryLockTimeout) {
		return fmt.Errorf("host did not observe the container lock: %v", err)
	}
	return store.WithLockTimeout(probe.runDir, name, time.Second, func() error { return nil })
}
