// Package harness installs Neil's portable integrations into agent harnesses.
package harness

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ivolejon/neil"
)

const usage = `Usage:
  neil install [TARGETS...] [--pi-dir <path>] [--skills-dir <path>] [--force]

With a terminal and no targets, shows an interactive chooser.
Use arrow keys or j/k to move, Space to toggle, a/n for all/none, Enter install, q cancel.
Targets:
  pi         Pi extension and skill (~/.pi/agent/extensions/neil.ts, ~/.pi/agent/skills/neil/SKILL.md)
  claude     Claude Code skill (~/.claude/skills/neil/SKILL.md)
  opencode   OpenCode skill (~/.config/opencode/skills/neil/SKILL.md)
  codex      Codex / shared Agent Skills skill (~/.agents/skills/neil/SKILL.md)
  skill      Portable Agent Skill (default ~/.agents/skills, or --skills-dir)
  all        All four harness targets

Several targets can be passed: neil install pi claude opencode

--pi-dir       Override the Pi agent config directory (default $PI_CODING_AGENT_DIR or ~/.pi/agent).
--skills-dir   Override the skill root for the 'skill' and 'codex' targets.
--force        Overwrite existing unmanaged files.`

const (
	piMarker    = "// Managed by `neil install pi`."
	skillMarker = "<!-- Managed by `neil install skill`."
)

type config struct {
	home             string
	getenv           func(string) string
	piDir, skillsDir string
	force            bool
}

type spec struct {
	path, label string
	data        []byte
	marker      string
}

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
	if _, writeErr := tmp.Write(data); writeErr != nil {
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

// canCreateDir checks a directory without creating a missing target path.
func canCreateDir(dir string) bool {
	cur := dir
	for {
		info, err := os.Stat(cur)
		if err == nil {
			if !info.IsDir() {
				return false
			}
			return ensureWritableDir(cur) == nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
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

func (c config) piRoot() string {
	if c.piDir != "" {
		return filepath.Clean(c.piDir)
	}
	if dir := c.getenv("PI_CODING_AGENT_DIR"); dir != "" {
		return filepath.Clean(dir)
	}
	return filepath.Join(c.home, ".pi", "agent")
}

func (c config) claudeRoot() string {
	if dir := c.getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Clean(dir)
	}
	return filepath.Join(c.home, ".claude")
}

func (c config) openCodeRoot() string {
	if dir := c.getenv("OPENCODE_CONFIG_DIR"); dir != "" {
		return filepath.Clean(dir)
	}
	base := c.getenv("XDG_CONFIG_HOME")
	if base == "" {
		base = filepath.Join(c.home, ".config")
	}
	return filepath.Join(base, "opencode")
}

func (c config) skillRoot() string {
	if c.skillsDir != "" {
		return filepath.Clean(c.skillsDir)
	}
	return filepath.Join(c.home, ".agents", "skills")
}

func (c config) specs(id string) []spec {
	skill := func(root string) spec {
		return spec{filepath.Join(root, "neil", "SKILL.md"), "Neil skill", neil.Skill, skillMarker}
	}
	switch id {
	case "pi":
		root := c.piRoot()
		return []spec{
			{filepath.Join(root, "extensions", "neil.ts"), "Pi extension", neil.PiExtension, piMarker},
			skill(filepath.Join(root, "skills")),
		}
	case "claude":
		return []spec{skill(filepath.Join(c.claudeRoot(), "skills"))}
	case "opencode":
		return []spec{skill(filepath.Join(c.openCodeRoot(), "skills"))}
	case "codex", "skill":
		return []spec{skill(c.skillRoot())}
	default:
		return nil
	}
}

func (c config) label(id string) string {
	switch id {
	case "pi":
		return "Pi (extension + skill)"
	case "claude":
		return "Claude Code (skill)"
	case "opencode":
		return "OpenCode (skill)"
	case "codex":
		return "Codex / shared Agent Skills (skill)"
	default:
		return "Agent Skill"
	}
}

func (c config) detected(id string) bool {
	switch id {
	case "pi":
		info, err := os.Stat(c.piRoot())
		return err == nil && info.IsDir()
	case "claude":
		info, err := os.Stat(c.claudeRoot())
		return err == nil && info.IsDir()
	case "opencode":
		info, err := os.Stat(c.openCodeRoot())
		return err == nil && info.IsDir()
	case "codex":
		if info, err := os.Stat(filepath.Join(c.home, ".codex")); err == nil && info.IsDir() {
			return true
		}
		info, err := os.Stat(filepath.Join(c.home, ".agents"))
		return err == nil && info.IsDir()
	}
	return false
}

func (c config) writable(id string) bool {
	for _, s := range c.specs(id) {
		if !canCreateDir(filepath.Dir(s.path)) {
			return false
		}
	}
	return true
}

func (c config) shortPath(path string) string {
	if path == c.home {
		return "~"
	}
	if strings.HasPrefix(path, c.home+string(os.PathSeparator)) {
		return "~" + path[len(c.home):]
	}
	return path
}

func (c config) pathSummary(id string) string {
	switch id {
	case "pi":
		return c.shortPath(c.piRoot())
	case "claude":
		return c.shortPath(filepath.Join(c.claudeRoot(), "skills"))
	case "opencode":
		return c.shortPath(filepath.Join(c.openCodeRoot(), "skills"))
	default:
		return c.shortPath(c.skillRoot())
	}
}

type menuKey int

const (
	keyNone menuKey = iota
	keyUp
	keyDown
	keySpace
	keyEnter
	keyCancel
	keyAll
	keyClear
)

func readMenuKey(r *bufio.Reader) (menuKey, error) {
	b, err := r.ReadByte()
	if err != nil {
		return keyNone, err
	}
	switch b {
	case 3, 'q', 'Q':
		return keyCancel, nil
	case ' ':
		return keySpace, nil
	case '\r', '\n':
		return keyEnter, nil
	case 'a', 'A':
		return keyAll, nil
	case 'n', 'N':
		return keyClear, nil
	case 'k':
		return keyUp, nil
	case 'j':
		return keyDown, nil
	case 27:
		// Escape alone cancels; an escape sequence starting with [ or O is an arrow.
		if r.Buffered() == 0 {
			return keyCancel, nil
		}
		first, err := r.ReadByte()
		if err != nil {
			return keyCancel, nil
		}
		if first != '[' && first != 'O' {
			return keyNone, nil
		}
		if r.Buffered() == 0 {
			return keyNone, nil
		}
		second, err := r.ReadByte()
		if err != nil {
			return keyNone, nil
		}
		switch second {
		case 'A':
			return keyUp, nil
		case 'B':
			return keyDown, nil
		default:
			return keyNone, nil
		}
	}
	return keyNone, nil
}

func chooseTargets(c config, in io.Reader, out io.Writer) ([]string, error) {
	if in == nil || out == nil {
		return nil, errors.New("interactive install requires input and output")
	}
	var restore func()
	if f, ok := in.(*os.File); ok && IsTerminal(f) {
		if r, err := makeRaw(f); err == nil {
			restore = r
			defer restore()
		}
	}
	color := false
	if f, ok := out.(*os.File); ok && IsTerminal(f) {
		color = true
		fmt.Fprint(out, "\x1b[?1049h\x1b[?25l")
		defer fmt.Fprint(out, "\x1b[?25h\x1b[?1049l")
	}
	ids := []string{"pi", "claude", "opencode", "codex"}
	selected := make(map[string]bool)
	for _, id := range ids {
		if c.detected(id) && c.writable(id) {
			selected[id] = true
		}
	}
	cursor := 0
	notice := ""
	rendered := 0
	render := func() {
		lines := []string{"Install Neil for"}
		for i, id := range ids {
			mark := "[ ]"
			if selected[id] {
				mark = "[x]"
			}
			cursorMark := "  "
			if i == cursor {
				cursorMark = ">"
			}
			var notes []string
			if !c.detected(id) {
				notes = append(notes, "not detected")
			}
			if !c.writable(id) {
				notes = append(notes, "not writable")
			}
			note := ""
			if len(notes) > 0 {
				note = " (" + strings.Join(notes, ", ") + ")"
			}
			line := fmt.Sprintf("%s %d. %s %s — %s%s", cursorMark, i+1, mark, c.label(id), c.pathSummary(id), note)
			if color && i == cursor {
				line = "\x1b[1m" + line + "\x1b[0m"
			}
			lines = append(lines, line)
		}
		lines = append(lines, notice, "↑/↓ or j/k move · Space toggle · a all · n none · Enter install · q cancel")
		if color {
			fmt.Fprint(out, "\x1b[2J\x1b[H"+strings.Join(lines, "\n"))
			rendered = len(lines)
		} else if rendered == 0 {
			fmt.Fprint(out, strings.Join(lines, "\n"))
			rendered = len(lines)
		}
	}
	reader := bufio.NewReader(in)
	for {
		render()
		key, err := readMenuKey(reader)
		if err != nil {
			if errors.Is(err, io.EOF) {
				fmt.Fprintln(out)
				return nil, nil
			}
			return nil, err
		}
		switch key {
		case keyUp:
			cursor = (cursor - 1 + len(ids)) % len(ids)
			notice = ""
		case keyDown:
			cursor = (cursor + 1) % len(ids)
			notice = ""
		case keySpace:
			selected[ids[cursor]] = !selected[ids[cursor]]
			notice = ""
		case keyAll:
			for _, id := range ids {
				selected[id] = true
			}
			notice = ""
		case keyClear:
			for _, id := range ids {
				delete(selected, id)
			}
			notice = ""
		case keyCancel:
			fmt.Fprintln(out)
			return nil, nil
		case keyEnter:
			if len(selected) == 0 {
				notice = "Select at least one target with Space."
				continue
			}
			var chosen []string
			for _, id := range ids {
				if selected[id] {
					chosen = append(chosen, id)
				}
			}
			fmt.Fprintln(out)
			return chosen, nil
		}
	}
}

func parseTargets(args []string, c *config) (ids []string, interactiveRequested bool, showHelp bool, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--help", "-h":
			showHelp = true
		case "--force":
			c.force = true
		case "--pi-dir", "--skills-dir":
			if i+1 == len(args) || strings.HasPrefix(args[i+1], "--") {
				return nil, false, false, fmt.Errorf("%s requires a path", arg)
			}
			i++
			if arg == "--pi-dir" {
				c.piDir = args[i]
			} else {
				c.skillsDir = args[i]
			}
		default:
			if strings.HasPrefix(arg, "-") {
				return nil, false, false, fmt.Errorf("unknown option: %s", arg)
			}
			for _, part := range strings.Split(arg, ",") {
				part = strings.TrimSpace(part)
				if part == "" {
					continue
				}
				switch part {
				case "all":
					ids = append(ids, "pi", "claude", "opencode", "codex")
				case "pi", "claude", "opencode", "codex", "skill":
					ids = append(ids, part)
				default:
					return nil, false, false, fmt.Errorf("unknown install target %q; use pi, claude, opencode, codex, skill or all", part)
				}
			}
		}
	}
	return ids, len(ids) == 0, showHelp, nil
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}

// Install parses `neil install` arguments and writes the selected integrations.
// With a terminal and no target, interactive enables the chooser. Without a
// terminal, detected writable harnesses are installed non-interactively.
func Install(args []string, getenv func(string) string, in io.Reader, out io.Writer, interactive bool) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("cannot determine home directory")
	}
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	c := config{home: home, getenv: getenv}
	ids, noTargets, showHelp, err := parseTargets(args, &c)
	if err != nil {
		return "", err
	}
	if showHelp {
		return usage, nil
	}
	if noTargets {
		if interactive {
			ids, err = chooseTargets(c, in, out)
			if err != nil {
				return "", err
			}
			if len(ids) == 0 {
				return "", nil
			}
		} else {
			for _, id := range []string{"pi", "claude", "opencode", "codex"} {
				if c.detected(id) && c.writable(id) {
					ids = append(ids, id)
				}
			}
			if len(ids) == 0 {
				return "", errors.New("no writable harness detected; pass a target such as 'neil install pi' or use an interactive terminal")
			}
		}
	}
	ids = uniqueStrings(ids)
	var plans []plan
	seenPaths := make(map[string]bool)
	for _, id := range ids {
		for _, s := range c.specs(id) {
			if seenPaths[s.path] {
				continue
			}
			seenPaths[s.path] = true
			p, err := planInstall(s.path, s.label, s.data, s.marker, c.force)
			if err != nil {
				return "", err
			}
			plans = append(plans, p)
		}
	}
	return apply(plans)
}
