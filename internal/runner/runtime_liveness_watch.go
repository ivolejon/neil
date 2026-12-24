package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ivolejon/neil/internal/integration"
	"github.com/ivolejon/neil/internal/store"
)

type livenessRecord struct {
	last  time.Time
	count int
}

func (r livenessRecord) allows(now time.Time, cooldown time.Duration, maxActions int) bool {
	return r.count < maxActions && (r.count == 0 || now.Sub(r.last) >= cooldown)
}

// livenessNote records one validated board action. Informational skills cannot
// wake turns; only the idle watchdog can wake its specific recipient through
// the existing scheduler. An empty target applies limits to the whole run.
func (rt *skillRuntime) livenessNote(principal store.Principal, sub *skillSubscriber, target, text, detail string, now time.Time) bool {
	r := sub.livenessRecords[target]
	if !r.allows(now, sub.livenessCooldown, sub.livenessMaxActions) || rt.actionsApplied >= rt.c.Budget.MaxActions {
		return false
	}
	wake := store.NoBoardWake
	if sub.builtin == "idle_watchdog" && store.ValidAgentID(target) {
		wake = target
	}
	if sub.livenessRecords == nil {
		sub.livenessRecords = make(map[string]livenessRecord)
	}
	// Rate limit attempts too, so a failed board write cannot spam the event
	// log with action rejections on each scheduler tick.
	sub.livenessRecords[target] = livenessRecord{last: now, count: r.count + 1}
	return rt.applyActionWithWake(principal, store.Action{
		Action: "board_note", NoteType: "OBSERVED", Text: text, Detail: detail,
	}, wake)
}

func (rt *skillRuntime) runWatchdog(principal store.Principal, sub *skillSubscriber, events []store.Event, now time.Time) error {
	records, err := store.ReadIdentities(rt.dir)
	if err != nil {
		return fmt.Errorf("read identities: %w", err)
	}
	active := store.LatestIdentityRecords(records)
	ids := make([]string, 0, len(active))
	for id, identity := range active {
		if store.ValidAgentID(id) && identity.Account == id && identity.Status == "active" {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	if sub.builtin == "silence_watchdog" {
		rt.watchSilence(principal, sub, events, ids, now)
		return nil
	}

	entries, err := store.ReadJSONL[store.Note](store.RunPaths(rt.dir).Board)
	if err != nil {
		return fmt.Errorf("read claims: %w", err)
	}
	claims := make(map[string]store.Note)
	for _, n := range store.OpenClaims(entries, now) {
		claims[n.Account] = n
	}
	open, err := integration.OpenRequests(rt.dir)
	if err != nil {
		return fmt.Errorf("read open reviews: %w", err)
	}
	turnEvents := latestAgentEvents(events, func(e store.Event) bool {
		return e.Type == "turn.started" || e.Type == "turn.finished"
	})
	for _, id := range ids {
		last := turnEvents[id]
		if active[id].ReviewOnly || last.Type != "turn.finished" || rt.turns.current(id) != nil || !pastThreshold(now, eventTime(last), sub.livenessThreshold) {
			continue
		}
		reason := idleReason(id, claims, open)
		if reason != "" {
			rt.livenessNote(principal, sub, id, fmt.Sprintf("%s is idle: %s", id, reason),
				fmt.Sprintf("No turn for at least %s while work remains. Check the board and review list.", sub.livenessThreshold), now)
		}
	}
	return nil
}

func idleReason(id string, claims map[string]store.Note, open []integration.OpenRequest) string {
	if claim, ok := claims[id]; ok {
		return "open claim " + claim.Label
	}
	for _, req := range open {
		if req.AuthorAccount != id && req.AuthorSlot != id {
			return "review " + req.ID + " needs a reviewer"
		}
	}
	return ""
}

func (rt *skillRuntime) watchSilence(principal store.Principal, sub *skillSubscriber, events []store.Event, ids []string, now time.Time) {
	lastEvents := latestAgentEvents(events, func(store.Event) bool { return true })
	for _, id := range ids {
		turn := rt.turns.current(id)
		if turn == nil || !sub.livenessRecords[id].allows(now, sub.livenessCooldown, sub.livenessMaxActions) {
			continue
		}
		last := latestTurnActivity(turn, eventTime(lastEvents[id]))
		if pastThreshold(now, last, sub.livenessThreshold) && rt.turns.current(id) == turn {
			rt.livenessNote(principal, sub, id, fmt.Sprintf("%s has been silent for %s during its turn", id, sub.livenessThreshold),
				"No adapter output or agent events were observed during this interval; check whether the turn is stuck.", now)
		}
	}
}

func latestTurnActivity(turn *runningTurn, lastEvent time.Time) time.Time {
	last := turn.started
	if lastEvent.After(last) {
		last = lastEvent
	}
	// Adapter output is already captured to files. Inspect only metadata, so
	// the watchdog never copies agent output or changes adapter buffering.
	for _, name := range []string{"stdout.txt", "stderr.txt"} {
		if info, err := os.Stat(filepath.Join(turn.logDir, name)); err == nil && info.Size() > 0 && info.ModTime().After(last) {
			last = info.ModTime()
		}
	}
	return last
}

func pastThreshold(now, since time.Time, threshold time.Duration) bool {
	return !since.IsZero() && now.Sub(since) >= threshold
}

func latestAgentEvents(events []store.Event, include func(store.Event) bool) map[string]store.Event {
	last := make(map[string]store.Event)
	for _, e := range events {
		if e.Actor.Kind == "agent" && include(e) {
			last[e.Actor.ID] = e
		}
	}
	return last
}

func eventTime(e store.Event) time.Time {
	at, _ := time.Parse(time.RFC3339Nano, e.At)
	return at
}
