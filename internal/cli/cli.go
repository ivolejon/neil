// Package cli implements Neil's agent commands.
package cli

import (
	"context"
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
	"time"
	"unicode/utf8"

	"github.com/ivolejon/neil/internal/gitutil"
	"github.com/ivolejon/neil/internal/integration"
	"github.com/ivolejon/neil/internal/sandbox"
	"github.com/ivolejon/neil/internal/store"
)

const Usage = `Usage: neil <command> [options]

Runner:
  neil "<prompt>"
  neil run <repo> "<prompt>"
  neil run <repo> <task.md> <config.json>
  neil dashboard <run-directory>

Setup:
  neil install [pi|claude|opencode|codex|skill|all] [--pi-dir <path>] [--skills-dir <path>] [--force]
  neil update [--check]
  neil doctor
  neil quickstart [repo]

Board:
  neil board read
  neil board write <TYPE> <text> [--detail <file>] [--delegation <id>]
  neil board grep [words] [--types TYPE|TYPE] [--limit <n>]
  neil board unfold <G1,G2>

Messages:
  neil msg send <agent-N|team> <text>
  neil msg inbox
  neil msg ack <id>

Work and lifecycle:
  neil work add <title> [--files a,b] [--depends W1,W2]
  neil work list
  neil work claim <id>
  neil work done <id>
  neil claim <text> [--delegation <id>]
  neil recruit <task>
  neil recruit --status
  neil retire [--reason <text>]

Peer review and merge:
  neil review request <branch> [--note <text>]
  neil review list
  neil review show <id>
  neil review approve <id> [--note <text>]
  neil review changes <id> --note <text>
  neil merge <branch>
  neil finish <branch> [--idea <text>]
  neil check

Specialist test reporting:
  neil test report --suite <name> --status <passed|failed|error|skipped> [--summary <text>] [--artifact <path>]
  neil test list

MCP:
  neil mcp`

const RecruitUsage = `Usage: neil recruit <task>
       neil recruit --status
       neil recruit --help | -h

Queues one concrete <task> for recruitment. Use --status to check active
agents, free capacity, queued requests and decisions without queuing a task.`

type recruitArgs struct {
	task   string
	status bool
	help   bool
}

// parseRecruitArgs parses recruit flags without touching run state. Unknown
// options fail instead of being treated as task text.
func parseRecruitArgs(args []string) (recruitArgs, error) {
	var parsed recruitArgs
	var positional []string
	flagsDone := false
	for _, arg := range args {
		if !flagsDone {
			switch arg {
			case "--help", "-h":
				return recruitArgs{help: true}, nil
			case "--status":
				if parsed.status {
					return recruitArgs{}, errors.New("recruit --status may be given only once")
				}
				parsed.status = true
				continue
			case "--":
				flagsDone = true
				continue
			}
			if strings.HasPrefix(arg, "-") && arg != "-" {
				return recruitArgs{}, fmt.Errorf("unknown option %s for recruit; run 'neil recruit --help' for usage", arg)
			}
		}
		positional = append(positional, arg)
	}
	if parsed.status {
		if len(positional) != 0 {
			return recruitArgs{}, errors.New("recruit --status takes no <task> argument")
		}
		return parsed, nil
	}
	if len(positional) != 1 {
		return recruitArgs{}, errors.New("recruit requires one concrete <task> (quote the task), or --status to check requests")
	}
	parsed.task = positional[0]
	return parsed, nil
}

type session struct {
	// The shared board and review schemas reuse both identity envelope fields.
	runDir, slot, account, cwd string
	buildCacheDir              string
	sandbox                    *sandbox.Runtime
	stable                     bool
}

type runConfig struct {
	PeerReview    *bool           `json:"peerReview"`
	Checks        string          `json:"checks"`
	InitialAgents *int            `json:"initialAgents"`
	MaxAgents     int             `json:"maxAgents"`
	AutoMerge     *bool           `json:"autoMerge"`
	Sandbox       *sandbox.Record `json:"sandbox"`
}

// Main dispatches an agent command. The executable handles run and dashboard.
func Main(argv []string, getenv func(string) string, cwd string) (string, error) {
	if len(argv) == 0 || argv[0] == "--help" || argv[0] == "-h" {
		return Usage, nil
	}
	command, args := argv[0], argv[1:]
	var recruit recruitArgs
	if command == "recruit" {
		var err error
		recruit, err = parseRecruitArgs(args)
		if err != nil {
			return "", err
		}
		if recruit.help {
			return RecruitUsage, nil
		}
	}
	w := session{runDir: getenv("NEIL_RUN"), cwd: cwd, buildCacheDir: getenv("NEIL_BUILD_CACHE_DIR")}
	if w.runDir == "" {
		return "", errors.New("NEIL_RUN and NEIL_AGENT must be set; run from a Neil agent turn")
	}
	config, err := loadRunConfig(w.runDir)
	if err != nil {
		return "", err
	}
	if config.Sandbox != nil && config.Sandbox.LockProtocol != "" {
		if config.Sandbox.LockProtocol != store.DirectoryLockProtocol {
			return "", fmt.Errorf("unsupported run lock protocol %q", config.Sandbox.LockProtocol)
		}
		enabled, err := store.DirectoryLocksEnabled(w.runDir)
		if err != nil {
			return "", err
		}
		if !enabled {
			return "", errors.New("sandbox run is missing its directory locking marker")
		}
	}
	if config.Sandbox != nil && config.Sandbox.Mode == "docker" && getenv("NEIL_SANDBOX_INNER") != "1" {
		// Host-side CLI commands wrap configured checks in the same sandbox
		// recorded in run.json. Inside the sandbox the CLI runs checks
		// natively in that container and must not nest another Docker.
		w.sandbox, err = sandbox.NewChecksRuntime(*config.Sandbox, w.runDir)
		if err != nil {
			return "", err
		}
	}
	agent := getenv("NEIL_AGENT")
	if config.InitialAgents != nil || agent != "" {
		if !store.ValidAgentID(agent) {
			return "", errors.New("NEIL_AGENT must be set to your agent-N identity; run from a Neil agent turn")
		}
		w.slot, w.account, w.stable = agent, agent, true
	} else {
		// Legacy run environments only.
		w.slot, w.account = getenv("NEIL_SLOT"), getenv("NEIL_ACCOUNT")
		if w.slot == "" || w.account == "" {
			return "", errors.New("NEIL_RUN and NEIL_AGENT must be set; run from a Neil agent turn")
		}
	}
	switch command {
	case "board":
		return w.board(args)
	case "msg":
		return w.message(args)
	case "work":
		return w.work(args)
	case "claim":
		if err := w.assertActive(); err != nil {
			return "", err
		}
		if err := w.assertMayModify(); err != nil {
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
	case "recruit":
		return w.recruit(recruit, config)
	case "retire":
		_, flags, err := parseOptions(args, "reason")
		if err != nil {
			return "", err
		}
		already, _, err := store.RetireIdentity(w.runDir, w.slot, w.account, flags["reason"])
		if err != nil {
			return "", err
		}
		if already {
			return w.account + " is already retired", nil
		}
		return "retired " + w.account, nil
	case "review":
		return w.review(args)
	case "test":
		return w.test(args)
	case "merge":
		if err := w.assertActive(); err != nil {
			return "", err
		}
		if err := w.assertMayModify(); err != nil {
			return "", err
		}
		pos, _, err := parseOptions(args)
		if err != nil {
			return "", err
		}
		if len(pos) != 1 {
			return "", errors.New("merge requires <branch>")
		}
		result, err := integration.MergeWithResultWithSandbox(context.Background(), w.runDir, w.cwd, w.slot, w.account, pos[0], config.PeerReview == nil || *config.PeerReview, config.Checks, w.buildCacheDir, w.sandbox)
		return result.Summary, err
	case "finish":
		return w.finish(args, config)
	case "check":
		return w.check(args, config)
	default:
		return "", fmt.Errorf("unknown command: %s", command)
	}
}

// finish performs the safe end-of-review path in one call. Merge still
// enforces the current head's peer approval and configured checks; only after
// that succeeds does it publish a factual patch summary, close the agent's
// claimed work items and retire the identity.
func (w session) finish(args []string, config runConfig) (string, error) {
	if err := w.assertActive(); err != nil {
		return "", err
	}
	if err := w.assertMayModify(); err != nil {
		return "", err
	}
	pos, flags, err := parseOptions(args, "idea")
	if err != nil {
		return "", err
	}
	if len(pos) != 1 {
		return "", errors.New("finish requires <branch> [--idea <text>]")
	}
	branch := pos[0]
	peerReview := config.PeerReview == nil || *config.PeerReview
	result, err := integration.MergeWithResultWithSandbox(context.Background(), w.runDir, w.cwd, w.slot, w.account, branch, peerReview, config.Checks, w.buildCacheDir, w.sandbox)
	if err != nil {
		return "", err
	}
	idea := strings.TrimSpace(flags["idea"])
	if idea == "" {
		idea = "Finished " + branch
	}
	delegation := integration.RequestDelegation(w.runDir, branch)
	if delegation == "" {
		delegation = store.LatestOpenDelegation(w.runDir, w.account)
	}
	note, err := store.AppendNote(w.runDir, store.Note{
		Type: "PATCH_SUMMARY", Text: store.PatchSummaryText(result.Files, idea, config.Checks),
		Slot: w.slot, Account: w.account, DelegationID: delegation,
	})
	if err != nil {
		return "", fmt.Errorf("merged %s, but recording the patch summary failed: %w", branch, err)
	}
	completed, workErr := store.CompleteClaimedWorkItems(w.runDir, store.AgentActor(w.account))
	_, _, retireErr := store.RetireIdentity(w.runDir, w.slot, w.account, "Finished "+branch)
	if retireErr != nil {
		return "", errors.Join(fmt.Errorf("merged %s and recorded %s, but retirement failed: %w", branch, note.Label, retireErr), workErr)
	}
	var lines []string
	lines = append(lines, result.Summary)
	lines = append(lines, fmt.Sprintf("patch summary %s; retired %s", note.Label, w.account))
	if len(completed) > 0 {
		lines = append(lines, "completed work items: "+strings.Join(completed, ", "))
	}
	if workErr != nil {
		lines = append(lines, "work item warnings: "+workErr.Error())
	}
	return strings.Join(lines, "\n"), nil
}

// check runs the configured check once on a clean committed tree and records
// the passing result for that exact tree. Merge and auto-merge reuse it only
// for the same tree and exact command.
func (w session) check(args []string, config runConfig) (string, error) {
	if err := w.assertActive(); err != nil {
		return "", err
	}
	pos, _, err := parseOptions(args)
	if err != nil {
		return "", err
	}
	if len(pos) != 0 {
		return "", errors.New("check takes no arguments")
	}
	checks := strings.TrimSpace(config.Checks)
	if checks == "" {
		return "no configured check", nil
	}
	status, err := gitutil.Run(context.Background(), w.cwd, "status", "--porcelain")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(status) != "" {
		return "", errors.New("neil check requires a clean working tree; commit changes first so the result is tied to an exact tree")
	}
	head, err := gitutil.Run(context.Background(), w.cwd, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	head = strings.TrimSpace(head)
	tree, err := gitutil.Run(context.Background(), w.cwd, "rev-parse", "HEAD^{tree}")
	if err != nil {
		return "", err
	}
	tree = strings.TrimSpace(tree)
	short := tree
	if len(short) > 12 {
		short = short[:12]
	}
	if cached, err := store.FindPassingCheck(w.runDir, tree, checks); err != nil {
		return "", err
	} else if cached != nil {
		return fmt.Sprintf("check already passed for tree %s", short), nil
	}
	output, err := integration.RunChecksWithSandbox(context.Background(), w.sandbox, w.cwd, checks, w.buildCacheDir)
	if err != nil {
		return "", fmt.Errorf("check failed for tree %s: %w", short, err)
	}
	if err := store.AppendPassingCheck(w.runDir, store.CheckResult{Tree: tree, Head: head, Checks: checks, Agent: w.account}); err != nil {
		return "", fmt.Errorf("record check result: %w", err)
	}
	message := "check passed for tree " + short
	if output = strings.TrimSpace(output); output != "" {
		if runes := []rune(output); len(runes) > 500 {
			output = string(runes[:499]) + "…"
		}
		message += ": " + output
	}
	return message, nil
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

// assertMayModify blocks dedicated auto-reviewers and specialist skill agents
// from changing code or advancing main. They may still read, run tests, write
// board reports/messages, and retire.
func (w session) assertMayModify() error {
	identity, err := store.GetIdentity(w.runDir, w.slot)
	if err != nil {
		return err
	}
	if identity != nil && identity.SkillName != "" {
		return fmt.Errorf("specialist agent %s may only test and report; it cannot modify code, cannot claim, cannot recruit, cannot request review, and cannot merge", w.account)
	}
	reviewer := identity != nil && identity.ReviewOnly
	if !reviewer {
		isReviewer, err := store.IsAutoReviewer(w.runDir, w.slot)
		if err != nil {
			return err
		}
		reviewer = isReviewer
	}
	if reviewer {
		return fmt.Errorf("dedicated reviewer %s may only review and report; it cannot modify code, cannot claim, cannot recruit, cannot request review, and cannot merge", w.account)
	}
	return nil
}

// assertMayReview blocks specialist agents from participating in review
// decisions. Dedicated reviewers still use assertMayModify for review
// requests and are allowed to approve or request changes on their assignment.
func (w session) assertMayReview() error {
	identity, err := store.GetIdentity(w.runDir, w.slot)
	if err != nil {
		return err
	}
	if identity != nil && identity.SkillName != "" {
		return fmt.Errorf("specialist agent %s may only test and report; it cannot submit review decisions", w.account)
	}
	return nil
}

func (w session) assertActive() error {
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

func (w session) board(argv []string) (string, error) {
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

func (w session) message(argv []string) (string, error) {
	command, args := subcommand(argv)
	switch command {
	case "ack":
		if !w.stable {
			return "", errors.New("msg ack is available only in new runs with stable agent IDs")
		}
		pos, _, err := parseOptions(args)
		if err != nil {
			return "", err
		}
		if len(pos) != 1 {
			return "", errors.New("msg ack requires <id>")
		}
		_, already, err := store.AckMessage(w.runDir, w.account, pos[0])
		if err != nil {
			return "", err
		}
		if already {
			return "already acknowledged " + pos[0], nil
		}
		return "acknowledged " + pos[0], nil
	case "send":
		if err := w.assertActive(); err != nil {
			return "", err
		}
		pos, _, err := parseOptions(args)
		if err != nil {
			return "", err
		}
		if len(pos) != 2 {
			return "", errors.New("msg send requires <agent-N|team> <text> (quote the text)")
		}
		var msg store.Message
		if w.stable {
			msg, err = store.AppendAgentMessage(w.runDir, w.account, pos[0], pos[1])
		} else {
			msg, err = store.AppendMessage(w.runDir, store.Message{From: w.slot, FromAccount: w.account, To: pos[0], Text: pos[1]})
		}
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

func splitWorkList(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(value, ",") {
		if item := strings.TrimSpace(part); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func (w session) work(args []string) (string, error) {
	command, rest := subcommand(args)
	switch command {
	case "add":
		if err := w.assertActive(); err != nil {
			return "", err
		}
		if err := w.assertMayModify(); err != nil {
			return "", err
		}
		pos, flags, err := parseOptions(rest, "files", "depends")
		if err != nil {
			return "", err
		}
		if len(pos) != 1 {
			return "", errors.New("work add requires a quoted <title>")
		}
		item, err := store.CreateWorkItem(w.runDir, store.AgentActor(w.account), pos[0], splitWorkList(flags["files"]), splitWorkList(flags["depends"]))
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("created work item %s: %s", item.ID, item.Title), nil
	case "list":
		items, err := store.ReadWorkItems(w.runDir)
		if err != nil {
			return "", err
		}
		if len(items) == 0 {
			return "no work items", nil
		}
		return strings.Join(store.FormatWorkItems(items), "\n"), nil
	case "claim", "done":
		if err := w.assertActive(); err != nil {
			return "", err
		}
		if err := w.assertMayModify(); err != nil {
			return "", err
		}
		pos, _, err := parseOptions(rest)
		if err != nil {
			return "", err
		}
		if len(pos) != 1 {
			return "", fmt.Errorf("work %s requires <id>", command)
		}
		if command == "claim" {
			item, err := store.ClaimWorkItem(w.runDir, store.AgentActor(w.account), pos[0])
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("claimed work item %s: %s", item.ID, item.Title), nil
		}
		item, err := store.CompleteWorkItem(w.runDir, store.AgentActor(w.account), pos[0])
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("completed work item %s: %s", item.ID, item.Title), nil
	default:
		return "", fmt.Errorf("unknown work command: %s", command)
	}
}

func (w session) recruit(args recruitArgs, config runConfig) (string, error) {
	if !w.stable {
		return "", errors.New("recruit is available only in new runs with an agent budget (maxAgents)")
	}
	if !args.status {
		if err := w.assertMayModify(); err != nil {
			return "", err
		}
	}
	if args.status {
		team, err := w.teamStatus(config)
		if err != nil {
			return "", err
		}
		requests, err := store.ReadRecruitRequests(w.runDir)
		if err != nil {
			return "", err
		}
		now := time.Now()
		report, err := store.AnalyzeDuplicates(w.runDir, now)
		if err != nil {
			return "", err
		}
		recommendations, err := store.RetireRecommendations(w.runDir, now)
		if err != nil {
			return "", err
		}
		claims, err := store.ActiveClaimNotes(w.runDir, now)
		if err != nil {
			return "", err
		}
		inventories, err := store.ActiveWorkInventories(w.runDir)
		if err != nil {
			return "", err
		}
		workItems, err := store.ReadWorkItems(w.runDir)
		if err != nil {
			return "", err
		}
		duplicateRequests := make(map[string]store.DuplicateConflict, len(report.Requests))
		for _, duplicate := range report.Requests {
			duplicateRequests[duplicate.Request.ID] = duplicate.Conflict
		}
		decisions, err := store.ReadRecruitDecisions(w.runDir)
		if err != nil {
			return "", err
		}
		byRequest := make(map[string]store.RecruitDecision, len(decisions))
		for _, decision := range decisions {
			byRequest[decision.RequestID] = decision
		}
		lines := []string{team}
		if len(requests) == 0 {
			lines = append(lines, "(no recruit requests)")
		} else {
			for _, request := range requests {
				status := "queued (not accepted)"
				if decision, ok := byRequest[request.ID]; ok {
					status = decision.Status
					if decision.Agent != "" {
						status += " as " + decision.Agent
					}
					if decision.Reason != "" {
						status += ": " + decision.Reason
					}
				} else if conflict, ok := duplicateRequests[request.ID]; ok {
					status += " [duplicate of " + conflict.Target() + "]"
				}
				lines = append(lines, fmt.Sprintf("[%s %s] %s — %q", request.ID, request.Requester, status, request.Task))
			}
		}
		if len(workItems) == 0 {
			lines = append(lines, "Work items: none")
		} else {
			lines = append(lines, "Work items:")
			lines = append(lines, store.FormatWorkItems(workItems)...)
		}
		if len(claims) == 0 {
			lines = append(lines, "Active claims: none")
		} else {
			lines = append(lines, fmt.Sprintf("Active claims: %d", len(claims)))
			for _, claim := range claims {
				lines = append(lines, fmt.Sprintf("- %s %s: %s", claim.Label, claim.Account, claim.Text))
			}
		}
		if len(inventories) == 0 {
			lines = append(lines, "Work inventories: none")
		} else {
			lines = append(lines, "Work inventories:")
			for _, inventory := range inventories {
				lines = append(lines, fmt.Sprintf("- %s %s: %s", inventory.Label, inventory.Account, inventory.Text))
			}
		}
		var duplicateLines []string
		for _, duplicate := range report.Claims {
			duplicateLines = append(duplicateLines, fmt.Sprintf("- claim %s by %s: %s", duplicate.Claim.Label, duplicate.Claim.Account, duplicate.Conflict.Describe()))
		}
		for _, duplicate := range report.Requests {
			duplicateLines = append(duplicateLines, fmt.Sprintf("- recruit %s by %s: %s", duplicate.Request.ID, duplicate.Request.Requester, duplicate.Conflict.Describe()))
		}
		if len(duplicateLines) == 0 {
			lines = append(lines, "Duplicates: none")
		} else {
			lines = append(lines, fmt.Sprintf("Duplicates: %d", len(duplicateLines)))
			lines = append(lines, duplicateLines...)
		}
		if len(recommendations) == 0 {
			lines = append(lines, "Recommendations: none")
		} else {
			lines = append(lines, "Recommendations:")
			for _, recommendation := range recommendations {
				lines = append(lines, fmt.Sprintf("- retire %s: %s", recommendation.Agent, recommendation.Reason))
			}
		}
		return strings.Join(lines, "\n"), nil
	}
	request, err := store.AppendRecruitRequest(w.runDir, w.account, args.task)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("queued recruit request %s (not accepted yet); Neil decides as capacity is available. Check with 'neil recruit --status'.", request.ID), nil
}

func (w session) teamStatus(config runConfig) (string, error) {
	records, err := store.ReadIdentities(w.runDir)
	if err != nil {
		return "", err
	}
	active := 0
	for _, identity := range store.LatestIdentityRecords(records) {
		if identity.SkillName != "" {
			continue
		}
		if store.ValidAgentID(identity.Account) && identity.Account == identity.Slot && identity.Status == "active" {
			active++
		}
	}
	if config.MaxAgents <= 0 {
		return fmt.Sprintf("Team: %d active", active), nil
	}
	free := max(0, config.MaxAgents-active)
	return fmt.Sprintf("Team: %d active / %d concurrent limit · %d free", active, config.MaxAgents, free), nil
}

func (w session) review(argv []string) (string, error) {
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
		if command == "approve" || command == "changes" {
			if err := w.assertMayReview(); err != nil {
				return "", err
			}
		}
		pos, flags, err := parseOptions(args, "note")
		if err != nil {
			return "", err
		}
		if command == "request" {
			if err := w.assertMayModify(); err != nil {
				return "", err
			}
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
