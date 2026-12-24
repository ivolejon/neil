package runner

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

// errTurnStopped is the cancellation cause used by a stop_turn action. A turn
// stopped this way is recorded as "stopped" rather than failing the run.
var errTurnStopped = errors.New("turn stopped")

type runningTurn struct {
	cancel  context.CancelCauseFunc
	started time.Time
	logDir  string
}

// turnRegistry tracks the currently running turn per agent so a skill action
// can request a graceful stop. Access is safe while turns run concurrently.
type turnRegistry struct {
	mu    sync.Mutex
	turns map[string]*runningTurn
}

func newTurnRegistry() *turnRegistry {
	return &turnRegistry{turns: make(map[string]*runningTurn)}
}

func (r *turnRegistry) register(agent string, cancel context.CancelCauseFunc, started time.Time, logDir string) func() {
	if r == nil {
		return func() {}
	}
	turn := &runningTurn{cancel: cancel, started: started, logDir: logDir}
	r.mu.Lock()
	r.turns[agent] = turn
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		if r.turns[agent] == turn {
			delete(r.turns, agent)
		}
		r.mu.Unlock()
	}
}

func (r *turnRegistry) current(agent string) *runningTurn {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.turns[agent]
}

func (r *turnRegistry) stop(agent string) bool {
	turn := r.current(agent)
	if turn == nil {
		return false
	}
	turn.cancel(errTurnStopped)
	return true
}

// applyAction validates and applies one action produced by a skill or hook.
// The runner is the only writer: skills and hooks never touch the logs
// directly. Rejections are recorded as events and never stop the run.
func (rt *skillRuntime) applyAction(principal store.Principal, raw store.Action) bool {
	return rt.applyActionWithWake(principal, raw, "")
}

// wakeTarget is runner-owned metadata, not part of the public action schema.
func (rt *skillRuntime) applyActionWithWake(principal store.Principal, raw store.Action, wakeTarget string) bool {
	normalized, err := principal.ValidateAction(raw)
	if err != nil {
		rt.rejectAction(principal, raw.Action, err)
		return false
	}
	if rt.actionsApplied >= rt.c.Budget.MaxActions {
		rt.logOnce("actions-budget", "Skill action budget exhausted (%d actions); rejecting further actions\n", rt.c.Budget.MaxActions)
		rt.rejectAction(principal, normalized.Action, errors.New("action budget exhausted"))
		return false
	}
	target, err := rt.applyNormalized(principal, normalized, wakeTarget)
	if err != nil {
		rt.rejectAction(principal, normalized.Action, err)
		return false
	}
	rt.actionsApplied++
	payload := map[string]any{"action": normalized.Action}
	if target != "" {
		payload["target"] = target
	}
	if err := rt.emit(principal.Actor, "action.applied", payload); err != nil {
		rt.p.log("Skill loop: record action.applied for %s: %v\n", principal.Actor.ID, err)
	}
	return true
}

func (rt *skillRuntime) applyNormalized(principal store.Principal, a store.Action, wakeTarget string) (string, error) {
	actor := principal.Actor
	switch a.Action {
	case "board_note":
		note, err := store.AppendNote(rt.dir, store.Note{
			Type: a.NoteType, Text: a.Text, Detail: a.Detail, DelegationID: a.Delegation,
			Slot: actor.ID, Account: actor.ID, WakeTarget: wakeTarget,
		})
		return note.Label, err
	case "message":
		if a.To != "team" {
			identity, err := store.GetIdentity(rt.dir, a.To)
			if err != nil {
				return "", err
			}
			if identity == nil || identity.Account != a.To || identity.Status != "active" {
				return "", errors.New("recipient is not an active agent")
			}
		}
		if actor.Kind == "agent" {
			msg, err := store.AppendAgentMessage(rt.dir, actor.ID, a.To, a.Text)
			return msg.ID, err
		}
		msg, err := store.AppendMessage(rt.dir, store.Message{
			From: actor.ID, FromAccount: actor.ID, To: a.To, Text: a.Text,
		})
		return msg.ID, err
	case "recruit":
		if actor.Kind == "agent" {
			request, err := store.AppendRecruitRequest(rt.dir, actor.ID, a.Task)
			return request.ID, err
		}
		request, err := store.AppendRecruitRequestFrom(rt.dir, actor, a.Task)
		return request.ID, err
	case "retire":
		if actor.Kind != "agent" {
			return "", errors.New("skill cannot change agent identity")
		}
		if _, _, err := store.RetireIdentity(rt.dir, actor.ID, actor.ID, a.Reason); err != nil {
			return "", err
		}
		return actor.ID, nil
	case "stop_turn":
		target := a.Agent
		if target == "" {
			target = actor.ID
		}
		if !rt.turns.stop(target) {
			return "", errors.New("no running turn for target")
		}
		return target, nil
	case "log":
		rt.p.log("[%s] %s\n", actor.ID, a.Message)
		return "", nil
	default:
		return "", fmt.Errorf("unsupported action %q", a.Action)
	}
}

// rejectAction records a bounded rejection event and logs it. The rejection
// reason never includes free-form action text.
func (rt *skillRuntime) rejectAction(principal store.Principal, kind string, err error) {
	kind = safeActionKind(kind)
	reason := safeReason(err)
	if emitErr := rt.emit(principal.Actor, "action.rejected", map[string]any{
		"action": kind, "reason": reason,
	}); emitErr != nil {
		rt.p.log("Skill loop: record action.rejected for %s: %v\n", principal.Actor.ID, emitErr)
	}
	rt.p.log("Skill action rejected from %s (%s): %s\n", principal.Actor.ID, kind, reason)
}

func safeActionKind(kind string) string {
	switch kind {
	case "board_note", "message", "recruit", "retire", "stop_turn", "log":
		return kind
	default:
		return "unknown"
	}
}

func safeReason(err error) string {
	if err == nil {
		return "invalid action"
	}
	text := []rune(err.Error())
	for i, r := range text {
		if r < 0x20 || r == 0x7f {
			text[i] = ' '
		}
	}
	if len(text) > 160 {
		text = text[:160]
	}
	reason := string(text)
	if reason == "" {
		return "invalid action"
	}
	return reason
}
