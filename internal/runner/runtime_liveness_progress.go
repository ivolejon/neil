package runner

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/ivolejon/neil/internal/integration"
	"github.com/ivolejon/neil/internal/store"
)

// progressLivenessState is owned by one subscriber on the skill loop. Its
// event cursor is separate from the filtered delivery cursor: publish_nudge
// must consider all board notes in a turn, not just subscribed event types.
type progressLivenessState struct {
	deadlineSent bool
	cursor       int
	turns        map[string]progressPublication
}

type progressPublication struct {
	turn      int
	published bool
}

func (s *progressLivenessState) run(builtin string, threshold time.Duration, dir string, deadline time.Time, events []store.Event, tick bool, now time.Time, note func(target, text, detail string)) error {
	switch builtin {
	case "deadline":
		if !tick || s.deadlineSent || deadline.IsZero() {
			return nil
		}
		remaining := deadline.Sub(now)
		if remaining <= 0 || remaining > threshold {
			return nil
		}
		s.deadlineSent = true
		seconds := (remaining-1)/time.Second + 1
		note("", fmt.Sprintf("Run deadline approaching: %ds left.", seconds),
			fmt.Sprintf("The run ends at %s. Prioritize pending verification, reviews, and handoffs.", deadline.UTC().Format(time.RFC3339)))
	case "publish_nudge":
		s.checkPublications(events, note)
	case "progress_digest":
		if !tick {
			return nil
		}
		digest, err := readProgressDigest(dir, events, now)
		if err != nil {
			return err
		}
		note("", fmt.Sprintf("Progress: %d claims, %d merges, %d active agents; risks: %d.",
			digest.claims, digest.merges, digest.activeAgents, digest.openReviews+digest.failedTurns),
			fmt.Sprintf("Risks: %d open reviews and %d failed turns. Claims counted while unexpired.", digest.openReviews, digest.failedTurns))
	}
	return nil
}

func (s *progressLivenessState) checkPublications(events []store.Event, note func(target, text, detail string)) {
	if s.turns == nil {
		s.turns = make(map[string]progressPublication)
	}
	for _, event := range events {
		if event.Seq <= s.cursor {
			continue
		}
		s.cursor = event.Seq
		if event.Actor.Kind != "agent" {
			continue
		}
		agent := event.Actor.ID
		turn, inTurn := s.turns[agent]
		switch event.Type {
		case "turn.started":
			if payload, ok := publicationTurn(event); ok {
				s.turns[agent] = progressPublication{turn: payload.Turn}
			}
		case "board.note":
			if inTurn {
				turn.published = true
				s.turns[agent] = turn
			}
		case "turn.finished":
			payload, ok := publicationTurn(event)
			if !ok || !inTurn || payload.Turn != turn.turn {
				continue
			}
			// Consume the finished turn even if the notification is suppressed
			// by cooldown. A later tick must not reissue it.
			delete(s.turns, agent)
			if payload.Status == "completed" && !turn.published {
				note(agent, fmt.Sprintf("%s finished turn %d without a board note.", agent, turn.turn),
					"Publish a finding, blocker, or progress update so the team can coordinate.")
			}
		}
	}
}

type publicationTurnPayload struct {
	Turn   int    `json:"turn"`
	Status string `json:"status"`
}

func publicationTurn(event store.Event) (publicationTurnPayload, bool) {
	var payload publicationTurnPayload
	err := json.Unmarshal(event.Payload, &payload)
	return payload, err == nil && payload.Turn > 0
}

type progressDigest struct {
	claims, merges, activeAgents, openReviews, failedTurns int
}

func readProgressDigest(dir string, events []store.Event, now time.Time) (progressDigest, error) {
	var digest progressDigest
	identities, err := store.ReadIdentities(dir)
	if err != nil {
		return digest, fmt.Errorf("read identities: %w", err)
	}
	for _, identity := range store.LatestIdentityRecords(identities) {
		if identity.Status == "active" {
			digest.activeAgents++
		}
	}
	entries, err := store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	if err != nil {
		return digest, fmt.Errorf("read board: %w", err)
	}
	for _, entry := range entries {
		if entry.Type != "CLAIM" {
			continue
		}
		expires, err := time.Parse(time.RFC3339Nano, entry.ExpiresAt)
		if entry.ExpiresAt == "" || (err == nil && expires.After(now)) {
			digest.claims++
		}
	}
	open, err := integration.OpenRequests(dir)
	if err != nil {
		return digest, fmt.Errorf("read open reviews: %w", err)
	}
	digest.openReviews = len(open)
	for _, event := range events {
		switch event.Type {
		case "merge.completed":
			digest.merges++
		case "turn.finished":
			if payload, ok := publicationTurn(event); ok && payload.Status == "failed" {
				digest.failedTurns++
			}
		}
	}
	return digest, nil
}
