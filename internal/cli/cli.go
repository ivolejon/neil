// Package cli implements neil's worker commands.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ivolejon/neil/internal/integration"
	"github.com/ivolejon/neil/internal/store"
)

const Usage = `Usage: neil <command> [options]

Runner:
  neil run <repo> <task.md> <config.json>
  neil dashboard <run-directory>

Board:
  neil board read
  neil board write <TYPE> <text> [--detail <file>] [--delegation <id>]
  neil board grep [words] [--types TYPE|TYPE] [--limit <n>]
  neil board unfold <G1,G2>

Messages:
  neil msg send <slot|team> <text>
  neil msg inbox

Work and lifecycle:
  neil claim <text> [--delegation <id>]
  neil retire [--reason <text>]

Peer review and merge:
  neil review request <branch> [--note <text>]
  neil review list
  neil review show <id>
  neil review approve <id> [--note <text>]
  neil review changes <id> --note <text>
  neil merge <branch>`

type worker struct {
	runDir, slot, account, cwd string
}

type runConfig struct {
	PeerReview *bool  `json:"peerReview"`
	Checks     string `json:"checks"`
}

// Main dispatches a worker command. The executable handles run and dashboard.
func Main(argv []string, getenv func(string) string, cwd string) (string, error) {
	if len(argv) == 0 || argv[0] == "--help" || argv[0] == "-h" {
		return Usage, nil
	}
	w := worker{runDir: getenv("NEIL_RUN"), slot: getenv("NEIL_SLOT"), account: getenv("NEIL_ACCOUNT"), cwd: cwd}
	if w.runDir == "" || w.slot == "" || w.account == "" {
		return "", errors.New("NEIL_RUN, NEIL_SLOT and NEIL_ACCOUNT must be set")
	}
	config, err := loadRunConfig(w.runDir)
	if err != nil {
		return "", err
	}
	command, args := argv[0], argv[1:]
	switch command {
	case "board":
		return w.board(args)
	case "msg":
		return w.message(args)
	case "claim":
		if err := w.assertActive(); err != nil {
			return "", err
		}
		pos, flags, err := parseOptions(args, "delegation")
		if err != nil {
			return "", err
		}
		if len(pos) != 1 {
			return "", errors.New("claim requires <text> (quote the text)")
		}
		note, err := store.AppendNote(w.runDir, store.Note{Type: "CLAIM", Text: pos[0], Slot: w.slot, Account: w.account, DelegationID: flags["delegation"]})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("claimed %s (expires %s)", note.Label, note.ExpiresAt), nil
	case "retire":
		_, flags, err := parseOptions(args, "reason")
		if err != nil {
			return "", err
		}
		already, _, err := store.RetireGeneration(w.runDir, w.slot, w.account, flags["reason"])
		if err != nil {
			return "", err
		}
		if already {
			return w.account + " is already retired", nil
		}
		return "retired " + w.account, nil
	case "review":
		return w.review(args)
	case "merge":
		if err := w.assertActive(); err != nil {
			return "", err
		}
		pos, _, err := parseOptions(args)
		if err != nil {
			return "", err
		}
		if len(pos) != 1 {
			return "", errors.New("merge requires <branch>")
		}
		return integration.Merge(w.runDir, w.cwd, w.slot, w.account, pos[0], config.PeerReview == nil || *config.PeerReview, config.Checks)
	default:
		return "", fmt.Errorf("unknown command: %s", command)
	}
}

func loadRunConfig(dir string) (runConfig, error) {
	var config runConfig
	file := filepath.Join(dir, "run.json")
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, err
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return config, fmt.Errorf("parse %s: %w", file, err)
	}
	return config, nil
}

func (w worker) assertActive() error {
	identity, err := store.GetIdentity(w.runDir, w.slot)
	switch {
	case err != nil:
		return err
	case identity == nil:
		return fmt.Errorf("no identity for %s", w.slot)
	case identity.Account != w.account:
		return fmt.Errorf("identity %s is no longer active for %s", w.account, w.slot)
	case identity.Status == "retired":
		return fmt.Errorf("identity %s has retired", w.account)
	default:
		return nil
	}
}

func subcommand(args []string) (string, []string) {
	if len(args) == 0 {
		return "(none)", nil
	}
	return args[0], args[1:]
}

func parseOptions(args []string, valueFlags ...string) ([]string, map[string]string, error) {
	var pos []string
	flags := make(map[string]string)
	for i := 0; i < len(args); i++ {
		name, found := strings.CutPrefix(args[i], "--")
		if !found {
			pos = append(pos, args[i])
			continue
		}
		if !slices.Contains(valueFlags, name) {
			return nil, nil, fmt.Errorf("unknown option --%s", name)
		}
		if i+1 == len(args) {
			return nil, nil, fmt.Errorf("--%s requires a value", name)
		}
		i++
		flags[name] = args[i]
	}
	return pos, flags, nil
}

func (w worker) board(argv []string) (string, error) {
	command, args := subcommand(argv)
	switch command {
	case "read":
		return store.BoardRead(w.runDir)
	case "write":
		if err := w.assertActive(); err != nil {
			return "", err
		}
		pos, flags, err := parseOptions(args, "detail", "delegation")
		if err != nil {
			return "", err
		}
		if len(pos) != 2 {
			return "", errors.New("board write requires <TYPE> <text> (quote the text)")
		}
		detail, err := readDetail(w.cwd, flags["detail"])
		if err != nil {
			return "", err
		}
		note, err := store.AppendNote(w.runDir, store.Note{
			Type: pos[0], Text: pos[1], Detail: detail, DelegationID: flags["delegation"], Slot: w.slot, Account: w.account,
		})
		if err != nil {
			return "", err
		}
		return "admitted " + note.Label, nil
	case "grep":
		pos, flags, err := parseOptions(args, "types", "limit")
		if err != nil {
			return "", err
		}
		words := strings.Join(pos, " ")
		result, err := store.BoardGrep(w.runDir, words, flags["types"], grepLimit(flags["limit"]))
		if err != nil {
			return "", err
		}
		switch {
		case result.Total == 0:
			forWords := ""
			if words != "" {
				forWords = " for [" + words + "]"
			}
			return "no match" + forWords + " in the full board history (0 of 0).", nil
		case result.Truncated:
			return fmt.Sprintf("%s\n\nshowing %d of %d matches - narrow the terms", result.Rendered, result.Returned, result.Total), nil
		case result.Total == 1:
			return result.Rendered + "\n\n1 match (complete).", nil
		default:
			return fmt.Sprintf("%s\n\n%d matches (complete).", result.Rendered, result.Total), nil
		}
	case "unfold":
		pos, _, err := parseOptions(args)
		if err != nil {
			return "", err
		}
		var labels []string
		for _, arg := range pos {
			for _, label := range strings.Split(arg, ",") {
				if label = strings.TrimSpace(label); label != "" {
					labels = append(labels, label)
				}
			}
		}
		if len(labels) == 0 {
			return "", errors.New("board unfold requires at least one label")
		}
		result, err := store.UnfoldNotes(w.runDir, labels)
		if err != nil {
			return "", err
		}
		var blocks []string
		for _, note := range result.Results {
			detail := note.Detail
			if detail == "" {
				detail = "(no detail)"
			}
			blocks = append(blocks, fmt.Sprintf("[%s %s/%s] %s\n%s", note.Label, note.Slot, note.Type, note.Text, detail))
		}
		if len(result.Unknown) != 0 {
			blocks = append(blocks, "unknown labels: "+strings.Join(result.Unknown, ", "))
		}
		if result.Dropped != 0 {
			blocks = append(blocks, fmt.Sprintf("dropped %d labels over the cap", result.Dropped))
		}
		if len(blocks) == 0 {
			return "(nothing unfolded)", nil
		}
		return strings.Join(blocks, "\n\n"), nil
	default:
		return "", fmt.Errorf("unknown board command: %s", command)
	}
}

func readDetail(cwd, path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(cwd, path)
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	const capBytes = 1 << 20
	data, err := io.ReadAll(io.LimitReader(file, capBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > capBytes {
		return "", errors.New("detail is larger than 1 MiB")
	}
	if !utf8.Valid(data) {
		// Validate the decoded UTF-8 byte length in AppendNote, not just
		// the original file length, when replacement runes are needed.
		return string([]rune(string(data))), nil
	}
	return string(data), nil
}

func grepLimit(value string) int {
	limit, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	switch {
	case err != nil, limit == 0, math.IsNaN(limit), limit > 500:
		return 500
	case limit < 1:
		return 1
	default:
		return int(limit)
	}
}

func (w worker) message(argv []string) (string, error) {
	command, args := subcommand(argv)
	switch command {
	case "send":
		if err := w.assertActive(); err != nil {
			return "", err
		}
		pos, _, err := parseOptions(args)
		if err != nil {
			return "", err
		}
		if len(pos) != 2 {
			return "", errors.New("msg send requires <slot|team> <text> (quote the text)")
		}
		msg, err := store.AppendMessage(w.runDir, store.Message{From: w.slot, FromAccount: w.account, To: pos[0], Text: pos[1]})
		if err != nil {
			return "", err
		}
		return "sent " + msg.ID, nil
	case "inbox":
		cursor, err := store.ReadCursor(w.runDir, w.slot)
		if err != nil {
			return "", err
		}
		messages, err := store.ReadMessages(w.runDir)
		if err != nil {
			return "", err
		}
		visible := messages[:0]
		for _, msg := range messages {
			if msg.Seq > cursor.MessageSeq && store.MessageVisibleTo(msg, w.slot, w.account) {
				visible = append(visible, msg)
			}
		}
		if len(visible) == 0 {
			return "(no unread messages)", nil
		}
		return store.RenderMessages(visible), nil
	default:
		return "", fmt.Errorf("unknown msg command: %s", command)
	}
}

func (w worker) review(argv []string) (string, error) {
	command, args := subcommand(argv)
	switch command {
	case "list":
		return integration.List(w.runDir)
	case "show":
		pos, _, err := parseOptions(args)
		if err != nil {
			return "", err
		}
		if len(pos) != 1 {
			return "", errors.New("review show requires <id>")
		}
		return integration.Show(w.runDir, pos[0])
	case "request", "approve", "changes":
		if err := w.assertActive(); err != nil {
			return "", err
		}
		pos, flags, err := parseOptions(args, "note")
		if err != nil {
			return "", err
		}
		if command == "request" {
			if len(pos) != 1 {
				return "", errors.New("review request requires <branch> [--note <text>]")
			}
			return integration.Request(w.runDir, w.cwd, w.slot, w.account, pos[0], flags["note"])
		}
		if len(pos) != 1 {
			return "", fmt.Errorf("review %s requires <id>", command)
		}
		return integration.Respond(w.runDir, w.cwd, w.slot, w.account, pos[0], command, flags["note"])
	default:
		return "", fmt.Errorf("unknown review command: %s", command)
	}
}
