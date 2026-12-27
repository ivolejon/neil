package sandbox

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func parse(t *testing.T, input string) (Config, error) {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(input), &value); err != nil {
		t.Fatalf("bad test JSON %s: %v", input, err)
	}
	return Parse(value)
}

func TestParseDefaultsOff(t *testing.T) {
	cfg, err := parse(t, `{}`)
	if err != nil || cfg.Enabled() || cfg.Mode != "off" {
		t.Fatalf("empty sandbox = %+v, %v", cfg, err)
	}
	if cfg.Record() != nil {
		t.Fatal("off sandbox must not produce a run.json record")
	}
}

func TestParseDockerDefaults(t *testing.T) {
	cfg, err := parse(t, `{"mode":"docker","image":"ghcr.io/me/dev@sha256:abc","network":"none"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Enabled() || cfg.CPUs != DefaultCPUs || cfg.MemoryMB != DefaultMemoryMB || cfg.PidsLimit != DefaultPidsLimit {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	optIn, err := parse(t, `{"mode":"docker","image":"x","network":"none","allowUnverifiedDesktop":true}`)
	if err != nil || !optIn.AllowUnverifiedDesktop {
		t.Fatalf("allowUnverifiedDesktop opt-in = %+v, %v", optIn, err)
	}
	record := cfg.Record()
	if record == nil || record.Mode != "docker" || record.Image != cfg.Image {
		t.Fatalf("unexpected record: %+v", record)
	}
	verified := runtime.GOOS == "linux"
	if record.BoundaryVerified != verified || record.NetworkVerified != verified {
		t.Fatalf("unexpected verification flags on %s: %+v", runtime.GOOS, record)
	}
}

func TestPlatformSupport(t *testing.T) {
	for _, tc := range []struct {
		host, network string
		want          support
	}{
		{"linux", "none", support{true, true, true}},
		{"linux", "allowlist", support{true, true, true}},
		{"linux", "bridge", support{true, true, false}},
		{"linux", "host", support{}},
		{"darwin", "none", support{}},
		{"darwin", "allowlist", support{}},
		{"darwin", "bridge", support{}},
		{"freebsd", "none", support{}},
	} {
		if got := platformSupport(tc.host, tc.network); got != tc.want {
			t.Errorf("%s/%s: %+v, want %+v", tc.host, tc.network, got, tc.want)
		}
	}
}

func TestParseValidation(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{`[]`, "sandbox must be an object"},
		{`{"mode":"podman","image":"x","network":"none"}`, `sandbox.mode must be`},
		{`{"image":"x","network":"none"}`, "requires sandbox.mode"},
		{`{"mode":"docker","network":"none"}`, "sandbox.image must be"},
		{`{"mode":"docker","image":"--privileged","network":"none"}`, "sandbox.image must be"},
		{`{"mode":"docker","image":"x"}`, "sandbox.network is required"},
		{`{"mode":"docker","image":"x","network":"host"}`, "sandbox.network must be"},
		{`{"mode":"docker","image":"x","network":"none","allowUnverifiedDesktop":"yes"}`, "sandbox.allowUnverifiedDesktop must be a boolean"},
		{`{"mode":"docker","image":"x","network":"none","allowUnverifiedDesktop":1}`, "sandbox.allowUnverifiedDesktop must be a boolean"},
		{`{"mode":"docker","image":"x","network":"none","cpus":0}`, "sandbox.cpus must be an integer"},
		{`{"mode":"docker","image":"x","network":"none","cpus":1.5}`, "sandbox.cpus must be an integer"},
		{`{"mode":"docker","image":"x","network":"none","memoryMb":64}`, "sandbox.memoryMb must be an integer"},
		{`{"mode":"docker","image":"x","network":"none","pidsLimit":4}`, "sandbox.pidsLimit must be an integer"},
		{`{"mode":"docker","image":"x","network":"none","extra":1}`, "unsupported sandbox field"},
		{`{"mode":"docker","image":"x","network":"none","env":["PATH"]}`, "sandbox.env cannot set PATH"},
		{`{"mode":"docker","image":"x","network":"none","env":["NEIL_RUN"]}`, "sandbox.env cannot set NEIL_RUN"},
		{`{"mode":"docker","image":"x","network":"none","env":["HOME"]}`, "sandbox.env cannot set HOME"},
		{`{"mode":"docker","image":"x","network":"none","env":["A","A"]}`, "lists A more than once"},
		{`{"mode":"docker","image":"x","network":"none","env":["bad-name"]}`, "environment variable names"},
		{`{"mode":"docker","image":"x","network":"allowlist"}`, "sandbox.allowHosts must list at least one host"},
		{`{"mode":"docker","image":"x","network":"none","allowHosts":["example.com"]}`, `sandbox.allowHosts requires sandbox.network "allowlist"`},
		{`{"mode":"docker","image":"x","network":"allowlist","allowHosts":["*.example.com"]}`, "plain lowercase host names"},
		{`{"mode":"docker","image":"x","network":"allowlist","allowHosts":["https://example.com"]}`, "plain lowercase host names"},
		{`{"mode":"docker","image":"x","network":"allowlist","allowHosts":["127.0.0.1"]}`, "plain lowercase host names"},
		{`{"mode":"docker","image":"x","network":"none","readOnlyMounts":[{"host":"/tmp","container":"relative"}]}`, "container must be an absolute path"},
		{`{"mode":"docker","image":"x","network":"none","readOnlyMounts":[{"host":"/tmp","container":"/"}]}`, "container must be an absolute path"},
		{`{"mode":"docker","image":"x","network":"none","readOnlyMounts":[{"host":"relative","container":"/opt/a"}]}`, ""},
		{`{"mode":"docker","image":"x","network":"none","readOnlyMounts":[{"host":"a","container":"/opt/a","readonly":true}]}`, "unsupported sandbox.readOnlyMounts field"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			_, err := parse(t, tc.input)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse(%s) = %v, want %q", tc.input, err, tc.want)
			}
		})
	}
}

func TestValidAllowedHost(t *testing.T) {
	for _, host := range []string{"api.anthropic.com", "localhost", "a-b.example.co.uk"} {
		if !ValidAllowedHost(host) {
			t.Errorf("expected %q to be valid", host)
		}
	}
	for _, host := range []string{"", ".example.com", "example.com.", "-bad.com", "bad-.com", "*.example.com", "http://x.com", "x.com:443", "127.0.0.1", "UPPER.com"} {
		if ValidAllowedHost(host) {
			t.Errorf("expected %q to be rejected", host)
		}
	}
}

func TestResolveMountValidation(t *testing.T) {
	base := t.TempDir()
	runDir := filepath.Join(base, "run")
	repo := filepath.Join(base, "repo")
	configDir := filepath.Join(base, "config")
	for _, d := range []string{runDir, repo, configDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	socket := filepath.Join(base, "docker.sock")
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Mode: "docker", Image: "img", Network: "none", ReadOnlyMounts: []Mount{{Host: configDir, Container: "/config"}}}
	mounts, err := cfg.Resolve(runDir, repo)
	canonicalConfigDir, canonErr := filepath.EvalSymlinks(configDir)
	if canonErr != nil {
		t.Fatal(canonErr)
	}
	if err != nil || len(mounts) != 1 || mounts[0].Container != "/config" || mounts[0].Host != canonicalConfigDir {
		t.Fatalf("valid mount resolved to %+v, %v", mounts, err)
	}
	for _, tc := range []struct{ host, want string }{
		{filepath.Join(base, "missing"), "no such file"},
		{socket, "Docker socket"},
		{base, "parent of the run directory"},
		{repo, "parent of the target repository"},
		{"~/definitely-missing-neil-config", "no such file"},
	} {
		cfg := Config{Mode: "docker", Image: "img", Network: "none", ReadOnlyMounts: []Mount{{Host: tc.host, Container: "/m"}}}
		if _, err := cfg.Resolve(runDir, repo); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Resolve(%s) = %v, want %q", tc.host, err, tc.want)
		}
	}
	commaCfg := Config{Mode: "docker", Image: "img", Network: "none", ReadOnlyMounts: []Mount{{Host: base + ",x", Container: "/m"}}}
	if _, err := commaCfg.Resolve(runDir, repo); err == nil || !strings.Contains(err.Error(), "comma") {
		t.Errorf("comma mount = %v", err)
	}
}

func TestResolveEnv(t *testing.T) {
	cfg, err := parse(t, `{"mode":"docker","image":"img","network":"none","env":["A","B"]}`)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{"A": "one", "B": "two"}
	got, err := cfg.ResolveEnv(func(key string) (string, bool) { v, ok := values[key]; return v, ok })
	if err != nil || got["A"] != "one" || got["B"] != "two" {
		t.Fatalf("resolved env = %+v, %v", got, err)
	}
	values = map[string]string{"A": "line1\nline2", "B": "two"}
	if _, err := cfg.ResolveEnv(func(key string) (string, bool) { v, ok := values[key]; return v, ok }); err == nil || !strings.Contains(err.Error(), "newline") {
		t.Fatalf("newline env = %v", err)
	}
	values = map[string]string{"A": "one"}
	if _, err := cfg.ResolveEnv(func(key string) (string, bool) { v, ok := values[key]; return v, ok }); err == nil || !strings.Contains(err.Error(), "B is not set") {
		t.Fatalf("missing env = %v", err)
	}
}
