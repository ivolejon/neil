package store

import (
	"testing"
	"time"
)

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
