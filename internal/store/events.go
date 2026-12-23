package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxEventPayloadBytes limits the encoded payload of one event. Events are a
// durable index of what happened, never a place to copy prompts, process
// output, or arbitrary files.
const MaxEventPayloadBytes = 2048

const maxEventPayloadKeys = 16
const maxEventPayloadStringBytes = 512
const eventTimeFormat = "2006-01-02T15:04:05.000Z"

// Actor identifies who caused an event. System and skill actors live in a
// separate namespace from agent-N identities, so a skill or hook can never
// present itself as a regular agent.
type Actor struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

var (
	eventTypePattern  = regexp.MustCompile(`^[a-z][a-z0-9]*\.[a-z][a-z0-9_]*$`)
	skillNamePattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
	payloadKeyPattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*$`)
)

var eventNamespaces = map[string]bool{
	"run": true, "turn": true, "board": true, "message": true,
	"review": true, "merge": true, "recruit": true, "retire": true,
	"action": true, "hook": true, "skill": true,
}

var forbiddenPayloadKeys = map[string]bool{
	"prompt": true, "prompts": true, "stdout": true, "stderr": true,
	"content": true, "contents": true, "file": true, "files": true,
	"filepath": true, "path": true, "paths": true, "data": true,
	"output": true, "outputs": true, "diff": true, "patch": true,
	"body": true, "text": true, "task": true, "detail": true,
	"details": true, "message": true, "messages": true, "log": true,
	"logs": true, "args": true, "env": true,
}

// SystemActor is the only system identity allowed in the event log.
func SystemActor() Actor { return Actor{Kind: "system", ID: "system"} }

// AgentActor builds an agent actor only for a canonical stable agent ID.
// Invalid IDs yield the zero Actor, which ValidateActor rejects.
func AgentActor(agentID string) Actor {
	if !ValidAgentID(agentID) {
		return Actor{}
	}
	return Actor{Kind: "agent", ID: agentID}
}

// SkillActor builds a skill identity in its own namespace. The name cannot
// begin with "agent-" and cannot be "system", so the resulting ID can never be
// mistaken for an ordinary agent.
func SkillActor(name string) (Actor, error) {
	if name == "system" || strings.HasPrefix(name, "agent-") || !skillNamePattern.MatchString(name) {
		return Actor{}, fmt.Errorf("invalid skill name %q", name)
	}
	return Actor{Kind: "skill", ID: "skill:" + name}, nil
}

// ValidateActor rejects malformed and cross-namespace identities.
func ValidateActor(a Actor) error {
	switch a.Kind {
	case "agent":
		if !ValidAgentID(a.ID) {
			return fmt.Errorf("agent actor requires a canonical agent-N identity")
		}
	case "system":
		if a.ID != "system" {
			return fmt.Errorf("system actor must use the canonical system identity")
		}
	case "skill":
		name, ok := strings.CutPrefix(a.ID, "skill:")
		if !ok {
			return fmt.Errorf("skill actor must use a skill: prefix")
		}
		if name == "system" || strings.HasPrefix(name, "agent-") || !skillNamePattern.MatchString(name) {
			return fmt.Errorf("skill actor has an invalid name")
		}
	default:
		return fmt.Errorf("unknown actor kind %q", a.Kind)
	}
	return nil
}

// ActorFromIdentity maps an existing record's slot/account pair to a canonical
// event actor. Legacy worker accounts are not representable and return false,
// which keeps old run formats readable without inventing new identities.
func ActorFromIdentity(slot, account string) (Actor, bool) {
	_ = slot
	if ValidAgentID(account) {
		return AgentActor(account), true
	}
	if account == "system" {
		return SystemActor(), true
	}
	if name, ok := strings.CutPrefix(account, "skill:"); ok {
		if actor, err := SkillActor(name); err == nil {
			return actor, true
		}
	}
	return Actor{}, false
}

// Event is one append-only record in shared/events.jsonl.
type Event struct {
	Seq     int             `json:"seq"`
	At      string          `json:"at"`
	Actor   Actor           `json:"actor"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// ValidEventType accepts the typed event format in a known namespace.
func ValidEventType(typ string) bool {
	if !eventTypePattern.MatchString(typ) {
		return false
	}
	namespace, _, _ := strings.Cut(typ, ".")
	return eventNamespaces[namespace]
}

// ValidEventFilter accepts either an exact event type or a bare namespace
// prefix used by config event filters.
func ValidEventFilter(filter string) bool {
	if ValidEventType(filter) {
		return true
	}
	return eventNamespaces[filter]
}

// AppendEvent validates the actor, type and bounded payload before taking the
// events lock, then appends one atomically published record with the next
// contiguous sequence number.
func AppendEvent(dir string, actor Actor, typ string, payload any) (Event, error) {
	if err := ValidateActor(actor); err != nil {
		return Event{}, err
	}
	if !ValidEventType(typ) {
		return Event{}, fmt.Errorf("invalid event type %q", typ)
	}
	raw, err := encodeEventPayload(payload)
	if err != nil {
		return Event{}, err
	}
	var event Event
	err = WithLock(dir, "events", func() error {
		events, err := ReadEvents(dir)
		if err != nil {
			return err
		}
		event = Event{
			Seq:     len(events) + 1,
			At:      timestamp(time.Now()),
			Actor:   actor,
			Type:    typ,
			Payload: raw,
		}
		return AppendJSONL(RunPaths(dir).Events, event)
	})
	if err != nil {
		return Event{}, err
	}
	return event, nil
}

func encodeEventPayload(payload any) (json.RawMessage, error) {
	var raw []byte
	switch v := payload.(type) {
	case nil:
		raw = []byte("{}")
	case json.RawMessage:
		raw = bytes.TrimSpace(append([]byte(nil), v...))
		if len(raw) == 0 {
			raw = []byte("{}")
		}
	default:
		var err error
		raw, err = json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("encode event payload: %w", err)
		}
	}
	if err := validateEventPayload(raw); err != nil {
		return nil, err
	}
	return json.RawMessage(append([]byte(nil), raw...)), nil
}

func validateEventPayload(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return errors.New("event payload must be an object")
	}
	if len(trimmed) > MaxEventPayloadBytes {
		return fmt.Errorf("event payload exceeds %d bytes", MaxEventPayloadBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return fmt.Errorf("invalid event payload: %w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("unexpected data after event payload")
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return errors.New("event payload must be an object")
	}
	if len(obj) > maxEventPayloadKeys {
		return fmt.Errorf("event payload has more than %d keys", maxEventPayloadKeys)
	}
	for key, val := range obj {
		if !payloadKeyPattern.MatchString(key) {
			return fmt.Errorf("event payload key %q must be an identifier", key)
		}
		if forbiddenPayloadKeys[strings.ToLower(key)] {
			return fmt.Errorf("event payload key %q is not allowed", key)
		}
		switch v := val.(type) {
		case string:
			if strings.ContainsRune(v, 0) {
				return fmt.Errorf("event payload field %q contains NUL", key)
			}
			if !utf8.ValidString(v) {
				return fmt.Errorf("event payload field %q is not valid UTF-8", key)
			}
			if len(v) > maxEventPayloadStringBytes {
				return fmt.Errorf("event payload field %q exceeds %d bytes", key, maxEventPayloadStringBytes)
			}
		case bool:
		case json.Number:
			n, err := strconv.ParseFloat(string(v), 64)
			if err != nil || n != n { // NaN check; JSON numbers cannot be infinities
				return fmt.Errorf("event payload field %q is not a finite number", key)
			}
		default:
			return fmt.Errorf("event payload field %q must be a scalar", key)
		}
	}
	return nil
}

// ReadEvents parses shared/events.jsonl. A run directory without the log is
// still a valid legacy run and yields an empty list.
func ReadEvents(dir string) ([]Event, error) {
	data, err := os.ReadFile(RunPaths(dir).Events)
	if errors.Is(err, os.ErrNotExist) {
		return []Event{}, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseEvents(data)
}

// ParseEvents parses all nonblank JSONL lines and enforces contiguous sequence
// numbers starting at 1.
func ParseEvents(data []byte) ([]Event, error) {
	events := []Event{}
	lines := bytes.Split(data, []byte{'\n'})
	expected := 1
	for i, line := range lines {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		event, err := ParseEvent(line)
		if err != nil {
			return nil, fmt.Errorf("invalid event on line %d: %w", i+1, err)
		}
		if event.Seq != expected {
			return nil, fmt.Errorf("invalid event on line %d: expected seq %d, got %d", i+1, expected, event.Seq)
		}
		expected++
		events = append(events, event)
	}
	return events, nil
}

// ParseEvent strictly parses one event record. Unknown fields, trailing data,
// bad timestamps, non-object payloads and forbidden payload keys are errors.
func ParseEvent(data []byte) (Event, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return Event{}, errors.New("empty event")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	var event Event
	if err := dec.Decode(&event); err != nil {
		return Event{}, fmt.Errorf("decode event: %w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return Event{}, errors.New("unexpected data after event")
	}
	if event.Seq < 1 {
		return Event{}, errors.New("event seq must be positive")
	}
	if _, err := time.Parse("2006-01-02T15:04:05.000Z", event.At); err != nil {
		return Event{}, fmt.Errorf("invalid event timestamp %q", event.At)
	}
	if err := ValidateActor(event.Actor); err != nil {
		return Event{}, err
	}
	if !ValidEventType(event.Type) {
		return Event{}, fmt.Errorf("invalid event type %q", event.Type)
	}
	if len(event.Payload) == 0 {
		return Event{}, errors.New("event payload is required")
	}
	if err := validateEventPayload(event.Payload); err != nil {
		return Event{}, err
	}
	return event, nil
}
