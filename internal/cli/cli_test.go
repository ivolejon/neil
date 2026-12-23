package cli_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/cli"
	"github.com/ivolejon/neil/internal/store"
)

func TestWorkerCLI(t *testing.T) {
	dir := t.TempDir()
	runDir := filepath.Join(dir, "run")
	if _, err := store.EnsureSharedLayout(runDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "run.json"), []byte(`{"claimTtlSeconds":3600,"peerReview":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	accounts := make(map[string]string)
	for _, slot := range []string{"worker1", "worker2"} {
		account, err := store.OnboardGeneration(runDir, slot, 1)
		if err != nil {
			t.Fatal(err)
		}
		accounts[slot] = account
	}
	invokeAccount := func(slot, account string, args ...string) (string, error) {
		env := map[string]string{"NEIL_RUN": runDir, "NEIL_SLOT": slot, "NEIL_ACCOUNT": account}
		return cli.Main(args, func(key string) string { return env[key] }, dir)
	}
	invoke := func(slot string, args ...string) string {
		t.Helper()
		out, err := invokeAccount(slot, accounts[slot], args...)
		if err != nil {
			t.Fatalf("neil %q: %v", args, err)
		}
		return out
	}
	wantError := func(slot, message string, args ...string) {
		t.Helper()
		_, err := invokeAccount(slot, accounts[slot], args...)
		if err == nil || !strings.Contains(err.Error(), message) {
			t.Fatalf("neil %q: got %v, want an error containing %q", args, err, message)
		}
	}
	contains := func(actual, text string) {
		t.Helper()
		if !strings.Contains(actual, text) {
			t.Fatalf("got %q, want it to contain %q", actual, text)
		}
	}

	if err := os.WriteFile(filepath.Join(dir, "detail.txt"), []byte("full detail text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	write := []string{"board", "write", "PATCH_SUMMARY", "files=a | idea=test | evidence=go test passes", "--detail", "detail.txt", "--delegation", "work"}
	wantError("worker1", "unknown option --note", append(write, "--note")...)
	wantError("worker1", "--detail requires a value", "board", "write", "FACT", "line", "--detail")
	note := invoke("worker1", write...)
	label := regexp.MustCompile(`^admitted (G\d+)$`).FindStringSubmatch(note)
	if label == nil {
		t.Fatalf("unexpected write result %q", note)
	}
	contains(invoke("worker2", "board", "read"), "files=a | idea=test")
	contains(invoke("worker2", "board", "grep", "files=a&idea=test"), "1 match (complete).")
	contains(invoke("worker2", "board", "grep", "--types", "ONBOARD", "--limit", "1"), "showing 1 of 2 matches")
	contains(invoke("worker2", "board", "unfold", label[1]+", G999"), "full detail text")
	contains(invoke("worker2", "board", "unfold", label[1]+", G999"), "unknown labels: G999")

	sent := invoke("worker1", "msg", "send", "worker2", "please check")
	if !regexp.MustCompile(`^sent M\d+$`).MatchString(sent) {
		t.Fatalf("unexpected send result %q", sent)
	}
	// Inbox reads are non-consuming.
	contains(invoke("worker2", "msg", "inbox"), "please check")
	contains(invoke("worker2", "msg", "inbox"), "please check")
	if got := invoke("worker1", "msg", "inbox"); got != "(no unread messages)" {
		t.Fatalf("sender inbox = %q", got)
	}

	claimed := invoke("worker1", "claim", "parser work", "--delegation", "parser")
	if !regexp.MustCompile(`^claimed G\d+ \(expires .+\)$`).MatchString(claimed) {
		t.Fatalf("unexpected claim result %q", claimed)
	}
	contains(invoke("worker1", "retire", "--reason", "done"), "retired worker1-g1")
	contains(invoke("worker1", "retire"), "worker1-g1 is already retired")
	wantError("worker1", "has retired", "board", "write", "FACT", "after retire")
	contains(invoke("worker2", "review", "list"), "no open review requests")
	wantError("worker2", "available only in new runs", "recruit", "check reports")
	if _, err := store.OnboardGeneration(runDir, "worker1", 2); err != nil {
		t.Fatal(err)
	}
	wantError("worker1", "is no longer active", "claim", "stale identity")
}

func TestHelpDoesNotRequireAgentEnvironment(t *testing.T) {
	noEnv := func(string) string { return "" }
	for _, args := range [][]string{nil, {"--help"}, {"-h"}} {
		out, err := cli.Main(args, noEnv, "")
		if err != nil || !strings.Contains(out, "neil run <repo> <task.md> <config.json>") {
			t.Fatalf("neil %q: output = %q, err = %v", args, out, err)
		}
	}
	if _, err := cli.Main([]string{"board", "read"}, noEnv, ""); err == nil || !strings.Contains(err.Error(), "NEIL_RUN and NEIL_AGENT must be set") {
		t.Fatalf("missing environment: %v", err)
	}
}
