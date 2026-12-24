package runner

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ivolejon/neil/internal/integration"
	"github.com/ivolejon/neil/internal/store"
)

func TestLivenessCooldownAndCap(t *testing.T) {
	dir := t.TempDir()
	if _, err := store.EnsureSharedLayout(dir); err != nil {
		t.Fatal(err)
	}
	rt := skillRuntime{c: config{Budget: defaultBudgetConfig()}, dir: dir}
	quiet := skillSubscriber{builtin: "silence_watchdog", livenessCooldown: time.Second, livenessMaxActions: 2}
	idle := skillSubscriber{builtin: "idle_watchdog", livenessCooldown: time.Second, livenessMaxActions: 2}
	start := time.Now()
	for _, tc := range []struct {
		sub    *skillSubscriber
		target string
		wait   time.Duration
		want   bool
	}{
		{&quiet, "agent-1", 0, true},
		{&quiet, "agent-1", time.Second - 1, false},
		{&quiet, "agent-2", 0, true}, // Another target has its own cooldown.
		{&quiet, "agent-1", time.Second, true},
		{&quiet, "agent-1", time.Hour, false}, // The run cap does not reset.
		{&idle, "agent-1", time.Hour, true},   // Another skill has its own cap.
	} {
		principal, err := store.SkillPrincipal(tc.sub.builtin)
		if err != nil {
			t.Fatal(err)
		}
		if got := rt.livenessNote(principal, tc.sub, tc.target, "Liveness test", "", start.Add(tc.wait)); got != tc.want {
			t.Errorf("%s/%s at %s: applied=%v, want %v", tc.sub.builtin, tc.target, tc.wait, got, tc.want)
		}
	}
	for _, tc := range []struct {
		id   string
		wake bool
	}{{"agent-1", true}, {"agent-2", false}, {"agent-3", false}} {
		wake, err := store.HasUnread(dir, tc.id, tc.id)
		if err != nil || wake != tc.wake {
			t.Errorf("%s: wake=%v, want %v, err=%v", tc.id, wake, tc.wake, err)
		}
		snapshot, err := store.SnapshotForSlot(dir, tc.id, tc.id, false)
		if err != nil || len(snapshot.Board) != 4 {
			t.Errorf("%s: board shows %d liveness notes, want all 4; err=%v", tc.id, len(snapshot.Board), err)
		}
	}
}

func TestLivenessSilenceThresholdAndActivity(t *testing.T) {
	base := time.Unix(12345, 0)
	turn := &runningTurn{started: base, logDir: t.TempDir()}
	stdout := filepath.Join(turn.logDir, "stdout.txt")
	writeOutput := func(text string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(stdout, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(stdout, at, at); err != nil {
			t.Fatal(err)
		}
	}
	now := base.Add(2 * time.Second)
	threshold := 2 * time.Second
	writeOutput("", now)
	if !pastThreshold(now, latestTurnActivity(turn, time.Time{}), threshold) || pastThreshold(now.Add(-time.Nanosecond), base, threshold) {
		t.Fatal("the threshold must be inclusive and empty logs are not activity")
	}
	writeOutput("new output", base.Add(time.Second))
	if pastThreshold(now, latestTurnActivity(turn, time.Time{}), threshold) {
		t.Fatal("adapter output should reset silence")
	}
	later := now.Add(time.Second)
	if !pastThreshold(later, latestTurnActivity(turn, time.Time{}), threshold) || pastThreshold(later, latestTurnActivity(turn, now), threshold) {
		t.Fatal("an agent event should reset silence again")
	}
}

func TestLivenessIdleReviewEligibility(t *testing.T) {
	open := []integration.OpenRequest{{ID: "R1", AuthorAccount: "agent-1", AuthorSlot: "agent-1"}}
	if reason := idleReason("agent-1", nil, open); reason != "" {
		t.Errorf("author should not review their own branch: %q", reason)
	}
	if reason := idleReason("agent-2", nil, open); reason == "" {
		t.Error("an idle peer can review the request")
	}
}
