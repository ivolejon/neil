package store

import (
	"strings"
	"testing"
)

func TestCheckCacheMatchesExactTreeAndCommand(t *testing.T) {
	dir := fixture(t)
	tree := strings.Repeat("a", 40)
	head := strings.Repeat("b", 40)
	checks := "go test ./..."
	if found, err := FindPassingCheck(dir, tree, checks); err != nil || found != nil {
		t.Fatalf("empty cache = %+v, %v", found, err)
	}
	if err := AppendPassingCheck(dir, CheckResult{Tree: tree, Head: head, Checks: checks, Agent: "agent-1"}); err != nil {
		t.Fatal(err)
	}
	found, err := FindPassingCheck(dir, tree, checks)
	if err != nil || found == nil || found.Head != head || found.Agent != "agent-1" {
		t.Fatalf("cached result = %+v, %v", found, err)
	}
	if other, err := FindPassingCheck(dir, tree, "go test ./other"); err != nil || other != nil {
		t.Fatalf("different check command matched: %+v, %v", other, err)
	}
	if other, err := FindPassingCheck(dir, strings.Repeat("c", 40), checks); err != nil || other != nil {
		t.Fatalf("different tree matched: %+v, %v", other, err)
	}
	for _, bad := range []CheckResult{
		{Tree: "short", Head: head, Checks: checks, Agent: "agent-1"},
		{Tree: tree, Head: "short", Checks: checks, Agent: "agent-1"},
		{Tree: tree, Head: head, Checks: "", Agent: "agent-1"},
		{Tree: tree, Head: head, Checks: checks, Agent: ""},
	} {
		if err := AppendPassingCheck(dir, bad); err == nil {
			t.Fatalf("invalid check result accepted: %+v", bad)
		}
	}
}
