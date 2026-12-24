package cli_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ivolejon/neil/internal/cli"
	"github.com/ivolejon/neil/internal/store"
)

func TestAgentCommands(t *testing.T) {
	dir := t.TempDir()
	if err := store.AtomicWrite(filepath.Join(dir, "run.json"), []byte(`{"initialAgents":2,"maxAgents":3}`)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"agent-1", "agent-2"} {
		if err := store.OnboardAgent(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	invoke := func(id string, args ...string) (string, error) {
		env := map[string]string{"NEIL_RUN": dir, "NEIL_AGENT": id}
		return cli.Main(args, func(key string) string { return env[key] }, dir)
	}
	check := func(id, want string, args ...string) {
		t.Helper()
		out, err := invoke(id, args...)
		if err != nil || !strings.Contains(out, want) {
			t.Fatalf("%s %q: got %q, %v; want %q", id, args, out, err, want)
		}
	}
	checkError := func(id, want string, args ...string) {
		t.Helper()
		out, err := invoke(id, args...)
		if err == nil || !strings.Contains(err.Error(), want) || out != "" {
			t.Fatalf("%s %q: got %q, %v; want error containing %q", id, args, out, err, want)
		}
	}
	legacyEnv := map[string]string{"NEIL_RUN": dir, "NEIL_SLOT": "agent-1", "NEIL_ACCOUNT": "agent-1"}
	if _, err := cli.Main([]string{"msg", "send", "unknown", "hi"}, func(key string) string { return legacyEnv[key] }, dir); err == nil || !strings.Contains(err.Error(), "NEIL_AGENT") {
		t.Fatalf("legacy environment did not require a stable ID: %v", err)
	}

	check("agent-1", "claimed G3", "claim", "parser work")
	check("agent-2", "[G3 agent-1/CLAIM]", "board", "read")
	checkError("agent-1", "unknown agent", "msg", "send", "agent-3", "not yet onboard")
	checkError("agent-1", "unknown agent", "msg", "send", "worker2", "not a legacy run")
	check("agent-1", "sent M1", "msg", "send", "agent-2", "direct to agent 2")
	check("agent-1", "sent M2", "msg", "send", "team", "previous team message")
	check("agent-2", "[M1 agent-1 -> agent-2] direct to agent 2", "msg", "inbox")
	check("agent-2", "[M2 agent-1 -> team] previous team message", "msg", "inbox")
	checkError("agent-1", "cannot acknowledge your own message M1", "msg", "ack", "M1")
	checkError("agent-2", "unknown message", "msg", "ack", "M99")
	check("agent-2", "acknowledged M1", "msg", "ack", "M1")
	check("agent-2", "already acknowledged M1", "msg", "ack", "M1")
	check("agent-2", "acknowledged M2", "msg", "ack", "M2")

	check("agent-1", "Team: 2 active / 3 concurrent limit · 1 free", "recruit", "--status")
	check("agent-1", "no recruit requests", "recruit", "--status")
	checkError("agent-1", "one concrete", "recruit")
	checkError("agent-1", "one concrete", "recruit", "two", "args")
	checkError("agent-1", "must not be empty", "recruit", "  \n ")
	check("agent-2", "queued recruit request RQ1 (not accepted yet)", "recruit", "check error handling")
	check("agent-2", "queued recruit request RQ2 (not accepted yet)", "recruit", "verify greeting output")
	check("agent-1", `[RQ1 agent-2] queued (not accepted) — "check error handling"`, "recruit", "--status")
	check("agent-2", "retired agent-2", "retire", "--reason", "done")
	check("agent-2", "already retired", "retire")
	check("agent-1", "Team: 1 active / 3 concurrent limit · 2 free", "recruit", "--status")
	checkError("agent-2", "has retired", "recruit", "cannot request")
	checkError("agent-1", "has retired", "msg", "send", "agent-2", "cannot send")

	if err := store.OnboardAgent(dir, "agent-3"); err != nil {
		t.Fatal(err)
	}
	for _, decision := range []store.RecruitDecision{
		{RequestID: "RQ1", Status: "accepted", Agent: "agent-3"},
		{RequestID: "RQ2", Status: "rejected", Reason: "lifetime agent budget exhausted"},
	} {
		if err := store.AppendRecruitDecision(dir, decision); err != nil {
			t.Fatal(err)
		}
	}
	check("agent-3", "[RQ1 agent-2] accepted as agent-3", "recruit", "--status")
	check("agent-3", "[RQ2 agent-2] rejected: lifetime agent budget exhausted", "recruit", "--status")
	checkError("agent-3", "addressed to agent-2", "msg", "ack", "M1")
	check("agent-3", "(no unread messages)", "msg", "inbox")
	check("agent-1", "sent M3", "msg", "send", "team", "new team message")
	check("agent-3", "[M3 agent-1 -> team] new team message", "msg", "inbox")
}
