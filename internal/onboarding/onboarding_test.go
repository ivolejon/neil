package onboarding

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetectChecks(t *testing.T) {
	for _, tc := range []struct{ name, file, content, want string }{
		{"go", "go.mod", "module example.test/app\n", "go test ./..."},
		{"cargo", "Cargo.toml", "[package]\nname = \"x\"\n", "cargo test"},
		{"npm", "package.json", `{"scripts":{"test":"vitest"}}`, "npm test"},
		{"pnpm", "package.json", `{"scripts":{"test":"vitest"}}`, "pnpm test"},
		{"pytest", "pyproject.toml", "[project]\nname='x'\n", "python3 -m pytest"},
		{"deno", "deno.json", "{}", "deno test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, tc.file), []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.name == "pnpm" {
				if err := os.WriteFile(filepath.Join(dir, "pnpm-lock.yaml"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if got := DetectChecks(dir); got != tc.want {
				t.Fatalf("DetectChecks() = %q, want %q", got, tc.want)
			}
		})
	}
	if got := DetectChecks(t.TempDir()); got != "" {
		t.Fatalf("empty repository detected checks %q", got)
	}
}

func TestParsePromptArgs(t *testing.T) {
	cwd := t.TempDir()
	opts, err := parsePromptArgs([]string{"--repo", "target", "--config", "neil.json", "--check", "make test", "Fix", "the", "bug"}, cwd)
	if err != nil {
		t.Fatal(err)
	}
	if opts.repo != filepath.Join(cwd, "target") || opts.config != "neil.json" || opts.prompt != "Fix the bug" || opts.checkOverride == nil || *opts.checkOverride != "make test" {
		t.Fatalf("unexpected options: %+v", opts)
	}
	if _, err := parsePromptArgs([]string{"one", "--file", "task.md"}, cwd); err == nil || !strings.Contains(err.Error(), "either") {
		t.Fatalf("expected prompt/file conflict, got %v", err)
	}
	if _, err := parsePromptArgs([]string{"--unknown", "x"}, cwd); err == nil {
		t.Fatal("unknown flag accepted")
	}
	if _, err := parsePromptArgs([]string{"--repo"}, cwd); err == nil {
		t.Fatal("missing option value accepted")
	}
}

func fakeGitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := append([]string{"-C", root}, args...)
		if out, err := runCommand("git", cmd...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("hello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "base")
	return root
}

func fakeExecutable(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "neil")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nif [ \"$1\" = dashboard ]; then echo http://127.0.0.1:12345/; fi\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNaturalPromptRunUsesGeneratedConfig(t *testing.T) {
	repo := fakeGitRepo(t)
	fakeBin := t.TempDir()
	marker := filepath.Join(t.TempDir(), "pi-called")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$MARKER\"\n"
	if err := os.WriteFile(filepath.Join(fakeBin, "pi"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MARKER", marker)
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("PI_MODEL", "")
	t.Setenv("PI_PROVIDER", "")
	var out bytes.Buffer
	if err := RunPrompt(context.Background(), []string{"--repo", repo, "Do", "the", "thing"}, &out, fakeExecutable(t), t.TempDir(), "test", os.Getenv); err != nil {
		t.Fatalf("RunPrompt: %v\n%s", err, out.String())
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("fake pi was not called: %v\n%s", err, out.String())
	}
	if !strings.Contains(string(data), "Do the thing") {
		t.Fatalf("prompt did not reach agent: %s", data)
	}
	if !strings.Contains(out.String(), "temporary Pi config") || !strings.Contains(out.String(), "Dashboard: http://127.0.0.1:") {
		t.Fatalf("did not print generated config/dashboard URL: %s", out.String())
	}
}

func TestQuickstartAndDoctor(t *testing.T) {
	repo := fakeGitRepo(t)
	fakeBin := t.TempDir()
	marker := filepath.Join(t.TempDir(), "quickstart-called")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$MARKER\"\n"
	if err := os.WriteFile(filepath.Join(fakeBin, "pi"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MARKER", marker)
	t.Setenv("NEIL_CONFIG", "")
	t.Setenv("PI_MODEL", "")
	t.Setenv("PI_PROVIDER", "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var out bytes.Buffer
	if err := Quickstart(context.Background(), []string{repo}, strings.NewReader("Do quick work\n\n\n"), &out, fakeExecutable(t), t.TempDir(), "test", os.Getenv); err != nil {
		t.Fatalf("Quickstart: %v\n%s", err, out.String())
	}
	if data, err := os.ReadFile(marker); err != nil || !strings.Contains(string(data), "Do quick work") {
		t.Fatalf("quickstart agent was not called with prompt: %v %q", err, data)
	}
	out.Reset()
	if err := Doctor(nil, os.Getenv, &out, repo, "test"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Neil doctor", "repository", repo, "harnesses", "config"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("doctor output missing %q:\n%s", want, out.String())
		}
	}
}
