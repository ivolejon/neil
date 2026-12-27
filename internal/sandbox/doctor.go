package sandbox

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// DoctorCheck is one sandbox prerequisite result for `neil doctor`.
type DoctorCheck struct {
	Level  string
	Name   string
	Detail string
}

// Doctor inspects Docker and the configured sandbox image without starting a
// run. It never fails the doctor command; missing prerequisites are reported.
func Doctor(ctx context.Context, cfg Config, version string) []DoctorCheck {
	if !cfg.Enabled() {
		return nil
	}
	var checks []DoctorCheck
	add := func(level, name, detail string) {
		checks = append(checks, DoctorCheck{Level: level, Name: name, Detail: detail})
	}
	desktop := desktopCandidate(runtime.GOOS, runtime.GOARCH, cfg.Network)
	if !desktop && !platformSupport(runtime.GOOS, cfg.Network).supported {
		add("warn", "sandbox platform", unsupportedPlatform(cfg.Network).Error())
	}
	bin, err := exec.LookPath("docker")
	if err != nil {
		add("fail", "sandbox docker", "docker CLI not found on PATH")
		return checks
	}
	add("ok", "sandbox docker", bin)
	r := &Runtime{cfg: cfg, dockerBin: bin, version: version}
	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	serverVersion, err := r.docker(probeCtx, "version", "--format", "{{.Server.Version}}")
	if err != nil {
		add("fail", "sandbox daemon", strings.TrimSpace(serverVersion+err.Error()))
		return checks
	}
	add("ok", "sandbox daemon", strings.TrimSpace(serverVersion))
	if desktop {
		build, err := r.daemonDesktopBuild(probeCtx)
		if err != nil {
			add("fail", "sandbox platform", err.Error())
			return checks
		}
		switch {
		case isVerifiedDesktopBuild(build):
			add("ok", "sandbox platform", build+" (verified); run directory lock probe is performed at run start")
		case cfg.AllowUnverifiedDesktop:
			add("warn", "sandbox platform", fmt.Sprintf("%s is not a verified Docker Desktop build (%s); runtime probes still run and run.json records boundaryVerified=false", build, verifiedDesktopDetail()))
		default:
			add("fail", "sandbox platform", unverifiedDesktopError(build).Error())
			return checks
		}
	}
	if security, err := r.docker(probeCtx, "info", "--format", "{{json .SecurityOptions}}"); err == nil {
		if strings.Contains(strings.ToLower(security), "rootless") {
			add("ok", "sandbox daemon mode", "rootless")
		} else {
			add("info", "sandbox daemon mode", "rootful (the Docker socket is root-equivalent; Neil never mounts it)")
		}
	}
	if info, err := r.docker(probeCtx, "image", "inspect", "--format", "{{.Os}}|{{.Architecture}}", cfg.Image); err != nil {
		add("fail", "sandbox image", fmt.Sprintf("%s not available locally; pull it first", cfg.Image))
		return checks
	} else if arch := strings.TrimSpace(info); arch != "linux|"+runtime.GOARCH {
		add("fail", "sandbox image", fmt.Sprintf("%s must be linux/%s, got %s", cfg.Image, runtime.GOARCH, arch))
		return checks
	} else {
		add("ok", "sandbox image", fmt.Sprintf("%s (linux/%s)", cfg.Image, runtime.GOARCH))
	}
	if err := r.probeImage(ctx); err != nil {
		add("fail", "sandbox image probe", err.Error())
	} else {
		add("ok", "sandbox image probe", "git and matching neil found")
	}
	return checks
}
