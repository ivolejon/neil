package dashboard

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func usageAgent(t *testing.T, s snapshot, agent string) agentUsage {
	t.Helper()
	for _, a := range s.UsageByAgent {
		if a.Agent == agent {
			return a
		}
	}
	t.Fatalf("missing usage agent %q in %+v", agent, s.UsageByAgent)
	return agentUsage{}
}

func TestUsageProjectionDistinguishesKnownUnknownAndZero(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, "run.json", agentRun)
	publish(t, dir, "shared/identities.jsonl", `{"slot":"agent-1","account":"agent-1","createdAt":"2026-02-01T10:00:00Z","status":"active"}
{"slot":"agent-2","account":"agent-2","createdAt":"2026-02-01T10:00:00Z","status":"active"}
`)
	publish(t, dir, "turns/agent-1/t1/turn.json", `{"slot":"agent-1","account":"agent-1","turn":1,"startedAt":"2026-02-01T10:00:01Z","status":"completed","durationMs":1000}`)
	publish(t, dir, "turns/agent-1/t2/turn.json", `{"slot":"agent-1","account":"agent-1","turn":2,"startedAt":"2026-02-01T10:00:03Z","status":"completed","durationMs":1000}`)
	publish(t, dir, "turns/agent-2/t1/turn.json", `{"slot":"agent-2","account":"agent-2","turn":1,"startedAt":"2026-02-01T10:00:04Z","status":"completed","durationMs":1000}`)
	// Deliberately unsorted. Component tokens resolve to 120, a reported zero
	// stays known, and omitted numeric fields stay unknown (never zero).
	publish(t, dir, "shared/usage.jsonl", `{"at":"2026-02-01T10:00:05Z","agent":"agent-2","slot":"agent-2","account":"agent-2","turn":1,"model":"m2","inputTokens":10,"source":"usage-file"}
{"at":"2026-02-01T10:00:02Z","agent":"agent-1","turn":1,"model":"m1","inputTokens":100,"outputTokens":20,"costUsd":0.5,"source":"pi-json"}
{"at":"2026-02-01T10:00:04Z","agent":"agent-1","turn":1,"model":"m0","totalTokens":0,"costUsd":0,"source":"usage-file"}
{"at":"2026-02-01T10:00:05Z","agent":"agent-1","turn":2,"source":"unknown"}
`)
	s, err := runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Usage) != 4 {
		t.Fatalf("usage records: %+v", s.Usage)
	}
	if !s.Usage[0].At.Equal(s.Usage[1].At.Add(-2*time.Second)) || !s.Usage[1].At.Equal(s.Usage[2].At.Add(-time.Second)) || s.Usage[0].Turn != 1 || s.Usage[0].Agent != "agent-1" {
		t.Errorf("usage records not ordered by timestamp: %+v", s.Usage)
	}
	if s.Usage[0].Slot != "agent-1" || s.Usage[0].Account != "agent-1" {
		t.Errorf("usage slot/account defaults: %+v", s.Usage[0])
	}
	if s.Usage[0].TotalTokens == nil || *s.Usage[0].TotalTokens != 120 {
		t.Errorf("component tokens should resolve to total 120: %+v", s.Usage[0])
	}

	want := usageSummary{
		Records: 4, Turns: 3, TotalTokens: 130, CostUSD: 0.5,
		KnownTokenRecords: 3, UnknownTokenRecords: 1,
		KnownCostRecords: 2, UnknownCostRecords: 2,
		UnknownTokenTurns: 1, UnknownCostTurns: 2,
	}
	if s.UsageSummary != want {
		t.Errorf("usage summary = %+v, want %+v", s.UsageSummary, want)
	}
	if len(s.UsageByAgent) != 2 || s.UsageByAgent[0].Agent != "agent-1" || s.UsageByAgent[1].Agent != "agent-2" {
		t.Fatalf("usage by agent: %+v", s.UsageByAgent)
	}
	a1 := usageAgent(t, s, "agent-1")
	if a1.Records != 3 || a1.Turns != 2 || a1.TotalTokens != 120 || a1.CostUSD != 0.5 ||
		a1.KnownTokenRecords != 2 || a1.UnknownTokenRecords != 1 ||
		a1.KnownCostRecords != 2 || a1.UnknownCostRecords != 1 ||
		a1.UnknownTokenTurns != 1 || a1.UnknownCostTurns != 1 {
		t.Errorf("agent-1 usage: %+v", a1)
	}
	if strings.Join(a1.Sources, ",") != "pi-json,unknown,usage-file" || strings.Join(a1.Models, ",") != "m0,m1,unknown" {
		t.Errorf("agent-1 sources/models: %+v", a1)
	}
	a2 := usageAgent(t, s, "agent-2")
	if a2.Records != 1 || a2.Turns != 1 || a2.TotalTokens != 10 || a2.CostUSD != 0 ||
		a2.KnownTokenRecords != 1 || a2.UnknownTokenRecords != 0 ||
		a2.KnownCostRecords != 0 || a2.UnknownCostRecords != 1 ||
		a2.UnknownTokenTurns != 0 || a2.UnknownCostTurns != 1 {
		t.Errorf("agent-2 usage: %+v", a2)
	}

	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Usage []map[string]any `json:"usage"`
	}
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Usage) != 4 {
		t.Fatalf("encoded usage: %s", b)
	}
	zero := decoded.Usage[1]
	if v, ok := zero["totalTokens"]; !ok || v != float64(0) {
		t.Errorf("reported zero totalTokens must be present as zero: %v", zero)
	}
	if v, ok := zero["costUsd"]; !ok || v != float64(0) {
		t.Errorf("reported zero costUsd must be present as zero: %v", zero)
	}
	unknown := decoded.Usage[3]
	if _, ok := unknown["totalTokens"]; ok {
		t.Errorf("unknown tokens must be omitted, not zero: %v", unknown)
	}
	if _, ok := unknown["costUsd"]; ok {
		t.Errorf("unknown cost must be omitted, not zero: %v", unknown)
	}
	if unknown["source"] != "unknown" || unknown["model"] != "unknown" {
		t.Errorf("unknown model/source defaults: %v", unknown)
	}
	for _, key := range []string{`"usageSummary"`, `"usageByAgent"`, `"knownTokenRecords"`, `"unknownTokenTurns"`, `"slot":"agent-2"`, `"account":"agent-2"`} {
		if !strings.Contains(string(b), key) {
			t.Errorf("missing %s in snapshot JSON: %s", key, b)
		}
	}
}

func TestLegacyRunWithoutUsageReportsUnknown(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, "run.json", `{"base":"abc","workers":1,"finishedAt":"2026-02-01T11:00:00Z","startedAt":"2026-02-01T10:00:00Z"}`)
	publish(t, dir, turnPath, `{"slot":"worker1","account":"worker1-g1","turn":1,"startedAt":"2026-02-01T10:00:02Z","status":"completed","durationMs":5000}`)
	s, err := runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Usage) != 0 {
		t.Errorf("legacy run should not invent usage records: %+v", s.Usage)
	}
	if s.UsageSummary.Records != 0 || s.UsageSummary.Turns != 1 || s.UsageSummary.KnownTokenRecords != 0 ||
		s.UsageSummary.KnownCostRecords != 0 || s.UsageSummary.UnknownTokenTurns != 1 || s.UsageSummary.UnknownCostTurns != 1 {
		t.Errorf("legacy usage summary must expose unknown turns: %+v", s.UsageSummary)
	}
	if len(s.UsageByAgent) != 1 {
		t.Fatalf("legacy usage agents: %+v", s.UsageByAgent)
	}
	legacy := s.UsageByAgent[0]
	if legacy.Agent != "worker1-g1" || legacy.Records != 0 || legacy.Turns != 1 || legacy.UnknownTokenTurns != 1 || legacy.UnknownCostTurns != 1 || legacy.KnownTokenRecords != 0 {
		t.Errorf("legacy agent usage: %+v", legacy)
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded["usage"]; ok {
		t.Errorf("legacy snapshot should omit empty usage list: %s", b)
	}
	if _, ok := decoded["usageSummary"]; !ok {
		t.Errorf("legacy snapshot should still report usage coverage: %s", b)
	}
}

func TestKnownZeroUsageIsNotUnknown(t *testing.T) {
	dir := t.TempDir()
	publish(t, dir, "run.json", `{"base":"abc123","initialAgents":1,"maxAgents":2,"agentsUsed":1,"status":"completed","startedAt":"2026-02-01T10:00:00Z","finishedAt":"2026-02-01T10:00:02Z"}`)
	publish(t, dir, "turns/agent-1/t1/turn.json", `{"slot":"agent-1","account":"agent-1","turn":1,"startedAt":"2026-02-01T10:00:01Z","status":"completed","durationMs":1000}`)
	publish(t, dir, "shared/usage.jsonl", `{"at":"2026-02-01T10:00:02Z","agent":"agent-1","turn":1,"model":"m","totalTokens":0,"costUsd":0,"source":"usage-file"}`)
	s, err := runFiles(dir).snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if s.UsageSummary.KnownTokenRecords != 1 || s.UsageSummary.UnknownTokenRecords != 0 ||
		s.UsageSummary.KnownCostRecords != 1 || s.UsageSummary.UnknownCostRecords != 0 ||
		s.UsageSummary.UnknownTokenTurns != 0 || s.UsageSummary.UnknownCostTurns != 0 {
		t.Errorf("explicit zero must count as known usage: %+v", s.UsageSummary)
	}
	if s.UsageSummary.TotalTokens != 0 || s.UsageSummary.CostUSD != 0 {
		t.Errorf("known totals should be zero: %+v", s.UsageSummary)
	}
}

func TestInvalidUsageLogIsRejected(t *testing.T) {
	cases := map[string]string{
		"bad timestamp": `{"at":"not-a-time","agent":"agent-1","turn":1}`,
		"missing agent": `{"at":"2026-02-01T10:00:01Z","turn":1}`,
		"zero turn":     `{"at":"2026-02-01T10:00:01Z","agent":"agent-1","turn":0}`,
		"negative":      `{"at":"2026-02-01T10:00:01Z","agent":"agent-1","turn":1,"totalTokens":-1}`,
		"negative cost": `{"at":"2026-02-01T10:00:01Z","agent":"agent-1","turn":1,"costUsd":-0.1}`,
	}
	for name, line := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			publish(t, dir, "run.json", `{"base":"abc123","initialAgents":1,"maxAgents":2,"status":"running","startedAt":"2026-02-01T10:00:00Z"}`)
			publish(t, dir, "shared/usage.jsonl", line)
			if _, err := runFiles(dir).snapshot(); err == nil {
				t.Fatal("invalid usage line was accepted")
			}
		})
	}
}

func TestUsageLogSymlinkIsIgnored(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	publish(t, dir, "run.json", `{"base":"abc123","initialAgents":1,"maxAgents":2,"status":"running","startedAt":"2026-02-01T10:00:00Z"}`)
	publish(t, other, "usage.jsonl", `{"at":"2026-02-01T10:00:01Z","agent":"agent-1","turn":1,"totalTokens":5}`)
	if err := os.MkdirAll(filepath.Join(dir, "shared"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, "usage.jsonl"), filepath.Join(dir, "shared", "usage.jsonl")); err != nil {
		t.Fatal(err)
	}
	s, err := runFiles(dir).snapshot()
	if err != nil || len(s.Usage) != 0 || s.UsageSummary.Records != 0 {
		t.Errorf("usage symlink was followed: %+v (%v)", s, err)
	}
}
