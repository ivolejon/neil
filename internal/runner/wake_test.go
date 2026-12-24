package runner

import (
	"math"
	"testing"
	"time"
)

func TestWakeRampDelayThresholdBoundaries(t *testing.T) {
	const maxStagger = 120 * time.Second
	for _, tc := range []struct {
		name       string
		maxStagger time.Duration
		threshold  int
		active     int
		maxAgents  int
		want       time.Duration
	}{
		{"small team at threshold", maxStagger, 16, 16, 32, 0},
		{"small team below threshold", maxStagger, 16, 4, 32, 0},
		{"small team default threshold", maxStagger, 16, 8, 10, 0},
		{"single active", maxStagger, 1, 1, 10, 0},
		{"zero stagger", 0, 4, 8, 16, 0},
		{"negative stagger", -time.Second, 4, 8, 16, 0},
		{"threshold below one", maxStagger, 0, 8, 16, 0},
		{"negative threshold", maxStagger, -2, 8, 16, 0},
		{"one over threshold", maxStagger, 4, 5, 10, maxStagger / 6},
		{"maxAgents equals threshold", maxStagger, 8, 9, 8, maxStagger},
		{"maxAgents below threshold", maxStagger, 8, 9, 4, maxStagger},
		{"active at maxAgents", maxStagger, 4, 10, 10, maxStagger},
		{"active above maxAgents clamped", maxStagger, 4, 20, 10, maxStagger},
		{"single step span", maxStagger, 4, 5, 5, maxStagger},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := wakeRampDelay(tc.maxStagger, tc.threshold, tc.active, tc.maxAgents)
			if got != tc.want {
				t.Fatalf("wakeRampDelay(%v, %d, %d, %d) = %v, want %v",
					tc.maxStagger, tc.threshold, tc.active, tc.maxAgents, got, tc.want)
			}
		})
	}
}

func TestWakeRampDelayMonotonicAndCapped(t *testing.T) {
	const (
		maxStagger = 120 * time.Second
		threshold  = 4
		maxAgents  = 20
	)
	var previous time.Duration
	for active := 0; active <= maxAgents+4; active++ {
		got := wakeRampDelay(maxStagger, threshold, active, maxAgents)
		if got < previous {
			t.Fatalf("delay decreased at active=%d: %v < %v", active, got, previous)
		}
		if got > maxStagger {
			t.Fatalf("delay at active=%d exceeds maxStagger: %v", active, got)
		}
		if active <= threshold && got != 0 {
			t.Fatalf("small team active=%d got delay %v, want 0", active, got)
		}
		previous = got
	}
	if got := wakeRampDelay(maxStagger, threshold, maxAgents, maxAgents); got != maxStagger {
		t.Fatalf("delay at maxAgents = %v, want %v", got, maxStagger)
	}
}

func TestWakeBackoffDelayAttempts(t *testing.T) {
	base := 15 * time.Second
	want := []time.Duration{
		15 * time.Second,
		30 * time.Second,
		60 * time.Second,
		120 * time.Second,
		120 * time.Second,
		120 * time.Second,
	}
	for attempt := 1; attempt <= len(want); attempt++ {
		if got := wakeBackoffDelay(base, attempt); got != want[attempt-1] {
			t.Fatalf("attempt %d = %v, want %v", attempt, got, want[attempt-1])
		}
	}
	// Attempts beyond the cap stay capped.
	for _, attempt := range []int{7, 8, 16, 100} {
		if got := wakeBackoffDelay(base, attempt); got != 8*base {
			t.Fatalf("attempt %d = %v, want cap %v", attempt, got, 8*base)
		}
	}
}

func TestWakeBackoffDelayEdgeCases(t *testing.T) {
	if got := wakeBackoffDelay(0, 1); got != 0 {
		t.Fatalf("zero base = %v, want 0", got)
	}
	if got := wakeBackoffDelay(-time.Second, 3); got != 0 {
		t.Fatalf("negative base = %v, want 0", got)
	}
	if got := wakeBackoffDelay(time.Second, 0); got != time.Second {
		t.Fatalf("attempt 0 = %v, want base", got)
	}
	if got := wakeBackoffDelay(time.Second, -2); got != time.Second {
		t.Fatalf("negative attempt = %v, want base", got)
	}
	// Very large bases must saturate rather than overflow negative.
	for _, attempt := range []int{1, 2, 3, 4, 100} {
		if got := wakeBackoffDelay(time.Duration(math.MaxInt64), attempt); got <= 0 {
			t.Fatalf("max base attempt %d overflowed: %v", attempt, got)
		}
	}
	if got := wakeBackoffDelay(time.Duration(math.MaxInt64/2+1), 2); got != time.Duration(math.MaxInt64) {
		t.Fatalf("near-max base attempt 2 = %v, want saturation", got)
	}
}

func TestWakeRateLimited(t *testing.T) {
	limited := []string{
		"429",
		"HTTP 429 Too Many Requests",
		"error 429: slow down",
		"429\n",
		"Too Many Requests",
		"rate limit exceeded",
		"RATE-LIMIT hit",
		"rate_limit",
		"ratelimit",
		"RESOURCE_EXHAUSTED",
		"Quota Exceeded for project",
		"server overloaded",
	}
	for _, sample := range limited {
		if !wakeRateLimited(sample) {
			t.Errorf("wakeRateLimited(%q) = false, want true", sample)
		}
	}
	notLimited := []string{
		"",
		"turn completed successfully",
		"exited with 1",
		"error code 4290",
		"request 1429 failed",
		"4290 tokens used",
		"completed in 429ms",
		"port 2429 closed",
		"resource exhausted",
	}
	for _, sample := range notLimited {
		if wakeRateLimited(sample) {
			t.Errorf("wakeRateLimited(%q) = true, want false", sample)
		}
	}
}
