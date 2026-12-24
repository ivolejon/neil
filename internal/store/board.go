package store

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Note struct {
	Seq          int    `json:"seq"`
	Label        string `json:"label"`
	Type         string `json:"type"`
	Slot         string `json:"slot"`
	Account      string `json:"account"`
	Text         string `json:"text"`
	Detail       string `json:"detail,omitempty"`
	DelegationID string `json:"delegationId,omitempty"`
	ExpiresAt    string `json:"expiresAt,omitempty"`
	// WakeTarget controls scheduling, not visibility. Empty preserves ordinary
	// board wake behavior; a liveness note can be passive or wake one agent.
	WakeTarget string `json:"wakeTarget,omitempty"`
	CreatedAt  string `json:"createdAt"`
	FoldCount  int    `json:"-"`
}

var noteCaps = map[string]int{
	"FACT": 100, "OBSERVED": 100, "FAIL": 100, "CLAIM": 100,
	"PATCH_SUMMARY": 300, "SUGGESTION": 300, "ONBOARD": 200, "RETIRE": 200,
	"TEST_RESULT": 300, "INVENTORY": 300,
}

var placeholderEvidence = regexp.MustCompile(`(?i)^(tbd|todo|pending|unverified|n/a|none|unknown)[.!]*$`)

func fieldValue(text, name string) string {
	for _, field := range strings.Split(text, "|") {
		key, value, ok := strings.Cut(strings.TrimSpace(field), "=")
		if ok && strings.EqualFold(key, name) {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func ValidateGist(kind, text string) error {
	cap, ok := noteCaps[kind]
	if !ok {
		return fmt.Errorf("unknown note type %s", kind)
	}
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return fmt.Errorf("text must not be empty")
	case strings.ContainsAny(text, "\r\n"):
		return fmt.Errorf("text must be a single line")
	case strings.ContainsRune(text, 0):
		return fmt.Errorf("text must not contain NUL")
	case utf16Len(text) > cap:
		return fmt.Errorf("%s text must be at most %d characters", kind, cap)
	}
	switch kind {
	case "PATCH_SUMMARY":
		if fieldValue(text, "files") == "" || fieldValue(text, "idea") == "" {
			return fmt.Errorf("PATCH_SUMMARY requires files=, idea= and evidence=")
		}
	case "SUGGESTION":
		if fieldValue(text, "change") == "" {
			return fmt.Errorf("SUGGESTION requires change= and evidence=")
		}
	default:
		return nil
	}
	if evidence := fieldValue(text, "evidence"); evidence == "" || placeholderEvidence.MatchString(evidence) {
		return fmt.Errorf("%s requires concrete evidence=", kind)
	}
	return nil
}

func claimTTL(dir string) (time.Duration, error) {
	data, err := readOptional(filepath.Join(dir, "run.json"))
	if err != nil {
		return 0, err
	}
	if data != nil {
		var fields map[string]any
		if err := json.Unmarshal(data, &fields); err != nil {
			return 0, err
		}
		if seconds, ok := fields["claimTtlSeconds"].(float64); ok && float64(int64(seconds)) == seconds {
			return time.Duration(seconds) * time.Second, nil
		}
	}
	return time.Hour, nil
}

func AppendNote(dir string, note Note) (Note, error) {
	note.Type = strings.ToUpper(note.Type)
	note.Text = strings.TrimSpace(note.Text)
	if err := ValidateGist(note.Type, note.Text); err != nil {
		kind := note.Type
		if kind == "" {
			kind = "note"
		}
		return Note{}, fmt.Errorf("invalid %s: %w", kind, err)
	}
	if len(note.Detail) > 1024*1024 {
		return Note{}, fmt.Errorf("detail is larger than 1 MiB")
	}
	if utf16Len(note.DelegationID) > 100 {
		return Note{}, fmt.Errorf("delegationId must be a string of at most 100 characters")
	}
	if err := WithLock(dir, "board", func() error {
		path := RunPaths(dir).Board
		entries, err := ReadJSONL[Note](path)
		if err != nil {
			return err
		}
		note.Seq = 1
		if len(entries) != 0 {
			note.Seq = entries[len(entries)-1].Seq + 1
		}
		note.Label = fmt.Sprintf("G%d", note.Seq)
		now := time.Now()
		writeNote := func() error {
			if note.Type == "CLAIM" && note.ExpiresAt == "" {
				ttl, err := claimTTL(dir)
				if err != nil {
					return err
				}
				note.ExpiresAt = timestamp(now.Add(ttl))
			}
			if note.CreatedAt == "" {
				note.CreatedAt = timestamp(now)
			}
			if err := AppendJSONL(path, note); err != nil {
				return err
			}
			if actor, ok := ActorFromIdentity(note.Slot, note.Account); ok {
				payload := map[string]any{"label": note.Label, "noteType": note.Type}
				if note.DelegationID != "" {
					payload["delegation"] = note.DelegationID
				}
				if _, err := AppendEvent(dir, actor, "board.note", payload); err != nil {
					return err
				}
			}
			return nil
		}
		if note.Type == "CLAIM" {
			// Shared innermost coordination lock makes claim and recruit
			// conflict checks atomic with respect to each other.
			return WithLock(dir, "coordination", func() error {
				conflict, err := findClaimConflict(dir, entries, note.Account, note.Text, now)
				if err != nil {
					return err
				}
				if conflict != nil {
					return fmt.Errorf("duplicate claim rejected: %s; choose a distinct area or coordinate with %s", conflict.Describe(), conflict.Owner)
				}
				return writeNote()
			})
		}
		return writeNote()
	}); err != nil {
		return Note{}, err
	}
	return note, nil
}

func claimExpired(note Note, now time.Time) bool {
	if note.Type != "CLAIM" || note.ExpiresAt == "" {
		return false
	}
	expires, err := time.Parse(time.RFC3339Nano, note.ExpiresAt)
	return err == nil && !expires.After(now)
}

// NoBoardWake marks an informational note that must not schedule a turn.
const NoBoardWake = "none"

// OpenClaims returns nonexpired claims not completed by a later patch summary
// from the same owner and delegation. Board display folding is deliberately
// not applied: different agents can have claims with the same gist.
func OpenClaims(entries []Note, now time.Time) []Note {
	type key struct{ account, delegation string }
	seen := make(map[key]bool)
	var claims []Note
	for i := len(entries) - 1; i >= 0; i-- {
		n := entries[i]
		k := key{n.Account, n.DelegationID}
		switch n.Type {
		case "PATCH_SUMMARY":
			if n.DelegationID != "" {
				seen[k] = true
			}
		case "CLAIM":
			if seen[k] || claimExpired(n, now) {
				continue
			}
			claims = append(claims, n)
			if n.DelegationID != "" {
				seen[k] = true
			}
		}
	}
	return claims
}

func ComputeLiveBoard(entries []Note, now time.Time) []Note {
	type key struct{ first, second string }
	invalid := make([]bool, len(entries))
	summaries := make(map[key]int)
	for i, entry := range entries {
		if entry.DelegationID == "" || (entry.Type != "FAIL" && entry.Type != "PATCH_SUMMARY") {
			continue
		}
		k := key{entry.Account, entry.DelegationID}
		if previous, ok := summaries[k]; ok {
			invalid[previous] = true
		}
		if entry.Type == "FAIL" {
			delete(summaries, k)
		} else {
			summaries[k] = i
		}
	}
	var folded []Note
	seen := make(map[key]int)
	for i, entry := range entries {
		if invalid[i] || claimExpired(entry, now) {
			continue
		}
		if entry.Type != "ONBOARD" && entry.Type != "RETIRE" && entry.WakeTarget == "" {
			k := key{entry.Type, entry.Text}
			if previous, ok := seen[k]; ok {
				folded[previous].FoldCount++
				continue
			}
			seen[k] = len(folded)
		}
		entry.FoldCount = 1
		folded = append(folded, entry)
	}
	return folded
}

func LiveBoardView(entries []Note, now time.Time) []Note {
	live := ComputeLiveBoard(entries, now)
	if len(live) > 2000 {
		return live[len(live)-2000:]
	}
	return live
}

func RenderBoardEntries(entries []Note, showFold bool) string {
	if len(entries) == 0 {
		return "(no notes)"
	}
	var b strings.Builder
	for i, n := range entries {
		if i != 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "[%s %s/%s] %s", n.Label, n.Slot, n.Type, n.Text)
		if showFold && n.FoldCount > 1 {
			fmt.Fprintf(&b, " (x%d)", n.FoldCount)
		}
		if n.Detail != "" {
			b.WriteString(" [unfoldable]")
		}
	}
	return b.String()
}

func BoardRead(dir string) (string, error) {
	entries, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		return "", err
	}
	return RenderBoardEntries(LiveBoardView(entries, time.Now()), true), nil
}

func HasActiveClaims(dir string) (bool, error) {
	entries, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		return false, err
	}
	now := time.Now()
	for _, n := range entries {
		if n.Type != "CLAIM" {
			continue
		}
		if n.ExpiresAt == "" {
			return true, nil
		}
		if expires, err := time.Parse(time.RFC3339Nano, n.ExpiresAt); err == nil && expires.After(now) {
			return true, nil
		}
	}
	return false, nil
}
