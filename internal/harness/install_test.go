package harness

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivolejon/neil"
)

func readInstalled(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestInstallExplicitTargetsAndManagedUpdates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	piExt := filepath.Join(home, ".pi", "agent", "extensions", "neil.ts")
	piSkill := filepath.Join(home, ".pi", "agent", "skills", "neil", "SKILL.md")
	claudeSkill := filepath.Join(home, ".claude", "skills", "neil", "SKILL.md")
	openCodeSkill := filepath.Join(home, ".config", "opencode", "skills", "neil", "SKILL.md")
	agentsSkill := filepath.Join(home, ".agents", "skills", "neil", "SKILL.md")
	out, err := Install([]string{"all"}, os.Getenv, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{piExt, piSkill, claudeSkill, openCodeSkill, agentsSkill} {
		if !strings.Contains(out, "installed: "+path) {
			t.Errorf("missing %q in %q", path, out)
		}
	}
	if readInstalled(t, piExt) != string(neil.PiExtension) || readInstalled(t, piSkill) != string(neil.Skill) {
		t.Error("installed Pi files differ from embedded source")
	}
	if readInstalled(t, claudeSkill) != string(neil.Skill) || readInstalled(t, openCodeSkill) != string(neil.Skill) || readInstalled(t, agentsSkill) != string(neil.Skill) {
		t.Error("installed skill differs from embedded source")
	}
	out, err = Install([]string{"all"}, os.Getenv, nil, nil, false)
	if err != nil || strings.Contains(out, "installed:") || strings.Count(out, "unchanged:") != 5 {
		t.Fatalf("second install was not idempotent: %q, %v", out, err)
	}
	if err := os.WriteFile(piExt, []byte(piMarker+"\n// stale local edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err = Install([]string{"pi"}, os.Getenv, nil, nil, false)
	if err != nil || !strings.Contains(out, "updated: "+piExt) || strings.Contains(out, claudeSkill) {
		t.Fatalf("managed Pi extension was not updated alone: %q, %v", out, err)
	}
	if readInstalled(t, piExt) != string(neil.PiExtension) {
		t.Error("updated extension content differs")
	}
	if err := os.WriteFile(claudeSkill, []byte("custom user skill\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install([]string{"claude"}, os.Getenv, nil, nil, false); err == nil || !strings.Contains(err.Error(), "not managed") {
		t.Fatalf("unmanaged skill was not protected: %v", err)
	}
	if readInstalled(t, claudeSkill) != "custom user skill\n" {
		t.Error("unmanaged skill changed without --force")
	}
	out, err = Install([]string{"claude", "--force"}, os.Getenv, nil, nil, false)
	if err != nil || !strings.Contains(out, "updated: "+claudeSkill) {
		t.Fatalf("--force did not replace unmanaged skill: %q, %v", out, err)
	}
	if readInstalled(t, claudeSkill) != string(neil.Skill) {
		t.Error("forced skill content differs")
	}
}

func TestInstallOverridesAndValidation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	piDir := filepath.Join(home, "custom-pi")
	skillsDir := filepath.Join(home, "custom-skills")
	out, err := Install([]string{"pi", "--pi-dir", piDir}, os.Getenv, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	piExt := filepath.Join(piDir, "extensions", "neil.ts")
	piSkill := filepath.Join(piDir, "skills", "neil", "SKILL.md")
	if !strings.Contains(out, "installed: "+piExt) || !strings.Contains(out, "installed: "+piSkill) {
		t.Fatalf("unexpected Pi install output: %q", out)
	}
	out, err = Install([]string{"skill", "--skills-dir", skillsDir}, os.Getenv, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "installed: "+filepath.Join(skillsDir, "neil", "SKILL.md")) || strings.Contains(out, ".pi") {
		t.Fatalf("unexpected custom skill output: %q", out)
	}
	if _, err := Install([]string{"unknown"}, os.Getenv, nil, nil, false); err == nil || !strings.Contains(err.Error(), "unknown install target") {
		t.Fatalf("unexpected target error: %v", err)
	}
	if _, err := Install([]string{"--pi-dir"}, os.Getenv, nil, nil, false); err == nil || !strings.Contains(err.Error(), "requires a path") {
		t.Fatalf("unexpected missing path error: %v", err)
	}
	if out, err := Install([]string{"--help"}, os.Getenv, nil, nil, false); err != nil || !strings.Contains(out, "neil install") || !strings.Contains(out, "opencode") {
		t.Fatalf("unexpected help: %q, %v", out, err)
	}
}

func TestInstallInteractiveChooser(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	for _, dir := range []string{".pi/agent", ".claude", ".config/opencode"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	result, err := Install(nil, os.Getenv, strings.NewReader("\x1b[B\x1b[B \r"), &out, true)
	if err != nil {
		t.Fatal(err)
	}
	prompt := out.String()
	for _, want := range []string{"[x] Pi", "[x] Claude Code", "[x] OpenCode", "[ ] Codex", "Space toggle"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing %q in menu:\n%s", want, prompt)
		}
	}
	if !strings.Contains(result, filepath.Join(home, ".pi", "agent", "extensions", "neil.ts")) ||
		!strings.Contains(result, filepath.Join(home, ".claude", "skills", "neil", "SKILL.md")) {
		t.Fatalf("unexpected selected install result: %q", result)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "opencode", "skills", "neil", "SKILL.md")); err == nil {
		t.Fatal("toggled-off OpenCode target was installed")
	}
}

func TestInstallNonInteractiveDetectsHarnessesAndCancel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	for _, dir := range []string{".pi/agent", ".claude"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	out, err := Install(nil, os.Getenv, nil, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "installed: "+filepath.Join(home, ".pi", "agent", "extensions", "neil.ts")) ||
		!strings.Contains(out, "installed: "+filepath.Join(home, ".claude", "skills", "neil", "SKILL.md")) ||
		strings.Contains(out, "opencode") || strings.Contains(out, ".agents") {
		t.Fatalf("unexpected detected defaults: %q", out)
	}
	var menu bytes.Buffer
	result, err := Install(nil, os.Getenv, strings.NewReader("q\n"), &menu, true)
	if err != nil || result != "" {
		t.Fatalf("cancel did not stop installation: %q, %v", result, err)
	}
	if !strings.Contains(menu.String(), "[x] Pi") {
		t.Fatalf("menu did not show detected selection: %s", menu.String())
	}
}
