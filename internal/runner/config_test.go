package runner

import (
	"strings"
	"testing"
	"time"
)

func TestConfigValidation(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{`{"roles":null}`, "roles is no longer supported"},
		{`{"workers":2,"agent":["test"],"maxAgents":1}`, "maxAgents must be an integer from workers"},
		{`{"workers":1.1,"agent":["test"]}`, "workers must be an integer"},
		{`{"workers":1,"agent":["test",null]}`, "agent must be a command"},
		{`{"workers":1,"agent":["test","\u0000"]}`, "agent must be a command"},
		{`{"workers":1,"agent":["{prompt}"]}`, "agent must be a command"},
		{`{"workers":1,"agent":["test"],"timeoutSeconds":0}`, "timeoutSeconds must be an integer"},
		{`{"workers":1,"agent":["test"],"maxTurnsPerSlot":1001}`, "maxTurnsPerSlot must be an integer"},
		{`{"workers":1,"agent":["test"],"runTimeoutSeconds":86401}`, "runTimeoutSeconds must be an integer"},
		{`{"workers":1,"agent":["test"],"wakeStaggerSeconds":-1}`, "wakeStaggerSeconds must be a number"},
		{`{"workers":1,"agent":["test"],"claimTtlSeconds":0}`, "claimTtlSeconds must be an integer"},
		{`{"workers":1,"agent":["test"],"checks":false}`, "checks must be a string"},
		{`{"workers":1,"agent":["test"],"peerReview":"false"}`, "peerReview must be a boolean"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			if _, err := parseConfig([]byte(tc.input)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("parseConfig(%s): got %v, want %s", tc.input, err, tc.want)
			}
		})
	}
}

func TestConfigDefaults(t *testing.T) {
	c, err := parseConfig([]byte(`{"workers":2e0,"agent":["test"],"wakeStaggerSeconds":0.125,"peerReview":null}`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Workers != 2 || !c.PeerReview || c.Timeout != 300*time.Second || c.MaxTurns != 4 || c.MaxAgents != 8 || c.RunTimeout != time.Hour || c.ClaimTTL != 3600 || c.WakeStagger != 125*time.Millisecond || c.Checks != "" {
		t.Fatalf("unexpected config defaults: %+v", c)
	}
}
