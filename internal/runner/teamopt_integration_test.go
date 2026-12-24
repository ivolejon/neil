package runner_test

import (
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/store"
)

const teamOptHelpers = `
wait_for_file() {
  i=0
  while [ ! -e "$NEIL_RUN/$1" ]; do
    sleep 0.02
    i=$((i+1))
    if [ "$i" -gt 500 ]; then echo "timeout waiting for $1" >&2; exit 90; fi
  done
}
`

func TestDuplicateClaimsAndRecruitmentInLiveTeamRun(t *testing.T) {
	f := setup(t)
	dir, output, err := f.run(teamOptHelpers+`
case "$NEIL_AGENT" in
  agent-1)
    neil claim "Fix parser error handling" --delegation parser > "$NEIL_RUN/a1-claim"
    if neil recruit "fix parser error handling" > "$NEIL_RUN/a1-dup-claim-recruit" 2>&1; then exit 31; fi
    touch "$NEIL_RUN/a1-claimed"
    wait_for_file rq-queued
    if neil recruit "write parser tests for malformed input!" > "$NEIL_RUN/a1-dup-rq" 2>&1; then exit 32; fi
    touch "$NEIL_RUN/a1-dup-rq-checked"
    wait_for_file a2-status-done
    neil retire --reason "parser error handling claimed"
    ;;
  agent-2)
    wait_for_file a1-claimed
    if neil claim "fix   parser error-handling!!" --delegation dup > "$NEIL_RUN/a2-dup-claim" 2>&1; then exit 33; fi
    neil claim "Fix renderer error handling" --delegation renderer > "$NEIL_RUN/a2-claim"
    neil recruit "Write parser tests for malformed input" > "$NEIL_RUN/a2-rq"
    touch "$NEIL_RUN/rq-queued"
    wait_for_file a1-dup-rq-checked
    neil recruit --status > "$NEIL_RUN/status"
    touch "$NEIL_RUN/a2-status-done"
    neil retire --reason "renderer error handling claimed"
    ;;
  agent-3)
    touch "$NEIL_RUN/a3-started"
    neil retire --reason "unrelated parser tests queued"
    ;;
  *) exit 34 ;;
esac`, map[string]any{
		"peerReview": true, "maxAgents": 2, "maxTurnsPerAgent": 2,
		"timeoutSeconds": 15, "runTimeoutSeconds": 25, "output": legacyPatchOnly,
	})
	if err != nil {
		t.Fatalf("run: %v\n%s\n%s", err, output, diagnostics(dir))
	}

	dupClaim := strings.ToLower(read(t, dir, "a2-dup-claim"))
	if !strings.Contains(dupClaim, "duplicate") && !strings.Contains(dupClaim, "overlap") {
		t.Fatalf("duplicate claim was not explained: %q", dupClaim)
	}
	dupClaimRecruit := strings.ToLower(read(t, dir, "a1-dup-claim-recruit"))
	if !strings.Contains(dupClaimRecruit, "duplicate") && !strings.Contains(dupClaimRecruit, "overlap") {
		t.Fatalf("recruit overlapping active claim was not explained: %q", dupClaimRecruit)
	}
	dupRQ := strings.ToLower(read(t, dir, "a1-dup-rq"))
	if !strings.Contains(dupRQ, "duplicate") && !strings.Contains(dupRQ, "overlap") {
		t.Fatalf("recruit overlapping queued request was not explained: %q", dupRQ)
	}

	status := read(t, dir, "status")
	lowerStatus := strings.ToLower(status)
	for _, want := range []string{"team: 2 active / 2 concurrent limit", "duplicates", "recommendations", "rq1", "queued (not accepted)"} {
		if !strings.Contains(lowerStatus, want) {
			t.Fatalf("status missing %q:\n%s", want, status)
		}
	}
	if strings.Contains(lowerStatus, "retire agent-1") || strings.Contains(lowerStatus, "retire agent-2") {
		t.Fatalf("agents with legitimate distinct claims were suggested for retirement:\n%s", status)
	}

	notes, err := store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	if err != nil {
		t.Fatal(err)
	}
	var claims []string
	for _, note := range notes {
		if note.Type == "CLAIM" {
			claims = append(claims, note.Text)
		}
	}
	if len(claims) != 2 {
		t.Fatalf("expected exactly two distinct claims, got %v", claims)
	}
	joined := strings.ToLower(strings.Join(claims, " | "))
	if !strings.Contains(joined, "parser") || !strings.Contains(joined, "renderer") {
		t.Fatalf("distinct parser/renderer claims not preserved: %v", claims)
	}

	requests, err := store.ReadRecruitRequests(dir)
	if err != nil || len(requests) != 1 || requests[0].Task != "Write parser tests for malformed input" {
		t.Fatalf("unexpected recruit requests: %+v, %v", requests, err)
	}
	decisions, err := store.ReadRecruitDecisions(dir)
	if err != nil || len(decisions) != 1 || decisions[0].Status != "accepted" || decisions[0].Agent != "agent-3" {
		t.Fatalf("unexpected recruit decisions: %+v, %v", decisions, err)
	}
	if m := readMetrics(t, dir); m.Status != "completed" || m.AgentsUsed != 3 || m.Turns != 3 {
		t.Fatalf("duplicate rejection disrupted the run lifecycle: %+v", m)
	}
}
