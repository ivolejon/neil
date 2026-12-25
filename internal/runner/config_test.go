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
	if c.InitialAgents != 1 || !c.PeerReview || c.Timeout != 3600*time.Second || c.MaxTurnsPerAgent != 4 || c.MaxAgents != 10 || c.RunTimeout != time.Hour || c.ClaimTTL != 3600 || c.WakeStagger != 125*time.Millisecond || c.Checks != "" {
		t.Fatalf("unexpected config defaults: %+v", c)
	}
	if c, err = parseConfig([]byte(`{"agent":["test"],"peerReview":true,"initialAgents":2}`)); err != nil || c.InitialAgents != 2 {
		t.Fatalf("explicit initialAgents: got %+v, %v", c, err)
	}
	if _, err := parseConfig([]byte(`{"agent":["test"],"maxAgents":2,"initialAgents":3}`)); err == nil || !strings.Contains(err.Error(), "initialAgents") {
		t.Fatalf("expected initialAgents over maxAgents to be rejected, got %v", err)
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

func TestPartitionInitialAgentsConfig(t *testing.T) {
	legacy, err := parseConfig([]byte(`{"agent":["test"]}`))
	if err != nil || !legacy.partitionInitialAgentsEnabled() {
		t.Fatalf("default partitionInitialAgents = %v, %v", legacy.partitionInitialAgentsEnabled(), err)
	}
	disabled, err := parseConfig([]byte(`{"agent":["test"],"partitionInitialAgents":false}`))
	if err != nil || disabled.partitionInitialAgentsEnabled() {
		t.Fatalf("explicit partitionInitialAgents=false = %v, %v", disabled.partitionInitialAgentsEnabled(), err)
	}
	if _, err := parseConfig([]byte(`{"agent":["test"],"partitionInitialAgents":"true"}`)); err == nil || !strings.Contains(err.Error(), "partitionInitialAgents must be a boolean") {
		t.Fatalf("invalid partitionInitialAgents error = %v", err)
	}
}

func TestWakeRampAndBackoffConfig(t *testing.T) {
	// A pre-existing config without the new wake keys keeps the historical
	// scheduling behavior: ramp and backoff are disabled by default.
	legacy, err := parseConfig([]byte(`{"agent":["test"],"wakeStaggerSeconds":0.125,"wake":{"tickerSeconds":0.5,"events":["board"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Wake.MaxStagger != 0 || legacy.Wake.Backoff != 0 || legacy.Wake.RampAgentThreshold != 16 || legacy.Wake.Ticker != 500*time.Millisecond {
		t.Fatalf("unexpected legacy wake defaults: %+v", legacy.Wake)
	}
	if legacy.WakeStagger != 125*time.Millisecond || legacy.wakeRampSpacing(200) != 0 || legacy.wakeBackoff(1) != 0 {
		t.Fatalf("legacy config gained ramp/backoff behavior: %+v", legacy)
	}

	configured, err := parseConfig([]byte(`{"maxAgents":32,"agent":["test"],"wake":{
		"maxStaggerSeconds":120,"rampAgentThreshold":16,"backoffSeconds":15
	}}`))
	if err != nil {
		t.Fatal(err)
	}
	if configured.Wake.MaxStagger != 120*time.Second || configured.Wake.RampAgentThreshold != 16 || configured.Wake.Backoff != 15*time.Second {
		t.Fatalf("unexpected wake config: %+v", configured.Wake)
	}
	if configured.skillsEnabled() {
		t.Fatal("wake ramp/backoff alone must not enable the skill loop")
	}
	// Small teams at or below the threshold get no extra ramp spacing.
	if configured.wakeRampSpacing(1) != 0 || configured.wakeRampSpacing(16) != 0 {
		t.Fatalf("small team should not be delayed: %v %v", configured.wakeRampSpacing(1), configured.wakeRampSpacing(16))
	}
	// A large team gets measurable progressive spacing up to maxStagger.
	if got := configured.wakeRampSpacing(24); got != 60*time.Second {
		t.Fatalf("ramp spacing at 24 agents = %s, want 60s", got)
	}
	if got := configured.wakeRampSpacing(32); got != 120*time.Second {
		t.Fatalf("ramp spacing at 32 agents = %s, want 120s", got)
	}
	if got := configured.wakeRampSpacing(64); got != 120*time.Second {
		t.Fatalf("ramp spacing should cap at maxStagger, got %s", got)
	}
	if got := configured.wakeBackoff(1); got != 15*time.Second {
		t.Fatalf("first backoff = %s, want 15s", got)
	}
	if got := configured.wakeBackoff(3); got != 60*time.Second {
		t.Fatalf("third backoff = %s, want 60s", got)
	}
	if got := configured.wakeBackoff(10); got != 120*time.Second {
		t.Fatalf("backoff should cap at 8x base, got %s", got)
	}

	// Explicit zeros disable opt-in safeguards.
	zero, err := parseConfig([]byte(`{"agent":["test"],"wake":{"maxStaggerSeconds":0,"rampAgentThreshold":1,"backoffSeconds":0}}`))
	if err != nil {
		t.Fatal(err)
	}
	if zero.Wake.RampAgentThreshold != 1 || zero.wakeRampSpacing(10) != 0 || zero.wakeBackoff(2) != 0 {
		t.Fatalf("zero settings should disable ramp/backoff: %+v", zero.Wake)
	}
}

func TestReviewConfigDefaults(t *testing.T) {
	c, err := parseConfig([]byte(`{"agent":["test"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !c.wakeIdleEnabled() || !c.autoReviewerEnabled() || !c.autoMergeEnabled() {
		t.Fatalf("review defaults with peerReview=true: wakeIdle=%v autoReviewer=%v autoMerge=%v", c.wakeIdleEnabled(), c.autoReviewerEnabled(), c.autoMergeEnabled())
	}
	c, err = parseConfig([]byte(`{"agent":["test"],"peerReview":false}`))
	if err != nil {
		t.Fatal(err)
	}
	if !c.wakeIdleEnabled() || c.autoReviewerEnabled() || !c.autoMergeEnabled() {
		t.Fatalf("review defaults with peerReview=false: wakeIdle=%v autoReviewer=%v autoMerge=%v", c.wakeIdleEnabled(), c.autoReviewerEnabled(), c.autoMergeEnabled())
	}
	// Zero-value config literals must retain the same defaults.
	if !(config{}).wakeIdleEnabled() || (config{}).autoReviewerEnabled() || !(config{}).autoMergeEnabled() {
		t.Fatalf("unexpected zero-value review defaults")
	}
	if !(config{PeerReview: true}).autoReviewerEnabled() {
		t.Fatal("autoReviewer should default to peerReview")
	}
}

func TestReviewConfigExplicitValues(t *testing.T) {
	for _, tc := range []struct {
		input                      string
		wantWake, wantAutoReviewer bool
	}{
		{`{"agent":["test"],"review":{"wakeIdle":false}}`, false, true},
		{`{"agent":["test"],"review":{"autoReviewer":false}}`, true, false},
		{`{"agent":["test"],"review":{"wakeIdle":false,"autoReviewer":false}}`, false, false},
		{`{"agent":["test"],"peerReview":false,"review":{"autoReviewer":true}}`, true, true},
		{`{"agent":["test"],"review":{}}`, true, true},
		{`{"agent":["test"],"review":null}`, true, true},
	} {
		c, err := parseConfig([]byte(tc.input))
		if err != nil {
			t.Fatalf("parseConfig(%s): %v", tc.input, err)
		}
		if c.wakeIdleEnabled() != tc.wantWake || c.autoReviewerEnabled() != tc.wantAutoReviewer {
			t.Fatalf("parseConfig(%s): wakeIdle=%v autoReviewer=%v, want %v/%v", tc.input, c.wakeIdleEnabled(), c.autoReviewerEnabled(), tc.wantWake, tc.wantAutoReviewer)
		}
	}
	// autoMerge is independent of the other review fields and defaults on.
	for _, tc := range []struct {
		input string
		want  bool
	}{
		{`{"agent":["test"],"review":{"autoMerge":false}}`, false},
		{`{"agent":["test"],"review":{"autoMerge":true}}`, true},
		{`{"agent":["test"],"review":{"wakeIdle":false,"autoMerge":false}}`, false},
	} {
		c, err := parseConfig([]byte(tc.input))
		if err != nil {
			t.Fatalf("parseConfig(%s): %v", tc.input, err)
		}
		if c.autoMergeEnabled() != tc.want {
			t.Fatalf("parseConfig(%s): autoMerge=%v, want %v", tc.input, c.autoMergeEnabled(), tc.want)
		}
	}
}

func TestReviewConfigValidation(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{`{"agent":["test"],"review":"on"}`, "review must be an object"},
		{`{"agent":["test"],"review":[]}`, "review must be an object"},
		{`{"agent":["test"],"review":true}`, "review must be an object"},
		{`{"agent":["test"],"review":{"wakeidle":false}}`, "unsupported review field"},
		{`{"agent":["test"],"review":{"unknown":true}}`, "unsupported review field"},
		{`{"agent":["test"],"review":{"wakeIdle":"false"}}`, "review.wakeIdle must be a boolean"},
		{`{"agent":["test"],"review":{"wakeIdle":null}}`, "review.wakeIdle must be a boolean"},
		{`{"agent":["test"],"review":{"autoReviewer":1}}`, "review.autoReviewer must be a boolean"},
		{`{"agent":["test"],"review":{"autoMerge":"false"}}`, "review.autoMerge must be a boolean"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			if _, err := parseConfig([]byte(tc.input)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("parseConfig(%s): got %v, want %s", tc.input, err, tc.want)
			}
		})
	}
}

func TestRuntimeConfigDefaultsAndOptIn(t *testing.T) {
	c, err := parseConfig([]byte(`{"agent":["test"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Budget.MaxTokens != 0 || c.Budget.MaxCostUSD != 0 || c.Budget.WarnAtPercent != 80 {
		t.Fatalf("unexpected token budget defaults: %+v", c.Budget)
	}
	if c.skillsEnabled() {
		t.Fatal("skill loop must be disabled without skills or hooks")
	}
	if c.Budget != defaultBudgetConfig() || c.Wake.Ticker != defaultWakeConfig().Ticker || len(c.Wake.Events) != 0 || len(c.Skills.Entries) != 0 || len(c.Hooks) != 0 {
		t.Fatalf("unexpected runtime defaults: %+v", c)
	}
	// budget and wake alone are inert and must not enable the loop.
	c, err = parseConfig([]byte(`{"agent":["test"],"budget":{"maxActions":5},"wake":{"tickerSeconds":0.01}}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.skillsEnabled() || c.Budget.MaxActions != 5 || c.Budget.MaxHookRuns != 200 || c.Wake.Ticker != 10*time.Millisecond {
		t.Fatalf("unexpected opt-in state: %+v", c)
	}
	c, err = parseConfig([]byte(`{"agent":["test"],"skills":[{"name":"audit","events":["board","message"],"intervalSeconds":2.5,"command":["hook","--flag"],"timeoutSeconds":1.5,"maxOutputBytes":2048}],"hooks":[{"name":"global","command":["./hook.sh"]}],"budget":{"timeoutSeconds":2,"maxOutputBytes":4096}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !c.skillsEnabled() || len(c.Skills.Entries) != 1 || len(c.Hooks) != 1 {
		t.Fatalf("runtime not enabled: %+v", c)
	}
	s := c.Skills.Entries[0]
	if s.Name != "audit" || len(s.Events) != 2 || s.Events[0] != "board" || s.Interval != 2500*time.Millisecond || s.Timeout != 1500*time.Millisecond || s.MaxOutputBytes != 2048 || s.Command[0] != "hook" {
		t.Fatalf("unexpected skill: %+v", s)
	}
	if c.Hooks[0].Timeout != 2*time.Second || c.Hooks[0].MaxOutputBytes != 4096 {
		t.Fatalf("hook did not inherit budget defaults: %+v", c.Hooks[0])
	}
	c, err = parseConfig([]byte(`{"agent":["test"],"skills":[{"name":"logger","builtin":"log","events":null,"timeoutSeconds":null}]}`))
	if err != nil || !c.skillsEnabled() || c.Skills.Entries[0].Timeout != 5*time.Second {
		t.Fatalf("unexpected builtin skill: %+v, %v", c, err)
	}
	c, err = parseConfig([]byte(`{"agent":["test"],"skills":null,"hooks":null}`))
	if err != nil || c.skillsEnabled() {
		t.Fatalf("null should behave as absent: %+v, %v", c, err)
	}
	c, err = parseConfig([]byte(`{"agent":["test"],"budget":{"maxTokens":2000000,"maxCostUsd":25,"warnAtPercent":80}}`))
	if err != nil || c.Budget.MaxTokens != 2000000 || c.Budget.MaxCostUSD != 25 || c.Budget.WarnAtPercent != 80 || c.skillsEnabled() {
		t.Fatalf("unexpected token budget config: %+v, %v", c.Budget, err)
	}
}

func TestLivenessSkillConfig(t *testing.T) {
	c, err := parseConfig([]byte(`{
		"agent":["test"],
		"skills":[
			{"name":"run-end","builtin":"deadline"},
			{"name":"publish","builtin":"publish_nudge"},
			{"name":"idle","builtin":"idle_watchdog"},
			{"name":"quiet","builtin":"silence_watchdog","intervalSeconds":0.01,"thresholdSeconds":1.25,"cooldownSeconds":0.5,"maxActions":2},
			{"name":"digest","builtin":"progress_digest"},
			{"name":"logger","builtin":"log"}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		builtin                       string
		interval, threshold, cooldown time.Duration
		maxActions                    int
	}{
		{"deadline", time.Second, time.Minute, time.Minute, 1},
		{"publish_nudge", 0, 0, time.Minute, 3},
		{"idle_watchdog", 5 * time.Second, 2 * time.Minute, time.Minute, 3},
		{"silence_watchdog", 10 * time.Millisecond, 1250 * time.Millisecond, 500 * time.Millisecond, 2},
		{"progress_digest", time.Minute, 0, time.Minute, 20},
		{"log", 0, 0, 0, 0},
	}
	if !c.skillsEnabled() || len(c.Skills.Entries) != len(want) {
		t.Fatalf("unexpected skills: %+v", c.Skills.Entries)
	}
	for i, w := range want {
		s := c.Skills.Entries[i]
		if s.Builtin != w.builtin || s.Interval != w.interval || s.Threshold != w.threshold || s.Cooldown != w.cooldown || s.MaxActions != w.maxActions {
			t.Errorf("skill %d: got %+v, want %+v", i, s, w)
		}
	}
}

func TestRuntimeConfigValidation(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{`{"agent":["test"],"skills":{}}`, "skills must be an array"},
		{`{"agent":["test"],"skills":[null]}`, "skills[0] must be an object"},
		{`{"agent":["test"],"skills":[{"name":"../x","builtin":"log"}]}`, "skills[0].name must match"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"log"},{"name":"a","builtin":"log"}]}`, "duplicated"},
		{`{"agent":["test"],"skills":[{"name":"agent-1","builtin":"log"}]}`, "must not imitate"},
		{`{"agent":["test"],"skills":[{"name":"system","builtin":"log"}]}`, "must not imitate"},
		{`{"agent":["test"],"hooks":[{"name":"Audit","command":["x"]}]}`, "name must match"},
		{`{"agent":["test"],"skills":[{"name":"shared","builtin":"log"}],"hooks":[{"name":"shared","command":["x"]}]}`, "duplicated"},
		{`{"agent":["test"],"skills":[{"name":"a"}]}`, "requires command or builtin"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"log","command":["x"]}]}`, "either command or builtin"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"nope"}]}`, "builtin must be"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"log","extra":1}]}`, "unsupported field skills[0].extra"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"log","events":["nope"]}]}`, "invalid event kind"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"log","intervalSeconds":-1}]}`, "intervalSeconds must be a number"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"deadline"},{"name":"b","builtin":"deadline"}]}`, "builtin \"deadline\" is duplicated"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"publish_nudge","events":["turn"]}]}`, "events cannot override liveness skill triggers"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"progress_digest","intervalSeconds":0}]}`, "intervalSeconds must be a number"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"publish_nudge","intervalSeconds":1}]}`, "intervalSeconds must be a number"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"idle_watchdog","thresholdSeconds":0}]}`, "thresholdSeconds must be a number"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"progress_digest","thresholdSeconds":10}]}`, "thresholdSeconds is only supported"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"silence_watchdog","cooldownSeconds":-1}]}`, "cooldownSeconds must be a number"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"publish_nudge","maxActions":0}]}`, "maxActions must be an integer"},
		{`{"agent":["test"],"skills":[{"name":"a","builtin":"log","cooldownSeconds":1}]}`, "cooldownSeconds is only supported"},
		{`{"agent":["test"],"skills":[{"name":"a","command":["x"],"maxActions":1}]}`, "maxActions is only supported"},
		{`{"agent":["test"],"skills":[{"name":"a","command":[]}]}`, "nonempty command array"},
		{`{"agent":["test"],"skills":[{"name":"a","command":[""]}]}`, "empty program"},
		{`{"agent":["test"],"skills":[{"name":"a","command":["x","\u0000"]}]}`, "without NUL"},
		{`{"agent":["test"],"hooks":[{"name":"h"}]}`, "hooks[0].command is required"},
		{`{"agent":["test"],"hooks":{}}`, "hooks must be an array"},
		{`{"agent":["test"],"hooks":[{"name":"h","command":["x"],"extra":true}]}`, "unsupported field hooks[0].extra"},
		{`{"agent":["test"],"budget":[]}`, "budget must be an object"},
		{`{"agent":["test"],"budget":{"maxActions":0}}`, "budget.maxActions must be an integer"},
		{`{"agent":["test"],"budget":{"maxHookRuns":1.5}}`, "budget.maxHookRuns must be an integer"},
		{`{"agent":["test"],"budget":{"maxOutputBytes":10}}`, "budget.maxOutputBytes must be an integer"},
		{`{"agent":["test"],"budget":{"unknown":1}}`, "unsupported budget field"},
		{`{"agent":["test"],"budget":{"maxTokens":-1}}`, "budget.maxTokens must be an integer"},
		{`{"agent":["test"],"budget":{"maxTokens":1.5}}`, "budget.maxTokens must be an integer"},
		{`{"agent":["test"],"budget":{"maxTokens":"10"}}`, "budget.maxTokens must be an integer"},
		{`{"agent":["test"],"budget":{"maxCostUsd":-1}}`, "budget.maxCostUsd must be a number"},
		{`{"agent":["test"],"budget":{"maxCostUsd":"2"}}`, "budget.maxCostUsd must be a number"},
		{`{"agent":["test"],"budget":{"warnAtPercent":101}}`, "budget.warnAtPercent must be a number"},
		{`{"agent":["test"],"budget":{"warnAtPercent":-1}}`, "budget.warnAtPercent must be a number"},
		{`{"agent":["test"],"budget":{"warnAtPercent":true}}`, "budget.warnAtPercent must be a number"},
		{`{"agent":["test"],"wake":"now"}`, "wake must be an object"},
		{`{"agent":["test"],"wake":{"tickerSeconds":0}}`, "wake.tickerSeconds must be a number"},
		{`{"agent":["test"],"wake":{"events":["bogus"]}}`, "invalid event kind"},
		{`{"agent":["test"],"wake":{"other":1}}`, "unsupported wake field"},
		{`{"agent":["test"],"wake":{"maxStaggerSeconds":-1}}`, "wake.maxStaggerSeconds must be a number from 0 to 86400"},
		{`{"agent":["test"],"wake":{"maxStaggerSeconds":86401}}`, "wake.maxStaggerSeconds must be a number from 0 to 86400"},
		{`{"agent":["test"],"wake":{"maxStaggerSeconds":"5"}}`, "wake.maxStaggerSeconds must be a number from 0 to 86400"},
		{`{"agent":["test"],"wake":{"rampAgentThreshold":0}}`, "wake.rampAgentThreshold must be an integer from 1 to 256"},
		{`{"agent":["test"],"wake":{"rampAgentThreshold":257}}`, "wake.rampAgentThreshold must be an integer from 1 to 256"},
		{`{"agent":["test"],"wake":{"rampAgentThreshold":1.5}}`, "wake.rampAgentThreshold must be an integer from 1 to 256"},
		{`{"agent":["test"],"wake":{"backoffSeconds":-0.1}}`, "wake.backoffSeconds must be a number from 0 to 86400"},
		{`{"agent":["test"],"wake":{"backoffSeconds":86401}}`, "wake.backoffSeconds must be a number from 0 to 86400"},
		{`{"agent":["test"],"wake":{"backoffSeconds":true}}`, "wake.backoffSeconds must be a number from 0 to 86400"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			if _, err := parseConfig([]byte(tc.input)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("parseConfig(%s): got %v, want %s", tc.input, err, tc.want)
			}
		})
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
	want := []string{"pi", "--print", "--no-session", "--no-approve", "--model", "opencode-go/deepseek-v4.1-flash", "--thinking", "high", "--mode", "json", "--", "{prompt}"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("unexpected inherited Pi args:\n got %q\nwant %q", got, want)
	}
	explicit := []string{"pi", "--model", "other/model", "--thinking", "low", "--", "{prompt}"}
	if got := inheritPiAgentDefaults(explicit, get); strings.Join(got, "\x00") != "pi\x00--model\x00other/model\x00--thinking\x00low\x00--mode\x00json\x00--\x00{prompt}" {
		t.Fatalf("explicit Pi model/thinking changed or JSON mode missing: %q", got)
	}
	nonPi := []string{"my-agent", "--print", "--", "{prompt}"}
	if got := inheritPiAgentDefaults(nonPi, get); strings.Join(got, "\x00") != strings.Join(nonPi, "\x00") {
		t.Fatalf("non-Pi agent changed: %q", got)
	}
	plain := []string{"pi", "--print", "--", "{prompt}"}
	if got := inheritPiAgentDefaults(plain, func(string) string { return "" }); strings.Join(got, "\x00") != "pi\x00--print\x00--mode\x00json\x00--\x00{prompt}" {
		t.Fatalf("empty session env should only select JSON usage mode: %q", got)
	}
	if got := inheritPiAgentDefaults([]string{"pi", "--mode", "text", "--print", "--", "{prompt}"}, func(string) string { return "" }); strings.Join(got, "\x00") != "pi\x00--mode\x00text\x00--print\x00--\x00{prompt}" {
		t.Fatalf("explicit Pi output mode changed: %q", got)
	}
	if got := inheritPiAgentDefaults([]string{"pi", "{prompt}"}, func(key string) string {
		if key == "PI_MODEL" {
			return "openai/gpt-5"
		}
		return ""
	}); strings.Join(got, "\x00") != "pi\x00--model\x00openai/gpt-5\x00--mode\x00json\x00{prompt}" {
		t.Fatalf("full model ID was modified or misplaced: %q", got)
	}
}

func TestRuntimeEventFiltersAcceptNamespacesAndExactTypes(t *testing.T) {
	c, err := parseConfig([]byte(`{"agent":["test"],"wake":{"events":["turn.finished","board"]},"hooks":[{"name":"h","command":["x"],"events":["retire.recorded","review"]}],"skills":[{"name":"s","builtin":"log","events":["message.sent"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Wake.Events) != 2 || c.Wake.Events[0] != "turn.finished" || c.Wake.Events[1] != "board" {
		t.Fatalf("wake.events = %+v", c.Wake.Events)
	}
	if len(c.Hooks) != 1 || len(c.Hooks[0].Events) != 2 || c.Hooks[0].Events[0] != "retire.recorded" {
		t.Fatalf("hook events = %+v", c.Hooks)
	}
	if len(c.Skills.Entries) != 1 || len(c.Skills.Entries[0].Events) != 1 || c.Skills.Entries[0].Events[0] != "message.sent" {
		t.Fatalf("skill events = %+v", c.Skills.Entries)
	}
	for _, bad := range []string{
		`{"agent":["test"],"hooks":[{"name":"h","command":["x"],"events":["action.applied"]}]}`,
		`{"agent":["test"],"hooks":[{"name":"h","command":["x"],"events":["hook.completed"]}]}`,
		`{"agent":["test"],"hooks":[{"name":"h","command":["x"],"events":["skill.foo"]}]}`,
		`{"agent":["test"],"hooks":[{"name":"h","command":["x"],"events":["nope"]}]}`,
		`{"agent":["test"],"wake":{"events":["run.finished.extra"]}}`,
	} {
		if _, err := parseConfig([]byte(bad)); err == nil || !strings.Contains(err.Error(), "invalid event kind") {
			t.Fatalf("parseConfig(%s) = %v, want invalid event kind", bad, err)
		}
	}
}
