package runner

import (
	"strings"
	"testing"
	"time"
)

func TestConfigValidation(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{`{"roles":null}`, "roles is no longer supported"},
		{`{"workers":null,"maxAgents":2,"agent":["test"]}`, "workers is no longer supported; set maxAgents to the concurrent active-agent limit"},
		{`{"maxTurnsPerSlot":4,"maxAgents":2,"agent":["test"]}`, "maxTurnsPerSlot is no longer supported; use maxTurnsPerAgent"},
		{`{"maxAgents":1,"agent":["test"]}`, "maxAgents must be at least 2 when peerReview is enabled"},
		{`{"maxAgents":1.1,"agent":["test"]}`, "maxAgents must be an integer from 1 to 256"},
		{`{"maxAgents":257,"agent":["test"]}`, "maxAgents must be an integer from 1 to 256"},
		{`{"maxAgents":0,"agent":["test"]}`, "maxAgents must be an integer from 1 to 256"},
		{`{"maxAgents":2,"agent":["test",null]}`, "agent must be a command"},
		{`{"maxAgents":2,"agent":["test","\u0000"]}`, "agent must be a command"},
		{`{"maxAgents":2,"agent":["{prompt}"]}`, "agent must be a command"},
		{`{"maxAgents":2,"agent":["test"],"timeoutSeconds":0}`, "timeoutSeconds must be an integer"},
		{`{"maxAgents":2,"agent":["test"],"maxTurnsPerAgent":1001}`, "maxTurnsPerAgent must be an integer from 1 to 1000"},
		{`{"maxAgents":2,"agent":["test"],"maxTurnsPerAgent":0}`, "maxTurnsPerAgent must be an integer from 1 to 1000"},
		{`{"maxAgents":2,"agent":["test"],"runTimeoutSeconds":86401}`, "runTimeoutSeconds must be an integer"},
		{`{"maxAgents":2,"agent":["test"],"wakeStaggerSeconds":-1}`, "wakeStaggerSeconds must be a number"},
		{`{"maxAgents":2,"agent":["test"],"claimTtlSeconds":0}`, "claimTtlSeconds must be an integer"},
		{`{"maxAgents":2,"agent":["test"],"checks":false}`, "checks must be a string"},
		{`{"maxAgents":2,"agent":["test"],"peerReview":"false"}`, "peerReview must be a boolean"},
		{`{"agent":["test"],"output":false}`, "output must be an object"},
		{`{"agent":["test"],"output":null}`, "output must be an object"},
		{`{"agent":["test"],"output":{"brnch":false}}`, "unsupported output field"},
		{`{"agent":["test"],"output":{"branch":true}}`, "output.branch must be a branch template or false"},
		{`{"agent":["test"],"output":{"branch":null}}`, "output.branch must be a branch template or false"},
		{`{"agent":["test"],"output":{"branch":"feat/{date}"}}`, "supports only the {runId} placeholder"},
		{`{"agent":["test"],"output":{"branch":"feat/{runID}"}}`, "supports only the {runId} placeholder"},
		{`{"agent":["test"],"output":{"branch":"{runId}/result"}}`, "must be <type>/<description>"},
		{`{"agent":["test"],"output":{"branch":"plain"}}`, "must be <type>/<description>"},
		{`{"agent":["test"],"output":{"branch":"Fix/title"}}`, "must be <type>/<description>"},
		{`{"agent":["test"],"output":{"branch":"fix/"}}`, "must be <type>/<description>"},
		{`{"agent":["test"],"output":{"branch":"/title"}}`, "must be <type>/<description>"},
		{`{"agent":["test"],"output":{"patch":8}}`, "output.patch must be a nonempty path or a boolean"},
		{`{"agent":["test"],"output":{"patch":""}}`, "output.patch must be a nonempty path or a boolean"},
		{`{"agent":["test"],"output":{"patch":"a\u0000b"}}`, "output.patch must be a nonempty path or a boolean"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			if _, err := parseConfig([]byte(tc.input)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("parseConfig(%s): got %v, want %s", tc.input, err, tc.want)
			}
		})
	}
}

func TestConfigDefaults(t *testing.T) {
	c, err := parseConfig([]byte(`{"agent":["test"],"wakeStaggerSeconds":0.125,"peerReview":null}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.InitialAgents != 2 || !c.PeerReview || c.Timeout != 3600*time.Second || c.MaxTurnsPerAgent != 4 || c.MaxAgents != 10 || c.RunTimeout != time.Hour || c.ClaimTTL != 3600 || c.WakeStagger != 125*time.Millisecond || c.Checks != "" {
		t.Fatalf("unexpected config defaults: %+v", c)
	}
	for _, tc := range []struct{ input, want string }{
		{`{"output":{"pullRequest":false},"agent":["test"]}`, ""},
		{`{"output":{"pullRequest":"ready"},"agent":["test"]}`, "ready"},
		{`{"output":{"pullRequest":"draft"},"agent":["test"]}`, "draft"},
		{`{"output":{"branch":false},"agent":["test"]}`, "draft"},
	} {
		cfg, err := parseConfig([]byte(tc.input))
		if err != nil || cfg.Output.pullRequest != tc.want {
			t.Fatalf("output config %s: got %+v, %v; want %q", tc.input, cfg.Output, err, tc.want)
		}
	}
	if c.Output != (outputConfig{branchTemplate: "chore/{runId}", pullRequest: "draft"}) {
		t.Fatalf("unexpected output defaults: %+v", c.Output)
	}
	c, err = parseConfig([]byte(`{"maxAgents":null,"agent":["test"],"peerReview":false}`))
	if err != nil || c.InitialAgents != 1 || c.MaxAgents != 10 {
		t.Fatalf("unexpected solo defaults: %+v, %v", c, err)
	}
	c, err = parseConfig([]byte(`{"maxAgents":1,"agent":["test"],"peerReview":false}`))
	if err != nil || c.InitialAgents != 1 || c.MaxAgents != 1 {
		t.Fatalf("unexpected solo config: %+v, %v", c, err)
	}
	c, err = parseConfig([]byte(`{"maxAgents":256,"agent":["test"],"maxTurnsPerAgent":1000}`))
	if err != nil || c.MaxAgents != 256 || c.MaxTurnsPerAgent != 1000 {
		t.Fatalf("unexpected boundary config: %+v, %v", c, err)
	}
}

func TestPiAgentDefaultsInheritSessionModel(t *testing.T) {
	env := map[string]string{
		"PI_PROVIDER":        "opencode-go",
		"PI_MODEL":           "deepseek-v4.1-flash",
		"PI_REASONING_LEVEL": "high",
	}
	get := func(key string) string { return env[key] }
	got := inheritPiAgentDefaults([]string{"pi", "--print", "--no-session", "--no-approve", "--", "{prompt}"}, get)
	want := []string{"pi", "--print", "--no-session", "--no-approve", "--model", "opencode-go/deepseek-v4.1-flash", "--thinking", "high", "--", "{prompt}"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("unexpected inherited Pi args:\n got %q\nwant %q", got, want)
	}
	explicit := []string{"pi", "--model", "other/model", "--thinking", "low", "--", "{prompt}"}
	if got := inheritPiAgentDefaults(explicit, get); strings.Join(got, "\x00") != strings.Join(explicit, "\x00") {
		t.Fatalf("explicit Pi model/thinking changed: %q", got)
	}
	nonPi := []string{"my-agent", "--print", "--", "{prompt}"}
	if got := inheritPiAgentDefaults(nonPi, get); strings.Join(got, "\x00") != strings.Join(nonPi, "\x00") {
		t.Fatalf("non-Pi agent changed: %q", got)
	}
	plain := []string{"pi", "--print", "--", "{prompt}"}
	if got := inheritPiAgentDefaults(plain, func(string) string { return "" }); strings.Join(got, "\x00") != strings.Join(plain, "\x00") {
		t.Fatalf("empty session env changed args: %q", got)
	}
	if got := inheritPiAgentDefaults([]string{"pi", "{prompt}"}, func(key string) string {
		if key == "PI_MODEL" {
			return "openai/gpt-5"
		}
		return ""
	}); strings.Join(got, "\x00") != "pi\x00--model\x00openai/gpt-5\x00{prompt}" {
		t.Fatalf("full model ID was modified or misplaced: %q", got)
	}
}
