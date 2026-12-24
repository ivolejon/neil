package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/cli"
	"github.com/ivolejon/neil/internal/store"
)

func setupTeamRun(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "run")
	if err := store.AtomicWrite(filepath.Join(dir, "run.json"), []byte(`{"initialAgents":2,"maxAgents":3,"claimTtlSeconds":60}`)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"agent-1", "agent-2"} {
		if err := store.OnboardAgent(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func invokeAs(dir, agent string, args ...string) (string, error) {
	env := map[string]string{"NEIL_RUN": dir, "NEIL_AGENT": agent}
	return cli.Main(args, func(key string) string { return env[key] }, dir)
}

func TestClaimRejectsDuplicateAndAllowsDistinctSimilarAreas(t *testing.T) {
	dir := setupTeamRun(t)
	out, err := invokeAs(dir, "agent-1", "claim", "Fix parser crash on empty input", "--delegation", "parser")
	if err != nil || !strings.Contains(out, "claimed G") {
		t.Fatalf("first claim failed: output=%q err=%v", out, err)
	}
	claims, err := store.FindClaimConflict(dir, "agent-2", "fix parser crash when input is empty")
	if err != nil || claims == nil {
		t.Fatalf("expected duplicate conflict, got %+v, %v", claims, err)
	}
	claimLabel := claims.ID

	out, err = invokeAs(dir, "agent-2", "claim", "fix parser crash when input is empty", "--delegation", "dup")
	if err == nil || out != "" || !strings.Contains(err.Error(), "duplicate claim") ||
		!strings.Contains(err.Error(), claimLabel) || !strings.Contains(err.Error(), "agent-1") {
		t.Fatalf("duplicate claim: output=%q err=%v", out, err)
	}

	// A regression test for the same feature is separate parallel work.
	if out, err := invokeAs(dir, "agent-2", "claim", "Add regression test for parser crash", "--delegation", "parser-tests"); err != nil {
		t.Fatalf("distinct test claim rejected: output=%q err=%v", out, err)
	}
	// Similar words with different scope are not duplicates.
	if out, err := invokeAs(dir, "agent-1", "claim", "Add version flag", "--delegation", "version"); err != nil {
		t.Fatalf("version claim rejected: output=%q err=%v", out, err)
	}
	if out, err := invokeAs(dir, "agent-2", "claim", "Add version flag tests", "--delegation", "version-tests"); err != nil {
		t.Fatalf("version test claim rejected: output=%q err=%v", out, err)
	}

	status, err := invokeAs(dir, "agent-1", "recruit", "--status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Team: 2 active / 3 concurrent limit · 1 free",
		"Duplicates: none",
		"Recommendations: none",
	} {
		if !strings.Contains(status, want) {
			t.Errorf("status missing %q:\n%s", want, status)
		}
	}
	if strings.Contains(status, "- retire agent-") {
		t.Errorf("working agents with unique claims suggested for retirement:\n%s", status)
	}
}

func TestRecruitStatusShowsDuplicatesAndRecommendations(t *testing.T) {
	dir := setupTeamRun(t)
	if out, err := invokeAs(dir, "agent-1", "claim", "Fix parser crash on empty input", "--delegation", "parser"); err != nil {
		t.Fatalf("claim failed: output=%q err=%v", out, err)
	}
	// Same-agent claim refresh is allowed and does not create a cross-agent duplicate.
	if out, err := invokeAs(dir, "agent-1", "claim", "Fix parser crash on empty input", "--delegation", "parser-again"); err != nil {
		t.Fatalf("claim refresh failed: output=%q err=%v", out, err)
	}

	if out, err := invokeAs(dir, "agent-1", "recruit", "fix parser crash when input is empty"); err != nil || !strings.Contains(out, "queued recruit request RQ1") {
		t.Fatalf("duplicate recruit queue: output=%q err=%v", out, err)
	}
	if out, err := invokeAs(dir, "agent-1", "recruit", "Add version flag regression test"); err != nil || !strings.Contains(out, "queued recruit request RQ2") {
		t.Fatalf("distinct recruit queue: output=%q err=%v", out, err)
	}

	status, err := invokeAs(dir, "agent-2", "recruit", "--status")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Team: 2 active / 3 concurrent limit · 1 free",
		"queued (not accepted) [duplicate of active claim G3 by agent-1]",
		`[RQ2 agent-1] queued (not accepted) — "Add version flag regression test"`,
		"Duplicates: 1",
		"- recruit RQ1 by agent-1: duplicate of active claim G3 by agent-1",
		"Recommendations:",
		"- retire agent-2: no active claim or unique work",
	} {
		if !strings.Contains(status, want) {
			t.Errorf("status missing %q:\n%s", want, status)
		}
	}
	if strings.Contains(status, "- retire agent-1") {
		t.Errorf("agent-1 has a unique claim but was recommended for retirement:\n%s", status)
	}

	// The runner records a durable rejection reason that status displays.
	if err := store.AppendRecruitDecision(dir, store.RecruitDecision{
		RequestID: "RQ1", Status: "rejected",
		Reason: "duplicate of active claim G3 by agent-1 (\"Fix parser crash on empty input\", similarity 1.00)",
	}); err != nil {
		t.Fatal(err)
	}
	status, err = invokeAs(dir, "agent-2", "recruit", "--status")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(status, "rejected: duplicate of active claim G3 by agent-1") {
		t.Errorf("status did not show rejection reason:\n%s", status)
	}
	if !strings.Contains(status, "Team: 2 active / 3 concurrent limit · 1 free") {
		t.Errorf("duplicate rejection changed free capacity accounting:\n%s", status)
	}
}
