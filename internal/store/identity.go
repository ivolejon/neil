package store

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type Identity struct {
	Slot            string `json:"slot"`
	Account         string `json:"account"`
	Generation      int    `json:"generation,omitempty"`
	Status          string `json:"status"`
	CreatedAt       string `json:"createdAt"`
	RetiredAt       string `json:"retiredAt,omitempty"`
	ReviewOnly      bool   `json:"reviewOnly,omitempty"`
	ReviewRequestID string `json:"reviewRequestId,omitempty"`
	ReviewBranch    string `json:"reviewBranch,omitempty"`
	ReviewHead      string `json:"reviewHead,omitempty"`
	// SkillName marks a specialist agent started by an opt-in skill. These
	// agents have their own checkout/test directory and turn budget, are not
	// counted against the regular team's maxAgents, and may only test/report.
	SkillName string `json:"skillName,omitempty"`
}

// OnboardOptions marks a dedicated reviewer that may inspect and report but
// must not change repository code or merge its own result.
type OnboardOptions struct {
	ReviewOnly      bool
	ReviewRequestID string
	ReviewBranch    string
	ReviewHead      string
	SkillName       string
}

func ReadIdentities(dir string) ([]Identity, error) {
	return ReadJSONL[Identity](RunPaths(dir).Identities)
}

func LatestIdentityRecords(records []Identity) map[string]Identity {
	latest := make(map[string]Identity)
	for _, r := range records {
		current, ok := latest[r.Slot]
		if !ok || r.Generation > current.Generation || (r.Generation == current.Generation && r.Account == current.Account) {
			latest[r.Slot] = r
		}
	}
	return latest
}

func GetIdentity(dir, slot string) (*Identity, error) {
	records, err := ReadIdentities(dir)
	if err != nil {
		return nil, err
	}
	if id, ok := LatestIdentityRecords(records)[slot]; ok {
		return &id, nil
	}
	return nil, nil
}

// ValidAgentID recognizes canonical stable identities (not legacy account IDs).
func ValidAgentID(id string) bool {
	suffix, ok := strings.CutPrefix(id, "agent-")
	n, err := strconv.Atoi(suffix)
	return ok && err == nil && n > 0 && suffix == strconv.Itoa(n)
}

// activeAgent requires the lifecycle lock when used in a mutation.
func activeAgent(dir, id string) error {
	current, err := GetIdentity(dir, id)
	switch {
	case err != nil:
		return err
	case !ValidAgentID(id) || current == nil || current.Account != id || current.Generation != 0:
		return fmt.Errorf("unknown agent %q; see 'neil board read' for onboard agents", id)
	case current.Status != "active":
		return fmt.Errorf("agent %s has retired; choose an active agent or team", id)
	default:
		return nil
	}
}

// OnboardAgent publishes a stable identity exactly once. New agents start
// with a clean inbox; prior board context is deliberately not consumed.
func OnboardAgent(dir, id string) error {
	return OnboardAgentWithOptions(dir, id, OnboardOptions{})
}

func OnboardAgentWithOptions(dir, id string, opts OnboardOptions) error {
	if !ValidAgentID(id) {
		return fmt.Errorf("invalid agent ID %q; expected agent-N", id)
	}
	if opts.SkillName != "" {
		if _, err := SkillActor(opts.SkillName); err != nil {
			return fmt.Errorf("invalid skill name for specialist agent: %w", err)
		}
	}
	return WithLock(dir, "lifecycle", func() error {
		current, err := GetIdentity(dir, id)
		if err != nil {
			return err
		}
		if current != nil {
			return fmt.Errorf("agent %s has already been onboarded and cannot be reused", id)
		}
		messages, err := ReadMessages(dir)
		if err != nil {
			return err
		}
		var cursor Cursor
		if len(messages) != 0 {
			cursor.MessageSeq = messages[len(messages)-1].Seq
		}
		if err := WriteCursor(dir, id, cursor); err != nil {
			return err
		}
		identity := Identity{
			Slot: id, Account: id, Status: "active", CreatedAt: timestamp(time.Now()),
			ReviewOnly: opts.ReviewOnly, ReviewRequestID: opts.ReviewRequestID,
			ReviewBranch: opts.ReviewBranch, ReviewHead: opts.ReviewHead, SkillName: opts.SkillName,
		}
		if err := AppendJSONL(RunPaths(dir).Identities, identity); err != nil {
			return err
		}
		// A dedicated reviewer's onboarding is informational: ordinary idle
		// agents wake from the review decision, not from seeing a reviewer
		// appear. Waking them on onboarding burns a turn before the review exists.
		note := Note{Type: "ONBOARD", Slot: id, Account: id, Text: id + " is onboard."}
		if opts.ReviewOnly {
			note.WakeTarget = NoBoardWake
		}
		_, err = AppendNote(dir, note)
		return err
	})
}

func OnboardGeneration(dir, slot string, generation int) (string, error) {
	account := fmt.Sprintf("%s-g%d", slot, generation)
	if err := WithLock(dir, "lifecycle", func() error {
		id := Identity{Slot: slot, Account: account, Generation: generation, Status: "active", CreatedAt: timestamp(time.Now())}
		if err := AppendJSONL(RunPaths(dir).Identities, id); err != nil {
			return err
		}
		_, err := AppendNote(dir, Note{Type: "ONBOARD", Slot: slot, Account: account, Text: account + " is onboard."})
		return err
	}); err != nil {
		return "", err
	}
	return account, nil
}

// RetireIdentity works with both stable agent IDs and legacy slot/account pairs.
func RetireIdentity(dir, slot, account, reason string) (bool, Note, error) {
	var already bool
	var note Note
	err := WithLock(dir, "lifecycle", func() error {
		current, err := GetIdentity(dir, slot)
		if err != nil {
			return err
		}
		if current == nil || current.Account != account {
			return fmt.Errorf("identity %s is not the current identity for %s", account, slot)
		}
		if current.Status == "retired" {
			already = true
			return nil
		}
		if len(reason) > 1024*1024 {
			return fmt.Errorf("detail is larger than 1 MiB")
		}
		current.Status = "retired"
		current.RetiredAt = timestamp(time.Now())
		if err := AppendJSONL(RunPaths(dir).Identities, current); err != nil {
			return err
		}
		note, err = AppendNote(dir, Note{Type: "RETIRE", Slot: slot, Account: account, Text: account + " is retiring.", Detail: reason})
		if err != nil {
			return err
		}
		if actor, ok := ActorFromIdentity(slot, account); ok {
			_, err = AppendEvent(dir, actor, "retire.recorded", map[string]any{"slot": slot})
			return err
		}
		return nil
	})
	return already, note, err
}
