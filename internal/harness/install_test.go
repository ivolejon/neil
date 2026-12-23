package harness

import (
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

func TestInstallDefaultTargetsAndManagedUpdates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0700); err != nil {
		t.Fatal(err)
	}
	piPath := filepath.Join(home, ".pi", "agent", "extensions", "neil.ts")
	agentSkill := filepath.Join(home, ".agents", "skills", "neil", "SKILL.md")
	claudeSkill := filepath.Join(home, ".claude", "skills", "neil", "SKILL.md")
	out, err := Install(nil, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"installed: " + piPath, "installed: " + agentSkill, "installed: " + claudeSkill} {
		if !strings.Contains(out, line) {
			t.Errorf("missing %q in %q", line, out)
		}
	}
	if got := readInstalled(t, piPath); got != string(neil.PiExtension) {
		t.Error("installed Pi extension differs from embedded source")
	}
	if got := readInstalled(t, agentSkill); got != string(neil.Skill) {
		t.Error("installed portable skill differs from embedded source")
	}
	if got := readInstalled(t, claudeSkill); got != string(neil.Skill) {
		t.Error("installed Claude skill differs from embedded source")
	}
	out, err = Install(nil, os.Getenv)
	if err != nil || strings.Contains(out, "installed:") || strings.Count(out, "unchanged:") != 3 {
		t.Fatalf("second install was not idempotent: %q, %v", out, err)
	}
	// A managed file can be updated in place back to the shipped version.
	if err := os.WriteFile(piPath, []byte(piMarker+"\n// stale local edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err = Install([]string{"pi"}, os.Getenv)
	if err != nil || !strings.Contains(out, "updated: "+piPath) {
		t.Fatalf("managed extension was not updated: %q, %v", out, err)
	}
	if readInstalled(t, piPath) != string(neil.PiExtension) {
		t.Error("updated extension content differs")
	}
	// An unmanaged custom file is protected unless --force is supplied.
	if err := os.WriteFile(agentSkill, []byte("custom user skill\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install([]string{"skill"}, os.Getenv); err == nil || !strings.Contains(err.Error(), "not managed") {
		t.Fatalf("unmanaged skill was not protected: %v", err)
	}
	if readInstalled(t, agentSkill) != "custom user skill\n" {
		t.Error("unmanaged skill changed without --force")
	}
	out, err = Install([]string{"skill", "--skills-dir", filepath.Join(home, ".agents", "skills"), "--force"}, os.Getenv)
	if err != nil || !strings.Contains(out, "updated: "+agentSkill) {
		t.Fatalf("--force did not replace unmanaged skill: %q, %v", out, err)
	}
	if readInstalled(t, agentSkill) != string(neil.Skill) {
		t.Error("forced skill content differs")
	}
}

func TestInstallOverridesAndValidation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	piDir := filepath.Join(home, "custom-pi")
	skillsDir := filepath.Join(home, "custom-skills")
	t.Setenv("PI_CODING_AGENT_DIR", piDir)
	out, err := Install([]string{"all", "--skills-dir", skillsDir}, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	piPath := filepath.Join(piDir, "extensions", "neil.ts")
	skillPath := filepath.Join(skillsDir, "neil", "SKILL.md")
	if !strings.Contains(out, "installed: "+piPath) || !strings.Contains(out, "installed: "+skillPath) || strings.Contains(out, ".claude") {
		t.Fatalf("unexpected install output: %q", out)
	}
	if _, err := Install([]string{"unknown"}, os.Getenv); err == nil || !strings.Contains(err.Error(), "unknown install target") {
		t.Fatalf("unexpected target error: %v", err)
	}
	if _, err := Install([]string{"pi", "skill"}, os.Getenv); err == nil || !strings.Contains(err.Error(), "at most one target") {
		t.Fatalf("unexpected multiple target error: %v", err)
	}
	if _, err := Install([]string{"--pi-dir"}, os.Getenv); err == nil || !strings.Contains(err.Error(), "requires a path") {
		t.Fatalf("unexpected missing path error: %v", err)
	}
	if out, err := Install([]string{"--help"}, os.Getenv); err != nil || !strings.Contains(out, "neil install") {
		t.Fatalf("unexpected help: %q, %v", out, err)
	}
}

func TestInstallSkillFallsBackWhenPortableDirectoryIsNotWritable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	readonly := filepath.Join(home, ".agents", "skills")
	if err := os.MkdirAll(readonly, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(readonly, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(readonly, 0700) })
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0700); err != nil {
		t.Fatal(err)
	}
	out, err := Install([]string{"skill"}, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	piSkill := filepath.Join(home, ".pi", "agent", "skills", "neil", "SKILL.md")
	claudeSkill := filepath.Join(home, ".claude", "skills", "neil", "SKILL.md")
	if !strings.Contains(out, "installed: "+piSkill) || !strings.Contains(out, "installed: "+claudeSkill) || !strings.Contains(out, "skipped: "+readonly) {
		t.Fatalf("unexpected fallback output: %q", out)
	}
	if _, err := os.Stat(filepath.Join(readonly, "neil", "SKILL.md")); err == nil {
		t.Fatal("wrote into read-only portable skills directory")
	}
	if readInstalled(t, piSkill) != string(neil.Skill) || readInstalled(t, claudeSkill) != string(neil.Skill) {
		t.Error("fallback skill content differs")
	}
}
