package runner

import (
	"strings"
	"testing"
	"time"
)

func TestTesterSkillConfigDefaultsAndBounds(t *testing.T) {
	c, err := parseConfig([]byte(`{"agent":["test"],"skills":[{"name":"tester","builtin":"tester"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.SkillAgents != 2 || !c.skillsEnabled() || len(c.Skills.Entries) != 1 {
		t.Fatalf("unexpected tester defaults: %+v", c)
	}
	entry := c.Skills.Entries[0]
	if entry.MaxTurns != 1 || entry.Judge || entry.JudgeTurns != 1 || entry.TurnTimeout != c.Timeout ||
		len(entry.Events) != 1 || entry.Events[0] != "run.started" {
		t.Fatalf("unexpected tester entry defaults: %+v", entry)
	}

	explicit, err := parseConfig([]byte(`{
		"agent":["test"],"skillAgents":3,"timeoutSeconds":20,
		"skills":[{
			"name":"tester","builtin":"tester","events":["turn.finished","merge"],
			"intervalSeconds":30,"maxTurns":2,"judge":true,"judgeTurns":3,
			"timeoutSeconds":7,"turnTimeoutSeconds":12.5
		}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if explicit.SkillAgents != 3 {
		t.Fatalf("skillAgents = %d", explicit.SkillAgents)
	}
	entry = explicit.Skills.Entries[0]
	if entry.MaxTurns != 2 || !entry.Judge || entry.JudgeTurns != 3 || entry.TurnTimeout != 12500*time.Millisecond ||
		!entry.TimeoutSet || len(entry.Events) != 2 || entry.Interval != 30*time.Second {
		t.Fatalf("unexpected explicit tester entry: %+v", entry)
	}

	// An explicit generic skill timeout also bounds specialist turns.
	timeoutFallback, err := parseConfig([]byte(`{"agent":["test"],"timeoutSeconds":20,"skills":[{"name":"tester","builtin":"tester","timeoutSeconds":7}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := timeoutFallback.Skills.Entries[0].TurnTimeout; got != 7*time.Second {
		t.Fatalf("turn timeout fallback = %s, want 7s", got)
	}

	for _, tc := range []struct{ input, want string }{
		{`{"agent":["test"],"skillAgents":-1}`, "skillAgents must be an integer from 0 to 256"},
		{`{"agent":["test"],"skillAgents":257}`, "skillAgents must be an integer from 0 to 256"},
		{`{"agent":["test"],"skillAgents":1.5}`, "skillAgents must be an integer from 0 to 256"},
		{`{"agent":["test"],"skills":[{"name":"tester","builtin":"tester","maxTurns":0}]}`, "maxTurns must be an integer from 1 to 100"},
		{`{"agent":["test"],"skills":[{"name":"tester","builtin":"tester","maxTurns":101}]}`, "maxTurns must be an integer from 1 to 100"},
		{`{"agent":["test"],"skills":[{"name":"tester","builtin":"tester","maxTurns":1.5}]}`, "maxTurns must be an integer from 1 to 100"},
		{`{"agent":["test"],"skills":[{"name":"tester","builtin":"tester","judge":"yes"}]}`, "judge must be a boolean"},
		{`{"agent":["test"],"skills":[{"name":"tester","builtin":"tester","judgeTurns":2}]}`, "judgeTurns requires judge: true"},
		{`{"agent":["test"],"skills":[{"name":"tester","builtin":"tester","judge":true,"judgeTurns":0}]}`, "judgeTurns must be an integer from 1 to 100"},
		{`{"agent":["test"],"skills":[{"name":"tester","builtin":"tester","turnTimeoutSeconds":0}]}`, "turnTimeoutSeconds must be a number from 0.01 to 86400"},
		{`{"agent":["test"],"skills":[{"name":"tester","builtin":"tester"},{"name":"tester2","builtin":"tester"}]}`, `builtin "tester" is duplicated`},
		{`{"agent":["test"],"skills":[{"name":"tester","builtin":"tester","maxTurns":100}]}`, ""},
		{`{"agent":["test"],"skills":[{"name":"logger","builtin":"log","maxTurns":2}]}`, "maxTurns is only supported for the tester builtin"},
		{`{"agent":["test"],"skills":[{"name":"logger","builtin":"log","judge":true}]}`, "judge is only supported for the tester builtin"},
		{`{"agent":["test"],"skills":[{"name":"logger","builtin":"log","judgeTurns":2}]}`, "judgeTurns is only supported for the tester builtin"},
		{`{"agent":["test"],"skills":[{"name":"logger","builtin":"log","turnTimeoutSeconds":2}]}`, "turnTimeoutSeconds is only supported for the tester builtin"},
	} {
		_, err := parseConfig([]byte(tc.input))
		if tc.want == "" {
			if err != nil {
				t.Errorf("parseConfig(%s): unexpected error %v", tc.input, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("parseConfig(%s): got %v, want %q", tc.input, err, tc.want)
		}
	}

	if c, err := parseConfig([]byte(`{"agent":["test"],"skillAgents":0,"skills":[{"name":"tester","builtin":"tester"}]}`)); err != nil || c.SkillAgents != 0 {
		t.Fatalf("skillAgents=0 should disable spawning cleanly: %+v, %v", c, err)
	}
}

func TestTesterSkillDoesNotAffectRuntimeDefaultsWithoutTester(t *testing.T) {
	c, err := parseConfig([]byte(`{"agent":["test"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.skillsEnabled() || len(c.Skills.Entries) != 0 || len(c.Hooks) != 0 {
		t.Fatalf("legacy config changed: %+v", c)
	}
	if c.SkillAgents != 2 {
		t.Fatalf("internal default skillAgents = %d, want 2", c.SkillAgents)
	}
}
