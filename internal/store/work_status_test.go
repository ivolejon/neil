package store

import (
	"testing"
	"time"
)

func TestActiveWorkStatusOrdersClaimsAndLatestInventories(t *testing.T) {
	dir := fixture(t)
	for _, id := range []string{"agent-1", "agent-2", "agent-3"} {
		if err := OnboardAgent(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	addNote(t, dir, Note{Type: "INVENTORY", Text: "old inventory", Slot: "agent-1", Account: "agent-1"})
	addNote(t, dir, Note{Type: "INVENTORY", Text: "agent-1 latest", Slot: "agent-1", Account: "agent-1"})
	addNote(t, dir, Note{Type: "CLAIM", Text: "parser claim", Slot: "agent-2", Account: "agent-2"})
	addNote(t, dir, Note{Type: "CLAIM", Text: "renderer claim", Slot: "agent-1", Account: "agent-1"})
	if _, _, err := RetireIdentity(dir, "agent-3", "agent-3", "done"); err != nil {
		t.Fatal(err)
	}
	addNote(t, dir, Note{Type: "INVENTORY", Text: "retired inventory", Slot: "agent-3", Account: "agent-3"})

	claims, err := ActiveClaimNotes(dir, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(claims) != 2 || claims[0].Account != "agent-1" || claims[0].Text != "renderer claim" ||
		claims[1].Account != "agent-2" || claims[1].Text != "parser claim" {
		t.Fatalf("active claims = %+v", claims)
	}
	inventories, err := ActiveWorkInventories(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(inventories) != 1 || inventories[0].Account != "agent-1" || inventories[0].Text != "agent-1 latest" {
		t.Fatalf("active inventories = %+v", inventories)
	}
}
