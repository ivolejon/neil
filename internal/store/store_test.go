package store

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func fixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if _, err := EnsureSharedLayout(dir); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(filepath.Join(dir, "run.json"), []byte(`{"claimTtlSeconds":60,"peerReview":true}`)); err != nil {
		t.Fatal(err)
	}
	return dir
}

func addNote(t *testing.T, dir string, note Note) Note {
	t.Helper()
	if note.Slot == "" {
		note.Slot, note.Account = "worker1", "worker1-g1"
	}
	saved, err := AppendNote(dir, note)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func readBoard(t *testing.T, dir string) string {
	t.Helper()
	view, err := BoardRead(dir)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func TestBoardValidationClaimsDelegationAndFolding(t *testing.T) {
	dir := fixture(t)
	first := addNote(t, dir, Note{Type: "fact", Text: " parser accepts input "})
	if first.Label != "G1" || first.Type != "FACT" || first.Text != "parser accepts input" {
		t.Fatalf("first note: %+v", first)
	}
	for _, tc := range []struct {
		note Note
		want string
	}{
		{Note{Type: "FACT", Text: strings.Repeat("x", 101)}, "at most 100 characters"},
		{Note{Type: "FACT", Text: strings.Repeat("😀", 51)}, "at most 100 characters"},
		{Note{Type: "FACT", Text: "two\nlines"}, "single line"},
		{Note{Type: "FACT", Text: "has\x00NUL"}, "must not contain NUL"},
		{Note{Type: "FACT", Text: "too big", Detail: strings.Repeat("é", 1<<19+1)}, "larger than 1 MiB"},
		{Note{Type: "PATCH_SUMMARY", Text: "files=a | idea=b | evidence=tbd"}, "concrete evidence"},
		{Note{Type: "PATCH_SUMMARY", Text: "files=a | evidence=test passes"}, "files=, idea= and evidence="},
		{Note{Type: "SUGGESTION", Text: "change=a | evidence=UNKNOWN!"}, "concrete evidence"},
		{Note{Type: "SUGGESTION", Text: "evidence=logs available"}, "change= and evidence="},
		{Note{Type: "INVENTORY", Text: strings.Repeat("x", 301)}, "at most 300 characters"},
	} {
		if _, err := AppendNote(dir, tc.note); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("invalid %s: got %v, want %q", tc.note.Type, err, tc.want)
		}
	}
	inventory := addNote(t, dir, Note{Type: "INVENTORY", Text: "units: parser | tests | dependency: config; parallel: docs"})
	if inventory.Type != "INVENTORY" || inventory.Text != "units: parser | tests | dependency: config; parallel: docs" {
		t.Fatalf("inventory note not persisted: %+v", inventory)
	}
	addNote(t, dir, Note{Type: "PATCH_SUMMARY", Text: "files=a | idea=first | evidence=test passes", DelegationID: "work"})
	addNote(t, dir, Note{Type: "PATCH_SUMMARY", Text: "files=a | idea=second | evidence=test passes", DelegationID: "work"})
	addNote(t, dir, Note{Type: "FAIL", Text: "unrelated failure", DelegationID: "work", Slot: "worker2", Account: "worker2-g1"})
	if view := readBoard(t, dir); strings.Contains(view, "idea=first") || !strings.Contains(view, "idea=second") {
		t.Fatalf("replacement or account scoping failed: %s", view)
	}
	fail := addNote(t, dir, Note{Type: "FAIL", Text: "hypothesis broken", Detail: "long detail", DelegationID: "work"})
	addNote(t, dir, Note{Type: "FACT", Text: "parser accepts input", Slot: "worker2", Account: "worker2-g1"})
	addNote(t, dir, Note{Type: "CLAIM", Text: "old claim", ExpiresAt: timestamp(time.Now().Add(-time.Minute))})
	if active, err := HasActiveClaims(dir); err != nil || active {
		t.Fatalf("expired claims should be inactive: %t, %v", active, err)
	}
	claim := addNote(t, dir, Note{Type: "CLAIM", Text: "new claim"})
	created, err := time.Parse(time.RFC3339Nano, claim.CreatedAt)
	if err != nil || claim.ExpiresAt != timestamp(created.Add(time.Minute)) {
		t.Fatalf("configured TTL not used: %+v", claim)
	}
	if active, err := HasActiveClaims(dir); err != nil || !active {
		t.Fatalf("expected active claim: %t, %v", active, err)
	}
	view := readBoard(t, dir)
	for _, want := range []string{"hypothesis broken", "(x2)", "[unfoldable]", "new claim"} {
		if !strings.Contains(view, want) {
			t.Errorf("board missing %q: %s", want, view)
		}
	}
	for _, unwanted := range []string{"idea=first", "idea=second", "old claim"} {
		if strings.Contains(view, unwanted) {
			t.Errorf("board includes %q: %s", unwanted, view)
		}
	}
	result, err := UnfoldNotes(dir, []string{strings.ToLower(fail.Label), "G99"})
	if err != nil || len(result.Results) != 1 || result.Results[0].Detail != "long detail" || strings.Join(result.Unknown, ",") != "G99" {
		t.Fatalf("unfold: %+v, %v", result, err)
	}
}

func TestBoardGrepBooleanAndHistory(t *testing.T) {
	dir := fixture(t)
	addNote(t, dir, Note{Type: "OBSERVED", Text: "parser crash on input"})
	addNote(t, dir, Note{Type: "FAIL", Text: "lexer crash was wrong"})
	addNote(t, dir, Note{Type: "FACT", Text: "null pointer in xref mode"})
	old := addNote(t, dir, Note{Type: "CLAIM", Text: "old parser crash claim", ExpiresAt: timestamp(time.Now().Add(-time.Minute))})
	addNote(t, dir, Note{Type: "FACT", Text: "literal & symbol"})
	for _, tc := range []struct {
		query, types   string
		limit          int
		total, returns int
	}{
		{"parser|lexer", "", 500, 3, 3},
		{"(parser|lexer)&crash", "", 500, 3, 3},
		{"null pointer&xref mode", "", 500, 1, 1},
		{"", "fail", 500, 1, 1},
		{"crash", "claim|fail", 500, 2, 2},
		{"parser crash", "", 1, 2, 1},
		{`literal \& symbol`, "", 500, 1, 1},
		{"parser|lexer&missing", "", 500, 2, 2},
	} {
		r, err := BoardGrep(dir, tc.query, tc.types, tc.limit)
		if err != nil || r.Total != tc.total || r.Returned != tc.returns || r.Truncated != (tc.total != tc.returns) {
			t.Errorf("grep %q %q: %+v, %v", tc.query, tc.types, r, err)
		}
		if tc.limit == 1 && !strings.HasPrefix(r.Rendered, "["+old.Label+" ") {
			t.Errorf("expected newest historical match first: %s", r.Rendered)
		}
	}
	for _, invalid := range []string{"a&", "(a|b", "a)b", "a&&b"} {
		if _, err := ParseBooleanExpression(invalid); err == nil || !strings.Contains(err.Error(), "invalid grep expression") {
			t.Errorf("invalid expression %q: %v", invalid, err)
		}
	}
}

func TestBoardWindowAndGrepCap(t *testing.T) {
	dir := fixture(t)
	var log []byte
	for i := 1; i <= 2010; i++ {
		line, err := json.Marshal(Note{Seq: i, Label: fmt.Sprintf("G%d", i), Type: "FACT", Text: fmt.Sprintf("note %d", i)})
		if err != nil {
			t.Fatal(err)
		}
		log = append(append(log, line...), '\n')
	}
	if err := AtomicWrite(RunPaths(dir).Board, log); err != nil {
		t.Fatal(err)
	}
	view := readBoard(t, dir)
	if strings.Count(view, "\n") != 1999 || !strings.HasPrefix(view, "[G11 ") {
		t.Fatal("live board must start at G11 and contain 2000 notes")
	}
	r, err := BoardGrep(dir, "note", "", 600)
	if err != nil || r.Total != 2010 || r.Returned != 500 || !r.Truncated {
		t.Fatalf("grep cap: total=%d returned=%d truncated=%t err=%v", r.Total, r.Returned, r.Truncated, err)
	}
}

func TestParallelBoardAppends(t *testing.T) {
	dir := fixture(t)
	const count = 30
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := AppendNote(dir, Note{Type: "FACT", Text: fmt.Sprintf("note %d", i)}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	entries, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil || len(entries) != count {
		t.Fatalf("read %d notes: %v", len(entries), err)
	}
	for i, n := range entries {
		if n.Seq != i+1 || n.Label != fmt.Sprintf("G%d", i+1) {
			t.Errorf("record %d: %+v", i, n)
		}
	}
}

func TestSnapshotUnreadCursorsAndMessages(t *testing.T) {
	dir := fixture(t)
	const slot, account = "worker2", "worker2-g1"
	addNote(t, dir, Note{Type: "FACT", Text: "from worker1"})
	addNote(t, dir, Note{Type: "FACT", Text: "from worker2", Slot: slot, Account: account})
	for _, m := range []Message{
		{From: "worker1", FromAccount: "worker1-g1", To: slot, Text: "direct hello"},
		{From: "worker1", FromAccount: "worker1-g1", To: "team", Text: "team hello"},
		{From: slot, FromAccount: account, To: "team", Text: "own hello"},
		{From: "worker1", FromAccount: "worker1-g1", To: "worker3", Text: "other hello"},
	} {
		if _, err := AppendMessage(dir, m); err != nil {
			t.Fatal(err)
		}
	}
	assertUnread := func(want bool) {
		t.Helper()
		if got, err := HasUnread(dir, slot, account); err != nil || got != want {
			t.Fatalf("unread = %t, %v; want %t", got, err, want)
		}
	}
	assertUnread(true)
	snapshot, err := SnapshotForSlot(dir, slot, account, false)
	if err != nil || len(snapshot.Board) != 1 || snapshot.Board[0].Text != "from worker1" ||
		len(snapshot.Messages) != 2 || snapshot.Messages[0].Text != "direct hello" || snapshot.Messages[1].Text != "team hello" ||
		snapshot.NextCursor != (Cursor{BoardSeq: 2, MessageSeq: 4}) {
		t.Fatalf("snapshot: %+v, %v", snapshot, err)
	}
	assertUnread(true)
	if err := WriteCursor(dir, slot, snapshot.NextCursor); err != nil {
		t.Fatal(err)
	}
	assertUnread(false)
	if empty, err := SnapshotForSlot(dir, slot, account, false); err != nil || len(empty.Board)+len(empty.Messages) != 0 {
		t.Fatalf("expected empty snapshot: %+v, %v", empty, err)
	}
	addNote(t, dir, Note{Type: "FAIL", Text: "new failure"})
	assertUnread(true)
	fresh, err := SnapshotForSlot(dir, slot, "worker2-g2", true)
	if err != nil || len(fresh.Board) != 3 || len(fresh.Messages) != 0 {
		t.Fatalf("fresh snapshot: %+v, %v", fresh, err)
	}
}
