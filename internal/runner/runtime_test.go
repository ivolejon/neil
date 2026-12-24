package runner_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/store"
)

func readEvents(t *testing.T, dir string) []store.Event {
	t.Helper()
	events, err := store.ReadEvents(dir)
	if err != nil {
		t.Fatalf("ReadEvents: %v", err)
	}
	return events
}

func eventPayload(t *testing.T, event store.Event) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		t.Fatalf("event payload %s: %v", event.Payload, err)
	}
	return payload
}

func countEvents(events []store.Event, kind, field, value string) int {
	count := 0
	for _, event := range events {
		if event.Type != kind {
			continue
		}
		if field == "" {
			count++
			continue
		}
		var payload map[string]any
		if json.Unmarshal(event.Payload, &payload) != nil {
			continue
		}
		if fmt.Sprint(payload[field]) == value {
			count++
		}
	}
	return count
}

func TestRunEventsAreBoundedAndExcludePromptAndStdout(t *testing.T) {
	f := setup(t)
	const promptSecret = "PROMPT_SECRET_PHRASE_41829"
	const stdoutSecret = "STDOUT_SECRET_MARKER_77311"
	const stderrSecret = "STDERR_SECRET_MARKER_55902"
	f.write(f.task, "Overall task: "+promptSecret+"\n", 0600)
	dir := f.runOK(`
echo "`+stdoutSecret+`"
echo "`+stderrSecret+`" >&2
neil board write OBSERVED "board note text stays out of events"
neil msg send team "message text stays out of events"
neil retire --reason "events checked"
`, map[string]any{"peerReview": false, "maxAgents": 1})
	events := readEvents(t, dir)
	if len(events) == 0 {
		t.Fatal("default run must write events")
	}
	seen := map[string]bool{}
	for i, event := range events {
		if event.Seq != i+1 {
			t.Fatalf("event %d has seq %d", i+1, event.Seq)
		}
		seen[event.Type] = true
		if len(event.Payload) > store.MaxEventPayloadBytes {
			t.Fatalf("event payload too large: %d", len(event.Payload))
		}
	}
	for _, typ := range []string{"run.started", "run.finished", "turn.started", "turn.finished", "board.note", "message.sent", "retire.recorded"} {
		if !seen[typ] {
			t.Errorf("missing event source %s", typ)
		}
	}
	raw := read(t, dir, "shared/events.jsonl")
	for _, secret := range []string{promptSecret, stdoutSecret, stderrSecret, "board note text stays out of events", "message text stays out of events"} {
		if strings.Contains(raw, secret) {
			t.Errorf("events log leaked %q", secret)
		}
	}
	// Missing events.jsonl still reads as an old run directory.
	oldDir := t.TempDir()
	if _, err := store.ReadEvents(oldDir); err != nil {
		t.Fatalf("old run directory should read empty events: %v", err)
	}
}

func TestSkillHookAppliesActionsAndRejectsIdentityChange(t *testing.T) {
	f := setup(t)
	capture := filepath.Join(f.dir, "hook-input.json")
	hook := filepath.Join(f.dir, "hook.sh")
	once := filepath.Join(f.dir, "hook-once")
	f.write(hook, `#!/bin/sh
set -eu
if [ -e '`+once+`' ]; then exit 0; fi
touch '`+once+`'
cat > '`+capture+`'
printf '%s\n' \
'{"action":"board_note","noteType":"OBSERVED","text":"hook saw recruit request"}' \
'{"action":"message","to":"team","text":"hook message to team"}' \
'{"action":"log","level":"info","message":"hook log line"}' \
'{"action":"retire","reason":"takeover","agent":"agent-1"}' \
'{"action":"board_note","noteType":"ONBOARD","text":"forged onboard"}' \
'{"action":"board_note","noteType":"FACT","text":"impersonation","actor":"agent-1"}'
`, 0700)
	dir, output, err := f.run(`
case "$NEIL_AGENT" in
  agent-1)
    neil recruit "extra helper for hook test"
    i=0
    while [ "$i" -lt 500 ]; do
      if grep -q '"action":"log"' "$NEIL_RUN/shared/events.jsonl" 2>/dev/null; then break; fi
      sleep 0.01
      i=$((i+1))
    done
    neil retire --reason "handoff to hook helper"
    ;;
  agent-2)
    neil retire --reason "helper done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": false, "maxAgents": 2, "timeoutSeconds": 12, "runTimeoutSeconds": 20,
		"wake":  map[string]any{"tickerSeconds": 0.01},
		"hooks": []any{map[string]any{"name": "testhook", "events": []any{"recruit"}, "command": []any{hook}, "timeoutSeconds": 2, "maxOutputBytes": 8192}},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	events := readEvents(t, dir)
	if countEvents(events, "hook.completed", "hook", "testhook") == 0 {
		t.Fatalf("expected hook.completed: %s", read(t, dir, "shared/events.jsonl"))
	}
	for _, action := range []string{"board_note", "message", "log"} {
		if countEvents(events, "action.applied", "action", action) != 1 {
			t.Errorf("expected one applied %s action, got events:\n%s", action, read(t, dir, "shared/events.jsonl"))
		}
	}
	for _, expected := range []string{"skill/system cannot change agent identity", "invalid noteType", "invalid action JSON"} {
		found := false
		for _, event := range events {
			if event.Type != "action.rejected" {
				continue
			}
			if strings.Contains(fmt.Sprint(eventPayload(t, event)["reason"]), expected) {
				found = true
			}
		}
		if !found {
			t.Errorf("missing action.rejected reason %q in:\n%s", expected, read(t, dir, "shared/events.jsonl"))
		}
	}
	for _, event := range events {
		if event.Type == "action.applied" || event.Type == "action.rejected" {
			if event.Actor.Kind != "skill" || event.Actor.ID != "skill:testhook" {
				t.Errorf("action event actor = %+v, want skill:testhook", event.Actor)
			}
		}
	}
	board := read(t, dir, "shared/board.jsonl")
	if !strings.Contains(board, `"slot":"skill:testhook"`) || !strings.Contains(board, "hook saw recruit request") {
		t.Errorf("skill board note missing: %s", board)
	}
	for _, unwanted := range []string{"forged onboard", "impersonation"} {
		if strings.Contains(board, unwanted) {
			t.Errorf("forbidden board note was applied: %s", unwanted)
		}
	}
	messages, err := store.ReadMessages(dir)
	if err != nil || len(messages) == 0 {
		t.Fatalf("messages: %+v, %v", messages, err)
	}
	foundSkillMessage := false
	for _, message := range messages {
		if message.FromAccount == "skill:testhook" && message.To == "team" && message.Text == "hook message to team" {
			foundSkillMessage = true
		}
	}
	if !foundSkillMessage {
		t.Errorf("skill message not recorded: %+v", messages)
	}
	contains(t, output, "[skill:testhook] hook log line", "Skill action rejected from skill:testhook")
	// Hook stdout and runner log output must not be copied into the event log.
	raw := read(t, dir, "shared/events.jsonl")
	for _, leaked := range []string{"hook log line", "hook message to team", "hook saw recruit request"} {
		if strings.Contains(raw, leaked) {
			t.Errorf("events log contains action text %q", leaked)
		}
	}
	input, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"hook":"testhook"`, `"kind":"skill"`, `"id":"skill:testhook"`, `"type":"recruit.requested"`} {
		if !strings.Contains(string(input), want) {
			t.Errorf("hook stdin missing %q: %s", want, input)
		}
	}
	if events := readEvents(t, dir); len(events) == 0 {
		t.Fatal("events disappeared")
	}
}

func TestSkillTickerBuiltinLog(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(`
case "$NEIL_AGENT" in
  agent-1)
    i=0
    while [ "$i" -lt 500 ]; do
      if [ "$(grep -c '"action":"log"' "$NEIL_RUN/shared/events.jsonl" 2>/dev/null || true)" -ge 2 ]; then break; fi
      sleep 0.01
      i=$((i+1))
    done
    neil retire --reason "saw two ticks"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": false, "maxAgents": 1, "timeoutSeconds": 10, "runTimeoutSeconds": 20,
		"wake":   map[string]any{"tickerSeconds": 0.01},
		"skills": []any{map[string]any{"name": "ticklog", "builtin": "log", "intervalSeconds": 0.03, "events": []any{"turn"}}},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	events := readEvents(t, dir)
	if applied := countEvents(events, "action.applied", "action", "log"); applied < 2 {
		t.Fatalf("expected at least two builtin log ticks, got %d:\n%s", applied, read(t, dir, "shared/events.jsonl"))
	}
	contains(t, output, "skill ticklog ran with")
	seenSkillActor := false
	for _, event := range events {
		if event.Type == "action.applied" && event.Actor.ID == "skill:ticklog" {
			seenSkillActor = true
		}
	}
	if !seenSkillActor {
		t.Fatal("builtin skill action did not use the skill actor")
	}
}

func TestStopTurnActionStopsRunningTurn(t *testing.T) {
	f := setup(t)
	marker := filepath.Join(f.dir, "stopped-once")
	hook := filepath.Join(f.dir, "stop-hook.sh")
	f.write(hook, `#!/bin/sh
set -eu
if [ ! -e '`+marker+`' ]; then
  touch '`+marker+`'
  printf '%s\n' '{"action":"stop_turn","agent":"agent-1","reason":"budget reached"}'
fi
`, 0700)
	dir := f.runOK(`
case "$NEIL_AGENT" in
  agent-1)
    sleep 3
    neil retire --reason "should have been stopped"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": false, "maxAgents": 1, "timeoutSeconds": 10, "runTimeoutSeconds": 15,
		"wake":  map[string]any{"tickerSeconds": 0.01},
		"hooks": []any{map[string]any{"name": "stopper", "events": []any{"turn"}, "command": []any{hook}, "timeoutSeconds": 2}},
	})
	metrics := readMetrics(t, dir)
	if metrics.Status != "completed" || metrics.TurnsByAgent["agent-1"] != 1 {
		t.Fatalf("unexpected metrics after stopped turn: %+v", metrics)
	}
	turnJSON := read(t, dir, "turns/agent-1/t1/turn.json")
	contains(t, turnJSON, `"status": "stopped"`)
	events := readEvents(t, dir)
	if countEvents(events, "turn.finished", "status", "stopped") != 1 {
		t.Fatalf("missing stopped turn event:\n%s", read(t, dir, "shared/events.jsonl"))
	}
	if countEvents(events, "action.applied", "action", "stop_turn") != 1 {
		t.Fatalf("stop_turn action not applied:\n%s", read(t, dir, "shared/events.jsonl"))
	}
}

func TestHookFailuresAreBoundedAndDoNotStopRun(t *testing.T) {
	f := setup(t)
	badExit := filepath.Join(f.dir, "bad-exit.sh")
	badJSON := filepath.Join(f.dir, "bad-json.sh")
	slow := filepath.Join(f.dir, "slow.sh")
	noisy := filepath.Join(f.dir, "noisy.sh")
	f.write(badExit, "#!/bin/sh\necho HOOK_STDOUT_SECRET_11\necho HOOK_STDERR_SECRET_22 >&2\nexit 3\n", 0700)
	f.write(badJSON, "#!/bin/sh\necho 'not json at all'\n", 0700)
	f.write(slow, "#!/bin/sh\nsleep 5\n", 0700)
	f.write(noisy, "#!/bin/sh\ni=0\nwhile [ \"$i\" -lt 500 ]; do printf 'xxxxxxxxxx'; i=$((i+1)); done\nsleep 5\n", 0700)
	dir, output, err := f.run(`
i=0
while [ "$i" -lt 1000 ]; do
  if grep -q '"reason":"output"' "$NEIL_RUN/shared/events.jsonl" 2>/dev/null &&
     grep -q '"reason":"timeout"' "$NEIL_RUN/shared/events.jsonl" 2>/dev/null &&
     grep -q '"hook":"bad-json"' "$NEIL_RUN/shared/events.jsonl" 2>/dev/null; then break; fi
  sleep 0.02
  i=$((i+1))
done
neil retire --reason "hooks tested"
`, map[string]any{
		"peerReview": false, "maxAgents": 1, "timeoutSeconds": 20, "runTimeoutSeconds": 30,
		"wake": map[string]any{"tickerSeconds": 0.01},
		"hooks": []any{
			map[string]any{"name": "bad-exit", "events": []any{"run"}, "command": []any{badExit}, "timeoutSeconds": 2},
			map[string]any{"name": "bad-json", "events": []any{"run"}, "command": []any{badJSON}, "timeoutSeconds": 2},
			map[string]any{"name": "slow", "events": []any{"run"}, "command": []any{slow}, "timeoutSeconds": 0.1},
			map[string]any{"name": "noisy", "events": []any{"run"}, "command": []any{noisy}, "timeoutSeconds": 2, "maxOutputBytes": 256},
		},
	})
	if err != nil {
		t.Fatalf("hook failures stopped the run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	if metrics := readMetrics(t, dir); metrics.Status != "completed" {
		t.Fatalf("run not completed: %+v", metrics)
	}
	events := readEvents(t, dir)
	for _, tc := range []struct{ hook, reason string }{
		{"bad-exit", "exit"}, {"slow", "timeout"}, {"noisy", "output"},
	} {
		found := false
		for _, event := range events {
			if event.Type != "hook.failed" {
				continue
			}
			payload := eventPayload(t, event)
			if payload["hook"] == tc.hook && payload["reason"] == tc.reason {
				found = true
			}
		}
		if !found {
			t.Errorf("missing hook.failed %s/%s in:\n%s", tc.hook, tc.reason, read(t, dir, "shared/events.jsonl"))
		}
	}
	if countEvents(events, "action.rejected", "action", "unknown") == 0 {
		t.Errorf("bad-json hook action was not rejected:\n%s", read(t, dir, "shared/events.jsonl"))
	}
	contains(t, output, "bad-exit (hook) failed: exit", "slow (hook) failed: timeout", "noisy (hook) failed: output")
	raw := read(t, dir, "shared/events.jsonl")
	for _, leaked := range []string{"HOOK_STDOUT_SECRET_11", "HOOK_STDERR_SECRET_22", "not json at all", "xxxxxxxxxx"} {
		if strings.Contains(raw, leaked) {
			t.Errorf("hook output leaked into events: %q", leaked)
		}
	}
}

func TestSkillRecruitActionAndActionBudget(t *testing.T) {
	f := setup(t)
	marker := filepath.Join(f.dir, "recruited-once")
	hook := filepath.Join(f.dir, "recruit-hook.sh")
	f.write(hook, `#!/bin/sh
set -eu
if [ ! -e '`+marker+`' ]; then
  touch '`+marker+`'
  printf '%s\n' \
'{"action":"recruit","task":"help from hook"}' \
'{"action":"board_note","noteType":"FACT","text":"hook note one"}' \
'{"action":"board_note","noteType":"FACT","text":"hook note two"}' \
'{"action":"board_note","noteType":"FACT","text":"hook note three"}'
fi
`, 0700)
	dir, output, err := f.run(`
case "$NEIL_AGENT" in
  agent-1)
    i=0
    while [ "$i" -lt 500 ]; do
      if grep -q 'action budget exhausted' "$NEIL_RUN/shared/events.jsonl" 2>/dev/null; then break; fi
      sleep 0.01
      i=$((i+1))
    done
    neil retire --reason "hook actions applied"
    ;;
  agent-2)
    neil retire --reason "recruited by skill done"
    ;;
  *) exit 12 ;;
esac`, map[string]any{
		"peerReview": false, "maxAgents": 2, "timeoutSeconds": 12, "runTimeoutSeconds": 20,
		"wake":   map[string]any{"tickerSeconds": 0.01},
		"budget": map[string]any{"maxActions": 3},
		"hooks":  []any{map[string]any{"name": "hookrec", "events": []any{"run"}, "command": []any{hook}, "timeoutSeconds": 2}},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	metrics := readMetrics(t, dir)
	if metrics.Status != "completed" || metrics.AgentsUsed != 2 {
		t.Fatalf("unexpected metrics: %+v", metrics)
	}
	events := readEvents(t, dir)
	if countEvents(events, "action.applied", "action", "recruit") != 1 ||
		countEvents(events, "action.applied", "action", "board_note") != 2 {
		t.Fatalf("unexpected applied actions:\n%s", read(t, dir, "shared/events.jsonl"))
	}
	rejected := 0
	for _, event := range events {
		if event.Type == "action.rejected" && eventPayload(t, event)["reason"] == "action budget exhausted" {
			rejected++
		}
	}
	if rejected != 1 {
		t.Fatalf("expected one budget rejection, got %d:\n%s", rejected, read(t, dir, "shared/events.jsonl"))
	}
	board := read(t, dir, "shared/board.jsonl")
	contains(t, board, "hook note one", "hook note two")
	if strings.Contains(board, "hook note three") {
		t.Errorf("budget-exceeded note was applied: %s", board)
	}
	requests, err := store.ReadRecruitRequests(dir)
	if err != nil || len(requests) != 1 || requests[0].Requester != "skill:hookrec" || requests[0].Task != "help from hook" {
		t.Fatalf("skill recruit request: %+v, %v", requests, err)
	}
	decisions, err := store.ReadRecruitDecisions(dir)
	if err != nil || len(decisions) != 1 || decisions[0].Status != "accepted" || decisions[0].Agent != "agent-2" {
		t.Fatalf("recruit decision: %+v, %v", decisions, err)
	}
	for _, event := range events {
		if event.Type == "recruit.requested" && (event.Actor.Kind != "skill" || event.Actor.ID != "skill:hookrec") {
			t.Fatalf("recruit.requested actor = %+v", event.Actor)
		}
	}
}

func TestSkillConfigEventsFilterAndBudgetBoundsFeedback(t *testing.T) {
	f := setup(t)
	hook := filepath.Join(f.dir, "loop-hook.sh")
	f.write(hook, `#!/bin/sh
set -eu
printf '%s\n' '{"action":"board_note","noteType":"OBSERVED","text":"triggered board note"}'
`, 0700)
	// The hook listens to board events and writes a board note, so it would
	// feed itself forever. maxHookRuns and maxActions bound the feedback; the
	// internal action/hook events it also produces are not subscribed.
	dir, output, err := f.run(`
sleep 0.3
neil retire --reason "feedback bounded"
`, map[string]any{
		"peerReview": false, "maxAgents": 1, "timeoutSeconds": 10, "runTimeoutSeconds": 15,
		"wake":   map[string]any{"tickerSeconds": 0.01, "events": []any{"board"}},
		"budget": map[string]any{"maxHookRuns": 2, "maxActions": 2},
		"hooks":  []any{map[string]any{"name": "boardloop", "events": []any{"board"}, "command": []any{hook}, "timeoutSeconds": 2}},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	events := readEvents(t, dir)
	if runs := countEvents(events, "hook.completed", "hook", "boardloop"); runs != 2 {
		t.Fatalf("expected 2 bounded hook runs, got %d:\n%s", runs, read(t, dir, "shared/events.jsonl"))
	}
	boardNotes := 0
	for _, event := range events {
		if event.Type == "action.applied" && event.Actor.ID == "skill:boardloop" && eventPayload(t, event)["action"] == "board_note" {
			boardNotes++
		}
	}
	if boardNotes != 2 {
		t.Fatalf("expected 2 bounded skill board notes, got %d:\n%s", boardNotes, read(t, dir, "shared/events.jsonl"))
	}
}

func TestRuntimeConfigEventsFilterValidation(t *testing.T) {
	f := setup(t)
	// wake.events only accepts domain event namespaces; internal namespaces
	// cannot be subscribed to, so skills cannot trigger themselves.
	_, _, err := f.run(`exit 0`, map[string]any{
		"peerReview": false, "maxAgents": 1,
		"wake": map[string]any{"events": []any{"action"}},
	})
	if err == nil {
		t.Fatal("expected internal event namespace to be rejected in wake.events")
	}
}

func TestHookEnvironmentContractAndTrustedConfigWarning(t *testing.T) {
	f := setup(t)
	// Sentinels in the runner's environment must never leak into hooks.
	t.Setenv("NEIL_RUN", "/tmp/outer-run-secret")
	t.Setenv("NEIL_AGENT", "agent-99")
	t.Setenv("NEIL_SLOT", "outer-slot")
	t.Setenv("NEIL_ACCOUNT", "outer-account")
	t.Setenv("NEIL_USAGE_FILE", "/tmp/outer-usage-secret")
	t.Setenv("NEIL_CONFIG", "/tmp/outer-config-secret")
	t.Setenv("NEIL_SKILL", "outer-skill")

	capture := filepath.Join(f.dir, "hook-env.txt")
	hook := filepath.Join(f.dir, "env-hook.sh")
	f.write(hook, `#!/bin/sh
set -eu
env > '`+capture+`'
printf '%s\n' '{"action":"log","level":"info","message":"env hook ran"}'
`, 0700)
	dir, output, err := f.run(`
sleep 0.1
neil retire --reason "env checked"
`, map[string]any{
		"peerReview": false, "maxAgents": 1, "timeoutSeconds": 10, "runTimeoutSeconds": 20,
		"wake":  map[string]any{"tickerSeconds": 0.01},
		"hooks": []any{map[string]any{"name": "envhook", "events": []any{"run"}, "command": []any{hook}, "timeoutSeconds": 2}},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	contains(t, output, "Warning: external hooks/skills execute local commands")
	data, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	env := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			env[key] = value
		}
	}
	repoRoot, err := filepath.EvalSymlinks(f.repo)
	if err != nil {
		t.Fatal(err)
	}
	for want, value := range map[string]string{
		"NEIL_SKILL": "envhook",
		"NEIL_HOOK":  "envhook",
		"NEIL_REPO":  repoRoot,
		"PWD":        repoRoot,
	} {
		if env[want] != value {
			t.Errorf("hook env %s = %q, want %q", want, env[want], value)
		}
	}
	for _, forbidden := range []string{"NEIL_RUN", "NEIL_AGENT", "NEIL_SLOT", "NEIL_ACCOUNT", "NEIL_USAGE_FILE", "NEIL_CONFIG"} {
		if _, present := env[forbidden]; present {
			t.Errorf("hook inherited forbidden env %s=%q", forbidden, env[forbidden])
		}
	}
	events := readEvents(t, dir)
	if countEvents(events, "hook.completed", "hook", "envhook") == 0 {
		t.Fatalf("missing hook.completed:\n%s", read(t, dir, "shared/events.jsonl"))
	}
	if countEvents(events, "action.applied", "action", "log") == 0 {
		t.Fatalf("hook action not applied:\n%s", read(t, dir, "shared/events.jsonl"))
	}

	// A run without external hooks or commands must not print the trusted-config warning.
	plain := setup(t)
	_, plainOutput, err := plain.run(`neil retire --reason "no hooks"`, map[string]any{"peerReview": false, "maxAgents": 1})
	if err != nil {
		t.Fatalf("plain run: %v\n%s", err, plainOutput)
	}
	if strings.Contains(plainOutput, "Warning: external hooks/skills") {
		t.Errorf("default run printed external-hook warning: %s", plainOutput)
	}
}

func TestHookObservesFinalRetireEventWithFilter(t *testing.T) {
	f := setup(t)
	capture := filepath.Join(f.dir, "retire-input.jsonl")
	hook := filepath.Join(f.dir, "retire-hook.sh")
	f.write(hook, `#!/bin/sh
set -eu
cat >> '`+capture+`'
printf '\n' >> '`+capture+`'
printf '%s\n' '{"action":"log","level":"info","message":"retire hook ran"}'
`, 0700)
	dir, output, err := f.run(`
sleep 0.2
neil retire --reason "final event checked"
`, map[string]any{
		"peerReview": false, "maxAgents": 1, "timeoutSeconds": 10, "runTimeoutSeconds": 20,
		// A long ticker guarantees the final drain, not a periodic cycle,
		// delivers the retire event emitted just before the round drained.
		"wake":  map[string]any{"tickerSeconds": 10},
		"hooks": []any{map[string]any{"name": "retirehook", "events": []any{"retire.recorded"}, "command": []any{hook}, "timeoutSeconds": 2}},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	data, err := os.ReadFile(capture)
	if err != nil {
		t.Fatal(err)
	}
	input := string(data)
	if !strings.Contains(input, `"type":"retire.recorded"`) {
		t.Fatalf("hook did not receive final retire event: %s", input)
	}
	for _, filtered := range []string{`"type":"run.started"`, `"type":"turn.started"`, `"type":"turn.finished"`} {
		if strings.Contains(input, filtered) {
			t.Errorf("hook event filter leaked %s: %s", filtered, input)
		}
	}
	events := readEvents(t, dir)
	if got := countEvents(events, "hook.completed", "hook", "retirehook"); got != 1 {
		t.Fatalf("hook.completed = %d, want 1:\n%s", got, read(t, dir, "shared/events.jsonl"))
	}
	applied := false
	for _, event := range events {
		if event.Type == "action.applied" && event.Actor.ID == "skill:retirehook" && eventPayload(t, event)["action"] == "log" {
			applied = true
		}
	}
	if !applied {
		t.Fatalf("final-drain hook action missing:\n%s", read(t, dir, "shared/events.jsonl"))
	}
}
