package store

import (
	"testing"
	"time"
)

func TestReviewOnlyOnboardingDoesNotWakeIdlePeers(t *testing.T) {
	dir := fixture(t)
	if err := OnboardAgent(dir, "agent-1"); err != nil {
		t.Fatal(err)
	}
	if err := OnboardAgentWithOptions(dir, "agent-2", OnboardOptions{
		ReviewOnly: true, ReviewRequestID: "R1", ReviewBranch: "agent-1/work", ReviewHead: "abc",
	}); err != nil {
		t.Fatal(err)
	}
	unread, err := HasUnread(dir, "agent-1", "agent-1")
	if err != nil {
		t.Fatal(err)
	}
	if unread {
		t.Fatal("review-only onboarding woke an idle ordinary agent")
	}
	if err := OnboardAgent(dir, "agent-3"); err != nil {
		t.Fatal(err)
	}
	unread, err = HasUnread(dir, "agent-1", "agent-1")
	if err != nil {
		t.Fatal(err)
	}
	if !unread {
		t.Fatal("ordinary onboarding did not wake an idle peer")
	}
}

func TestOpenClaims(t *testing.T) {
	now := time.Now()
	expires := now.Add(time.Hour).Format(time.RFC3339Nano)
	entries := []Note{
		{Type: "CLAIM", Label: "G1", Account: "agent-1", DelegationID: "done", ExpiresAt: expires, Text: "same gist"},
		{Type: "CLAIM", Label: "G2", Account: "agent-1", DelegationID: "open", ExpiresAt: expires, Text: "same gist"},
		{Type: "CLAIM", Label: "G3", Account: "agent-2", DelegationID: "done", ExpiresAt: expires, Text: "same gist"},
		{Type: "CLAIM", Label: "G4", Account: "agent-2", DelegationID: "expired", ExpiresAt: now.Format(time.RFC3339Nano)},
		{Type: "PATCH_SUMMARY", Account: "agent-1", DelegationID: "done"},
		{Type: "CLAIM", Label: "G6", Account: "agent-1", DelegationID: "open", ExpiresAt: expires},
		{Type: "FAIL", Account: "agent-1", DelegationID: "open"},
	}
	claims := OpenClaims(entries, now)
	if len(claims) != 2 || claims[0].Label != "G6" || claims[1].Label != "G3" {
		t.Fatalf("got claims %+v, want G6 and G3", claims)
	}
}
