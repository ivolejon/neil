package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ivolejon/neil/internal/cli"
	"github.com/ivolejon/neil/internal/gitutil"
	"github.com/ivolejon/neil/internal/runner"
)

// The runner symlinks its executable as neil. Re-executing the test binary
// through that symlink exercises the real worker CLI without building a binary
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
	// Worker CLI subprocesses need not wait for a race report after each exit.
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
	worker := filepath.Join(f.dir, "fake worker")
	f.write(worker, "#!/bin/sh\nset -eu\n"+script+"\n", 0700)
	config := map[string]any{"workers": 2, "agent": []string{worker}, "timeoutSeconds": 12, "maxTurnsPerSlot": 4, "runTimeoutSeconds": 30, "checks": `test "$(cat greeting.txt)" = hello`}
	for key, value := range overrides {
		config[key] = value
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
	err = runner.Run(context.Background(), []string{f.repo, f.task, configPath}, &out, exe)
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
	Workers           int
	MaxAgents         int
	WorkersUsed       int
	WorkerGenerations int
	Turns             int
	TurnsBySlot       map[string]int
	GenerationsBySlot map[string]int
	Main              string
	Status            string
	Error             string
	StartedAt         time.Time
	FinishedAt        time.Time
}

func readMetrics(t *testing.T, dir string) metrics {
	t.Helper()
	var m metrics
	if err := json.Unmarshal([]byte(read(t, dir, "run.json")), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestLifecyclePublishedBeforeAdapter(t *testing.T) {
	f := setup(t)
	const turnFile = "turns/worker1/g1-t1/turn.json"
	dir := f.runOK(`
cp "$NEIL_RUN/run.json" "$NEIL_RUN/run-at-start.json"
cp "$NEIL_RUN/`+turnFile+`" "$NEIL_RUN/turn-at-start.json"
`, map[string]any{"workers": 1})

	var running metrics
	if err := json.Unmarshal([]byte(read(t, dir, "run-at-start.json")), &running); err != nil {
		t.Fatal(err)
	}
	completed := readMetrics(t, dir)
	if running.Status != "running" || running.StartedAt.IsZero() || !running.FinishedAt.IsZero() {
		t.Errorf("unexpected run marker during adapter: %+v", running)
	}
	if completed.Status != "completed" || !completed.StartedAt.Equal(running.StartedAt) || completed.FinishedAt.Before(completed.StartedAt) {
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
	if before.Status != "running" || before.Slot != "worker1" || before.Account != "worker1-g1" || before.Generation != 1 || before.Turn != 1 || before.MainHead != f.base || before.Error != nil || before.DurationMs != 0 || before.StartedAt.IsZero() || before.StartedAt.Before(running.StartedAt) {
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

const workerFunctions = `
wait_for() {
  while [ ! -e "$NEIL_RUN/$1" ]; do sleep 0.02; done
}
make_branch() {
  git fetch origin main
  git checkout -b "$1" origin/main
  printf '%s\n' "$NEIL_SLOT" > "$2"
  git add "$2"
  git commit -m "add $2"
  git push origin "$1"
}
`

func TestTwoWorkersReviewMergeAndMakeCombinedPatch(t *testing.T) {
	f := setup(t)
	dir := f.runOK(workerFunctions+`
branch="$NEIL_SLOT/work"
file="$NEIL_SLOT.txt"
if [ "$NEIL_SLOT" = worker1 ]; then other=worker2; else other=worker1; fi
if ! git rev-parse --verify "refs/heads/$branch" >/dev/null 2>&1; then
  touch "$NEIL_RUN/$NEIL_SLOT-started"
  wait_for "$other-started"
  neil claim "add $file" --delegation "$NEIL_SLOT"
  make_branch "$branch" "$file"
  neil review request "$branch" --note "please review $file"
  touch "$NEIL_RUN/$NEIL_SLOT-requested"
  wait_for "$other-requested"
else
  pending=$(neil review list | awk -v branch="branch=$other/work" '$2 == branch {print $1}')
  neil review approve "$pending" --note "verified $other"
  touch "$NEIL_RUN/$NEIL_SLOT-approved"
  wait_for "$other-approved"
  neil merge "$branch"
  neil board write PATCH_SUMMARY "files=$file | idea=add $file | evidence=git diff --check passes" --delegation "$NEIL_SLOT"
  neil retire --reason "$file merged"
fi`, map[string]any{"wakeStaggerSeconds": 0.01, "maxTurnsPerSlot": 2})
	contains(t, read(t, dir, "implementation.patch"), "worker1.txt", "worker2.txt", "+worker1", "+worker2")
	contains(t, read(t, dir, "shared/board.jsonl"), `"type":"ONBOARD"`, `"type":"CLAIM"`, `"type":"PATCH_SUMMARY"`, `"type":"RETIRE"`)
	m := readMetrics(t, dir)
	if m.Main == "" || m.Main == f.base || m.Workers != 2 || m.MaxAgents != 4 || m.WorkersUsed != 2 || m.Turns != 4 ||
		m.Status != "completed" || m.Error != "" || m.FinishedAt.IsZero() {
		t.Fatalf("unexpected metadata: %+v", m)
	}
	f.sourceUntouched()
}

func TestMergeRequiresPeerApprovalAndPassingChecks(t *testing.T) {
	f := setup(t)
	dir := f.runOK(workerFunctions+`
if [ "$NEIL_SLOT" = worker2 ]; then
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
fi`, map[string]any{"maxTurnsPerSlot": 1, "checks": "echo expected check failure >&2; exit 1"})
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

const retireWorker = `
case "$NEIL_ACCOUNT" in
  worker1-g1)
    touch untracked
    neil retire --reason "handover to replacement"
    ;;
  worker1-g2)
    test ! -e untracked
    cat > "$NEIL_RUN/replacement-prompt"
    neil board write FACT "replacement $NEIL_ACCOUNT ran" --delegation handover
    neil retire --reason "replacement done"
    ;;
  worker2-g1)
    if neil board read | grep -q 'FACT] worker2 alive'; then
      neil retire --reason "worker2 done"
    else
      neil board write FACT "worker2 alive"
    fi
    ;;
  *) exit 12 ;;
esac
`

func TestReplacementGetsCleanCloneAndRecentBoard(t *testing.T) {
	f := setup(t)
	dir := f.runOK(retireWorker, map[string]any{"maxTurnsPerSlot": 2, "peerReview": false, "checks": ""})
	identities := read(t, dir, "shared/identities.jsonl")
	contains(t, identities, `"account":"worker1-g1"`, `"status":"retired"`, `"account":"worker1-g2"`, `"status":"active"`)
	contains(t, read(t, dir, "shared/board.jsonl"), "replacement worker1-g2 ran", `"type":"RETIRE"`)
	contains(t, read(t, dir, "replacement-prompt"), "Shared context board (recent)", "worker1-g1 is retiring. [unfoldable]", "worker2 alive")
	m := readMetrics(t, dir)
	if m.Workers != 2 || m.MaxAgents != 4 || m.WorkersUsed != 2 || m.WorkerGenerations != 3 || m.Turns != 4 ||
		!reflect.DeepEqual(m.TurnsBySlot, map[string]int{"worker1": 2, "worker2": 2}) ||
		!reflect.DeepEqual(m.GenerationsBySlot, map[string]int{"worker1": 2, "worker2": 1}) {
		t.Fatalf("unexpected metrics: %+v", m)
	}
}

func TestMaxAgentsCapsReplacementGenerations(t *testing.T) {
	f := setup(t)
	dir := f.runOK(retireWorker, map[string]any{"maxTurnsPerSlot": 2, "peerReview": false, "maxAgents": 2})
	if identities := read(t, dir, "shared/identities.jsonl"); strings.Contains(identities, "worker1-g2") {
		t.Errorf("replacement exceeded maxAgents: %s", identities)
	}
	if m := readMetrics(t, dir); m.MaxAgents != 2 || m.WorkersUsed != 2 || m.WorkerGenerations != 2 {
		t.Errorf("unexpected metrics: %+v", m)
	}
}

func TestSingleWorkerMergesWithoutReview(t *testing.T) {
	f := setup(t)
	dir := f.runOK(workerFunctions+`
make_branch single/work single.txt
neil merge single/work
neil board write PATCH_SUMMARY "files=single.txt | idea=add single | evidence=git diff --check passes" --delegation single
neil retire --reason "single merged"
`, map[string]any{"workers": 1, "maxTurnsPerSlot": 1, "peerReview": false})
	contains(t, read(t, dir, "implementation.patch"), "single.txt", "+worker1")
	m := readMetrics(t, dir)
	if m.WorkersUsed != 1 || m.WorkerGenerations != 1 || !reflect.DeepEqual(m.TurnsBySlot, map[string]int{"worker1": 1}) || !reflect.DeepEqual(m.GenerationsBySlot, map[string]int{"worker1": 1}) {
		t.Errorf("unexpected metrics: %+v", m)
	}
	f.sourceUntouched()
}

func TestTimeoutPreservesDiagnosticsAndKillsProcessGroup(t *testing.T) {
	for _, kind := range []struct{ field, message string }{{"timeoutSeconds", "worker1: timed out"}, {"runTimeoutSeconds", "run timed out"}} {
		t.Run(kind.field, func(t *testing.T) {
			f := setup(t)
			dir, output, err := f.run(`
printf 'started\n' >&2
(sleep 1.5; touch "$NEIL_RUN/orphan") &
wait
`, map[string]any{"workers": 1, kind.field: 1})
			if err == nil || !strings.Contains(err.Error(), kind.message) {
				t.Fatalf("unexpected run result: %v\n%s", err, output)
			}
			turn := filepath.Join(dir, "turns", "worker1", "g1-t1")
			if got := read(t, turn, "stderr.txt"); got != "started\n" {
				t.Errorf("unexpected stderr: %q", got)
			}
			contains(t, read(t, turn, "turn.json"), `"status": "failed"`, kind.message)
			if patch := read(t, dir, "implementation.patch"); patch != "" {
				t.Errorf("unexpected patch: %s", patch)
			}
			m := readMetrics(t, dir)
			if m.Status != "failed" || !strings.Contains(m.Error, kind.message) || m.StartedAt.IsZero() || m.FinishedAt.Before(m.StartedAt) || m.Main != f.base ||
				m.WorkersUsed != 1 || m.WorkerGenerations != 1 || m.Turns != 1 {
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

func TestWorkerTimeoutExportsOnlyMergedWork(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(workerFunctions+`
if [ "$NEIL_SLOT" = worker1 ]; then
  make_branch landed landed.txt
  neil merge landed
  touch "$NEIL_RUN/landed"
else
  wait_for landed
  make_branch unmerged unmerged.txt
  sleep 30
fi`, map[string]any{"timeoutSeconds": 4, "peerReview": false})
	if err == nil || !strings.Contains(err.Error(), "worker2: timed out") {
		t.Fatalf("unexpected result: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	team := filepath.Join(dir, "shared", "team.git")
	if _, err := gitutil.Run(context.Background(), team, "rev-parse", "--verify", "refs/heads/unmerged"); err != nil {
		t.Fatalf("expected unmerged work on the team repo: %v", err)
	}
	patch := read(t, dir, "implementation.patch")
	contains(t, patch, "+++ b/landed.txt", "+worker1")
	if strings.Contains(patch, "unmerged.txt") {
		t.Errorf("patch included unmerged work: %s", patch)
	}
	m := readMetrics(t, dir)
	if m.Status != "failed" || !strings.Contains(m.Error, "worker2: timed out") || m.FinishedAt.IsZero() || m.Main == "" || m.Main == f.base ||
		m.WorkersUsed != 2 || m.WorkerGenerations != 2 || m.Turns != 2 ||
		!reflect.DeepEqual(m.TurnsBySlot, map[string]int{"worker1": 1, "worker2": 1}) ||
		!reflect.DeepEqual(m.GenerationsBySlot, map[string]int{"worker1": 1, "worker2": 1}) {
		t.Errorf("unexpected metadata: %+v", m)
	}
	contains(t, output, "Patch: "+filepath.Join(dir, "implementation.patch"))
	f.sourceUntouched()
}

func TestAdapterNonzeroExitFailsRun(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run("echo 'cannot continue' >&2; exit 23", map[string]any{"workers": 1})
	if err == nil || !strings.Contains(err.Error(), "worker1: exited with 23") {
		t.Fatalf("unexpected result: %v\n%s", err, output)
	}
	contains(t, read(t, dir, "turns/worker1/g1-t1/stderr.txt"), "cannot continue")
	contains(t, read(t, dir, "turns/worker1/g1-t1/turn.json"), `"status": "failed"`)
	m := readMetrics(t, dir)
	if m.Status != "failed" || !strings.Contains(m.Error, "exited with 23") || m.StartedAt.IsZero() || m.FinishedAt.Before(m.StartedAt) {
		t.Errorf("unexpected metadata: %+v", m)
	}
	if patch := read(t, dir, "implementation.patch"); patch != "" {
		t.Errorf("unexpected patch: %s", patch)
	}
	f.sourceUntouched()
}

func TestPatchExportFailureStillFinalizesMetadata(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(`mkdir "$NEIL_RUN/implementation.patch"; exit 23`, map[string]any{"workers": 1})
	if err == nil {
		t.Fatalf("expected both worker and export errors:\n%s", output)
	}
	contains(t, err.Error(), "worker1: exited with 23", "export implementation.patch")
	m := readMetrics(t, dir)
	if m.Status != "failed" || m.FinishedAt.IsZero() || m.Main != f.base || m.Turns != 1 {
		t.Errorf("unexpected metadata: %+v", m)
	}
	contains(t, m.Error, "worker1: exited with 23", "export implementation.patch")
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
			path := filepath.Join(f.dir, "fake worker")
			args := []string{path, "$NEIL_SLOT", "prefix{prompt}", "*"}
			script := `cat > "$NEIL_RUN/received"`
			if withArg {
				args = append(args, "{prompt}")
				script = `printf '%s' "$4" > "$NEIL_RUN/received"; if read -r extra; then exit 20; fi`
			}
			dir := f.runOK(`
test "$PWD" = "$(pwd)"
test -z "${GIT_DIR+x}${GIT_WORK_TREE+x}"
test "$NEIL_SLOT:$NEIL_ACCOUNT" = worker1:worker1-g1
test "$1:$2:$3" = '$NEIL_SLOT:prefix{prompt}:*'
command -v neil
`+script, map[string]any{"workers": 1, "agent": args})
			prompt := read(t, dir, "turns/worker1/g1-t1/prompt.md")
			if received := read(t, dir, "received"); received != prompt {
				t.Errorf("adapter received a different prompt")
			}
		})
	}
}
