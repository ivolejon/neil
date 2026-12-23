package harness

import (
	"bytes"
	"os"
	"path/filepath"
)

// IntegrationStatus describes one installed or missing harness resource.
type IntegrationStatus struct {
	Name, Path string
	Installed  bool
	Managed    bool
}

// Status lists the expected harness integration files without modifying them.
func Status(getenv func(string) string) []IntegrationStatus {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	c := config{home: home, getenv: getenv}
	piRoot := c.piRoot()
	entries := []struct {
		name, path, marker string
	}{
		{"Pi extension", filepath.Join(piRoot, "extensions", "neil.ts"), piMarker},
		{"Pi skill", filepath.Join(piRoot, "skills", "neil", "SKILL.md"), skillMarker},
		{"Claude Code skill", filepath.Join(c.claudeRoot(), "skills", "neil", "SKILL.md"), skillMarker},
		{"OpenCode skill", filepath.Join(c.openCodeRoot(), "skills", "neil", "SKILL.md"), skillMarker},
		{"Codex / shared skill", filepath.Join(c.skillRoot(), "neil", "SKILL.md"), skillMarker},
	}
	var status []IntegrationStatus
	for _, entry := range entries {
		item := IntegrationStatus{Name: entry.name, Path: entry.path}
		if data, err := os.ReadFile(entry.path); err == nil {
			item.Installed = true
			item.Managed = bytes.Contains(data, []byte(entry.marker))
		}
		status = append(status, item)
	}
	return status
}
