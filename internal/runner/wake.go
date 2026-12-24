package runner

import (
	"math"
	"regexp"
	"strings"
	"time"
)

// maxWakeRetryAttempts is the total number of adapter attempts per turn when
// wake backoff is configured.
const maxWakeRetryAttempts = 4

var wakeRateLimit429 = regexp.MustCompile(`\b429\b`)

// wakeRampDelay returns the progressive start delay for a launch when the
// number of active agents exceeds threshold. Small teams (active <= threshold)
// are never delayed. The delay grows linearly up to maxStagger as active
// approaches maxAgents.
func wakeRampDelay(maxStagger time.Duration, threshold, active, maxAgents int) time.Duration {
	if maxStagger <= 0 || threshold < 1 || active <= threshold {
		return 0
	}
	span := maxAgents - threshold
	if span <= 0 {
		return maxStagger
	}
	excess := active - threshold
	if excess < 0 {
		excess = 0
	} else if excess > span {
		excess = span
	}
	return maxStagger * time.Duration(excess) / time.Duration(span)
}

// wakeBackoffDelay returns the exponential backoff delay for the given
// 1-based attempt, capped at 8x base without overflowing time.Duration.
func wakeBackoffDelay(base time.Duration, attempt int) time.Duration {
	if base <= 0 {
		return 0
	}
	if attempt <= 1 {
		return base
	}
	capDelay := base
	for i := 0; i < 3; i++ {
		if capDelay > math.MaxInt64/2 {
			capDelay = math.MaxInt64
			break
		}
		capDelay *= 2
	}
	delay := base
	for i := 0; i < attempt-1; i++ {
		if delay >= capDelay || delay > math.MaxInt64/2 {
			return capDelay
		}
		delay *= 2
	}
	if delay > capDelay {
		return capDelay
	}
	return delay
}

// wakeRateLimited reports whether adapter output signals a rate limit or
// transient overload (HTTP 429, quota/rate-limit messages).
func wakeRateLimited(output string) bool {
	lower := strings.ToLower(output)
	if wakeRateLimit429.MatchString(lower) {
		return true
	}
	for _, needle := range []string{
		"too many requests",
		"rate limit",
		"rate-limit",
		"rate_limit",
		"ratelimit",
		"resource_exhausted",
		"quota exceeded",
		"overloaded",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}
