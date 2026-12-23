package store

import (
	"strings"
	"testing"
)

func TestMessageDeliveriesAndExplicitAcks(t *testing.T) {
	dir := fixture(t)
	for _, id := range []string{"agent-1", "agent-2", "agent-3"} {
		if err := OnboardAgent(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	direct, err := AppendAgentMessage(dir, "agent-1", "agent-2", "direct hello")
	if err != nil {
		t.Fatal(err)
	}
	team, err := AppendAgentMessage(dir, "agent-1", "team", "team hello")
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordMessageDeliveries(dir, "agent-2", []Message{direct, direct, {ID: ""}, team}); err != nil {
		t.Fatal(err)
	}
	if err := RecordMessageDeliveries(dir, "agent-2", []Message{direct, team}); err != nil {
		t.Fatal(err)
	}
	deliveries, err := ReadMessageDeliveries(dir)
	if err != nil || len(deliveries) != 2 || deliveries[0].MessageID != direct.ID || deliveries[1].MessageID != team.ID || deliveries[0].Account != "agent-2" || deliveries[0].CreatedAt == "" {
		t.Fatalf("unexpected deliveries: %+v, %v", deliveries, err)
	}
	if _, _, err := AckMessage(dir, "agent-1", direct.ID); err == nil || !strings.Contains(err.Error(), "your own message") {
		t.Fatalf("author acknowledged own message: %v", err)
	}
	if _, _, err := AckMessage(dir, "agent-3", direct.ID); err == nil || !strings.Contains(err.Error(), "addressed to agent-2") {
		t.Fatalf("unrelated agent acknowledged direct message: %v", err)
	}
	if _, _, err := AckMessage(dir, "agent-2", "M99"); err == nil || !strings.Contains(err.Error(), "unknown message") {
		t.Fatalf("acknowledged unknown message: %v", err)
	}
	ack, already, err := AckMessage(dir, "agent-2", direct.ID)
	if err != nil || already || ack.MessageID != direct.ID || ack.Account != "agent-2" || ack.CreatedAt == "" {
		t.Fatalf("unexpected ack: %+v, %v, %v", ack, already, err)
	}
	again, already, err := AckMessage(dir, "agent-2", direct.ID)
	if err != nil || !already || again != ack {
		t.Fatalf("idempotent ack mismatch: %+v, %v, %v", again, already, err)
	}
	if _, already, err := AckMessage(dir, "agent-2", team.ID); err != nil || already {
		t.Fatalf("team ack failed: %v", err)
	}
	acks, err := ReadMessageAcks(dir)
	if err != nil || len(acks) != 2 || acks[1].MessageID != team.ID || acks[1].Account != "agent-2" {
		t.Fatalf("unexpected ack log: %+v, %v", acks, err)
	}
	if _, _, err := RetireIdentity(dir, "agent-2", "agent-2", "done"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := AckMessage(dir, "agent-2", team.ID); err == nil || !strings.Contains(err.Error(), "has retired") {
		t.Fatalf("retired agent acknowledged a message: %v", err)
	}
}
