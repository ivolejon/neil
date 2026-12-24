package dashboard

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

type rawStoredEvent struct {
	Seq     int             `json:"seq"`
	At      time.Time       `json:"at"`
	Actor   rawEventActor   `json:"actor"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

type rawEventActor struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

var (
	runtimeEventType = regexp.MustCompile(`^(skill|hook|action)\.[a-z][a-z0-9_]{0,59}$`)
	runtimeActorID   = regexp.MustCompile(`^(agent-[1-9][0-9]*|skill:[a-z0-9][a-z0-9._-]{0,31}|system)$`)
)

// collectRuntimeEvents projects a bounded whitelist of skill, hook and action
// events from shared/events.jsonl. Board, message, review, recruit and run
// events already have richer first-class projections and are not duplicated.
// Only known scalar metadata fields are copied; payload text, diffs, prompts
// and arbitrary unknown keys never enter the snapshot.
func (r runFiles) collectRuntimeEvents(s *snapshot) error {
	return readLog(r, "events.jsonl", func(raw rawStoredEvent) {
		if event, ok := projectRuntimeEvent(raw); ok {
			s.Events = append(s.Events, event)
		}
	})
}

func projectRuntimeEvent(raw rawStoredEvent) (event, bool) {
	if raw.At.IsZero() || !runtimeEventType.MatchString(raw.Type) {
		return event{}, false
	}
	actor := "system"
	if runtimeActorID.MatchString(raw.Actor.ID) {
		actor = raw.Actor.ID
	}
	namespace, _, _ := strings.Cut(raw.Type, ".")
	kind := namespace
	if kind == "hook" {
		kind = "skill"
	}
	payload := make(map[string]json.RawMessage)
	if len(raw.Payload) > 0 {
		_ = json.Unmarshal(raw.Payload, &payload)
	}
	field := func(key string) string { return jsonStringField(payload, key) }
	var label string
	var parts []string
	switch raw.Type {
	case "skill.started":
		label = "Skill started"
		parts = appendField(parts, "skill", field("skill"))
		parts = appendField(parts, "role", field("role"))
		parts = appendField(parts, "agent", field("agent"))
	case "skill.finished":
		label = "Skill finished"
		parts = appendField(parts, "skill", field("skill"))
		parts = appendField(parts, "role", field("role"))
		parts = appendField(parts, "agent", field("agent"))
		parts = appendField(parts, "turns", field("turns"))
	case "skill.failed":
		label = "Skill failed"
		parts = appendField(parts, "skill", field("skill"))
		parts = appendField(parts, "role", field("role"))
		parts = appendField(parts, "agent", field("agent"))
		parts = appendField(parts, "reason", field("reason"))
	case "skill.skipped":
		label = "Skill skipped"
		parts = appendField(parts, "skill", field("skill"))
		parts = appendField(parts, "reason", field("reason"))
	case "skill.test_result":
		label = "Test result"
		parts = appendField(parts, "agent", field("agent"))
		parts = appendField(parts, "result", field("resultId"))
		parts = appendField(parts, "suite", field("suite"))
		parts = appendField(parts, "status", field("status"))
		parts = appendField(parts, "role", field("role"))
	case "hook.completed":
		label = "Hook completed"
		parts = appendField(parts, "hook", field("hook"))
		parts = appendField(parts, "events", field("events"))
		parts = appendField(parts, "actions", field("actions"))
	case "hook.failed":
		label = "Hook failed"
		parts = appendField(parts, "hook", field("hook"))
		parts = appendField(parts, "reason", field("reason"))
	case "action.applied":
		label = "Action applied"
		parts = appendField(parts, "action", field("action"))
		parts = appendField(parts, "target", field("target"))
	case "action.rejected":
		label = "Action rejected"
		parts = appendField(parts, "action", field("action"))
		parts = appendField(parts, "reason", field("reason"))
	default:
		// Only the explicit whitelist of known event types is projected.
		return event{}, false
	}
	return event{
		At: raw.At.UTC(), Slot: actor, Account: actor, Kind: kind, Label: label,
		Text: boundedTestText(strings.Join(parts, " · "), 400),
	}, true
}
