// Package harness installs Neil's portable integrations into agent harnesses.
package harness

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ivolejon/neil"
)

const usage = `Usage:
  neil install [all|pi|skill] [--pi-dir <path>] [--skills-dir <path>] [--force]

With no target, installs both the global Pi extension and the portable Agent Skill.
  pi     Install the Pi extension into <pi-agent-dir>/extensions/neil.ts
  skill  Install SKILL.md into <skills-dir>/neil/SKILL.md (or default harness skill dirs)

--pi-dir       Override the Pi agent config directory (default $PI_CODING_AGENT_DIR or ~/.pi/agent).
--skills-dir   Override the skills root directory. Omit to use ~/.agents/skills and, when present, ~/.claude/skills.
--force        Overwrite an existing unmanaged file.`

const (
	piMarker    = "// Managed by `neil install pi`."
	skillMarker = "<!-- Managed by `neil install skill`."
)

type plan struct {
	path, label, status string
	data                []byte
}

func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".neil-install-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, writeErr := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return writeErr
	}
	if err := tmp.Chmod(0644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func planInstall(path, label string, data []byte, marker string, force bool) (plan, error) {
	p := plan{path: path, label: label, data: data}
	existing, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		p.status = "installed"
		return p, nil
	}
	if err != nil {
		return plan{}, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return plan{}, err
	}
	if !info.Mode().IsRegular() {
		return plan{}, fmt.Errorf("%s destination %s is not a regular file", label, path)
	}
	if bytes.Equal(existing, data) {
		p.status = "unchanged"
		return p, nil
	}
	if !bytes.Contains(existing, []byte(marker)) && !force {
		return plan{}, fmt.Errorf("%s already exists at %s and is not managed by neil; use --force to overwrite", label, path)
	}
	p.status = "updated"
	return p, nil
}

func ensureWritableDir(dir string) error {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".neil-install-check-*")
	if err != nil {
		return err
	}
	name := f.Name()
	closeErr := f.Close()
	removeErr := os.Remove(name)
	return errors.Join(closeErr, removeErr)
}

func apply(plans []plan) (string, error) {
	for _, p := range plans {
		if p.status == "unchanged" {
			continue
		}
		if err := ensureWritableDir(filepath.Dir(p.path)); err != nil {
			return "", fmt.Errorf("install %s at %s: directory is not writable: %w", p.label, p.path, err)
		}
	}
	var out strings.Builder
	for _, p := range plans {
		if p.status != "unchanged" {
			if err := atomicWrite(p.path, p.data); err != nil {
				return "", fmt.Errorf("install %s at %s: %w", p.label, p.path, err)
			}
		}
		fmt.Fprintf(&out, "%s: %s\n", p.status, p.path)
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

func skillRoots(home, explicit string) (roots []string, skipped []string) {
	if explicit != "" {
		return []string{filepath.Clean(explicit)}, nil
	}
	portable := filepath.Join(home, ".agents", "skills")
	if err := ensureWritableDir(portable); err == nil {
		roots = append(roots, portable)
	} else {
		skipped = append(skipped, portable+" (not writable)")
		piSkills := filepath.Join(home, ".pi", "agent", "skills")
		if err := ensureWritableDir(piSkills); err == nil {
			roots = append(roots, piSkills)
		} else {
			skipped = append(skipped, piSkills+" (not writable)")
		}
	}
	if info, err := os.Stat(filepath.Join(home, ".claude")); err == nil && info.IsDir() {
		claudeSkills := filepath.Join(home, ".claude", "skills")
		if err := ensureWritableDir(claudeSkills); err == nil {
			roots = append(roots, claudeSkills)
		} else {
			skipped = append(skipped, claudeSkills+" (not writable)")
		}
	}
	return roots, skipped
}

// Install parses `neil install` arguments and writes the selected integrations.
func Install(args []string, getenv func(string) string) (string, error) {
	target := "all"
	piDir, skillsDir := "", ""
	force := false
	seenTarget := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--help", "-h":
			return usage, nil
		case "--force":
			force = true
		case "--pi-dir", "--skills-dir":
			if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") {
				return "", fmt.Errorf("%s requires a path", arg)
			}
			i++
			if arg == "--pi-dir" {
				piDir = args[i]
			} else {
				skillsDir = args[i]
			}
		default:
			if strings.HasPrefix(arg, "-") {
				return "", fmt.Errorf("unknown option: %s", arg)
			}
			if seenTarget {
				return "", fmt.Errorf("install takes at most one target (all, pi or skill): %s", arg)
			}
			seenTarget = true
			switch arg {
			case "all", "pi", "skill":
				target = arg
			default:
				return "", fmt.Errorf("unknown install target %q; use all, pi or skill", arg)
			}
		}
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("cannot determine home directory")
	}
	var plans []plan
	var skipped []string
	if target == "all" || target == "pi" {
		if piDir == "" {
			piDir = getenv("PI_CODING_AGENT_DIR")
		}
		if piDir == "" {
			piDir = filepath.Join(home, ".pi", "agent")
		}
		path := filepath.Join(piDir, "extensions", "neil.ts")
		p, err := planInstall(path, "Pi extension", neil.PiExtension, piMarker, force)
		if err != nil {
			return "", err
		}
		plans = append(plans, p)
	}
	if target == "all" || target == "skill" {
		var roots []string
		roots, skipped = skillRoots(home, skillsDir)
		if len(roots) == 0 {
			return "", errors.New("no writable skills directory found; pass --skills-dir <path>")
		}
		for _, root := range roots {
			path := filepath.Join(root, "neil", "SKILL.md")
			p, err := planInstall(path, "Neil skill", neil.Skill, skillMarker, force)
			if err != nil {
				return "", err
			}
			plans = append(plans, p)
		}
	}
	out, err := apply(plans)
	if err != nil {
		return "", err
	}
	for _, line := range skipped {
		out += "\nskipped: " + line
	}
	return out, nil
}
