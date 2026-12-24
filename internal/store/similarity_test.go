package store

import (
	"strings"
	"testing"
	"time"
)

func TestNormalizeTaskText(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"  CLAIM: Fix the Parser-Crash!! ", "parser crash"},
		{"Add parser tests", "parser test"},
		{"claim/parser_error handling", "parser error handling"},
		{"parseRecruitArgs args", "parse recruit arg"},
		{"Fixa Åtgärda Parserfel", "fixa åtgärda parserfel"},
		{"  the   task  ", "the task"},
	} {
		if got := NormalizeTaskText(tc.input); got != tc.want {
			t.Errorf("NormalizeTaskText(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestTaskSimilarityAndDistinctAreas(t *testing.T) {
	duplicates := [][2]string{
		{"Fix parser crash on empty input", "fix parser crash when input is empty"},
		{"CLAIM duplicate claim detection", "Implement duplicate detection"},
		{"Add version flag CLI", "version flag for cli"},
		{"Review branch foo at head abc", "review branch foo at head abc"},
	}
	for _, pair := range duplicates {
		if !IsDuplicateTask(pair[0], pair[1]) {
			t.Errorf("expected duplicate: %q ~ %q", pair[0], pair[1])
		}
		if score := TaskSimilarity(pair[0], pair[1]); score < 0.75 {
			t.Errorf("similarity(%q, %q) = %.2f, want at least 0.75", pair[0], pair[1], score)
		}
	}

	distinct := [][2]string{
		{"Add version flag", "Add regression test for --version"},
		{"Add version flag", "Add version flag tests"},
		{"parser error handling", "parser error reporting"},
		{"Fix parser crash", "Fix lexer crash"},
		{"recruit duplicate detection", "recruit status display"},
		{"Add parser tests", "Add parser docs"},
	}
	for _, pair := range distinct {
		if IsDuplicateTask(pair[0], pair[1]) {
			t.Errorf("distinct areas falsely classified as duplicate: %q ~ %q (similarity %.2f)", pair[0], pair[1], TaskSimilarity(pair[0], pair[1]))
		}
	}

	if same := TaskSimilarity("Fix parser crash on empty input", "fix parser crash when input is empty"); same != 1 {
		t.Errorf("identical normalized token sets scored %.2f, want 1", same)
	}
	if score := TaskSimilarity("parser error handling", "recruit status display"); score >= 0.75 {
		t.Errorf("unrelated areas scored too similar: %.2f", score)
	}
}

func TestClaimAndRecruitConflictDetection(t *testing.T) {
	dir := fixture(t)
	for _, id := range []string{"agent-1", "agent-2", "agent-3"} {
		if err := OnboardAgent(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	claim, err := AppendNote(dir, Note{Type: "CLAIM", Text: "Fix parser crash on empty input", Slot: "agent-1", Account: "agent-1"})
	if err != nil {
		t.Fatal(err)
	}
	conflict, err := FindClaimConflict(dir, "agent-2", "fix parser crash when input is empty")
	if err != nil || conflict == nil || conflict.Kind != "claim" || conflict.ID != claim.Label || conflict.Owner != "agent-1" {
		t.Fatalf("duplicate claim conflict = %+v, %v", conflict, err)
	}
	if conflict, err := FindClaimConflict(dir, "agent-2", "Add regression test for parser crash"); err != nil || conflict != nil {
		t.Fatalf("distinct test claim flagged as duplicate: %+v, %v", conflict, err)
	}
	if conflict, err := FindClaimConflict(dir, "agent-1", "Fix parser crash on empty input"); err != nil || conflict != nil {
		t.Fatalf("same-agent claim refresh flagged as duplicate: %+v, %v", conflict, err)
	}
	if _, err := AppendNote(dir, Note{Type: "CLAIM", Text: "fix parser crash when input is empty", Slot: "agent-2", Account: "agent-2"}); err == nil ||
		!strings.Contains(err.Error(), "duplicate claim") || !strings.Contains(err.Error(), claim.Label) || !strings.Contains(err.Error(), "agent-1") {
		t.Fatalf("duplicate claim was not rejected clearly: %v", err)
	}
	if _, err := AppendNote(dir, Note{Type: "CLAIM", Text: "Add version flag", Slot: "agent-1", Account: "agent-1"}); err != nil {
		t.Fatalf("claim distinct area failed: %v", err)
	}
	if _, err := AppendNote(dir, Note{Type: "CLAIM", Text: "Add version flag tests", Slot: "agent-2", Account: "agent-2"}); err != nil {
		t.Fatalf("distinct similar-word claim was falsely rejected: %v", err)
	}

	// Expired claims do not block.
	if _, err := AppendNote(dir, Note{
		Type: "CLAIM", Text: "Fix lexer crash on empty input", Slot: "agent-2", Account: "agent-2",
		ExpiresAt: timestamp(time.Now().Add(-time.Minute)),
	}); err != nil {
		t.Fatal(err)
	}
	if conflict, err := FindClaimConflict(dir, "agent-1", "fix lexer crash when input is empty"); err != nil || conflict != nil {
		t.Fatalf("expired claim blocked new work: %+v, %v", conflict, err)
	}

	// Completed claims (same owner and delegation with PATCH_SUMMARY) do not block.
	if _, err := AppendNote(dir, Note{Type: "CLAIM", Text: "Handle config parser errors", Slot: "agent-1", Account: "agent-1", DelegationID: "config"}); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendNote(dir, Note{Type: "PATCH_SUMMARY", Text: "files=config.go | idea=parser errors | evidence=tests pass", Slot: "agent-1", Account: "agent-1", DelegationID: "config"}); err != nil {
		t.Fatal(err)
	}
	if conflict, err := FindClaimConflict(dir, "agent-2", "handle config parser errors"); err != nil || conflict != nil {
		t.Fatalf("completed claim blocked new work: %+v, %v", conflict, err)
	}

	// Pending recruitment requests own their area; rejected ones do not.
	request, err := AppendRecruitRequest(dir, "agent-1", "Document duplicate detection behavior")
	if err != nil {
		t.Fatal(err)
	}
	recruitClaim := "document duplicate detection behavior"
	conflict, err = FindClaimConflict(dir, "agent-2", recruitClaim)
	if err != nil || conflict == nil || conflict.Kind != "recruit" || conflict.ID != request.ID || conflict.Owner != "agent-1" {
		t.Fatalf("pending recruit conflict = %+v, %v", conflict, err)
	}
	if _, err := AppendNote(dir, Note{Type: "CLAIM", Text: recruitClaim, Slot: "agent-2", Account: "agent-2"}); err == nil ||
		!strings.Contains(err.Error(), "duplicate claim") || !strings.Contains(err.Error(), request.ID) {
		t.Fatalf("claim overlapping queued recruit was not rejected: %v", err)
	}
	if err := AppendRecruitDecision(dir, RecruitDecision{RequestID: request.ID, Status: "rejected", Reason: "manual test rejection"}); err != nil {
		t.Fatal(err)
	}
	if conflict, err := FindClaimConflict(dir, "agent-2", recruitClaim); err != nil || conflict != nil {
		t.Fatalf("rejected recruit still blocked claim: %+v, %v", conflict, err)
	}
}

func TestFindRecruitConflictAgainstClaimsAndRequests(t *testing.T) {
	dir := fixture(t)
	for _, id := range []string{"agent-1", "agent-2", "agent-3"} {
		if err := OnboardAgent(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	claim, err := AppendNote(dir, Note{Type: "CLAIM", Text: "Fix parser crash on empty input", Slot: "agent-1", Account: "agent-1"})
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := AppendRecruitRequest(dir, "agent-2", "fix parser crash when input is empty")
	if err != nil {
		t.Fatal(err)
	}
	conflict, err := FindRecruitConflict(dir, duplicate)
	if err != nil || conflict == nil || conflict.Kind != "claim" || conflict.ID != claim.Label || conflict.Owner != "agent-1" {
		t.Fatalf("recruit conflict against claim = %+v, %v", conflict, err)
	}
	distinct, err := AppendRecruitRequest(dir, "agent-2", "Add regression test for parser crash")
	if err != nil {
		t.Fatal(err)
	}
	if conflict, err := FindRecruitConflict(dir, distinct); err != nil || conflict != nil {
		t.Fatalf("distinct recruit request flagged duplicate: %+v, %v", conflict, err)
	}

	first, err := AppendRecruitRequest(dir, "agent-2", "Test parser error handling")
	if err != nil {
		t.Fatal(err)
	}
	second, err := AppendRecruitRequest(dir, "agent-1", "test parser error handling")
	if err != nil {
		t.Fatal(err)
	}
	conflict, err = FindRecruitConflict(dir, second)
	if err != nil || conflict == nil || conflict.Kind != "recruit" || conflict.ID != first.ID || conflict.Owner != "agent-2" {
		t.Fatalf("recruit conflict against queued request = %+v, %v", conflict, err)
	}

	// Scope variants remain separate queued work.
	feature, err := AppendRecruitRequest(dir, "agent-1", "Add version flag")
	if err != nil {
		t.Fatal(err)
	}
	docs, err := AppendRecruitRequest(dir, "agent-2", "Add version flag tests")
	if err != nil {
		t.Fatal(err)
	}
	if conflict, err := FindRecruitConflict(dir, docs); err != nil || conflict != nil {
		t.Fatalf("scope variant flagged as duplicate: %+v, %v", conflict, err)
	}

	// Rejected earlier requests do not block; accepted earlier requests do.
	rejectedFirst, err := AppendRecruitRequest(dir, "agent-1", "Inspect contribution guide")
	if err != nil {
		t.Fatal(err)
	}
	if err := AppendRecruitDecision(dir, RecruitDecision{RequestID: rejectedFirst.ID, Status: "rejected", Reason: "superseded"}); err != nil {
		t.Fatal(err)
	}
	retry, err := AppendRecruitRequest(dir, "agent-2", "Inspect contribution guide")
	if err != nil {
		t.Fatal(err)
	}
	if conflict, err := FindRecruitConflict(dir, retry); err != nil || conflict != nil {
		t.Fatalf("rejected earlier request blocked retry: %+v, %v", conflict, err)
	}
	if err := AppendRecruitDecision(dir, RecruitDecision{RequestID: feature.ID, Status: "accepted", Agent: "agent-3"}); err != nil {
		t.Fatal(err)
	}
	duplicateAccepted, err := AppendRecruitRequest(dir, "agent-2", "add version flag")
	if err != nil {
		t.Fatal(err)
	}
	conflict, err = FindRecruitConflict(dir, duplicateAccepted)
	if err != nil || conflict == nil || conflict.Kind != "recruit" || conflict.ID != feature.ID {
		t.Fatalf("accepted earlier request did not block duplicate: %+v, %v", conflict, err)
	}
}

func TestAnalyzeDuplicatesAndRetireRecommendations(t *testing.T) {
	dir := fixture(t)
	for _, id := range []string{"agent-1", "agent-2", "agent-3"} {
		if err := OnboardAgent(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := OnboardAgentWithOptions(dir, "agent-4", OnboardOptions{ReviewOnly: true, ReviewRequestID: "R1", ReviewBranch: "b", ReviewHead: "h"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	original, err := AppendNote(dir, Note{Type: "CLAIM", Text: "Fix parser crash on empty input", Slot: "agent-1", Account: "agent-1"})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a pre-existing/legacy duplicate claim that bypassed claim validation.
	var entries []Note
	if entries, err = ReadJSONL[Note](RunPaths(dir).Board); err != nil {
		t.Fatal(err)
	}
	seq := entries[len(entries)-1].Seq + 1
	duplicateClaim := Note{
		Seq: seq, Label: "G" + itoa(seq), Type: "CLAIM", Slot: "agent-2", Account: "agent-2",
		Text: "fix parser crash when input is empty", ExpiresAt: timestamp(now.Add(time.Hour)), CreatedAt: timestamp(now),
	}
	if err := WithLock(dir, "board", func() error { return AppendJSONL(RunPaths(dir).Board, duplicateClaim) }); err != nil {
		t.Fatal(err)
	}
	request, err := AppendRecruitRequest(dir, "agent-1", "fix parser crash when input is empty")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AppendRecruitRequest(dir, "agent-1", "Add version flag"); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendRecruitRequest(dir, "agent-2", "Add version flag tests"); err != nil {
		t.Fatal(err)
	}

	report, err := AnalyzeDuplicates(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Claims) != 1 {
		t.Fatalf("claim duplicates = %+v, want one", report.Claims)
	}
	if got := report.Claims[0]; got.Claim.Label != duplicateClaim.Label || got.Conflict.Owner != "agent-1" || got.Conflict.ID != original.Label {
		t.Errorf("claim duplicate = %+v", got)
	}
	if len(report.Requests) != 1 {
		t.Fatalf("request duplicates = %+v, want one", report.Requests)
	}
	if got := report.Requests[0]; got.Request.ID != request.ID || got.Conflict.Kind != "claim" || got.Conflict.Owner != "agent-1" {
		t.Errorf("request duplicate = %+v", got)
	}
	if report.Total() != 2 {
		t.Errorf("total duplicates = %d, want 2", report.Total())
	}

	recommendations, err := RetireRecommendations(dir, now)
	if err != nil {
		t.Fatal(err)
	}
	byAgent := make(map[string]RetireRecommendation, len(recommendations))
	for _, rec := range recommendations {
		byAgent[rec.Agent] = rec
	}
	if _, ok := byAgent["agent-1"]; ok {
		t.Errorf("original claim owner recommended for retirement: %+v", byAgent["agent-1"])
	}
	rec, ok := byAgent["agent-2"]
	if !ok || !strings.Contains(rec.Reason, "no unique work") || !strings.Contains(rec.Reason, "agent-1") {
		t.Errorf("duplicate claim owner recommendation = %+v, ok=%t", rec, ok)
	}
	if rec, ok := byAgent["agent-3"]; !ok || !strings.Contains(rec.Reason, "no active claim") {
		t.Errorf("idle agent recommendation = %+v, ok=%t", rec, ok)
	}
	if _, ok := byAgent["agent-4"]; ok {
		t.Errorf("dedicated reviewer recommended for retirement: %+v", byAgent["agent-4"])
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
