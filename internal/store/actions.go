package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Principal is the authenticated identity a hook or runner acts as. An action
// is always validated against its principal so a skill or system actor cannot
// impersonate an agent or change agent identity.
type Principal struct {
	Actor Actor
}

func AgentPrincipal(agentID string) (Principal, error) {
	if !ValidAgentID(agentID) {
		return Principal{}, fmt.Errorf("invalid agent principal")
	}
	actor := AgentActor(agentID)
	if err := ValidateActor(actor); err != nil {
		return Principal{}, fmt.Errorf("invalid agent principal")
	}
	return Principal{Actor: actor}, nil
}

func SkillPrincipal(name string) (Principal, error) {
	actor, err := SkillActor(name)
	if err != nil {
		return Principal{}, fmt.Errorf("invalid skill principal")
	}
	if err := ValidateActor(actor); err != nil {
		return Principal{}, fmt.Errorf("invalid skill principal")
	}
	return Principal{Actor: actor}, nil
}

func SystemPrincipal() Principal {
	return Principal{Actor: SystemActor()}
}

const (
	MaxActionLineBytes    = 16384
	MaxActionsPerPayload  = 64
	MaxActionDetailBytes  = 8192
	maxActionErrorLen     = 200
	maxMessageActionChars = 4000
	maxLogActionChars     = 512
	maxStopReasonChars    = 512
	maxRetireReasonBytes  = 1024
	maxActionDelegation   = 100
)

// Action is one JSON Lines instruction emitted by an external hook. The
// runner validates and applies actions; hooks never write logs directly.
type Action struct {
	Action     string `json:"action"`
	NoteType   string `json:"noteType,omitempty"`
	Text       string `json:"text,omitempty"`
	Detail     string `json:"detail,omitempty"`
	Delegation string `json:"delegation,omitempty"`
	To         string `json:"to,omitempty"`
	Task       string `json:"task,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Agent      string `json:"agent,omitempty"`
	Level      string `json:"level,omitempty"`
	Message    string `json:"message,omitempty"`
}

var allowedNoteTypes = map[string]bool{
	"FACT":          true,
	"OBSERVED":      true,
	"FAIL":          true,
	"CLAIM":         true,
	"PATCH_SUMMARY": true,
	"SUGGESTION":    true,
	"TEST_RESULT":   true,
}

var allowedLogLevels = map[string]bool{
	"debug": true,
	"info":  true,
	"warn":  true,
	"error": true,
}

// ParseActionLine parses exactly one strict JSON action object. Unknown fields
// (including identity-like fields such as actor, slot, account, from or as)
// and trailing tokens are rejected.
func ParseActionLine(line []byte) (Action, error) {
	if len(line) > MaxActionLineBytes {
		return Action{}, fmt.Errorf("action line exceeds %d bytes", MaxActionLineBytes)
	}
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return Action{}, fmt.Errorf("action line is empty")
	}
	if trimmed[0] != '{' {
		return Action{}, fmt.Errorf("action must be a JSON object")
	}
	if !utf8.Valid(trimmed) {
		return Action{}, fmt.Errorf("action must be valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var action Action
	if err := dec.Decode(&action); err != nil {
		return Action{}, safeActionJSONError(err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Action{}, fmt.Errorf("unexpected trailing data after action")
	}
	return action, nil
}

func safeActionJSONError(err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "unknown field"):
		return fmt.Errorf("unknown field in action")
	case strings.Contains(msg, "cannot unmarshal"):
		return fmt.Errorf("invalid action field type")
	default:
		return fmt.Errorf("invalid action JSON")
	}
}

// ParseActions parses a JSON Lines payload of actions. Blank lines are ignored
// and at most MaxActionsPerPayload non-blank actions are accepted.
func ParseActions(data []byte) ([]Action, error) {
	actions := make([]Action, 0)
	for i, raw := range bytes.Split(data, []byte{'\n'}) {
		line := bytes.TrimSpace(raw)
		if len(line) == 0 {
			continue
		}
		if len(actions) >= MaxActionsPerPayload {
			return nil, fmt.Errorf("too many actions: at most %d per payload", MaxActionsPerPayload)
		}
		action, err := ParseActionLine(line)
		if err != nil {
			return nil, boundedActionError(fmt.Errorf("action line %d: %w", i+1, err))
		}
		actions = append(actions, action)
	}
	return actions, nil
}

// ValidateAction checks an action against its principal and returns the
// normalized action. Errors are bounded and never echo user-supplied text.
func (p Principal) ValidateAction(a Action) (Action, error) {
	if err := ValidateActor(p.Actor); err != nil {
		return Action{}, fmt.Errorf("invalid principal")
	}
	if err := checkActionEncoding(a); err != nil {
		return Action{}, err
	}

	a.Action = strings.ToLower(strings.TrimSpace(a.Action))
	a.NoteType = strings.ToUpper(strings.TrimSpace(a.NoteType))
	a.Level = strings.ToLower(strings.TrimSpace(a.Level))

	switch a.Action {
	case "board_note":
		if err := requireOnlyFields(a, "noteType", "text", "detail", "delegation"); err != nil {
			return Action{}, err
		}
		return validateBoardNoteAction(a)
	case "message":
		if err := requireOnlyFields(a, "to", "text"); err != nil {
			return Action{}, err
		}
		return validateMessageAction(a)
	case "recruit":
		if err := requireOnlyFields(a, "task"); err != nil {
			return Action{}, err
		}
		return validateRecruitAction(a)
	case "retire":
		if err := requireOnlyFields(a, "reason", "agent"); err != nil {
			return Action{}, err
		}
		return validateRetireAction(p, a)
	case "stop_turn":
		if err := requireOnlyFields(a, "reason", "agent"); err != nil {
			return Action{}, err
		}
		return validateStopTurnAction(p, a)
	case "log":
		if err := requireOnlyFields(a, "level", "message"); err != nil {
			return Action{}, err
		}
		return validateLogAction(a)
	case "":
		return Action{}, fmt.Errorf("action kind is required")
	default:
		return Action{}, fmt.Errorf("unknown action kind")
	}
}

func checkActionEncoding(a Action) error {
	fields := []struct {
		name       string
		value      string
		singleLine bool
	}{
		{"action", a.Action, true},
		{"noteType", a.NoteType, true},
		{"text", a.Text, true},
		{"detail", a.Detail, false},
		{"delegation", a.Delegation, true},
		{"to", a.To, true},
		{"task", a.Task, true},
		{"reason", a.Reason, true},
		{"agent", a.Agent, true},
		{"level", a.Level, true},
		{"message", a.Message, true},
	}
	for _, f := range fields {
		if !utf8.ValidString(f.value) {
			return fmt.Errorf("field %s must be valid UTF-8", f.name)
		}
		if f.singleLine && hasActionControl(f.value) {
			return fmt.Errorf("field %s contains control characters", f.name)
		}
	}
	return nil
}

func hasActionControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func requireOnlyFields(a Action, allowed ...string) error {
	ok := make(map[string]bool, len(allowed))
	for _, name := range allowed {
		ok[name] = true
	}
	fields := []struct {
		name  string
		value string
	}{
		{"noteType", a.NoteType},
		{"text", a.Text},
		{"detail", a.Detail},
		{"delegation", a.Delegation},
		{"to", a.To},
		{"task", a.Task},
		{"reason", a.Reason},
		{"agent", a.Agent},
		{"level", a.Level},
		{"message", a.Message},
	}
	for _, f := range fields {
		if f.value != "" && !ok[f.name] {
			return fmt.Errorf("field %s is not allowed for this action", f.name)
		}
	}
	return nil
}

func validateBoardNoteAction(a Action) (Action, error) {
	if !allowedNoteTypes[a.NoteType] {
		return Action{}, fmt.Errorf("invalid noteType")
	}
	if strings.TrimSpace(a.Text) == "" {
		return Action{}, fmt.Errorf("board_note text is required")
	}
	if err := ValidateGist(a.NoteType, a.Text); err != nil {
		return Action{}, boundedActionError(fmt.Errorf("invalid board note: %w", err))
	}
	if len(a.Detail) > MaxActionDetailBytes {
		return Action{}, fmt.Errorf("detail exceeds %d bytes", MaxActionDetailBytes)
	}
	if strings.ContainsRune(a.Detail, 0) {
		return Action{}, fmt.Errorf("detail must not contain NUL")
	}
	if utf16Len(a.Delegation) > maxActionDelegation {
		return Action{}, fmt.Errorf("delegation must be at most %d characters", maxActionDelegation)
	}
	return a, nil
}

func validateMessageAction(a Action) (Action, error) {
	if a.To != "team" && !ValidAgentID(a.To) {
		return Action{}, fmt.Errorf("invalid message recipient")
	}
	if strings.TrimSpace(a.Text) == "" {
		return Action{}, fmt.Errorf("message text is required")
	}
	if utf16Len(a.Text) > maxMessageActionChars {
		return Action{}, fmt.Errorf("message text must be at most %d characters", maxMessageActionChars)
	}
	return a, nil
}

func validateRecruitAction(a Action) (Action, error) {
	if len(a.Task) > MaxRecruitTaskBytes {
		return Action{}, fmt.Errorf("recruit task must be at most %d bytes", MaxRecruitTaskBytes)
	}
	if strings.TrimSpace(a.Task) == "" {
		return Action{}, fmt.Errorf("recruit task is required")
	}
	return a, nil
}

func validateRetireAction(p Principal, a Action) (Action, error) {
	if p.Actor.Kind != "agent" {
		return Action{}, fmt.Errorf("skill/system cannot change agent identity")
	}
	if strings.TrimSpace(a.Reason) == "" {
		return Action{}, fmt.Errorf("retire reason is required")
	}
	if len(a.Reason) > maxRetireReasonBytes {
		return Action{}, fmt.Errorf("retire reason must be at most %d bytes", maxRetireReasonBytes)
	}
	if a.Agent != "" && a.Agent != p.Actor.ID {
		return Action{}, fmt.Errorf("retire may only target the acting agent")
	}
	return a, nil
}

func validateStopTurnAction(p Principal, a Action) (Action, error) {
	if utf16Len(a.Reason) > maxStopReasonChars {
		return Action{}, fmt.Errorf("stop_turn reason must be at most %d characters", maxStopReasonChars)
	}
	if p.Actor.Kind == "agent" {
		if a.Agent != "" && a.Agent != p.Actor.ID {
			return Action{}, fmt.Errorf("stop_turn may only target the acting agent")
		}
		return a, nil
	}
	if !ValidAgentID(a.Agent) {
		return Action{}, fmt.Errorf("stop_turn requires a valid agent")
	}
	return a, nil
}

func validateLogAction(a Action) (Action, error) {
	if a.Level == "" {
		a.Level = "info"
	}
	if !allowedLogLevels[a.Level] {
		return Action{}, fmt.Errorf("invalid log level")
	}
	if strings.TrimSpace(a.Message) == "" {
		return Action{}, fmt.Errorf("log message is required")
	}
	if utf16Len(a.Message) > maxLogActionChars {
		return Action{}, fmt.Errorf("log message must be at most %d characters", maxLogActionChars)
	}
	return a, nil
}

func boundedActionError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if len(msg) <= maxActionErrorLen {
		return err
	}
	return fmt.Errorf("%s", msg[:maxActionErrorLen])
}
