package runner

import (
	"reflect"
	"testing"
)

func TestExtractTaskFilePaths(t *testing.T) {
	task := "Edit `src/solutions/a.zig` and ./internal/pkg/b.go or greeting.txt. " +
		"Ignore https://example.com/path/file.go and .git/config and ../secret.txt and /etc/passwd."
	got := extractTaskFilePaths(task)
	want := []string{"src/solutions/a.zig", "internal/pkg/b.go", "greeting.txt"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("extractTaskFilePaths() = %v, want %v", got, want)
	}
	if got := extractTaskFilePaths("no paths here"); len(got) != 0 {
		t.Fatalf("unexpected paths: %v", got)
	}
}
