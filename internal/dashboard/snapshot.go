// Package dashboard serves a read-only projection of Neil's published run artifacts.
package dashboard

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type runRecord struct {
	Base           string         `json:"base"`
	Workers        int            `json:"workers,omitempty"`
	InitialAgents  *int           `json:"initialAgents,omitempty"`
	MaxAgents      int            `json:"maxAgents,omitempty"`
	AgentLimitMode string         `json:"agentLimitMode,omitempty"`
	AgentsUsed     *int           `json:"agentsUsed,omitempty"`
	TurnsByAgent   map[string]int `json:"turnsByAgent,omitempty"`
	Status         string         `json:"status"`
	ResultBranch   string         `json:"resultBranch,omitempty"`
	PullRequestURL string         `json:"pullRequestUrl,omitempty"`
	StartedAt      time.Time      `json:"startedAt"`
	FinishedAt     *time.Time     `json:"finishedAt,omitempty"`
}

type snapshot struct {
	runRecord
	Name       string     `json:"name"`
	ObservedAt time.Time  `json:"observedAt"`
	Identities []identity `json:"identities"`
	Turns      []turn     `json:"turns"`
	Events     []event    `json:"events"`
}

type identity struct {
	Slot       string     `json:"slot"`
	Account    string     `json:"account"`
	Generation int        `json:"generation,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	RetiredAt  *time.Time `json:"retiredAt,omitempty"`
}

type turn struct {
	Slot       string    `json:"slot"`
	Account    string    `json:"account"`
	Turn       int       `json:"turn"`
	StartedAt  time.Time `json:"startedAt"`
	DurationMs int64     `json:"durationMs"`
	Status     string    `json:"status"`
}

type event struct {
	At        time.Time  `json:"at"`
	Slot      string     `json:"slot"`
	Account   string     `json:"account"`
	Kind      string     `json:"kind"`
	Label     string     `json:"label"`
	Text      string     `json:"text"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	MessageID string     `json:"messageId,omitempty"`
	To        string     `json:"to,omitempty"`
	Protocol  string     `json:"protocol,omitempty"`
	Acks      []eventAck `json:"acks,omitempty"`
}

type eventAck struct {
	Account     string     `json:"account"`
	DeliveredAt *time.Time `json:"deliveredAt,omitempty"`
	AckedAt     *time.Time `json:"ackedAt,omitempty"`
}

// runFiles only receives fixed artifact paths and runner-generated directory
// names, never HTTP input. Ignore links rather than following them into a
// checkout or other files. The operator must select a trusted local run.
type runFiles string

func (r runFiles) path(parent []string) (string, error) {
	p := string(r)
	for _, part := range parent {
		p = filepath.Join(p, part)
		info, err := os.Lstat(p)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fs.ErrNotExist
		}
	}
	return p, nil
}

func (r runFiles) dirs(parent ...string) ([]os.DirEntry, error) {
	p, err := r.path(parent)
	var entries []os.DirEntry
	if err == nil {
		entries, err = os.ReadDir(p)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return entries, err
}

func (r runFiles) open(parts []string) (*os.File, error) {
	p, err := r.path(parts[:len(parts)-1])
	if err != nil {
		return nil, err
	}
	p = filepath.Join(p, parts[len(parts)-1])
	info, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	// Atomic replacement by the writer is expected; never follow a final
	// symlink or block if a special file replaces the regular file.
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err = f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, errors.Join(err, fs.ErrNotExist)
	}
	return f, nil
}

func (r runFiles) readJSON(v any, parts ...string) error {
	f, err := r.open(parts)
	if err != nil {
		return err
	}
	defer f.Close()
	d := json.NewDecoder(f)
	if err := d.Decode(v); err != nil {
		return err
	}
	if err := d.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.New("unexpected data after JSON object")
	}
	return nil
}

func readLog[T any](r runFiles, name string, each func(T)) error {
	f, err := r.open([]string{"shared", name})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}
	defer f.Close()
	d := json.NewDecoder(f)
	for i := 1; ; i++ {
		var v T
		switch err := d.Decode(&v); err {
		case nil:
			each(v)
		case io.EOF:
			return nil
		default:
			return fmt.Errorf("read %s record %d: %w", name, i, err)
		}
	}
}

func (r runFiles) run() (runRecord, error) {
	var run runRecord
	if err := r.readJSON(&run, "run.json"); err != nil {
		return run, fmt.Errorf("read run.json: %w", err)
	}
	if run.Base == "" {
		return run, errors.New("invalid run.json: expected a base")
	}
	if run.InitialAgents != nil {
		initial := *run.InitialAgents
		if run.Workers != 0 || initial < 1 || initial > 2 || run.MaxAgents < initial || run.MaxAgents > 256 {
			return run, errors.New("invalid run.json: expected 1–2 initial agents within an agent limit of at most 256")
		}
		if run.AgentsUsed != nil && (*run.AgentsUsed < 0 || (run.AgentLimitMode != "concurrent" && *run.AgentsUsed > run.MaxAgents)) {
			return run, errors.New("invalid run.json: agentsUsed out of range for this run")
		}
	} else if run.Workers < 1 || run.Workers > 256 {
		return run, errors.New("invalid run.json: expected 1–256 workers for a legacy run")
	}
	if run.Status != "completed" {
		run.ResultBranch = ""
		run.PullRequestURL = ""
	}
	switch run.Status {
	case "completed", "running", "failed":
	case "":
		run.Status = "unknown"
		if run.FinishedAt != nil && !run.FinishedAt.IsZero() {
			run.Status = "completed"
		}
	default:
		run.Status = "unknown"
	}
	run.StartedAt = run.StartedAt.UTC()
	if run.FinishedAt != nil {
		t := run.FinishedAt.UTC()
		run.FinishedAt = &t
	}
	return run, nil
}

var (
	legacySlotName = regexp.MustCompile(`^worker[1-9][0-9]*$`)
	legacyTurnName = regexp.MustCompile(`^g[1-9][0-9]*-t[1-9][0-9]*$`)
	agentName      = regexp.MustCompile(`^agent-[1-9][0-9]*$`)
	agentTurnName  = regexp.MustCompile(`^t[1-9][0-9]*$`)
)

func (r runFiles) collectTurns(s *snapshot) error {
	owners, err := r.dirs("turns")
	if err != nil {
		return err
	}
	ownerName, turnName := legacySlotName, legacyTurnName
	stableAgents := s.InitialAgents != nil
	if stableAgents {
		ownerName, turnName = agentName, agentTurnName
	}
	for _, owner := range owners {
		if !owner.IsDir() || !ownerName.MatchString(owner.Name()) {
			continue
		}
		dirs, err := r.dirs("turns", owner.Name())
		if err != nil {
			return err
		}
		for _, dir := range dirs {
			if !dir.IsDir() || !turnName.MatchString(dir.Name()) {
				continue
			}
			var t turn
			err := r.readJSON(&t, "turns", owner.Name(), dir.Name(), "turn.json")
			if errors.Is(err, fs.ErrNotExist) {
				continue // The runner may still be preparing this turn.
			}
			if err != nil {
				return fmt.Errorf("read turn.json: %w", err)
			}
			if t.Slot != owner.Name() || t.Account == "" || t.Turn < 1 || t.StartedAt.IsZero() || t.DurationMs < 0 ||
				(stableAgents && (t.Account != t.Slot || dir.Name() != "t"+strconv.Itoa(t.Turn))) {
				return errors.New("invalid turn.json metadata")
			}
			switch t.Status {
			case "completed", "running", "failed":
			default:
				t.Status = "unknown"
			}
			t.StartedAt = t.StartedAt.UTC()
			s.Turns = append(s.Turns, t)
		}
	}
	return nil
}

func (r runFiles) snapshot() (snapshot, error) {
	run, err := r.run()
	if err != nil {
		return snapshot{}, err
	}
	s := snapshot{
		runRecord: run, Name: filepath.Base(string(r)),
		Identities: []identity{}, Turns: []turn{}, Events: []event{},
	}
	type identityKey struct {
		id         string
		generation int
	}
	indices := map[identityKey]int{}
	if err := readLog(r, "identities.jsonl", func(id identity) {
		if run.InitialAgents != nil {
			if !agentName.MatchString(id.Slot) || id.Slot != id.Account {
				return
			}
			id.Generation = 0
		}
		id.CreatedAt = id.CreatedAt.UTC()
		if id.RetiredAt != nil {
			t := id.RetiredAt.UTC()
			id.RetiredAt = &t
		}
		k := identityKey{id.Slot, id.Generation}
		if i, ok := indices[k]; ok {
			s.Identities[i] = id
		} else {
			indices[k] = len(s.Identities)
			s.Identities = append(s.Identities, id)
		}
	}); err != nil {
		return snapshot{}, err
	}
	if err := r.collectTurns(&s); err != nil {
		return snapshot{}, err
	}
	if err := r.collectEvents(&s); err != nil {
		return snapshot{}, err
	}
	s.ObservedAt = time.Now().UTC()
	// Separate published artifacts are atomic, not a single transaction.
	// Stable timestamp order preserves log order among ties in each source.
	sort.SliceStable(s.Identities, func(i, j int) bool { return s.Identities[i].CreatedAt.Before(s.Identities[j].CreatedAt) })
	sort.SliceStable(s.Turns, func(i, j int) bool {
		a, b := s.Turns[i], s.Turns[j]
		if !a.StartedAt.Equal(b.StartedAt) {
			return a.StartedAt.Before(b.StartedAt)
		}
		if a.Slot != b.Slot {
			return a.Slot < b.Slot
		}
		return a.Turn < b.Turn
	})
	sort.SliceStable(s.Events, func(i, j int) bool { return s.Events[i].At.Before(s.Events[j].At) })
	if s.StartedAt.IsZero() {
		for _, earliest := range []time.Time{firstTime(s.Identities, func(i identity) time.Time { return i.CreatedAt }), firstTime(s.Turns, func(t turn) time.Time { return t.StartedAt }), firstTime(s.Events, func(e event) time.Time { return e.At })} {
			if !earliest.IsZero() && (s.StartedAt.IsZero() || earliest.Before(s.StartedAt)) {
				s.StartedAt = earliest
			}
		}
		if s.StartedAt.IsZero() {
			s.StartedAt = s.ObservedAt
			if s.FinishedAt != nil && !s.FinishedAt.IsZero() {
				s.StartedAt = *s.FinishedAt
			}
		}
	}
	return s, nil
}

func firstTime[T any](values []T, at func(T) time.Time) time.Time {
	for _, v := range values {
		if t := at(v); !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}

func (r runFiles) collectEvents(s *snapshot) error {
	if err := readLog(r, "board.jsonl", func(n struct {
		Slot, Account, Type, Text string
		CreatedAt                 time.Time
		ExpiresAt                 *time.Time
	}) {
		var expires *time.Time
		if n.Type == "CLAIM" && n.ExpiresAt != nil {
			t := n.ExpiresAt.UTC()
			expires = &t
		}
		s.Events = append(s.Events, event{At: n.CreatedAt.UTC(), Slot: n.Slot, Account: n.Account, Kind: "board", Label: n.Type, Text: n.Text, ExpiresAt: expires})
	}); err != nil {
		return err
	}
	cursors, err := r.messageCursors()
	if err != nil {
		return err
	}
	deliveries, err := r.messageReceipts("message-deliveries.jsonl")
	if err != nil {
		return err
	}
	acks, err := r.messageReceipts("message-acks.jsonl")
	if err != nil {
		return err
	}
	if err := readLog(r, "messages.jsonl", func(m struct {
		Seq                       int
		ID, From, FromAccount, To string
		Text                      string
		CreatedAt                 time.Time
	}) {
		created := m.CreatedAt.UTC()
		protocol := "a2a"
		if m.To == "team" {
			protocol = "broadcast"
		}
		e := event{
			At: created, Slot: m.From, Account: m.FromAccount, Kind: "message", Label: "To " + m.To, Text: m.Text,
			MessageID: m.ID, To: m.To, Protocol: protocol,
		}
		if m.To != "team" {
			turnAccount := m.To
			if s.InitialAgents == nil {
				turnAccount = ""
			}
			e.Acks = []eventAck{messageAckFor(s, cursors, deliveries, acks, m.To, m.To, turnAccount, m.ID, m.Seq, created)}
		} else {
			for _, recipient := range teamRecipients(s, m.FromAccount, created) {
				e.Acks = append(e.Acks, messageAckFor(s, cursors, deliveries, acks, recipient.Slot, recipient.Account, recipient.Account, m.ID, m.Seq, created))
			}
		}
		s.Events = append(s.Events, e)
	}); err != nil {
		return err
	}
	if err := readLog(r, "reviews.jsonl", func(rec reviewRecord) {
		if e, ok := rec.event(); ok {
			s.Events = append(s.Events, e)
		}
	}); err != nil {
		return err
	}
	if s.InitialAgents != nil {
		return r.collectRecruitEvents(s)
	}
	return nil
}

// messageCursors reads the durable delivery positions written before each
// scheduled turn. They let the replay show when a message entered a recipient's
// next snapshot, without inferring delivery from overlapping turn intervals.
func (r runFiles) messageCursors() (map[string]int, error) {
	entries, err := r.dirs("shared", "cursors")
	if err != nil {
		return nil, err
	}
	cursors := make(map[string]int)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || !entry.Type().IsRegular() {
			continue
		}
		slot := strings.TrimSuffix(name, ".json")
		if !agentName.MatchString(slot) && !legacySlotName.MatchString(slot) {
			continue
		}
		var cursor struct {
			MessageSeq int `json:"messageSeq"`
		}
		err := r.readJSON(&cursor, "shared", "cursors", name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read cursor %s: %w", slot, err)
		}
		cursors[slot] = cursor.MessageSeq
	}
	return cursors, nil
}

func teamRecipients(s *snapshot, fromAccount string, at time.Time) []identity {
	var recipients []identity
	seen := make(map[string]bool)
	for _, id := range s.Identities {
		if id.Account == "" || id.Account == fromAccount || id.CreatedAt.After(at) || (id.RetiredAt != nil && !id.RetiredAt.After(at)) {
			continue
		}
		key := id.Slot + "\n" + strconv.Itoa(id.Generation) + "\n" + id.Account
		if seen[key] {
			continue
		}
		seen[key] = true
		recipients = append(recipients, id)
	}
	sort.Slice(recipients, func(i, j int) bool {
		if recipients[i].Account != recipients[j].Account {
			return recipients[i].Account < recipients[j].Account
		}
		return recipients[i].Slot < recipients[j].Slot
	})
	return recipients
}

func (r runFiles) messageReceipts(name string) (map[string]time.Time, error) {
	receipts := make(map[string]time.Time)
	err := readLog(r, name, func(record struct {
		MessageID, Account string
		CreatedAt          time.Time
	}) {
		if record.MessageID == "" || record.Account == "" || record.CreatedAt.IsZero() {
			return
		}
		key := record.MessageID + "\n" + record.Account
		at := record.CreatedAt.UTC()
		if earlier, ok := receipts[key]; !ok || at.Before(earlier) {
			receipts[key] = at
		}
	})
	if err != nil {
		return nil, err
	}
	return receipts, nil
}

func messageAckFor(s *snapshot, cursors map[string]int, deliveries, acks map[string]time.Time, slot, account, turnAccount, messageID string, seq int, created time.Time) eventAck {
	ack := eventAck{Account: account}
	key := messageID + "\n" + account
	if messageID != "" {
		if at, ok := deliveries[key]; ok {
			t := at
			ack.DeliveredAt = &t
		}
		if at, ok := acks[key]; ok {
			t := at
			ack.AckedAt = &t
		}
	}
	if ack.DeliveredAt == nil {
		ack.DeliveredAt = deliveryAt(s, cursors, slot, turnAccount, seq, created)
	}
	return ack
}

// deliveryAt is the legacy fallback for runs recorded before durable message
// delivery logs were added. It is conservative: without a cursor advanced past
// the message and a later recorded turn, delivery is not inferred.
func deliveryAt(s *snapshot, cursors map[string]int, slot, account string, seq int, created time.Time) *time.Time {
	if slot == "" || cursors[slot] < seq {
		return nil
	}
	var earliest time.Time
	for _, turn := range s.Turns {
		if turn.Slot != slot || (account != "" && turn.Account != account) || turn.StartedAt.Before(created) {
			continue
		}
		if earliest.IsZero() || turn.StartedAt.Before(earliest) {
			earliest = turn.StartedAt
		}
	}
	if earliest.IsZero() {
		return nil
	}
	earliest = earliest.UTC()
	return &earliest
}

func (r runFiles) collectRecruitEvents(s *snapshot) error {
	type decision struct {
		RequestID, Status, Agent, Reason string
		CreatedAt                        time.Time
	}
	// Read decisions first: a request observed by the runner to make any
	// decision should also be in the request log we read immediately afterward.
	var decisions []decision
	if err := readLog(r, "recruit-decisions.jsonl", func(d decision) {
		decisions = append(decisions, d)
	}); err != nil {
		return err
	}
	requesters := make(map[string]string)
	if err := readLog(r, "recruit-requests.jsonl", func(q struct {
		ID, Requester, Task string
		CreatedAt           time.Time
	}) {
		requesters[q.ID] = q.Requester
		s.Events = append(s.Events, event{At: q.CreatedAt.UTC(), Slot: q.Requester, Account: q.Requester, Kind: "recruit", Label: "Recruitment requested", Text: q.ID + " · " + q.Task})
	}); err != nil {
		return err
	}
	for _, d := range decisions {
		actor := requesters[d.RequestID]
		e := event{At: d.CreatedAt.UTC(), Slot: actor, Account: actor, Kind: "recruit", Text: d.RequestID}
		switch d.Status {
		case "accepted":
			e.Label = "Recruitment accepted"
			e.Text += " → " + d.Agent
		case "rejected":
			e.Label = "Recruitment rejected"
		default:
			continue
		}
		if d.Reason != "" {
			e.Text += " · " + d.Reason
		}
		s.Events = append(s.Events, e)
	}
	return nil
}

type reviewRecord struct {
	Kind, ID, RequestID, Branch, Head, Commit, Decision, Note string
	AuthorSlot, AuthorAccount, ReviewerSlot, ReviewerAccount  string
	MergedBySlot, MergedByAccount                             string
	CreatedAt                                                 time.Time
}

func (r reviewRecord) event() (event, bool) {
	e := event{At: r.CreatedAt.UTC(), Kind: "review"}
	var description string
	switch r.Kind {
	case "request":
		e.Slot, e.Account, e.Label = r.AuthorSlot, r.AuthorAccount, "Review requested"
		description = fmt.Sprintf("%s · %s at %.12s", r.ID, r.Branch, r.Head)
	case "review":
		e.Slot, e.Account = r.ReviewerSlot, r.ReviewerAccount
		switch r.Decision {
		case "approve":
			e.Label = "Review approved"
		case "changes":
			e.Label = "Changes requested"
		default:
			return event{}, false
		}
		description = fmt.Sprintf("%s · %s at %.12s", r.RequestID, r.Branch, r.Head)
	case "merged":
		e.Kind, e.Slot, e.Account, e.Label = "merge", r.MergedBySlot, r.MergedByAccount, "Merged into main"
		description = fmt.Sprintf("%s → main at %.12s", r.Branch, r.Commit)
		if r.RequestID != "" {
			description = r.RequestID + " · " + description
		}
	default:
		return event{}, false
	}
	e.Text = description
	if note := strings.TrimSpace(r.Note); note != "" && r.Kind != "merged" {
		for i := range note {
			if i >= 800 {
				note = note[:i] + "…"
				break
			}
		}
		e.Text += " — " + note
	}
	return e, true
}
