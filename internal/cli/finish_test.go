package cli_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ivolejon/neil/internal/store"
)

func TestPatchSummaryTextFitsBoardCapAndKeepsEvidence(t *testing.T) {
	longFiles := make([]string, 40)
	for i := range longFiles {
		longFiles[i] = "src/very/long/path/to/module/file_" + strings.Repeat("x", 12) + ".go"
	}
	text := store.PatchSummaryText(longFiles, strings.Repeat("idea ", 40), strings.Repeat("check ", 40))
	if utf8.RuneCountInString(text) > 300 {
		t.Fatalf("patch summary exceeds cap: %d runes: %s", utf8.RuneCountInString(text), text)
	}
	if err := store.ValidateGist("PATCH_SUMMARY", text); err != nil {
		t.Fatalf("patch summary is invalid: %v: %s", err, text)
	}
	if !strings.Contains(text, "files=src/") || !strings.Contains(text, "idea=") || !strings.Contains(text, "evidence=checks passed") {
		t.Fatalf("patch summary lost a required field: %s", text)
	}
	short := store.PatchSummaryText([]string{"a.go", "b.go"}, "Add flag", "go test ./...")
	if short != "files=a.go,b.go | idea=Add flag | evidence=checks passed: go test ./..." {
		t.Fatalf("unexpected short patch summary: %q", short)
	}
}
