package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/cli"
	"github.com/ivolejon/neil/internal/store"
)

func TestTestReportCLI(t *testing.T) {
	dir := t.TempDir()
	if err := store.AtomicWrite(filepath.Join(dir, "run.json"), []byte(`{"initialAgents":1,"maxAgents":2}`)); err != nil {
		t.Fatal(err)
	}
	if err := store.OnboardAgent(dir, "agent-1"); err != nil {
		t.Fatal(err)
	}
	invoke := func(args ...string) (string, error) {
		env := map[string]string{"NEIL_RUN": dir, "NEIL_AGENT": "agent-1"}
		return cli.Main(args, func(key string) string { return env[key] }, dir)
	}
	out, err := invoke("test", "report", "--suite", "go-test", "--status", "passed",
		"--summary", "all packages green", "--artifact", "reports/go-test.txt", "--skill", "tester", "--role", "tester")
	if err != nil || !strings.Contains(out, "recorded test result T1: suite=go-test status=passed") {
		t.Fatalf("test report = %q, %v", out, err)
	}
	results, err := store.ReadTestResults(dir)
	if err != nil || len(results) != 1 || results[0].Agent != "agent-1" || results[0].Artifact != "reports/go-test.txt" {
		t.Fatalf("results = %+v, %v", results, err)
	}
	out, err = invoke("test", "list")
	if err != nil || !strings.Contains(out, "suite=go-test status=passed agent=agent-1") {
		t.Fatalf("test list = %q, %v", out, err)
	}
	for _, args := range [][]string{
		{"test", "report", "--suite", "x"},
		{"test", "report", "--status", "passed"},
		{"test", "report", "--suite", "x", "--status", "bogus"},
		{"test", "report", "--suite", "x", "--status", "passed", "--unknown", "y"},
		{"test", "report", "--suite", "x", "--status", "passed", "extra"},
		{"test", "list", "extra"},
		{"test", "bogus"},
	} {
		if out, err := invoke(args...); err == nil || out != "" {
			t.Fatalf("%q = %q, %v; want error", args, out, err)
		}
	}
	if _, _, err := store.RetireIdentity(dir, "agent-1", "agent-1", "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := invoke("test", "report", "--suite", "x", "--status", "passed"); err == nil || !strings.Contains(err.Error(), "has retired") {
		t.Fatalf("retired agent report error = %v", err)
	}
}
