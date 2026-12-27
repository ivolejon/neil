package runner_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/store"
)

const specialistWait = `
wait_for_condition() {
  i=0
  while [ "$i" -lt 750 ]; do
    if eval "$1"; then return 0; fi
    sleep 0.02
    i=$((i+1))
  done
  return 1
}
`

func TestDisabledTesterSkillLeavesRunUnchanged(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(`
neil board write OBSERVED "regular run without specialist"
neil retire --reason "done"
`, map[string]any{"peerReview": false, "maxAgents": 1})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	m := readMetrics(t, dir)
	if m.Status != "completed" || m.AgentsUsed != 1 || m.Turns != 1 || m.MaxAgents != 1 {
		t.Fatalf("unexpected metrics: %+v", m)
	}
	raw := read(t, dir, "run.json")
	for _, unwanted := range []string{"skillAgents", "skillTurns"} {
		if strings.Contains(raw, unwanted) {
			t.Errorf("disabled tester run.json gained %q: %s", unwanted, raw)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "skill-agents")); !os.IsNotExist(err) {
		t.Errorf("disabled tester created a skill-agents directory: %v", err)
	}
	events := readEvents(t, dir)
	for _, event := range events {
		if strings.HasPrefix(event.Type, "skill.") {
			t.Errorf("disabled tester emitted %s", event.Type)
		}
	}
}

func TestTesterSkillPublishesResultsJudgeAndKeepsRegularTeamCap(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(specialistWait+`
case "$NEIL_AGENT" in
  agent-1)
    wait_for_condition 'grep -q "test suite=unit status=passed" "$NEIL_RUN/shared/board.jsonl" 2>/dev/null'
    wait_for_condition 'grep -q "test suite=judge status=passed" "$NEIL_RUN/shared/board.jsonl" 2>/dev/null'
    wait_for_condition 'grep -q "suite=unit status=passed agent=agent-2" "$NEIL_RUN/shared/messages.jsonl" 2>/dev/null'
    wait_for_condition 'grep -q "suite=judge status=passed agent=agent-3" "$NEIL_RUN/shared/messages.jsonl" 2>/dev/null'
    grep -q 'test suite=unit status=passed' "$NEIL_RUN/shared/board.jsonl" || exit 51
    grep -q 'test suite=judge status=passed' "$NEIL_RUN/shared/board.jsonl" || exit 52
    grep -q 'suite=unit status=passed agent=agent-2' "$NEIL_RUN/shared/messages.jsonl" || exit 53
    grep -q 'suite=judge status=passed agent=agent-3' "$NEIL_RUN/shared/messages.jsonl" || exit 53
    test -s "$NEIL_RUN/skill-agents/agent-2/tests/result.txt" || exit 54
    test -s "$NEIL_RUN/skill-agents/agent-3/tests/judge.txt" || exit 55
    neil test list > "$NEIL_RUN/test-list" || exit 56
    neil retire --reason "specialist results observed"
    ;;
  *)
    role=$(head -n1 "$NEIL_RUN/turns/$NEIL_AGENT/t1/prompt.md")
    case "$role" in
      *"test agent"*)
        mkdir -p "$NEIL_RUN/skill-agents/$NEIL_AGENT/tests"
        echo "unit test artifact" > "$NEIL_RUN/skill-agents/$NEIL_AGENT/tests/result.txt"
        neil test report --suite unit --status passed --summary "unit suite passed" \
          --artifact "skill-agents/$NEIL_AGENT/tests/result.txt" --skill tester --role tester
        neil retire --reason "test complete"
        ;;
      *"judge agent"*)
        mkdir -p "$NEIL_RUN/skill-agents/$NEIL_AGENT/tests"
        echo "judge artifact" > "$NEIL_RUN/skill-agents/$NEIL_AGENT/tests/judge.txt"
        neil test report --suite judge --status passed --summary "judge verdict=pass" \
          --artifact "skill-agents/$NEIL_AGENT/tests/judge.txt" --skill tester --role judge
        neil retire --reason "judge complete"
        ;;
      *) exit 60 ;;
    esac
    ;;
esac`, map[string]any{
		"peerReview": false, "maxAgents": 1, "skillAgents": 1,
		"timeoutSeconds": 12, "runTimeoutSeconds": 25, "maxTurnsPerAgent": 4,
		"wake": map[string]any{"tickerSeconds": 0.01},
		"skills": []any{map[string]any{
			"name": "tester", "builtin": "tester", "maxTurns": 1, "judge": true, "judgeTurns": 1,
		}},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	m := readMetrics(t, dir)
	rawMetrics := read(t, dir, "run.json")
	var extra struct {
		SkillAgents       int            `json:"skillAgents"`
		SkillAgentsUsed   int            `json:"skillAgentsUsed"`
		SkillTurns        int            `json:"skillTurns"`
		SkillTurnsByAgent map[string]int `json:"skillTurnsByAgent"`
	}
	if err := json.Unmarshal([]byte(rawMetrics), &extra); err != nil {
		t.Fatal(err)
	}
	if m.Status != "completed" || m.AgentsUsed != 1 || m.Turns != 1 || m.MaxAgents != 1 {
		t.Fatalf("regular team metrics changed: %+v\n%s", m, rawMetrics)
	}
	if extra.SkillAgents != 1 || extra.SkillAgentsUsed != 2 || extra.SkillTurns != 2 ||
		extra.SkillTurnsByAgent["agent-2"] != 1 || extra.SkillTurnsByAgent["agent-3"] != 1 {
		t.Fatalf("unexpected specialist metrics: %+v", extra)
	}
	identities, err := store.ReadIdentities(dir)
	if err != nil {
		t.Fatal(err)
	}
	latest := store.LatestIdentityRecords(identities)
	for _, id := range []string{"agent-2", "agent-3"} {
		identity := latest[id]
		if identity.SkillName != "tester" || identity.Status != "retired" {
			t.Errorf("specialist %s identity = %+v", id, identity)
		}
	}
	if latest["agent-1"].SkillName != "" {
		t.Errorf("regular agent gained skillName: %+v", latest["agent-1"])
	}
	events := readEvents(t, dir)
	for _, want := range []struct{ kind, field, value string }{
		{"skill.started", "role", "test"},
		{"skill.finished", "role", "test"},
		{"skill.started", "role", "judge"},
		{"skill.finished", "role", "judge"},
	} {
		if countEvents(events, want.kind, want.field, want.value) == 0 {
			t.Errorf("missing %s %s=%s in:\n%s", want.kind, want.field, want.value, read(t, dir, "shared/events.jsonl"))
		}
	}
	board := read(t, dir, "shared/board.jsonl")
	if !strings.Contains(board, "test suite=unit status=passed") || !strings.Contains(board, "test suite=judge status=passed") {
		t.Errorf("board missing specialist results: %s", board)
	}
	messages := read(t, dir, "shared/messages.jsonl")
	if !strings.Contains(messages, "suite=unit status=passed agent=agent-2") || !strings.Contains(messages, "suite=judge status=passed agent=agent-3") {
		t.Errorf("messages missing specialist results: %s", messages)
	}
	results, err := store.ReadTestResults(dir)
	if err != nil || len(results) != 2 {
		t.Fatalf("test results = %+v, %v", results, err)
	}
	if results[0].Agent != "agent-2" || results[0].Skill != "tester" || results[0].Role != "tester" || results[0].Status != "passed" ||
		results[0].Artifact != "skill-agents/agent-2/tests/result.txt" {
		t.Errorf("unexpected test result: %+v", results[0])
	}
	if results[1].Agent != "agent-3" || results[1].Skill != "tester" || results[1].Role != "judge" || results[1].Status != "passed" {
		t.Errorf("unexpected judge result: %+v", results[1])
	}
	if list := read(t, dir, "test-list"); !strings.Contains(list, "suite=unit status=passed") || !strings.Contains(list, "suite=judge status=passed") {
		t.Errorf("neil test list missing results: %s", list)
	}
	if countEvents(readEvents(t, dir), "skill.test_result", "status", "passed") != 2 {
		t.Errorf("missing skill.test_result events: %s", read(t, dir, "shared/events.jsonl"))
	}
}

func TestSkillAgentsCapBoundsConcurrentSpecialists(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(specialistWait+`
case "$NEIL_AGENT" in
  agent-1)
    wait_for_condition 'grep -q "\"skillName\":\"tester\"" "$NEIL_RUN/shared/identities.jsonl" 2>/dev/null' || exit 70
    neil claim "cap probe status check" --delegation capstatus >/dev/null
    neil recruit --status > "$NEIL_RUN/skill-status"
    grep -q 'Team: 1 active / 1 concurrent limit' "$NEIL_RUN/skill-status" || exit 73
    if grep -q 'retire agent-2' "$NEIL_RUN/skill-status"; then exit 74; fi
    # The first specialist is blocked on release. Further tester ticks must be
    # skipped instead of creating a second concurrent skill agent.
    sleep 0.3
    count=$(grep -c '"skillName":"tester"' "$NEIL_RUN/shared/identities.jsonl")
    if [ "$count" -ne 1 ]; then
      echo "cap violated: $count skill identities" > "$NEIL_RUN/cap-count"
      exit 71
    fi
    touch "$NEIL_RUN/release"
    wait_for_condition 'grep -q "cap probe status=passed" "$NEIL_RUN/shared/board.jsonl" 2>/dev/null' || exit 72
    neil retire --reason "cap verified"
    ;;
  *)
    if [ ! -e "$NEIL_RUN/release" ]; then
      touch "$NEIL_RUN/specialist-started"
      i=0
      while [ ! -e "$NEIL_RUN/release" ] && [ "$i" -lt 600 ]; do
        sleep 0.02
        i=$((i+1))
      done
    fi
    neil board write OBSERVED "cap probe status=passed agent=$NEIL_AGENT"
    neil retire --reason "cap probe complete"
    ;;
esac`, map[string]any{
		"peerReview": false, "maxAgents": 1, "skillAgents": 1,
		"timeoutSeconds": 12, "runTimeoutSeconds": 25, "maxTurnsPerAgent": 4,
		"wake": map[string]any{"tickerSeconds": 0.005},
		"skills": []any{map[string]any{
			"name": "tester", "builtin": "tester", "intervalSeconds": 0.02, "maxTurns": 1,
		}},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	if _, err := os.Stat(filepath.Join(dir, "cap-count")); !os.IsNotExist(err) {
		t.Fatalf("skillAgents cap was exceeded: %s", read(t, dir, "cap-count"))
	}
	if !strings.Contains(read(t, dir, "shared/board.jsonl"), "cap probe status=passed") {
		t.Fatal("specialist result was not published")
	}
	events := readEvents(t, dir)
	if countEvents(events, "skill.skipped", "reason", "skillAgents cap reached") == 0 {
		t.Fatalf("expected bounded cap skip event:\n%s", read(t, dir, "shared/events.jsonl"))
	}
	if m := readMetrics(t, dir); m.Status != "completed" || m.AgentsUsed != 1 || m.MaxAgents != 1 {
		t.Fatalf("regular team metrics changed: %+v", m)
	}
}

func TestSpecialistPermissionBoundaryKeepsTeamMainAndCheckoutsSafe(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(specialistWait+`
case "$NEIL_AGENT" in
  agent-1)
    wait_for_condition '[ -e "$NEIL_RUN/perm-done" ]' || exit 80
    wait_for_condition 'grep -q "permission boundary status=passed" "$NEIL_RUN/shared/board.jsonl" 2>/dev/null' || exit 81
    neil retire --reason "permission boundary observed"
    ;;
  *)
    case "$PWD" in
      *"/skill-agents/$NEIL_AGENT/checkout") ;;
      *) echo "unexpected cwd $PWD" > "$NEIL_RUN/bad-cwd"; exit 82 ;;
    esac
    if neil claim "forbidden specialist claim" > "$NEIL_RUN/claim.out" 2>&1; then exit 83; fi
    grep -q 'specialist agent' "$NEIL_RUN/claim.out" || exit 84
    if neil recruit "forbidden specialist recruit" > "$NEIL_RUN/recruit.out" 2>&1; then exit 85; fi
    grep -q 'specialist agent' "$NEIL_RUN/recruit.out" || exit 86
    if neil review request agent-1/nope > "$NEIL_RUN/review-request.out" 2>&1; then exit 87; fi
    grep -q 'specialist agent' "$NEIL_RUN/review-request.out" || exit 88
    if neil review approve R1 > "$NEIL_RUN/review-approve.out" 2>&1; then exit 89; fi
    grep -q 'specialist agent' "$NEIL_RUN/review-approve.out" || exit 90
    if neil merge agent-1/nope > "$NEIL_RUN/merge.out" 2>&1; then exit 91; fi
    grep -q 'specialist agent' "$NEIL_RUN/merge.out" || exit 92
    if git push origin HEAD:refs/heads/main > "$NEIL_RUN/push.out" 2>&1; then exit 93; fi
    mkdir -p "$NEIL_RUN/skill-agents/$NEIL_AGENT/tests"
    echo "boundary verified" > "$NEIL_RUN/skill-agents/$NEIL_AGENT/tests/result.txt"
    neil board write OBSERVED "permission boundary status=passed agent=$NEIL_AGENT"
    neil msg send team "permission boundary message from $NEIL_AGENT"
    touch "$NEIL_RUN/perm-done"
    neil retire --reason "permission boundary verified"
    ;;
esac`, map[string]any{
		"peerReview": false, "maxAgents": 1, "skillAgents": 1,
		"timeoutSeconds": 12, "runTimeoutSeconds": 25, "maxTurnsPerAgent": 4,
		"wake": map[string]any{"tickerSeconds": 0.01},
		"skills": []any{map[string]any{
			"name": "tester", "builtin": "tester", "maxTurns": 1,
		}},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	m := readMetrics(t, dir)
	if m.Status != "completed" || m.Main != f.base || m.AgentsUsed != 1 {
		t.Fatalf("specialist changed team main or regular metrics: %+v base=%s", m, f.base)
	}
	for _, check := range []struct{ file, want string }{
		{"claim.out", "specialist agent"},
		{"recruit.out", "specialist agent"},
		{"review-request.out", "specialist agent"},
		{"review-approve.out", "specialist agent"},
		{"merge.out", "specialist agent"},
	} {
		if got := read(t, dir, check.file); !strings.Contains(got, check.want) {
			t.Errorf("%s missing %q: %s", check.file, check.want, got)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "bad-cwd")); !os.IsNotExist(err) {
		t.Fatalf("specialist cwd was not isolated: %s", read(t, dir, "bad-cwd"))
	}
	if !strings.Contains(read(t, dir, "shared/messages.jsonl"), "permission boundary message") {
		t.Error("specialist could not report through messages")
	}
	if _, err := os.Stat(filepath.Join(dir, "skill-agents", "agent-2", "tests", "result.txt")); err != nil {
		t.Errorf("specialist artifact missing: %v", err)
	}
	// Team git main must still point at the starting commit.
	teamMain, err := os.ReadFile(filepath.Join(dir, "shared", "team.git", "refs", "heads", "main"))
	if err == nil && strings.TrimSpace(string(teamMain)) != f.base {
		t.Errorf("team main moved to %s, want %s", strings.TrimSpace(string(teamMain)), f.base)
	}
}

func TestTesterFailureIsBoundedAndDoesNotFailRegularTeam(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(specialistWait+`
case "$NEIL_AGENT" in
  agent-1)
    wait_for_condition 'grep -q "\"type\":\"skill.failed\"" "$NEIL_RUN/shared/events.jsonl" 2>/dev/null' || exit 95
    neil board write OBSERVED "regular team survived specialist failure"
    neil retire --reason "regular work complete"
    ;;
  *)
    sleep 5
    exit 96
    ;;
esac`, map[string]any{
		"peerReview": false, "maxAgents": 1, "skillAgents": 1,
		"timeoutSeconds": 12, "runTimeoutSeconds": 10, "maxTurnsPerAgent": 2,
		"wake": map[string]any{"tickerSeconds": 0.01},
		"skills": []any{map[string]any{
			"name": "tester", "builtin": "tester", "maxTurns": 2, "turnTimeoutSeconds": 0.5,
		}},
	})
	if err != nil {
		t.Fatalf("specialist failure stopped the run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	m := readMetrics(t, dir)
	if m.Status != "completed" || m.AgentsUsed != 1 || m.Turns != 1 {
		t.Fatalf("unexpected regular metrics: %+v", m)
	}
	events := readEvents(t, dir)
	if countEvents(events, "skill.failed", "reason", "turn timeout") == 0 {
		t.Fatalf("missing bounded specialist failure event:\n%s", read(t, dir, "shared/events.jsonl"))
	}
	if countEvents(events, "skill.finished", "role", "test") != 0 {
		t.Fatalf("failed specialist was recorded as finished:\n%s", read(t, dir, "shared/events.jsonl"))
	}
	board := read(t, dir, "shared/board.jsonl")
	if !strings.Contains(board, "regular team survived specialist failure") {
		t.Fatalf("regular team did not finish its work: %s", board)
	}
	identities, err := store.ReadIdentities(dir)
	if err != nil {
		t.Fatal(err)
	}
	if latest := store.LatestIdentityRecords(identities); latest["agent-2"].Status != "retired" {
		t.Fatalf("failed specialist was not retired: %+v", latest["agent-2"])
	}
}

func TestTesterHonorsOwnTurnBudget(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(specialistWait+`
case "$NEIL_AGENT" in
  agent-1)
    wait_for_condition 'grep -q "\"type\":\"skill.finished\"" "$NEIL_RUN/shared/events.jsonl" 2>/dev/null' || exit 97
    neil retire --reason "turn budget observed"
    ;;
  *)
    echo "$NEIL_AGENT" >> "$NEIL_RUN/specialist-turn-runs"
    neil board write OBSERVED "turn budget probe from $NEIL_AGENT"
    # Deliberately do not retire; the runner's turn budget must end the agent.
    ;;
esac`, map[string]any{
		"peerReview": false, "maxAgents": 1, "skillAgents": 1,
		"timeoutSeconds": 12, "runTimeoutSeconds": 25, "maxTurnsPerAgent": 2,
		"wake": map[string]any{"tickerSeconds": 0.01},
		"skills": []any{map[string]any{
			"name": "tester", "builtin": "tester", "maxTurns": 2,
		}},
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}
	raw := read(t, dir, "run.json")
	var extra struct {
		SkillTurns        int            `json:"skillTurns"`
		SkillTurnsByAgent map[string]int `json:"skillTurnsByAgent"`
	}
	if err := json.Unmarshal([]byte(raw), &extra); err != nil {
		t.Fatal(err)
	}
	if extra.SkillTurns != 2 || extra.SkillTurnsByAgent["agent-2"] != 2 {
		t.Fatalf("specialist turn budget not honored: %+v", extra)
	}
	if got := strings.Count(read(t, dir, "specialist-turn-runs"), "agent-2"); got != 2 {
		t.Fatalf("specialist adapter ran %d turns, want 2", got)
	}
	identities, err := store.ReadIdentities(dir)
	if err != nil {
		t.Fatal(err)
	}
	if latest := store.LatestIdentityRecords(identities); latest["agent-2"].Status != "retired" {
		t.Fatalf("specialist stayed active after turn budget: %+v", latest["agent-2"])
	}
}
