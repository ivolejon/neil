package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ivolejon/neil/internal/cli"
	"github.com/ivolejon/neil/internal/gitutil"
	"github.com/ivolejon/neil/internal/runner"
	"github.com/ivolejon/neil/internal/store"
)

// The runner symlinks its executable as neil. Re-executing the test binary
// through that symlink exercises the real agent CLI without building a binary
// as part of the test or depending on any other runtime.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "neil" {
		cwd, err := os.Getwd()
		if err == nil {
			var out string
			out, err = cli.Main(os.Args[1:], os.Getenv, cwd)
			if out != "" {
				fmt.Println(out)
			}
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type fixture struct {
	t                     *testing.T
	dir, repo, task, base string
}

func setup(t *testing.T) fixture {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	// CLI subprocesses need not wait for a race report after each exit.
	t.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	// The runner and adapters should ignore inherited Git overrides.
	t.Setenv("GIT_DIR", filepath.Join(dir, "nonexistent.git"))
	t.Setenv("GIT_WORK_TREE", filepath.Join(dir, "wrong-tree"))
	f := fixture{t: t, dir: dir, repo: filepath.Join(dir, "source repo"), task: filepath.Join(dir, "task.md")}
	if err := os.Mkdir(f.repo, 0700); err != nil {
		t.Fatal(err)
	}
	f.git("init", "-q")
	f.write(filepath.Join(f.repo, "greeting.txt"), "hello\n", 0600)
	f.git("add", ".")
	f.git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "baseline")
	f.base = f.git("rev-parse", "HEAD")
	f.write(filepath.Join(f.repo, "greeting.txt"), "uncommitted source edit\n", 0600)
	f.write(f.task, "Add a small file through the team and merge it.\n", 0600)
	return f
}

func (f fixture) write(path, value string, perm os.FileMode) {
	f.t.Helper()
	if err := os.WriteFile(path, []byte(value), perm); err != nil {
		f.t.Fatal(err)
	}
}

func (f fixture) git(args ...string) string {
	f.t.Helper()
	out, err := gitutil.Run(context.Background(), f.repo, args...)
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func (f fixture) run(script string, overrides map[string]any) (dir, output string, err error) {
	f.t.Helper()
	return f.runWithProgress(script, overrides, io.Discard)
}

func (f fixture) runWithProgress(script string, overrides map[string]any, progress io.Writer) (dir, output string, err error) {
	f.t.Helper()
	return f.runContext(context.Background(), script, overrides, progress)
}

func (f fixture) runContext(ctx context.Context, script string, overrides map[string]any, progress io.Writer) (dir, output string, err error) {
	f.t.Helper()
	agent := filepath.Join(f.dir, "fake agent")
	f.write(agent, "#!/bin/sh\nset -eu\n"+script+"\n", 0700)
	config := map[string]any{"maxAgents": 4, "agent": []string{agent}, "timeoutSeconds": 12, "maxTurnsPerAgent": 4, "runTimeoutSeconds": 30, "checks": `test "$(cat greeting.txt)" = hello`}
	for key, value := range overrides {
		config[key] = value
	}
	// Most integration tests exercise multi-agent coordination. Keep their
	// historical two-agent setup unless a test opts into an explicit initial
	// team size; config defaults themselves are covered by TestConfigDefaults.
	if _, explicit := config["initialAgents"]; !explicit {
		peerReview := true
		if value, ok := config["peerReview"].(bool); ok {
			peerReview = value
		}
		if maxAgents, ok := config["maxAgents"].(int); ok && peerReview && maxAgents >= 2 {
			config["initialAgents"] = 2
		}
	}
	if _, explicit := config["partitionInitialAgents"]; !explicit {
		config["partitionInitialAgents"] = false
	}
	data, err := json.Marshal(config)
	if err != nil {
		f.t.Fatal(err)
	}
	configPath := filepath.Join(f.dir, "neil.json")
	f.write(configPath, string(data), 0600)
	exe, err := os.Executable()
	if err != nil {
		f.t.Fatal(err)
	}
	var out bytes.Buffer
	err = runner.Run(ctx, []string{f.repo, f.task, configPath}, io.MultiWriter(&out, progress), exe, "test")
	output = out.String()
	if line, _, _ := strings.Cut(output, "\n"); strings.HasPrefix(line, "Run directory: ") {
		dir = strings.TrimPrefix(line, "Run directory: ")
	}
	return dir, output, err
}

func (f fixture) runOK(script string, config map[string]any) string {
	f.t.Helper()
	dir, output, err := f.run(script, config)
	if err != nil {
		f.t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	return dir
}

func diagnostics(dir string) string {
	var logs strings.Builder
	paths, _ := filepath.Glob(filepath.Join(dir, "turns", "*", "*", "*.txt"))
	for _, path := range paths {
		data, _ := os.ReadFile(path)
		if len(data) > 0 {
			fmt.Fprintf(&logs, "%s:\n%s\n", path, data)
		}
	}
	return logs.String()
}

func read(t *testing.T, dir, file string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func contains(t *testing.T, value string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(value, s) {
			t.Errorf("missing %q in:\n%s", s, value)
		}
	}
}

func (f fixture) sourceUntouched() {
	f.t.Helper()
	if got := read(f.t, f.repo, "greeting.txt"); got != "uncommitted source edit\n" {
		f.t.Errorf("source greeting changed to %q", got)
	}
	if got := f.git("rev-parse", "HEAD"); got != f.base {
		f.t.Errorf("source commit changed to %s", got)
	}
	if got := f.git("status", "--porcelain"); got != "M greeting.txt" {
		f.t.Errorf("unexpected source status: %q", got)
	}
	if got := f.git("for-each-ref", "--format=%(refname)", "refs/heads"); strings.Contains(got, "\n") {
		f.t.Errorf("extra branches in source: %s", got)
	}
}

type metrics struct {
	OutputVersion  int
	ResultBranch   string
	PatchPath      string
	PullRequestURL string
	InitialAgents  int
	MaxAgents      int
	AgentLimitMode string
	AgentsUsed     int
	Turns          int
	TurnsByAgent   map[string]int
	Main           string
	Status         string
	Error          string
	StartedAt      time.Time
	FinishedAt     time.Time
	Phases         *struct {
		QueueMs      int64
		AdapterMs    int64
		ModelMs      int64
		ToolMs       int64
		CheckMs      int64
		ReviewWaitMs int64
		MergeMs      int64
		ModelRounds  int
		ToolCalls    int
	}
}

func readMetrics(t *testing.T, dir string) metrics {
	t.Helper()
	data := []byte(read(t, dir, "run.json"))
	var m metrics
	var fields map[string]json.RawMessage
	for _, v := range []any{&m, &fields} {
		if err := json.Unmarshal(data, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, legacy := range []string{"workers", "workersUsed", "workerGenerations", "turnsBySlot", "generationsBySlot"} {
		if _, present := fields[legacy]; present {
			t.Errorf("unexpected legacy metric %q in %s", legacy, data)
		}
	}
	return m
}

func TestLifecyclePublishedBeforeAdapter(t *testing.T) {
	f := setup(t)
	const turnFile = "turns/agent-1/t1/turn.json"
	dir := f.runOK(`
cp "$NEIL_RUN/run.json" "$NEIL_RUN/run-at-start.json"
cp "$NEIL_RUN/`+turnFile+`" "$NEIL_RUN/turn-at-start.json"
`, map[string]any{"peerReview": false})

	var running metrics
	if err := json.Unmarshal([]byte(read(t, dir, "run-at-start.json")), &running); err != nil {
		t.Fatal(err)
	}
	completed := readMetrics(t, dir)
	if running.Status != "running" || running.InitialAgents != 1 || running.AgentLimitMode != "concurrent" || running.StartedAt.IsZero() || !running.FinishedAt.IsZero() {
		t.Errorf("unexpected run marker during adapter: %+v", running)
	}
	if completed.Status != "completed" || completed.AgentLimitMode != "concurrent" || !completed.StartedAt.Equal(running.StartedAt) || completed.FinishedAt.Before(completed.StartedAt) {
		t.Errorf("unexpected completed run: %+v", completed)
	}

	type turn struct {
		Slot, Account, Status, MainHead string
		Generation, Turn                int
		StartedAt                       time.Time
		DurationMs                      int64
		Error                           *string
	}
	readTurn := func(path string) turn {
		t.Helper()
		var record turn
		if err := json.Unmarshal([]byte(read(t, dir, path)), &record); err != nil {
			t.Fatal(err)
		}
		return record
	}
	before, after := readTurn("turn-at-start.json"), readTurn(turnFile)
	if before.Status != "running" || before.Slot != "agent-1" || before.Account != "agent-1" || before.Generation != 0 || before.Turn != 1 || before.MainHead != f.base || before.Error != nil || before.DurationMs != 0 || before.StartedAt.IsZero() || before.StartedAt.Before(running.StartedAt) {
		t.Errorf("unexpected turn marker during adapter: %+v", before)
	}
	if after.Status != "completed" || after.DurationMs < 0 || completed.FinishedAt.Before(after.StartedAt) {
		t.Errorf("unexpected completed turn: %+v", after)
	}
	after.Status, after.DurationMs = before.Status, before.DurationMs
	if after != before {
		t.Errorf("turn metadata changed across completion: before=%+v after=%+v", before, after)
	}
}

const adapterFunctions = `
wait_for() {
  while [ ! -e "$NEIL_RUN/$1" ]; do sleep 0.02; done
}
make_branch() {
  git fetch origin main
  git checkout -b "$1" origin/main
  printf '%s\n' "$NEIL_AGENT" > "$2"
  git add "$2"
  git commit -m "add $2"
  git push origin "$1"
}
`

func TestTwoAgentsReviewMergeAndMakeCombinedPatch(t *testing.T) {
	f := setup(t)
	dir := f.runOK(adapterFunctions+`
branch="$NEIL_AGENT/work"
file="$NEIL_AGENT.txt"
if [ "$NEIL_AGENT" = agent-1 ]; then other=agent-2; else other=agent-1; fi
if ! git rev-parse --verify "refs/heads/$branch" >/dev/null 2>&1; then
  touch "$NEIL_RUN/$NEIL_AGENT-started"
  wait_for "$other-started"
  neil claim "add $file" --delegation "$NEIL_AGENT"
  make_branch "$branch" "$file"
  neil review request "$branch" --note "please review $file"
  touch "$NEIL_RUN/$NEIL_AGENT-requested"
  wait_for "$other-requested"
else
  pending=$(neil review list | awk -v branch="branch=$other/work" '$2 == branch {print $1}')
  neil review approve "$pending" --note "verified $other"
  touch "$NEIL_RUN/$NEIL_AGENT-approved"
  wait_for "$other-approved"
  neil merge "$branch"
  neil board write PATCH_SUMMARY "files=$file | idea=add $file | evidence=git diff --check passes" --delegation "$NEIL_AGENT"
  neil retire --reason "$file merged"
fi`, map[string]any{"wakeStaggerSeconds": 0.01, "maxTurnsPerAgent": 2, "output": legacyPatchOnly, "review": map[string]any{"autoMerge": false}})
	contains(t, read(t, dir, "implementation.patch"), "agent-1.txt", "agent-2.txt", "+agent-1", "+agent-2")
	contains(t, read(t, dir, "shared/board.jsonl"), `"type":"ONBOARD"`, `"type":"CLAIM"`, `"type":"PATCH_SUMMARY"`, `"type":"RETIRE"`)
	m := readMetrics(t, dir)
	if m.Main == "" || m.Main == f.base || m.InitialAgents != 2 || m.MaxAgents != 4 || m.AgentsUsed != 2 || m.Turns != 4 ||
		m.Status != "completed" || m.Error != "" || m.FinishedAt.IsZero() ||
		!reflect.DeepEqual(m.TurnsByAgent, map[string]int{"agent-1": 2, "agent-2": 2}) {
		t.Fatalf("unexpected metadata: %+v", m)
	}
	f.sourceUntouched()
}

func TestMergeRequiresPeerApprovalAndPassingChecks(t *testing.T) {
	f := setup(t)
	dir := f.runOK(adapterFunctions+`
if [ "$NEIL_AGENT" = agent-2 ]; then
  wait_for requested
  pending=$(neil review list | awk '$2 == "branch=w1" {print $1}')
  neil review approve "$pending" --note "looks good"
  touch "$NEIL_RUN/approved"
else
  make_branch w1 w1.txt
  if neil merge w1 > "$NEIL_RUN/no-review" 2>&1; then exit 10; fi
  neil review request w1 --note "please review"
  touch "$NEIL_RUN/requested"
  wait_for approved
  if neil merge w1 > "$NEIL_RUN/failed-check" 2>&1; then exit 11; fi
  neil retire --reason "checks failed as expected"
fi`, map[string]any{"maxTurnsPerAgent": 1, "checks": "echo expected check failure >&2; exit 1", "output": legacyPatchOnly})
	if reason := read(t, dir, "no-review"); !strings.Contains(reason, "review request") && !strings.Contains(reason, "approval") {
		t.Errorf("unexpected merge refusal: %s", reason)
	}
	contains(t, read(t, dir, "failed-check"), "checks failed", "expected check failure")
	if patch := read(t, dir, "implementation.patch"); patch != "" {
		t.Errorf("unexpected patch: %s", patch)
	}
	if m := readMetrics(t, dir); m.Main != f.base {
		t.Errorf("final main advanced despite failure: %s", m.Main)
	}
	f.sourceUntouched()
}

func TestRecruitGetsFirstTurnAfterSoloRequesterRetires(t *testing.T) {
	f := setup(t)
	dir := f.runOK(`
case "$NEIL_AGENT" in
  agent-1)
    test "$(pwd -P)" = "$(cd "$NEIL_RUN/agents/agent-1/checkout" && pwd -P)"
    touch untracked
    neil board write FACT "Use greeting.txt as the baseline"
    neil recruit "Test the greeting behavior" > "$NEIL_RUN/queue-reply"
    test ! -e "$NEIL_RUN/agents/agent-2"
    neil retire --reason "handover on the board"
    ;;
  agent-2)
    test ! -e untracked
    cat > "$NEIL_RUN/recruit-prompt"
    neil board write FACT "Tested the greeting behavior"
    neil retire --reason "done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{"maxTurnsPerAgent": 1, "peerReview": false, "maxAgents": 1})
	if reply := read(t, dir, "queue-reply"); !strings.Contains(strings.ToLower(reply), "queued") || strings.Contains(strings.ToLower(reply), "accepted:") {
		t.Errorf("ambiguous queue reply: %s", reply)
	}
	contains(t, read(t, dir, "recruit-prompt"), "Add a small file through the team and merge it.", "Delegated task from agent-1", "Test the greeting behavior", "Shared context board (recent)", "Use greeting.txt as the baseline", "agent-1 is retiring.", "If the task names a structured work-item ID, claim that item with 'neil work claim <id>'", "do not repartition the overall task")
	contains(t, read(t, dir, "shared/board.jsonl"), "Tested the greeting behavior")
	assertRetirements(t, dir, map[string]string{"agent-1": "handover on the board", "agent-2": "done"})
	if m := readMetrics(t, dir); m.InitialAgents != 1 || m.AgentsUsed != 2 || m.Turns != 2 ||
		!reflect.DeepEqual(m.TurnsByAgent, map[string]int{"agent-1": 1, "agent-2": 1}) {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func TestRecruitmentUsesLogOrderAndConcurrentCapWithoutInboxInheritance(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(adapterFunctions+`
if [ -e "$NEIL_RUN/$NEIL_AGENT-first-turn" ]; then exit; fi
touch "$NEIL_RUN/$NEIL_AGENT-first-turn"
case "$NEIL_AGENT" in
  agent-1)
    wait_for first-request
    neil recruit "Check checks" &
    p=$!
    neil recruit "Inspect greeting output" &
    q=$!
    wait "$p"; wait "$q"
    ;;
  agent-2)
    neil msg send agent-1 "private-for-agent-1"
    neil recruit "Verify team output"
    touch "$NEIL_RUN/first-request"
    ;;
  agent-3)
    cat > "$NEIL_RUN/recruit-prompt"
    neil msg inbox > "$NEIL_RUN/recruit-inbox"
    ;;
  *) exit 12 ;;
esac`, map[string]any{"maxAgents": 3})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	requests, err := store.ReadRecruitRequests(dir)
	if err != nil || len(requests) != 3 || requests[0].Requester != "agent-2" {
		t.Fatalf("unexpected request log: %+v, %v", requests, err)
	}
	tasks := map[string]bool{requests[1].Task: true, requests[2].Task: true}
	if !tasks["Check checks"] || !tasks["Inspect greeting output"] {
		t.Fatalf("concurrent requests were not both queued: %+v", requests)
	}
	decisions, err := store.ReadRecruitDecisions(dir)
	if err != nil || len(decisions) != 3 || decisions[0].Status != "accepted" || decisions[0].Agent != "agent-3" {
		t.Fatalf("unexpected decisions: %+v, %v", decisions, err)
	}
	for i, decision := range decisions {
		if decision.RequestID != requests[i].ID {
			t.Errorf("decision %d is out of log order: %+v", i, decision)
		}
		if i > 0 && (decision.Status != "rejected" || !strings.Contains(decision.Reason, "maxAgents")) {
			t.Errorf("request exceeded concurrent limit: %+v", decision)
		}
	}
	contains(t, output, "accepted: agent-3", "maxAgents concurrent limit (3) reached")
	prompt := read(t, dir, "recruit-prompt")
	contains(t, prompt, "Delegated task from agent-2", "Verify team output")
	for _, text := range []string{prompt, read(t, dir, "recruit-inbox")} {
		if strings.Contains(text, "private-for-agent-1") {
			t.Errorf("new agent inherited a private message: %s", text)
		}
	}
	if m := readMetrics(t, dir); m.InitialAgents != 2 || m.AgentsUsed != 3 || m.TurnsByAgent["agent-3"] != 1 {
		t.Errorf("unexpected metrics: %+v", m)
	}
}

func assertRetirements(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	board, err := store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, n := range board {
		if n.Type != "RETIRE" {
			continue
		}
		if _, ok := got[n.Account]; ok {
			t.Errorf("duplicate RETIRE note for %s", n.Account)
		}
		got[n.Account] = n.Detail
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("retirement reasons: got %v, want %v", got, want)
	}
}

func TestRetirementAllowsFourthAgentWhileWaitingAgentsStillCount(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    # Wakes can coalesce, so key this on agent-4 existing, not on a turn number.
    if [ -e "$NEIL_RUN/agents/agent-4" ]; then
      if [ ! -e "$NEIL_RUN/agent-4-messaged" ]; then
        touch "$NEIL_RUN/agent-4-messaged"
        wait_for agent-4-started
        neil msg send agent-4 "Please try to recruit while peers are idle"
      fi
    elif [ ! -e "$NEIL_RUN/agent-1-t1-done" ]; then
      touch "$NEIL_RUN/agent-1-t1-done"
      neil recruit "Check the first change"
      wait_for agent-3-started
      neil msg send agent-2 "please take over the review and retire"
      neil msg send agent-3 "observe retirement"
    fi
    ;;
  agent-2)
    if [ -e "$NEIL_RUN/turns/agent-2/t2/turn.json" ]; then
      neil recruit "Take over the review"
      neil retire --reason "handover to a new reviewer"
      touch "$NEIL_RUN/agent-2-retired"
      wait_for agent-3-saw-retirement
      test ! -e "$NEIL_RUN/agents/agent-4"
    fi
    ;;
  agent-3)
    if [ ! -e "$NEIL_RUN/turns/agent-3/t2/turn.json" ]; then
      touch "$NEIL_RUN/agent-3-started"
      wait_for agent-2-retired
      test ! -e "$NEIL_RUN/agents/agent-4"
      touch "$NEIL_RUN/agent-3-saw-retirement"
    fi
    ;;
  agent-4)
    if [ -e "$NEIL_RUN/turns/agent-4/t2/turn.json" ]; then
      neil recruit "This request exceeds the cap"
    else
      touch "$NEIL_RUN/agent-4-started"
      neil msg send agent-1 "agent-4 started"
      if neil msg send agent-2 "already retired" > "$NEIL_RUN/retired-msg" 2>&1; then exit 13; fi
    fi
    ;;
  *) exit 12 ;;
esac`, map[string]any{"maxAgents": 3})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	contains(t, output, "accepted: agent-3", "accepted: agent-4", "maxAgents concurrent limit (3) reached", "Agents: 4 total used (concurrent limit: 3)")
	contains(t, read(t, dir, "retired-msg"), "agent-2", "retired")
	m := readMetrics(t, dir)
	// agent-1 takes two turns when its wakes coalesce and three otherwise.
	agent1Turns := m.TurnsByAgent["agent-1"]
	if m.AgentsUsed != 4 || m.AgentLimitMode != "concurrent" || agent1Turns < 2 || agent1Turns > 3 ||
		!reflect.DeepEqual(m.TurnsByAgent, map[string]int{"agent-1": agent1Turns, "agent-2": 2, "agent-3": 2, "agent-4": 2}) {
		t.Errorf("unexpected metrics: %+v", m)
	}
	requests, err := store.ReadRecruitRequests(dir)
	if err != nil || len(requests) != 3 || requests[1].Requester != "agent-2" || requests[2].Requester != "agent-4" {
		t.Fatalf("unexpected requests: %+v, %v", requests, err)
	}
	decisions, err := store.ReadRecruitDecisions(dir)
	if err != nil || len(decisions) != 3 {
		t.Fatalf("unexpected decisions: %+v, %v", decisions, err)
	}
	for i, decision := range decisions {
		if decision.RequestID != requests[i].ID {
			t.Errorf("decision %d is out of log order: %+v", i, decision)
		}
		switch i {
		case 0, 1:
			if decision.Status != "accepted" || decision.Agent != fmt.Sprintf("agent-%d", i+3) {
				t.Errorf("unexpected acceptance: %+v", decision)
			}
		case 2:
			if decision.Status != "rejected" || !strings.Contains(decision.Reason, "concurrent limit") {
				t.Errorf("idle identities did not block recruitment: %+v", decision)
			}
		}
	}
	identities, err := store.ReadIdentities(dir)
	if err != nil || len(identities) != 5 || identities[3].Account != "agent-2" || identities[3].Status != "retired" ||
		identities[3].RetiredAt == "" || identities[4].Account != "agent-4" || identities[4].CreatedAt < identities[3].RetiredAt {
		t.Fatalf("unexpected lifecycle: %+v, %v", identities, err)
	}
	assertRetirements(t, dir, map[string]string{"agent-2": "handover to a new reviewer"})
}

func TestTurnExhaustionPersistsRetirementAndReleasesCapacity(t *testing.T) {
	f := setup(t)
	dir := f.runOK(`
case "$NEIL_AGENT" in
  agent-1) neil recruit "Do the next task" ;;
  agent-2) : ;;
  *) exit 12 ;;
esac`, map[string]any{"maxAgents": 1, "maxTurnsPerAgent": 1, "peerReview": false})
	if m := readMetrics(t, dir); m.Status != "completed" || m.AgentsUsed != 2 ||
		!reflect.DeepEqual(m.TurnsByAgent, map[string]int{"agent-1": 1, "agent-2": 1}) {
		t.Errorf("unexpected metrics: %+v", m)
	}
	decisions, err := store.ReadRecruitDecisions(dir)
	if err != nil || len(decisions) != 1 || decisions[0].Status != "accepted" || decisions[0].Agent != "agent-2" {
		t.Fatalf("unexpected decisions: %+v, %v", decisions, err)
	}
	identities, err := store.ReadIdentities(dir)
	if err != nil || len(identities) != 4 || identities[1].Account != "agent-1" || identities[1].Status != "retired" || identities[1].RetiredAt == "" ||
		identities[2].Account != "agent-2" || identities[2].CreatedAt < identities[1].RetiredAt ||
		identities[3].Account != "agent-2" || identities[3].Status != "retired" || identities[3].RetiredAt == "" {
		t.Fatalf("unexpected lifecycle: %+v, %v", identities, err)
	}
	assertRetirements(t, dir, map[string]string{"agent-1": "Reached maxTurnsPerAgent (1)", "agent-2": "Reached maxTurnsPerAgent (1)"})
}

type progressFunc func(string)

func (f progressFunc) Write(p []byte) (int, error) {
	f(string(p))
	return len(p), nil
}

func TestRecruitmentQueuedBetweenRoundAndQuiescenceIsDecided(t *testing.T) {
	f := setup(t)
	var runDir string
	var queueErr error
	progress := progressFunc(func(line string) {
		if strings.HasPrefix(line, "Run directory: ") {
			runDir, _, _ = strings.Cut(strings.TrimPrefix(line, "Run directory: "), "\n")
		}
		if strings.HasPrefix(line, "Recruit request RQ1 from agent-1 rejected:") {
			// RQ1 is the only request in the scheduler's first snapshot.
			// Appending here does not write any board notes to wake agent-1.
			_, queueErr = store.AppendRecruitRequest(runDir, "agent-1", "Check another file")
		}
	})
	dir, output, err := f.runWithProgress(`neil recruit "Check the first file"`, map[string]any{"maxAgents": 1, "peerReview": false}, progress)
	if err != nil || queueErr != nil {
		t.Fatalf("run: %v, request: %v\n%s\n%s", err, queueErr, output, diagnostics(dir))
	}
	decisions, err := store.ReadRecruitDecisions(dir)
	if err != nil || len(decisions) != 2 || decisions[1].RequestID != "RQ2" || decisions[1].Status != "rejected" {
		t.Fatalf("between-round request not decided: %+v, %v", decisions, err)
	}
	if m := readMetrics(t, dir); m.Status != "completed" || m.AgentsUsed != 1 || m.Turns != 1 {
		t.Errorf("unexpected metrics: %+v", m)
	}
}

func TestExhaustionPersistsForSuccessfulPeerInFailedRound(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(`
case "$NEIL_AGENT" in
  agent-1)
    while ! grep -q '"status": "failed"' "$NEIL_RUN/turns/agent-2/t1/turn.json" 2>/dev/null; do sleep 0.02; done
    neil recruit "Check a follow-up"
    ;;
  agent-2) exit 24 ;;
  *) exit 12 ;;
esac`, map[string]any{"maxAgents": 2, "maxTurnsPerAgent": 1})
	if err == nil {
		t.Fatalf("expected a failed round\n%s\n%s", output, diagnostics(dir))
	}
	contains(t, err.Error(), "agent-2: exited with 24")
	assertRetirements(t, dir, map[string]string{"agent-1": "Reached maxTurnsPerAgent (1)"})
	decisions, err := store.ReadRecruitDecisions(dir)
	if err != nil || len(decisions) != 1 || decisions[0].Status != "rejected" || !strings.Contains(decisions[0].Reason, "run stopped") {
		t.Fatalf("unexpected decisions: %+v, %v", decisions, err)
	}
}

func TestUnavailableRecruitmentGetsADurableDecision(t *testing.T) {
	f := setup(t)
	dir, output, runErr := f.run(`
case "$NEIL_AGENT" in
  agent-1)
    mkdir -p "$NEIL_RUN/agents/agent-3/checkout"
    touch "$NEIL_RUN/agents/agent-3/checkout/conflicting-file"
    neil recruit "Verify team output"
    neil recruit "Review the documentation"
    neil recruit "Inspect the tests"
    neil retire --reason "handed off"
    ;;
  agent-2)
    neil recruit "Check the patch"
    ;;
  *) exit 12 ;;
esac`, map[string]any{"peerReview": false, "output": legacyPatchOnly})
	if runErr == nil || !strings.Contains(runErr.Error(), "recruit for") {
		t.Fatalf("expected onboarding failure, got %v\n%s", runErr, output)
	}
	decisions, err := store.ReadRecruitDecisions(dir)
	if err != nil || len(decisions) != 4 || decisions[0].Status != "accepted" || decisions[0].Agent != "agent-2" {
		t.Fatalf("unexpected decisions: %+v, %v", decisions, err)
	}
	for _, decision := range decisions[1:] {
		if decision.Status != "rejected" {
			t.Errorf("unexpected decision: %+v", decision)
		}
	}
	contains(t, decisions[1].Reason, "unable to prepare an agent")
	contains(t, decisions[2].Reason, "run stopped")
	contains(t, decisions[3].Reason, "run stopped")
	contains(t, output, "rejected: unable to prepare an agent", "rejected: run stopped", "Finished agent-2 turn 1")
	if m := readMetrics(t, dir); m.Status != "failed" || m.AgentsUsed != 2 || m.TurnsByAgent["agent-2"] != 1 || m.Turns != 2 {
		t.Errorf("unexpected metrics: %+v", m)
	}
	if patch := read(t, dir, "implementation.patch"); patch != "" {
		t.Errorf("unexpected patch: %s", patch)
	}
}

func TestRetirementDoesNotReplaceIdentityEvenWithActiveClaimAndPeer(t *testing.T) {
	f := setup(t)
	dir := f.runOK(`
case "$NEIL_AGENT" in
  agent-1)
    neil claim "Unfinished claim" --delegation handover
    neil retire --reason "cannot finish"
    ;;
  agent-2)
    :
    ;;
  *) exit 12 ;;
esac`, nil)
	if m := readMetrics(t, dir); m.AgentsUsed != 2 || m.TurnsByAgent["agent-1"] != 1 || m.TurnsByAgent["agent-2"] < 1 {
		t.Fatal("unexpected metrics:", m)
	}
	identities, err := store.ReadIdentities(dir)
	if err != nil || len(identities) != 3 || identities[2].Account != "agent-1" || identities[2].Status != "retired" {
		t.Fatalf("unexpected identities: %+v, %v", identities, err)
	}
}

func TestSingleAgentMergesWithoutReview(t *testing.T) {
	f := setup(t)
	dir := f.runOK(adapterFunctions+`
make_branch single/work single.txt
neil merge single/work
neil board write PATCH_SUMMARY "files=single.txt | idea=add single | evidence=git diff --check passes" --delegation single
neil retire --reason "single merged"
`, map[string]any{"maxAgents": 1, "maxTurnsPerAgent": 1, "peerReview": false, "output": legacyPatchOnly})
	contains(t, read(t, dir, "implementation.patch"), "single.txt", "+agent-1")
	m := readMetrics(t, dir)
	if m.InitialAgents != 1 || m.AgentsUsed != 1 || !reflect.DeepEqual(m.TurnsByAgent, map[string]int{"agent-1": 1}) {
		t.Errorf("unexpected metrics: %+v", m)
	}
	f.sourceUntouched()
}

func TestTimeoutPreservesDiagnosticsAndKillsProcessGroup(t *testing.T) {
	for _, kind := range []struct{ field, message string }{{"timeoutSeconds", "agent-1: timed out"}, {"runTimeoutSeconds", "run timed out"}} {
		t.Run(kind.field, func(t *testing.T) {
			f := setup(t)
			dir, output, err := f.run(`
printf 'started\n' >&2
(sleep 1.5; touch "$NEIL_RUN/orphan") &
wait
`, map[string]any{"peerReview": false, kind.field: 1, "output": map[string]any{"patch": true}})
			if err == nil || !strings.Contains(err.Error(), kind.message) {
				t.Fatalf("unexpected run result: %v\n%s", err, output)
			}
			turn := filepath.Join(dir, "turns", "agent-1", "t1")
			if got := read(t, turn, "stderr.txt"); got != "started\n" {
				t.Errorf("unexpected stderr: %q", got)
			}
			contains(t, read(t, turn, "turn.json"), `"status": "failed"`, kind.message)
			if patch := read(t, dir, "implementation.patch"); patch != "" {
				t.Errorf("unexpected patch: %s", patch)
			}
			m := readMetrics(t, dir)
			if m.Status != "failed" || !strings.Contains(m.Error, kind.message) || m.StartedAt.IsZero() || m.FinishedAt.Before(m.StartedAt) || m.Main != f.base ||
				m.AgentsUsed != 1 || m.Turns != 1 || m.TurnsByAgent["agent-1"] != 1 {
				t.Errorf("unexpected metadata: %+v", m)
			}
			if kind.field == "timeoutSeconds" {
				time.Sleep(800 * time.Millisecond)
				if _, err := os.Stat(filepath.Join(dir, "orphan")); !os.IsNotExist(err) {
					t.Errorf("timed-out adapter left a running child: %v", err)
				}
			}
			f.sourceUntouched()
		})
	}
}

func TestAgentTimeoutExportsOnlyMergedWork(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(adapterFunctions+`
if [ "$NEIL_AGENT" = agent-1 ]; then
  make_branch landed landed.txt
  neil merge landed
  neil recruit "Add and verify unmerged.txt"
  neil retire --reason "landed first change"
else
  test "$NEIL_AGENT" = agent-2
  make_branch unmerged unmerged.txt
  neil recruit "Verify this follow-up"
  sleep 30
fi`, map[string]any{"maxAgents": 1, "timeoutSeconds": 4, "peerReview": false, "output": map[string]any{"patch": true}})
	if err == nil || !strings.Contains(err.Error(), "agent-2: timed out") {
		t.Fatalf("unexpected result: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	team := filepath.Join(dir, "shared", "team.git")
	if _, err := gitutil.Run(context.Background(), team, "rev-parse", "--verify", "refs/heads/unmerged"); err != nil {
		t.Fatalf("expected unmerged work on the team repo: %v", err)
	}
	patch := read(t, dir, "implementation.patch")
	contains(t, patch, "+++ b/landed.txt", "+agent-1")
	if strings.Contains(patch, "unmerged.txt") {
		t.Errorf("patch included unmerged work: %s", patch)
	}
	m := readMetrics(t, dir)
	if m.Status != "failed" || !strings.Contains(m.Error, "agent-2: timed out") || m.FinishedAt.IsZero() || m.Main == "" || m.Main == f.base ||
		m.AgentsUsed != 2 || m.Turns != 2 || !reflect.DeepEqual(m.TurnsByAgent, map[string]int{"agent-1": 1, "agent-2": 1}) {
		t.Errorf("unexpected metadata: %+v", m)
	}
	decisions, err := store.ReadRecruitDecisions(dir)
	if err != nil || len(decisions) != 2 || decisions[1].Status != "rejected" || !strings.Contains(decisions[1].Reason, "run stopped") {
		t.Errorf("request from failed round not explicitly rejected: %+v, %v", decisions, err)
	}
	contains(t, output, "Patch: "+filepath.Join(dir, "implementation.patch"))
	if m.ResultBranch != "" || m.PatchPath != filepath.Join(dir, "implementation.patch") || strings.Contains(output, "\nBranch: ") {
		t.Errorf("unexpected artifact report: %+v\n%s", m, output)
	}
	f.sourceUntouched()
}

func TestAdapterNonzeroExitFailsRun(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run("echo 'cannot continue' >&2; exit 23", map[string]any{"peerReview": false})
	if err == nil || !strings.Contains(err.Error(), "agent-1: exited with 23") {
		t.Fatalf("unexpected result: %v\n%s", err, output)
	}
	contains(t, read(t, dir, "turns/agent-1/t1/stderr.txt"), "cannot continue")
	contains(t, read(t, dir, "turns/agent-1/t1/turn.json"), `"status": "failed"`)
	m := readMetrics(t, dir)
	if m.Status != "failed" || !strings.Contains(m.Error, "exited with 23") || m.StartedAt.IsZero() || m.FinishedAt.Before(m.StartedAt) {
		t.Errorf("unexpected metadata: %+v", m)
	}
	assertNoArtifacts(t, dir, output, m)
	f.sourceUntouched()
}

func TestPostTurnRecordOrIdentityFailureStopsRecruitmentButExportsPatch(t *testing.T) {
	for _, tc := range []struct{ name, breakState, wantError string }{
		{"turn record", `rm "$NEIL_RUN/turns/agent-1/t1/turn.json"; mkdir "$NEIL_RUN/turns/agent-1/t1/turn.json"`, "turn.json"},
		{"identity lookup", `printf 'invalid\n' > "$NEIL_RUN/shared/identities.jsonl"`, "read identity for agent-1"},
		{"missing identity", `rm "$NEIL_RUN/shared/identities.jsonl"`, "missing or mismatched identity for agent-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			dir, output, err := f.run(adapterFunctions+`
make_branch landed landed.txt
neil merge landed
neil recruit "Check the merged change"
neil retire --reason "done"
`+tc.breakState, map[string]any{"maxAgents": 1, "maxTurnsPerAgent": 1, "peerReview": false, "output": map[string]any{"patch": true}})
			if err == nil {
				t.Fatalf("expected failure\n%s\n%s", output, diagnostics(dir))
			}
			contains(t, err.Error(), tc.wantError)
			contains(t, read(t, dir, "implementation.patch"), "+++ b/landed.txt", "+agent-1")
			assertRetirements(t, dir, map[string]string{"agent-1": "done"})
			decisions, err := store.ReadRecruitDecisions(dir)
			if err != nil || len(decisions) != 1 || decisions[0].Status != "rejected" || !strings.Contains(decisions[0].Reason, "run stopped") {
				t.Fatalf("unexpected decisions: %+v, %v", decisions, err)
			}
			if m := readMetrics(t, dir); m.Status != "failed" || m.AgentsUsed != 1 || m.Turns != 1 || m.Main == f.base {
				t.Errorf("unexpected metrics: %+v", m)
			}
		})
	}
}

func TestPatchExportFailureStillFinalizesMetadata(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(`mkdir "$NEIL_RUN/implementation.patch"; exit 23`, map[string]any{"peerReview": false, "output": map[string]any{"patch": true}})
	if err == nil {
		t.Fatalf("expected both agent and export errors:\n%s", output)
	}
	contains(t, err.Error(), "agent-1: exited with 23", "export implementation.patch")
	m := readMetrics(t, dir)
	if m.Status != "failed" || m.FinishedAt.IsZero() || m.Main != f.base || m.Turns != 1 {
		t.Errorf("unexpected metadata: %+v", m)
	}
	contains(t, m.Error, "agent-1: exited with 23", "export implementation.patch")
	if strings.Contains(output, "Patch: ") {
		t.Errorf("reported an unpublished patch: %s", output)
	}
	matches, err := filepath.Glob(filepath.Join(dir, ".implementation-*.patch"))
	if err != nil || len(matches) != 0 {
		t.Errorf("temporary patch files: %v, %v", matches, err)
	}
}

func TestAdapterPromptArgumentAndStdinContract(t *testing.T) {
	for _, withArg := range []bool{false, true} {
		t.Run(fmt.Sprintf("promptArgument=%t", withArg), func(t *testing.T) {
			f := setup(t)
			t.Setenv("NEIL_SLOT", "legacy-slot")
			t.Setenv("NEIL_ACCOUNT", "legacy-account")
			t.Setenv("NEIL_AGENT", "agent-42")
			t.Setenv("NEIL_RUN", "/outer/run")
			path := filepath.Join(f.dir, "fake agent")
			args := []string{path, "$NEIL_AGENT", "prefix{prompt}", "*"}
			script := `cat > "$NEIL_RUN/received"`
			if withArg {
				args = append(args, "{prompt}")
				script = `printf '%s' "$4" > "$NEIL_RUN/received"; if read -r extra; then exit 20; fi`
			}
			dir := f.runOK(`
test "$PWD" = "$(pwd)"
test -z "${GIT_DIR+x}${GIT_WORK_TREE+x}"
test -z "${NEIL_SLOT+x}${NEIL_ACCOUNT+x}"
test "$NEIL_AGENT" = agent-1
test "$NEIL_RUN" != /outer/run
test "$1:$2:$3" = '$NEIL_AGENT:prefix{prompt}:*'
command -v neil
`+script, map[string]any{"peerReview": false, "agent": args})
			prompt := read(t, dir, "turns/agent-1/t1/prompt.md")
			if received := read(t, dir, "received"); received != prompt {
				t.Errorf("adapter received a different prompt")
			}
		})
	}
}

func checkEarlySplitPrompt(t *testing.T, prompt string) {
	t.Helper()
	contains(t, prompt,
		"For a small or single-unit task, do it directly and skip inventory",
		"If you own a repository-wide migration, rewrite, or other multi-module task",
		"Before broad implementation, publish a short 'neil board write INVENTORY",
		"any concrete reason not to recruit now",
		"Use waiting starters first",
		"another unowned, unblocked unit can start, use available capacity now",
		"with its work-item ID, files, expected result and check",
		"revisit recruitment as soon as the dependency clears",
	)
	if strings.Contains(strings.ToLower(prompt), "keep it solo") {
		t.Error("the prompt should not default to solo work when parallelism is unclear")
	}
}

func TestCompactReviewAuthorPromptKeepsSafetyRules(t *testing.T) {
	f := setup(t)
	f.write(f.task, "Update greeting.txt safely and merge after review.\n", 0600)
	dir := f.runOK(`neil retire --reason "prompt inspected"`, map[string]any{
		"peerReview": true, "initialAgents": 1, "maxAgents": 2, "output": legacyPatchOnly,
	})
	prompt := read(t, dir, "turns/agent-1/t1/prompt.md")
	checkEarlySplitPrompt(t, prompt)
	contains(t, prompt,
		"Peer approval is required in this run",
		"may not merge your own branch until another agent approves its exact current head",
		"neil review request",
		"Do not review your own branch and do not recruit a reviewer for your own request",
		"Neil auto-merges the exact approved head",
		"never merge without the required approval",
		"neil review approve <id>",
		"neil check",
		"neil finish",
		"Preloaded files from team main",
		"### greeting.txt",
		"Stop when done",
	)
	if strings.Contains(prompt, "## Continuing your work") {
		t.Error("first turn must not be described as a continuation")
	}
}

func TestDefaultPromptEncouragesProactiveSelfScaling(t *testing.T) {
	f := setup(t)
	dir := f.runOK(`:`, map[string]any{"peerReview": false, "maxAgents": 4})
	prompt := read(t, dir, "turns/agent-1/t1/prompt.md")
	if strings.Contains(prompt, "## Continuing your work") {
		t.Error("first turn must not be described as a continuation")
	}
	if strings.Contains(prompt, "Team roster (active peers)") {
		t.Error("single-agent prompt should not include an empty team roster")
	}
	checkEarlySplitPrompt(t, prompt)
	contains(t, prompt,
		"Peer review is off in this run. Do not request review; verify your own work and merge directly.",
		"Do not write a plan or progress message before your first tool call",
		"skip generic ls, find, git status, git log, board, inbox and recruit orientation",
		"skip inventory, work-item, claim and recruitment bookkeeping",
		"one concrete, self-contained recruit request",
		"Claim only the work you will do yourself and do not create a claim for a unit you delegate",
		"the recruited agent owns its own claim",
		"neil check",
		"neil finish",
		"PATCH_SUMMARY",
		"smallest verification",
		"Stop when done",
	)
}

func TestFinishCommandMergesApprovedBranchWithSummaryAndRetirement(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    if [ ! -e "$NEIL_RUN/requested" ]; then
      neil work add "Update greeting" --files greeting.txt > /dev/null
      neil work claim W1 > /dev/null
      neil claim "update greeting" --delegation greeting-work > /dev/null
      make_branch agent-1/work agent-1.txt
      if neil finish agent-1/work --idea "Early finish" > "$NEIL_RUN/premature-finish" 2>&1; then exit 10; fi
      neil review request agent-1/work --note "ready for finish"
      touch "$NEIL_RUN/requested"
    else
      neil finish agent-1/work --idea "Add reviewed greeting file" > "$NEIL_RUN/finish-output"
    fi
    ;;
  agent-2)
    wait_for requested
    id=$(neil review list | awk '$2 == "branch=agent-1/work" {print $1}')
    test -n "$id"
    neil review approve "$id" --note "reviewed before finish"
    touch "$NEIL_RUN/approved"
    neil retire --reason "review complete"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "initialAgents": 1, "maxAgents": 2, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "checks": `test -f agent-1.txt`,
		"review": map[string]any{"autoMerge": false}, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	contains(t, read(t, dir, "premature-finish"), "review request")
	contains(t, read(t, dir, "finish-output"), "merged agent-1/work", "patch summary", "retired agent-1", "completed work items: W1")
	items, err := store.ReadWorkItems(dir)
	if err != nil || len(items) != 1 || items[0].Status != store.WorkItemDone {
		t.Fatalf("work items after finish = %+v, %v", items, err)
	}
	notes, err := store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	if err != nil {
		t.Fatal(err)
	}
	foundSummary := false
	for _, note := range notes {
		if note.Type == "PATCH_SUMMARY" {
			foundSummary = true
			contains(t, note.Text, "files=agent-1.txt", "idea=Add reviewed greeting file", "evidence=checks passed")
			if note.DelegationID != "greeting-work" {
				t.Errorf("patch summary delegation = %q, want greeting-work", note.DelegationID)
			}
		}
	}
	if !foundSummary {
		t.Fatal("finish did not record a patch summary")
	}
	identity, err := store.GetIdentity(dir, "agent-1")
	if err != nil || identity == nil || identity.Status != "retired" {
		t.Fatalf("agent-1 identity after finish = %+v, %v", identity, err)
	}
	m := readMetrics(t, dir)
	if m.Status != "completed" || m.TurnsByAgent["agent-1"] != 2 || m.Main == f.base {
		t.Fatalf("unexpected metrics after finish: %+v", m)
	}
	if m.Phases == nil || m.Phases.CheckMs < 0 || m.Phases.AdapterMs <= 0 || m.Phases.ReviewWaitMs <= 0 || m.Phases.MergeMs <= 0 {
		t.Fatalf("missing phase timings: %+v", m.Phases)
	}
	f.sourceUntouched()
}

func TestBuildCacheDirPropagatesToAgentAndMergeChecks(t *testing.T) {
	f := setup(t)
	cacheRoot := filepath.Join(f.dir, "build-cache")
	cacheFile := filepath.Join(f.dir, "check-cache-env")
	checks := `printf '%s' "$NEIL_BUILD_CACHE_DIR" > '` + cacheFile + `'; test "$(cat greeting.txt)" = hello`
	dir, output, err := f.run(`
printf '%s' "$NEIL_BUILD_CACHE_DIR" > "$NEIL_RUN/agent-cache"
printf 'cache\n' > cache.txt
git fetch origin main
git checkout -b agent-1/cache origin/main
git add cache.txt
git commit -m "cache test"
git push origin agent-1/cache
neil merge agent-1/cache
neil retire --reason "cache test done"
`, map[string]any{
		"peerReview": false, "buildCacheDir": cacheRoot, "checks": checks, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	agentCache := strings.TrimSpace(read(t, dir, "agent-cache"))
	checkCache := strings.TrimSpace(readFile(t, cacheFile))
	if agentCache == "" || agentCache != checkCache {
		t.Fatalf("cache env mismatch: agent=%q check=%q", agentCache, checkCache)
	}
	canonicalRoot, err := filepath.EvalSymlinks(cacheRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(agentCache, canonicalRoot+string(filepath.Separator)) {
		t.Fatalf("cache dir %q is not under configured root %q", agentCache, canonicalRoot)
	}
	info, err := os.Stat(agentCache)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("cache scope dir = %v, %v", info, err)
	}
	f.sourceUntouched()
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestFirstTurnPreloadsTaskNamedFiles(t *testing.T) {
	f := setup(t)
	f.write(f.task, "Change greeting.txt and internal/missing.txt; ignore ../outside.txt and /etc/passwd.\n", 0600)
	dir, output, err := f.run(`neil retire --reason "prompt inspected"`, map[string]any{
		"peerReview": false, "initialAgents": 1, "maxAgents": 1, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	prompt := read(t, dir, "turns/agent-1/t1/prompt.md")
	contains(t, prompt, "## Preloaded files from team main", "### greeting.txt", "hello",
		"without spending shell rounds re-reading unchanged files")
	if strings.Contains(prompt, "uncommitted source edit") {
		t.Error("preloaded uncommitted source instead of committed team main content")
	}
	if strings.Contains(prompt, "root:") {
		t.Error("preloaded a path outside the repository")
	}
	if strings.Contains(prompt, "### internal/missing.txt") {
		t.Error("missing file appeared in preloaded section")
	}
	f.sourceUntouched()
}

func TestPeerRosterEncouragesDirectAgentMessages(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    neil work add "First unit" --files a.txt > /dev/null
    neil work claim W1 > /dev/null
    neil work add "Second unit" --files b.txt > /dev/null
    neil work add "Third unit" --files c.txt > /dev/null
    wait_for_file agent2-messaged
    neil retire --reason "peer roster checked"
    ;;
  agent-2)
    neil msg send agent-1 "I own b.txt; ping me for changes" > "$NEIL_RUN/msg-sent"
    touch "$NEIL_RUN/agent2-messaged"
    neil retire --reason "sent peer message"
    ;;
  agent-3)
    neil retire --reason "third starter done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": false, "initialAgents": 3, "maxAgents": 3, "partitionInitialAgents": true,
		"output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	contains(t, read(t, dir, "turns/agent-2/t1/prompt.md"),
		"Team roster (active peers)",
		"- agent-1: work W1 [claimed]: First unit files=a.txt",
		"neil msg send <agent-N>",
		"Prefer a direct peer message over a team broadcast",
		"Reply/ack direct messages to their sender",
		"Concrete first check-in for this turn: send it to `agent-3` (not coordinator `agent-1`)")
	messages, err := store.ReadMessages(dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, message := range messages {
		if message.From == "agent-2" && message.To == "agent-1" && strings.Contains(message.Text, "I own b.txt") {
			found = true
		}
	}
	if !found {
		t.Fatalf("direct peer message missing: %+v", messages)
	}
	f.sourceUntouched()
}

func TestPartitionRejectsRecruitForAlreadyAssignedWorkItem(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    neil work add "First unit" --files a.txt > /dev/null
    neil work claim W1 > /dev/null
    neil work add "Second unit" --files b.txt > /dev/null
    neil recruit "Work item W2: duplicate second unit" > "$NEIL_RUN/recruit-out" 2>&1 || true
    wait_for_file agent2-ran
    neil retire --reason "duplicate recruit checked"
    ;;
  agent-2)
    touch "$NEIL_RUN/agent2-ran"
    neil retire --reason "assigned work item done"
    ;;
  *) echo "duplicate recruit spawned an extra agent" >&2; exit 12 ;;
esac`, map[string]any{
		"peerReview": false, "initialAgents": 2, "maxAgents": 4, "partitionInitialAgents": true,
		"output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	decisions, err := store.ReadRecruitDecisions(dir)
	if err != nil {
		t.Fatal(err)
	}
	foundReason := false
	for _, decision := range decisions {
		if decision.Status == "accepted" {
			t.Fatalf("work-item duplicate recruit was accepted: %+v", decision)
		}
		if decision.Status == "rejected" && strings.Contains(decision.Reason, "work item W2") {
			foundReason = true
		}
	}
	if !foundReason {
		if data, readErr := os.ReadFile(filepath.Join(dir, "recruit-out")); readErr == nil && strings.Contains(string(data), "work item W2") {
			foundReason = true
		}
	}
	if !foundReason {
		t.Fatalf("missing work item duplicate rejection; decisions=%+v output=%s", decisions, output)
	}
	if m := readMetrics(t, dir); m.AgentsUsed != 2 {
		t.Fatalf("duplicate recruit increased agents: %+v", m)
	}
	f.sourceUntouched()
}

func TestPartitionedInitialAgentsRetireUnneededStarter(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(`
case "$NEIL_AGENT" in
  agent-1)
    printf 'one\n' > agent-1.txt
    git fetch origin main
    git checkout -b agent-1/solo origin/main
    git add agent-1.txt
    git commit -m "solo"
    git push origin agent-1/solo
    neil merge agent-1/solo
    neil retire --reason "done alone"
    ;;
  *) echo "waiting starter should not run" >&2; exit 12 ;;
esac`, map[string]any{
		"peerReview": false, "initialAgents": 2, "maxAgents": 2, "partitionInitialAgents": true,
		"output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	contains(t, read(t, dir, "turns/agent-1/t1/prompt.md"), "Partitioned starter team", "1 other starter agent(s) are waiting")
	contains(t, output, "Retired agent-2")
	m := readMetrics(t, dir)
	if m.Status != "completed" || m.AgentsUsed != 2 || m.TurnsByAgent["agent-1"] != 1 || m.TurnsByAgent["agent-2"] != 0 || m.Main == f.base {
		t.Fatalf("unexpected metrics for retired waiting starter: %+v", m)
	}
	identity, err := store.GetIdentity(dir, "agent-2")
	if err != nil || identity == nil || identity.Status != "retired" {
		t.Fatalf("waiting starter identity = %+v, %v", identity, err)
	}
	f.sourceUntouched()
}

func TestPartitionedInitialAgentsAssignWorkItemsAndRunParallel(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    neil work add "First unit" --files a.txt > /dev/null
    neil work claim W1 > /dev/null
    neil work add "Second unit" --files b.txt > /dev/null
    neil claim "first unit" --delegation W1 > /dev/null
    touch "$NEIL_RUN/a1-started"
    wait_for a2-started
    printf 'a\n' > a.txt
    git fetch origin main
    git checkout -b agent-1/first origin/main
    git add a.txt
    git commit -m "first"
    git push origin agent-1/first
    neil merge agent-1/first
    neil work done W1 > /dev/null
    neil retire --reason "first done"
    ;;
  agent-2)
    touch "$NEIL_RUN/a2-started"
    neil claim "second unit" --delegation W2 > /dev/null
    printf 'b\n' > b.txt
    git fetch origin main
    git checkout -b agent-2/second origin/main
    git add b.txt
    git commit -m "second"
    git push origin agent-2/second
    neil merge agent-2/second
    neil work done W2 > /dev/null
    neil retire --reason "second done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": false, "initialAgents": 2, "maxAgents": 2, "partitionInitialAgents": true,
		"output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	contains(t, read(t, dir, "turns/agent-1/t1/prompt.md"), "Partitioned starter team", "1 other starter agent(s) are waiting")
	contains(t, read(t, dir, "turns/agent-2/t1/prompt.md"),
		"Assigned work unit (partitioned startup)", "Work item: W2", "Second unit", "Files: b.txt")
	contains(t, read(t, dir, "implementation.patch"), "a.txt", "b.txt", "+a", "+b")
	items, err := store.ReadWorkItems(dir)
	if err != nil || len(items) != 2 || items[0].Status != store.WorkItemDone || items[1].Status != store.WorkItemDone {
		t.Fatalf("work items after partitioned run = %+v, %v", items, err)
	}
	m := readMetrics(t, dir)
	if m.Status != "completed" || m.TurnsByAgent["agent-1"] != 1 || m.TurnsByAgent["agent-2"] != 1 || m.Main == f.base {
		t.Fatalf("unexpected metrics for partitioned parallel run: %+v", m)
	}
	f.sourceUntouched()
}

func TestAutoMergeReusesAuthorCheckAndRetiresIdleAuthor(t *testing.T) {
	f := setup(t)
	countPath := filepath.Join(f.dir, "check-count")
	checks := `printf x >> '` + countPath + `'; test -f agent-1.txt`
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    neil work add "Update greeting" --files agent-1.txt > /dev/null
    neil work claim W1 > /dev/null
    neil claim "auto merge greeting" --delegation auto-merge > /dev/null
    make_branch agent-1/work agent-1.txt
    neil check > "$NEIL_RUN/check-output"
    neil review request agent-1/work --note "Auto merge reviewed greeting" > "$NEIL_RUN/request-output"
    ;;
  agent-2)
    id=$(neil review list | awk '$2 == "branch=agent-1/work" {print $1}')
    test -n "$id"
    neil review approve "$id" --note "looks good"
    neil retire --reason "review done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "initialAgents": 1, "maxAgents": 2, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "checks": checks,
		"output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	contains(t, read(t, dir, "check-output"), "check passed for tree")
	contains(t, read(t, dir, "request-output"), "requested R1")
	if data, err := os.ReadFile(countPath); err != nil || string(data) != "x" {
		t.Fatalf("configured check count = %q, %v, want one author run then cached merge; check output: %s", data, err, read(t, dir, "check-output"))
	}
	m := readMetrics(t, dir)
	if m.Status != "completed" || m.AgentsUsed != 2 || m.TurnsByAgent["agent-1"] != 1 || m.TurnsByAgent["agent-2"] != 1 || m.Main == f.base {
		t.Fatalf("unexpected metrics after auto-merge: %+v", m)
	}
	if m.Phases == nil || m.Phases.MergeMs <= 0 {
		t.Fatalf("missing auto-merge phase timing: %+v", m.Phases)
	}
	items, err := store.ReadWorkItems(dir)
	if err != nil || len(items) != 1 || items[0].Status != store.WorkItemDone {
		t.Fatalf("work items after auto-merge = %+v, %v", items, err)
	}
	notes, err := store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	if err != nil {
		t.Fatal(err)
	}
	foundSummary := false
	for _, note := range notes {
		if note.Type == "PATCH_SUMMARY" {
			foundSummary = true
			contains(t, note.Text, "files=agent-1.txt", "idea=Auto merge reviewed greeting", "evidence=checks passed")
			if note.DelegationID != "auto-merge" {
				t.Errorf("patch summary delegation = %q, want auto-merge", note.DelegationID)
			}
		}
	}
	if !foundSummary {
		t.Fatal("auto-merge did not record a patch summary")
	}
	identity, err := store.GetIdentity(dir, "agent-1")
	if err != nil || identity == nil || identity.Status != "retired" {
		t.Fatalf("agent-1 identity after auto-merge = %+v, %v", identity, err)
	}
	f.sourceUntouched()
}

func TestAutoMergeCheckHonorsRunTimeoutWithoutHanging(t *testing.T) {
	f := setup(t)
	start := time.Now()
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    make_branch agent-1/slow slow.txt
    neil review request agent-1/slow --note "slow check" > /dev/null
    ;;
  agent-2)
    id=$(neil review list | awk '$2 == "branch=agent-1/slow" {print $1}')
    test -n "$id"
    neil review approve "$id" --note "approved"
    neil retire --reason "review done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "initialAgents": 1, "maxAgents": 2, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 1, "checks": `sleep 10`,
		"output": legacyPatchOnly,
	})
	if err == nil || !strings.Contains(err.Error(), "run timed out") {
		t.Fatalf("run error = %v, output=%s\n%s", err, output, diagnostics(dir))
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("cancelled auto-merge took too long to return: %s", time.Since(start))
	}
}

func TestAutoMergeKeepsAuthorActiveWhenOtherClaimsRemain(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    if [ ! -e "$NEIL_RUN/a1-requested" ]; then
      neil claim "first area" --delegation first > /dev/null
      neil claim "second area" --delegation second > /dev/null
      make_branch agent-1/first first.txt
      neil check > /dev/null
      neil review request agent-1/first --note "First area ready" > /dev/null
      touch "$NEIL_RUN/a1-requested"
    else
      neil retire --reason "remaining work complete"
    fi
    ;;
  agent-2)
    id=$(neil review list | awk '$2 == "branch=agent-1/first" {print $1}')
    test -n "$id"
    neil review approve "$id" --note "approved first"
    neil retire --reason "review done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "initialAgents": 1, "maxAgents": 2, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "checks": `test -f first.txt`,
		"output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	contains(t, read(t, dir, "turns/agent-1/t2/prompt.md"), "Auto-merged R1", "agent-1/first", "Continue with your remaining work")
	notes, err := store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	if err != nil {
		t.Fatal(err)
	}
	foundSummary := false
	for _, note := range notes {
		if note.Type == "PATCH_SUMMARY" {
			foundSummary = true
			if note.DelegationID != "first" {
				t.Fatalf("auto-merge patch summary delegation = %q, want first", note.DelegationID)
			}
		}
	}
	if !foundSummary {
		t.Fatal("missing auto-merge patch summary")
	}
	m := readMetrics(t, dir)
	if m.Status != "completed" || m.TurnsByAgent["agent-1"] != 2 || m.TurnsByAgent["agent-2"] != 1 || m.Main == f.base {
		t.Fatalf("unexpected metrics with remaining work: %+v", m)
	}
	identity, err := store.GetIdentity(dir, "agent-1")
	if err != nil || identity == nil || identity.Status != "retired" {
		t.Fatalf("agent-1 identity = %+v, %v", identity, err)
	}
	f.sourceUntouched()
}

func TestAutoMergeFailureWakesAuthorWithReason(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(reviewTestHelpers+adapterFunctions+`
case "$NEIL_AGENT" in
  agent-1)
    if [ ! -e "$NEIL_RUN/a1-requested" ]; then
      make_branch agent-1/work agent-1.txt
      neil review request agent-1/work --note "needs required file" > "$NEIL_RUN/request-output"
      touch "$NEIL_RUN/a1-requested"
    else
      touch "$NEIL_RUN/a1-woken"
      neil retire --reason "saw auto-merge failure"
    fi
    ;;
  agent-2)
    id=$(neil review list | awk '$2 == "branch=agent-1/work" {print $1}')
    test -n "$id"
    neil review approve "$id" --note "approved head"
    neil retire --reason "review done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": true, "initialAgents": 1, "maxAgents": 2, "maxTurnsPerAgent": 4,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "checks": `test -f required.txt`,
		"output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	contains(t, read(t, dir, "a1-woken"), "")
	contains(t, read(t, dir, "turns/agent-1/t2/prompt.md"), "Auto-merge failed for R1", "agent-1/work", "Resolve the issue")
	m := readMetrics(t, dir)
	if m.Status != "completed" || m.Main != f.base || m.TurnsByAgent["agent-1"] != 2 {
		t.Fatalf("unexpected metrics after failed auto-merge: %+v", m)
	}
	f.sourceUntouched()
}

func TestRecruitedAgentIsToldToOwnItsClaim(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(`
case "$NEIL_AGENT" in
  agent-1)
    neil recruit "Verify greeting behavior; files=greeting.txt; expected=passes; check=$(cat greeting.txt)" > "$NEIL_RUN/queue-reply"
    neil retire --reason "delegated"
    ;;
  agent-2)
    cat > "$NEIL_RUN/recruit-prompt"
    neil retire --reason "prompt checked"
    ;;
  *) exit 12 ;;
esac`, map[string]any{"peerReview": false, "maxAgents": 2})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	parentPrompt := read(t, dir, "turns/agent-1/t1/prompt.md")
	contains(t, parentPrompt, "Claim only the work you will do yourself", "do not create a claim for a unit you delegate", "self-contained recruit request")
	recruitPrompt := read(t, dir, "turns/agent-2/t1/prompt.md")
	contains(t, recruitPrompt,
		"Delegated task from agent-1",
		"Verify greeting behavior; files=greeting.txt",
		"This delegated task is yours to own",
		"publish your own claim on the shared board",
		"Do not wait for the requester to answer",
	)
}

func TestTurnRecordsMessageDeliveryAndAgentAck(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(`
case "$NEIL_AGENT" in
  agent-1)
    while [ ! -e "$NEIL_RUN/agent2-ready" ]; do sleep 0.02; done
    neil msg send agent-2 "check the greeting"
    neil retire --reason "handed off"
    ;;
  agent-2)
    n=$(cat "$NEIL_RUN/agent2-turns" 2>/dev/null || echo 0)
    n=$((n + 1))
    printf '%s\n' "$n" > "$NEIL_RUN/agent2-turns"
    if [ "$n" -eq 1 ]; then
      touch "$NEIL_RUN/agent2-ready"
    else
      neil msg ack M1 > "$NEIL_RUN/ack-reply"
      neil retire --reason "acknowledged"
    fi
    ;;
  *) exit 12 ;;
esac`, map[string]any{"maxAgents": 2})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	deliveries, err := store.ReadMessageDeliveries(dir)
	if err != nil || len(deliveries) != 1 || deliveries[0].MessageID != "M1" || deliveries[0].Account != "agent-2" || deliveries[0].CreatedAt == "" {
		t.Fatalf("unexpected deliveries: %+v, %v", deliveries, err)
	}
	acks, err := store.ReadMessageAcks(dir)
	if err != nil || len(acks) != 1 || acks[0].MessageID != "M1" || acks[0].Account != "agent-2" || acks[0].CreatedAt == "" {
		t.Fatalf("unexpected acks: %+v, %v", acks, err)
	}
	contains(t, read(t, dir, "ack-reply"), "acknowledged M1")
	contains(t, read(t, dir, "turns/agent-2/t2/prompt.md"), "[M1 agent-1 -> agent-2] check the greeting", "neil msg ack <id>", "## Continuing your work", "Do not re-read unchanged files, repeat a check that already passed", "Neil auto-merges an approved branch", "neil finish <branch>")
}

func TestRecruitmentStartsWhilePeerTurnIsStillRunning(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(`
case "$NEIL_AGENT" in
  agent-1)
    while [ ! -e "$NEIL_RUN/agent2-running" ]; do sleep 0.02; done
    neil recruit "Verify prompt spawning"
    neil retire --reason "queued help"
    ;;
  agent-2)
    touch "$NEIL_RUN/agent2-running"
    while [ ! -e "$NEIL_RUN/agent3-started" ]; do sleep 0.02; done
    touch "$NEIL_RUN/agent2-saw-agent3"
    neil retire --reason "peer spawned while I worked"
    ;;
  agent-3)
    touch "$NEIL_RUN/agent3-started"
    neil retire --reason "spawned quickly"
    ;;
  *) exit 12 ;;
esac`, map[string]any{"maxAgents": 3})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	if _, err := os.Stat(filepath.Join(dir, "agent2-saw-agent3")); err != nil {
		t.Fatalf("agent-3 did not start while agent-2 was still running: %v", err)
	}
	decisions, err := store.ReadRecruitDecisions(dir)
	if err != nil || len(decisions) != 1 || decisions[0].Status != "accepted" || decisions[0].Agent != "agent-3" {
		t.Fatalf("unexpected decision: %+v, %v", decisions, err)
	}
}
