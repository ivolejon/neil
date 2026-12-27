// Package sandbox runs agent turns and configured checks inside an opt-in
// Docker container. The zero configuration keeps Neil's historical local
// behavior: nothing here runs unless sandbox.mode is explicitly "docker".
package sandbox

import (
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Config is the parsed sandbox object from a Neil config file.
type Config struct {
	Mode                   string   `json:"mode"`
	Image                  string   `json:"image,omitempty"`
	Network                string   `json:"network,omitempty"`
	CPUs                   int      `json:"cpus,omitempty"`
	MemoryMB               int      `json:"memoryMb,omitempty"`
	PidsLimit              int      `json:"pidsLimit,omitempty"`
	Env                    []string `json:"env,omitempty"`
	ReadOnlyMounts         []Mount  `json:"readOnlyMounts,omitempty"`
	AllowHosts             []string `json:"allowHosts,omitempty"`
	AllowUnverifiedDesktop bool     `json:"allowUnverifiedDesktop,omitempty"`
}

// Mount is one explicit read-only host path exposed inside the container.
type Mount struct {
	Host      string `json:"host"`
	Container string `json:"container"`
}

// Record is the audit trail written to run.json. It carries only what is
// needed to describe and reproduce the check environment, never environment
// values or mount sources.
type Record struct {
	Mode                  string   `json:"mode"`
	Image                 string   `json:"image,omitempty"`
	Network               string   `json:"network,omitempty"`
	CPUs                  int      `json:"cpus,omitempty"`
	MemoryMB              int      `json:"memoryMb,omitempty"`
	PidsLimit             int      `json:"pidsLimit,omitempty"`
	AllowHosts            []string `json:"allowHosts,omitempty"`
	BoundaryVerified      bool     `json:"boundaryVerified"`
	NetworkVerified       bool     `json:"networkVerified"`
	LockProtocol          string   `json:"lockProtocol,omitempty"`
	DockerDesktop         string   `json:"dockerDesktop,omitempty"`
	DockerDesktopVerified bool     `json:"dockerDesktopVerified,omitempty"`
}

// Defaults for resource limits when sandbox.mode is "docker".
const (
	DefaultCPUs      = 2
	DefaultMemoryMB  = 4096
	DefaultPidsLimit = 512
)

var (
	imagePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/@:-]*$`)
	envPattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	hostPattern  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
)

// Enabled reports whether container sandboxing is requested.
func (c Config) Enabled() bool { return c.Mode == "docker" }

// Parse validates the raw sandbox config object. Unknown fields are rejected
// so a typo cannot silently disable a security control.
func Parse(raw any) (Config, error) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return Config{}, fmt.Errorf("sandbox must be an object")
	}
	known := map[string]bool{
		"mode": true, "image": true, "network": true, "cpus": true, "memoryMb": true,
		"pidsLimit": true, "env": true, "readOnlyMounts": true, "allowHosts": true,
		"allowUnverifiedDesktop": true,
	}
	for key := range obj {
		if !known[key] {
			return Config{}, fmt.Errorf("unsupported sandbox field %q", key)
		}
	}
	c := Config{Mode: "off"}
	if v, present := obj["mode"]; present {
		s, ok := v.(string)
		if !ok || (s != "off" && s != "docker") {
			return Config{}, fmt.Errorf("sandbox.mode must be \"off\" or \"docker\"")
		}
		c.Mode = s
	}
	if c.Mode == "off" {
		for key := range obj {
			if key != "mode" {
				return Config{}, fmt.Errorf("sandbox.%s requires sandbox.mode \"docker\"", key)
			}
		}
		return c, nil
	}
	image, ok := obj["image"].(string)
	if !ok || strings.TrimSpace(image) == "" || !imagePattern.MatchString(image) {
		return Config{}, fmt.Errorf("sandbox.image must be a container image reference when sandbox.mode is \"docker\"")
	}
	c.Image = image
	network, ok := obj["network"].(string)
	if !ok || network == "" {
		return Config{}, fmt.Errorf("sandbox.network is required when sandbox.mode is \"docker\" (\"none\", \"bridge\" or \"allowlist\")")
	}
	switch network {
	case "none", "bridge", "allowlist":
	default:
		return Config{}, fmt.Errorf("sandbox.network must be \"none\", \"bridge\" or \"allowlist\"")
	}
	c.Network = network
	if v, present := obj["allowUnverifiedDesktop"]; present && v != nil {
		b, ok := v.(bool)
		if !ok {
			return Config{}, fmt.Errorf("sandbox.allowUnverifiedDesktop must be a boolean")
		}
		c.AllowUnverifiedDesktop = b
	}
	integer := func(name string, fallback, min, max int) (int, error) {
		v, present := obj[name]
		if !present || v == nil {
			return fallback, nil
		}
		f, ok := v.(float64)
		if !ok || f != math.Trunc(f) || f < float64(min) || f > float64(max) {
			return 0, fmt.Errorf("sandbox.%s must be an integer from %d to %d", name, min, max)
		}
		return int(f), nil
	}
	var err error
	if c.CPUs, err = integer("cpus", DefaultCPUs, 1, 64); err != nil {
		return Config{}, err
	}
	if c.MemoryMB, err = integer("memoryMb", DefaultMemoryMB, 128, 1048576); err != nil {
		return Config{}, err
	}
	if c.PidsLimit, err = integer("pidsLimit", DefaultPidsLimit, 16, 65536); err != nil {
		return Config{}, err
	}
	if v, present := obj["env"]; present && v != nil {
		list, ok := v.([]any)
		if !ok {
			return Config{}, fmt.Errorf("sandbox.env must be an array of environment variable names")
		}
		seen := map[string]bool{}
		for _, entry := range list {
			name, ok := entry.(string)
			if !ok || !envPattern.MatchString(name) {
				return Config{}, fmt.Errorf("sandbox.env must contain environment variable names")
			}
			if strings.HasPrefix(name, "NEIL_") || name == "PATH" || name == "HOME" {
				return Config{}, fmt.Errorf("sandbox.env cannot set %s; NEIL_*, PATH and HOME are controlled by Neil", name)
			}
			if seen[name] {
				return Config{}, fmt.Errorf("sandbox.env lists %s more than once", name)
			}
			seen[name] = true
			c.Env = append(c.Env, name)
		}
	}
	if v, present := obj["readOnlyMounts"]; present && v != nil {
		list, ok := v.([]any)
		if !ok {
			return Config{}, fmt.Errorf("sandbox.readOnlyMounts must be an array of {host, container} objects")
		}
		seenContainer := map[string]bool{}
		for _, entry := range list {
			m, ok := entry.(map[string]any)
			if !ok {
				return Config{}, fmt.Errorf("sandbox.readOnlyMounts must be an array of {host, container} objects")
			}
			for key := range m {
				if key != "host" && key != "container" {
					return Config{}, fmt.Errorf("unsupported sandbox.readOnlyMounts field %q", key)
				}
			}
			host, _ := m["host"].(string)
			container, _ := m["container"].(string)
			if strings.TrimSpace(host) == "" || strings.ContainsAny(host, "\x00\r\n,") {
				return Config{}, fmt.Errorf("sandbox.readOnlyMounts host must be a nonempty path without commas or newlines")
			}
			if !filepath.IsAbs(container) || filepath.Clean(container) == "/" || strings.ContainsAny(container, "\x00\r\n,") {
				return Config{}, fmt.Errorf("sandbox.readOnlyMounts container must be an absolute path other than /")
			}
			container = filepath.Clean(container)
			if seenContainer[container] {
				return Config{}, fmt.Errorf("sandbox.readOnlyMounts container %s is listed more than once", container)
			}
			seenContainer[container] = true
			c.ReadOnlyMounts = append(c.ReadOnlyMounts, Mount{Host: host, Container: container})
		}
	}
	if v, present := obj["allowHosts"]; present && v != nil {
		if c.Network != "allowlist" {
			return Config{}, fmt.Errorf("sandbox.allowHosts requires sandbox.network \"allowlist\"")
		}
		list, ok := v.([]any)
		if !ok {
			return Config{}, fmt.Errorf("sandbox.allowHosts must be an array of host names")
		}
		seen := map[string]bool{}
		for _, entry := range list {
			host, ok := entry.(string)
			if !ok || !ValidAllowedHost(host) {
				return Config{}, fmt.Errorf("sandbox.allowHosts must contain plain lowercase host names, got %v", entry)
			}
			if seen[host] {
				return Config{}, fmt.Errorf("sandbox.allowHosts lists %s more than once", host)
			}
			seen[host] = true
			c.AllowHosts = append(c.AllowHosts, host)
		}
	}
	if c.Network == "allowlist" && len(c.AllowHosts) == 0 {
		return Config{}, fmt.Errorf("sandbox.allowHosts must list at least one host when sandbox.network is \"allowlist\"")
	}
	return c, nil
}

// ValidAllowedHost reports whether host is a plain lowercase DNS host name.
// Wildcards, schemes, ports and IP literals are rejected on purpose.
func ValidAllowedHost(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if net.ParseIP(host) != nil {
		return false
	}
	return hostPattern.MatchString(host)
}

type support struct {
	supported, boundaryVerified, networkVerified bool
}

// platformSupport records the supported boundary per host OS and network mode.
// This is the static Linux baseline. Docker Desktop verification is attached
// to the runtime record only after probing its actual run directory.
func platformSupport(goos, network string) support {
	switch goos {
	case "linux":
		switch network {
		case "none", "allowlist":
			return support{supported: true, boundaryVerified: true, networkVerified: true}
		case "bridge":
			return support{supported: true, boundaryVerified: true}
		}
	}
	return support{}
}

// Record summarizes the active sandbox for run.json.
func (c Config) Record() *Record {
	if !c.Enabled() {
		return nil
	}
	verified := platformSupport(runtime.GOOS, c.Network)
	return &Record{
		Mode: c.Mode, Image: c.Image, Network: c.Network, CPUs: c.CPUs, MemoryMB: c.MemoryMB,
		PidsLimit: c.PidsLimit, AllowHosts: append([]string(nil), c.AllowHosts...),
		BoundaryVerified: verified.boundaryVerified,
		NetworkVerified:  verified.networkVerified,
	}
}

// Resolve validates the mounts and env allowlist against the host filesystem
// and returns resolved absolute read-only mount hosts.
func (c Config) Resolve(runDir, repo string) ([]Mount, error) {
	mounts := make([]Mount, 0, len(c.ReadOnlyMounts))
	canonRun, _ := canonicalPath(runDir)
	canonRepo, _ := canonicalPath(repo)
	for _, m := range c.ReadOnlyMounts {
		host, err := expandHome(m.Host)
		if err != nil {
			return nil, fmt.Errorf("resolve sandbox.readOnlyMounts host %q: %w", m.Host, err)
		}
		if strings.ContainsRune(host, ',') {
			return nil, fmt.Errorf("sandbox.readOnlyMounts host %q must not contain a comma", m.Host)
		}
		canonHost, err := canonicalPath(host)
		if err != nil {
			return nil, fmt.Errorf("sandbox.readOnlyMounts host %q: %w", m.Host, err)
		}
		if _, err := os.Stat(canonHost); err != nil {
			return nil, fmt.Errorf("sandbox.readOnlyMounts host %q: %w", m.Host, err)
		}
		if isDockerSocket(canonHost) {
			return nil, fmt.Errorf("sandbox.readOnlyMounts must not mount the Docker socket")
		}
		if isWithinPath(canonHost, canonRun) {
			return nil, fmt.Errorf("sandbox.readOnlyMounts must not mount a parent of the run directory")
		}
		if canonRepo != "" && isWithinPath(canonHost, canonRepo) {
			return nil, fmt.Errorf("sandbox.readOnlyMounts must not mount a parent of the target repository")
		}
		mounts = append(mounts, Mount{Host: canonHost, Container: filepath.Clean(m.Container)})
	}
	return mounts, nil
}

// ResolveEnv reads the configured host variables once so a typo fails before
// any agent starts instead of silently producing an unauthenticated turn.
func (c Config) ResolveEnv(getenv func(string) (string, bool)) (map[string]string, error) {
	resolved := make(map[string]string, len(c.Env))
	for _, name := range c.Env {
		value, ok := getenv(name)
		if !ok {
			return nil, fmt.Errorf("sandbox.env %s is not set in the host environment", name)
		}
		if strings.ContainsAny(value, "\r\n") {
			return nil, fmt.Errorf("sandbox.env %s contains a newline, which Docker env files cannot represent", name)
		}
		resolved[name] = value
	}
	return resolved, nil
}

func isDockerSocket(path string) bool {
	return filepath.Base(path) == "docker.sock"
}

func expandHome(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~/"))
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("must be an absolute path or start with ~/")
	}
	return filepath.Clean(path), nil
}

func canonicalPath(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil {
		return resolved, nil
	}
	// Resolve the longest existing parent so missing paths still compare
	// canonically, mirroring build cache validation.
	parent := filepath.Dir(abs)
	if resolvedParent, err := filepath.EvalSymlinks(parent); err == nil {
		return filepath.Join(resolvedParent, filepath.Base(abs)), nil
	}
	return abs, nil
}

// isWithinPath reports whether target is base or inside it.
func isWithinPath(base, target string) bool {
	if base == "" || target == "" {
		return false
	}
	if base == target {
		return true
	}
	return strings.HasPrefix(target, strings.TrimSuffix(base, string(filepath.Separator))+string(filepath.Separator))
}
