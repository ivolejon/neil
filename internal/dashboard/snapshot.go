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
	Phases         *phaseSummary  `json:"phases,omitempty"`
	Sandbox        *sandboxInfo   `json:"sandbox,omitempty"`
	// SandboxBlockedAttempts is the top-level run.json counter of egress
	// attempts denied by the allowlist proxy.
	SandboxBlockedAttempts int `json:"sandboxBlockedAttempts,omitempty"`
}

// sandboxInfo is the dashboard's read-only projection of run.json sandbox
// metadata. It deliberately carries only audit fields, never environment
// values or mount sources.
type sandboxInfo struct {
	Mode                  string `json:"mode"`
	Image                 string `json:"image,omitempty"`
	Network               string `json:"network,omitempty"`
	BoundaryVerified      bool   `json:"boundaryVerified"`
	NetworkVerified       bool   `json:"networkVerified"`
	DockerDesktop         string `json:"dockerDesktop,omitempty"`
	DockerDesktopVerified bool   `json:"dockerDesktopVerified,omitempty"`
	LockProtocol          string `json:"lockProtocol,omitempty"`
}

type phaseSummary struct {
	QueueMs      int64 `json:"queueMs"`
	AdapterMs    int64 `json:"adapterMs"`
	ModelMs      int64 `json:"modelMs"`
	ToolMs       int64 `json:"toolMs"`
	CheckMs      int64 `json:"checkMs"`
	ReviewWaitMs int64 `json:"reviewWaitMs"`
	MergeMs      int64 `json:"mergeMs"`
	ModelRounds  int   `json:"modelRounds"`
	ToolCalls    int   `json:"toolCalls"`
}

type snapshot struct {
	runRecord
	Name         string              `json:"name"`
	ObservedAt   time.Time           `json:"observedAt"`
	Identities   []identity          `json:"identities"`
	Turns        []turn              `json:"turns"`
	Events       []event             `json:"events"`
	Usage        []usageRecord       `json:"usage,omitempty"`
	UsageByAgent []agentUsage        `json:"usageByAgent,omitempty"`
	UsageSummary usageSummary        `json:"usageSummary"`
	Reviewers    []dedicatedReviewer `json:"reviewers,omitempty"`
	TestResults  []testResult        `json:"testResults,omitempty"`
	Code         *codeView           `json:"code,omitempty"`
}

type identity struct {
	Slot       string     `json:"slot"`
	Account    string     `json:"account"`
	Generation int        `json:"generation,omitempty"`
	SkillName  string     `json:"skillName,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	RetiredAt  *time.Time `json:"retiredAt,omitempty"`
}

type turn struct {
	Slot        string    `json:"slot"`
	Account     string    `json:"account"`
	Turn        int       `json:"turn"`
	StartedAt   time.Time `json:"startedAt"`
	DurationMs  int64     `json:"durationMs"`
	QueueMs     int64     `json:"queueMs,omitempty"`
	AdapterMs   int64     `json:"adapterMs,omitempty"`
	ModelMs     int64     `json:"modelMs,omitempty"`
	ToolMs      int64     `json:"toolMs,omitempty"`
	ModelRounds int       `json:"modelRounds,omitempty"`
	ToolCalls   int       `json:"toolCalls,omitempty"`
	Status      string    `json:"status"`
}

// usageRecord is one reported usage row for an agent, turn and model. Numeric
// pointers keep an unreported value unknown instead of turning it into zero.
// A reported zero remains a known value.
type usageRecord struct {
	At               time.Time `json:"at"`
	Agent            string    `json:"agent"`
	Slot             string    `json:"slot,omitempty"`
	Account          string    `json:"account,omitempty"`
	Turn             int       `json:"turn"`
	Model            string    `json:"model,omitempty"`
	InputTokens      *int64    `json:"inputTokens,omitempty"`
	OutputTokens     *int64    `json:"outputTokens,omitempty"`
	CacheReadTokens  *int64    `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens *int64    `json:"cacheWriteTokens,omitempty"`
	TotalTokens      *int64    `json:"totalTokens,omitempty"`
	CostUSD          *float64  `json:"costUsd,omitempty"`
	Source           string    `json:"source,omitempty"`
}

// usageSummary aggregates known usage and records how many records or turns
// lacked a reported value. Known totals contain only reported numbers.
type usageSummary struct {
	Records             int     `json:"records"`
	Turns               int     `json:"turns"`
	TotalTokens         int64   `json:"totalTokens"`
	CostUSD             float64 `json:"costUsd"`
	KnownTokenRecords   int     `json:"knownTokenRecords"`
	UnknownTokenRecords int     `json:"unknownTokenRecords"`
	KnownCostRecords    int     `json:"knownCostRecords"`
	UnknownCostRecords  int     `json:"unknownCostRecords"`
	UnknownTokenTurns   int     `json:"unknownTokenTurns"`
	UnknownCostTurns    int     `json:"unknownCostTurns"`
}

type agentUsage struct {
	Agent string `json:"agent"`
	usageSummary
	Sources []string `json:"sources,omitempty"`
	Models  []string `json:"models,omitempty"`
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

// dedicatedReviewer is the read-only projection of one auto-recruited reviewer
// assignment and its recorded outcome. It intentionally carries only the
// assignment metadata and terminal status, never prompts or process output.
type dedicatedReviewer struct {
	Agent      string     `json:"agent"`
	RequestID  string     `json:"requestId"`
	Branch     string     `json:"branch"`
	Head       string     `json:"head"`
	AssignedAt time.Time  `json:"assignedAt"`
	Outcome    string     `json:"outcome,omitempty"`
	Decision   string     `json:"decision,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	RecordedAt *time.Time `json:"recordedAt,omitempty"`
}

// testResult is the bounded read-only projection of one specialist test result.
// Artifact contents, free-form detail and unknown fields never enter it.
type testResult struct {
	ID       string    `json:"id"`
	At       time.Time `json:"at"`
	Agent    string    `json:"agent"`
	Skill    string    `json:"skill,omitempty"`
	Role     string    `json:"role,omitempty"`
	Suite    string    `json:"suite"`
	Status   string    `json:"status"`
	Summary  string    `json:"summary,omitempty"`
	Artifact string    `json:"artifact,omitempty"`
	Head     string    `json:"head,omitempty"`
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
		if run.Workers != 0 || initial < 1 || initial > run.MaxAgents || run.MaxAgents > 256 {
			return run, errors.New("invalid run.json: expected 1..maxAgents initial agents within an agent limit of at most 256")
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
	run.Sandbox = sanitizeSandbox(run.Sandbox)
	if run.SandboxBlockedAttempts < 0 {
		run.SandboxBlockedAttempts = 0
	}
	return run, nil
}

// sanitizeSandbox keeps only a bounded, well-formed sandbox projection so a
// malformed or hand-edited run.json cannot inject arbitrary text or flags.
func sanitizeSandbox(s *sandboxInfo) *sandboxInfo {
	if s == nil || s.Mode != "docker" || strings.TrimSpace(s.Image) == "" {
		return nil
	}
	out := &sandboxInfo{
		Mode:                  "docker",
		Image:                 truncateText(strings.TrimSpace(s.Image), 300),
		Network:               s.Network,
		BoundaryVerified:      s.BoundaryVerified,
		NetworkVerified:       s.NetworkVerified,
		DockerDesktop:         truncateText(strings.TrimSpace(s.DockerDesktop), 160),
		DockerDesktopVerified: s.DockerDesktopVerified,
		LockProtocol:          truncateText(strings.TrimSpace(s.LockProtocol), 64),
	}
	switch out.Network {
	case "none", "bridge", "allowlist":
	default:
		out.Network = "unknown"
	}
	if !out.BoundaryVerified {
		out.NetworkVerified = false
	}
	if out.DockerDesktop == "" {
		out.DockerDesktopVerified = false
	}
	return out
}

func truncateText(value string, max int) string {
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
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
				t.QueueMs < 0 || t.AdapterMs < 0 || t.ModelMs < 0 || t.ToolMs < 0 || t.ModelRounds < 0 || t.ToolCalls < 0 ||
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

type snapshotOptions struct {
	ShowCode bool
}

func (r runFiles) snapshot() (snapshot, error) {
	return r.snapshotWithOptions(snapshotOptions{})
}

func (r runFiles) snapshotWithOptions(opts snapshotOptions) (snapshot, error) {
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
		id.SkillName = strings.TrimSpace(id.SkillName)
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
	if err := r.collectUsage(&s); err != nil {
		return snapshot{}, err
	}
	if err := r.collectEvents(&s); err != nil {
		return snapshot{}, err
	}
	if err := r.collectReviewers(&s); err != nil {
		return snapshot{}, err
	}
	if err := r.collectTestResults(&s); err != nil {
		return snapshot{}, err
	}
	if err := r.collectRuntimeEvents(&s); err != nil {
		return snapshot{}, err
	}
	if err := r.collectLivePhases(&s); err != nil {
		return snapshot{}, err
	}
	if opts.ShowCode {
		s.Code = collectCodeView(r, run)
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

var (
	testResultID       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	testResultArtifact = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}(/[A-Za-z0-9][A-Za-z0-9._-]{0,127})*$`)
	testResultSkill    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
)

func boundedTestText(s string, limit int) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\n', '\r', '\t':
			b.WriteByte(' ')
		default:
			if r < 0x20 || r == 0x7f {
				continue
			}
			b.WriteRune(r)
		}
	}
	runes := []rune(strings.TrimSpace(b.String()))
	if len(runes) <= limit {
		return string(runes)
	}
	if limit <= 1 {
		return string(runes[:limit])
	}
	return string(runes[:limit-1]) + "…"
}

func cleanTestResult(raw testResult) (testResult, bool) {
	raw.ID = strings.TrimSpace(raw.ID)
	if !testResultID.MatchString(raw.ID) || raw.At.IsZero() || !agentName.MatchString(raw.Agent) {
		return testResult{}, false
	}
	switch raw.Status {
	case "passed", "failed", "error", "skipped":
	default:
		return testResult{}, false
	}
	suite := boundedTestText(raw.Suite, 120)
	if suite == "" {
		return testResult{}, false
	}
	skill := strings.TrimSpace(raw.Skill)
	if skill == "system" || strings.HasPrefix(skill, "agent-") || !testResultSkill.MatchString(skill) {
		skill = ""
	}
	role := strings.ToLower(strings.TrimSpace(raw.Role))
	if role != "tester" && role != "judge" {
		role = ""
	}
	head := strings.TrimSpace(raw.Head)
	if len(head) > 100 || strings.ContainsAny(head, " \t\r\n\x00") {
		head = ""
	}
	artifact := strings.TrimSpace(raw.Artifact)
	if len(artifact) > 200 || strings.Contains(artifact, "..") || strings.HasPrefix(artifact, "/") || !testResultArtifact.MatchString(artifact) {
		artifact = ""
	}
	return testResult{
		ID: raw.ID, At: raw.At.UTC(), Agent: raw.Agent, Skill: skill, Role: role,
		Suite: suite, Status: raw.Status, Summary: boundedTestText(raw.Summary, 500),
		Artifact: artifact, Head: head,
	}, true
}

// collectTestResults reads the optional bounded specialist result index.
// Older runs and disabled tester skills have no file and stay unchanged.
func (r runFiles) collectTestResults(s *snapshot) error {
	if err := readLog(r, "test-results.jsonl", func(raw testResult) {
		if result, ok := cleanTestResult(raw); ok {
			s.TestResults = append(s.TestResults, result)
		}
	}); err != nil {
		return err
	}
	sort.SliceStable(s.TestResults, func(i, j int) bool {
		a, b := s.TestResults[i], s.TestResults[j]
		if !a.At.Equal(b.At) {
			return a.At.Before(b.At)
		}
		return a.ID < b.ID
	})
	return nil
}

func firstTime[T any](values []T, at func(T) time.Time) time.Time {
	for _, v := range values {
		if t := at(v); !t.IsZero() {
			return t
		}
	}
	return time.Time{}
}

func (r runFiles) collectUsage(s *snapshot) error {
	type rawUsage struct {
		At               string   `json:"at"`
		Agent            string   `json:"agent"`
		Slot             string   `json:"slot"`
		Account          string   `json:"account"`
		Turn             int      `json:"turn"`
		Model            string   `json:"model"`
		InputTokens      *int64   `json:"inputTokens"`
		OutputTokens     *int64   `json:"outputTokens"`
		CacheReadTokens  *int64   `json:"cacheReadTokens"`
		CacheWriteTokens *int64   `json:"cacheWriteTokens"`
		TotalTokens      *int64   `json:"totalTokens"`
		CostUSD          *float64 `json:"costUsd"`
		Source           string   `json:"source"`
	}
	var raw []rawUsage
	if err := readLog(r, "usage.jsonl", func(u rawUsage) { raw = append(raw, u) }); err != nil {
		return err
	}
	records := make([]usageRecord, 0, len(raw))
	for i, u := range raw {
		at, err := time.Parse(time.RFC3339Nano, u.At)
		agent, slot, account := u.Agent, u.Slot, u.Account
		if agent == "" {
			agent = account
		}
		if agent == "" {
			agent = slot
		}
		if err != nil || agent == "" || u.Turn < 1 {
			return fmt.Errorf("invalid usage.jsonl record %d: expected timestamp, agent and positive turn", i+1)
		}
		if slot == "" {
			slot = agent
		}
		if account == "" {
			account = agent
		}
		model, source := u.Model, u.Source
		if model == "" {
			model = "unknown"
		}
		if source == "" {
			source = "unknown"
		}
		rec := usageRecord{
			At: at.UTC(), Agent: agent, Slot: slot, Account: account, Turn: u.Turn, Model: model,
			InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
			CacheReadTokens: u.CacheReadTokens, CacheWriteTokens: u.CacheWriteTokens,
			TotalTokens: u.TotalTokens, CostUSD: u.CostUSD, Source: source,
		}
		for _, tok := range []*int64{rec.InputTokens, rec.OutputTokens, rec.CacheReadTokens, rec.CacheWriteTokens, rec.TotalTokens} {
			if tok != nil && *tok < 0 {
				return fmt.Errorf("invalid usage.jsonl record %d: negative tokens", i+1)
			}
		}
		if rec.CostUSD != nil && *rec.CostUSD < 0 {
			return fmt.Errorf("invalid usage.jsonl record %d: negative cost", i+1)
		}
		resolveUsageTotal(&rec)
		records = append(records, rec)
	}
	sort.SliceStable(records, func(i, j int) bool { return records[i].At.Before(records[j].At) })
	if len(records) > 0 {
		s.Usage = records
	}

	// Known coverage per agent and turn. A turn with no reported token or cost
	// value is unknown, never zero; this includes legacy turns recorded before
	// usage logging existed.
	type coverage struct{ tokens, cost bool }
	known := make(map[string]*coverage)
	usageAgent := func(u usageRecord) string {
		if u.Account != "" {
			return u.Account
		}
		if u.Slot != "" {
			return u.Slot
		}
		return u.Agent
	}
	turnKey := func(agent string, turn int) string { return agent + "\n" + strconv.Itoa(turn) }
	for _, u := range records {
		k := turnKey(usageAgent(u), u.Turn)
		c := known[k]
		if c == nil {
			c = &coverage{}
			known[k] = c
		}
		if u.TotalTokens != nil {
			c.tokens = true
		}
		if u.CostUSD != nil {
			c.cost = true
		}
	}

	agents := make(map[string]*agentUsage)
	bucket := func(agent string) *agentUsage {
		if agent == "" {
			return nil
		}
		a := agents[agent]
		if a == nil {
			a = &agentUsage{Agent: agent}
			agents[agent] = a
		}
		return a
	}
	var overall usageSummary
	addRecord := func(sum *usageSummary, u usageRecord) {
		sum.Records++
		if u.TotalTokens != nil {
			sum.TotalTokens += *u.TotalTokens
			sum.KnownTokenRecords++
		} else {
			sum.UnknownTokenRecords++
		}
		if u.CostUSD != nil {
			sum.CostUSD += *u.CostUSD
			sum.KnownCostRecords++
		} else {
			sum.UnknownCostRecords++
		}
	}
	for _, id := range s.Identities {
		agent := id.Account
		if agent == "" {
			agent = id.Slot
		}
		bucket(agent)
	}
	sources := make(map[string]map[string]bool)
	models := make(map[string]map[string]bool)
	for _, u := range records {
		agent := usageAgent(u)
		a := bucket(agent)
		addRecord(&a.usageSummary, u)
		addRecord(&overall, u)
		if sources[agent] == nil {
			sources[agent] = make(map[string]bool)
			models[agent] = make(map[string]bool)
		}
		sources[agent][u.Source] = true
		models[agent][u.Model] = true
	}
	for _, t := range s.Turns {
		agent := t.Account
		if agent == "" {
			agent = t.Slot
		}
		a := bucket(agent)
		if a == nil {
			continue
		}
		a.Turns++
		overall.Turns++
		c := known[turnKey(agent, t.Turn)]
		if c == nil || !c.tokens {
			a.UnknownTokenTurns++
			overall.UnknownTokenTurns++
		}
		if c == nil || !c.cost {
			a.UnknownCostTurns++
			overall.UnknownCostTurns++
		}
	}
	for name, a := range agents {
		for source := range sources[name] {
			a.Sources = append(a.Sources, source)
		}
		for model := range models[name] {
			a.Models = append(a.Models, model)
		}
		sort.Strings(a.Sources)
		sort.Strings(a.Models)
		s.UsageByAgent = append(s.UsageByAgent, *a)
	}
	sort.Slice(s.UsageByAgent, func(i, j int) bool { return s.UsageByAgent[i].Agent < s.UsageByAgent[j].Agent })
	s.UsageSummary = overall
	return nil
}

func resolveUsageTotal(u *usageRecord) {
	if u.TotalTokens != nil {
		return
	}
	var total int64
	known := false
	for _, value := range []*int64{u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens} {
		if value != nil {
			total += *value
			known = true
		}
	}
	if known {
		u.TotalTokens = &total
	}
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

type reviewerRecord struct {
	Seq       int
	Agent     string
	RequestID string
	Branch    string
	Head      string
	CreatedAt time.Time
}

type reviewerOutcomeRecord struct {
	Seq       int
	Agent     string
	RequestID string
	Branch    string
	Head      string
	Outcome   string
	Decision  string
	Reason    string
	CreatedAt time.Time
}

// collectReviewers joins the fixed auto-reviewer assignment/outcome artifacts
// with recorded review decisions. Older runs have neither file and stay empty.
func (r runFiles) collectReviewers(s *snapshot) error {
	var assignments []dedicatedReviewer
	byAgent := make(map[string]int)
	err := readLog(r, "auto-reviewers.jsonl", func(raw reviewerRecord) {
		if !agentName.MatchString(raw.Agent) || strings.TrimSpace(raw.RequestID) == "" ||
			strings.TrimSpace(raw.Branch) == "" || strings.TrimSpace(raw.Head) == "" || raw.CreatedAt.IsZero() {
			return
		}
		at := raw.CreatedAt.UTC()
		record := dedicatedReviewer{
			Agent: raw.Agent, RequestID: strings.TrimSpace(raw.RequestID),
			Branch: strings.TrimSpace(raw.Branch), Head: strings.TrimSpace(raw.Head), AssignedAt: at,
		}
		if i, ok := byAgent[record.Agent]; ok {
			assignments[i] = record
			return
		}
		byAgent[record.Agent] = len(assignments)
		assignments = append(assignments, record)
	})
	if err != nil {
		return err
	}
	var outcomes []reviewerOutcomeRecord
	if err := readLog(r, "auto-reviewer-outcomes.jsonl", func(raw reviewerOutcomeRecord) {
		if !agentName.MatchString(raw.Agent) || strings.TrimSpace(raw.RequestID) == "" ||
			strings.TrimSpace(raw.Branch) == "" || strings.TrimSpace(raw.Head) == "" || raw.CreatedAt.IsZero() {
			return
		}
		outcomes = append(outcomes, raw)
	}); err != nil {
		return err
	}
	// A review decision recorded for the exact assigned request and head is an
	// outcome even when an older runner did not write the outcome log.
	type reviewDecision struct {
		decision string
		at       time.Time
	}
	decisions := make(map[string]reviewDecision)
	if err := readLog(r, "reviews.jsonl", func(rec reviewRecord) {
		if rec.Kind != "review" || rec.ReviewerAccount == "" || rec.RequestID == "" || rec.CreatedAt.IsZero() {
			return
		}
		if rec.Decision != "approve" && rec.Decision != "changes" {
			return
		}
		key := rec.ReviewerAccount + "\n" + rec.RequestID + "\n" + rec.Branch + "\n" + rec.Head
		if prior, ok := decisions[key]; !ok || !rec.CreatedAt.Before(prior.at) {
			decisions[key] = reviewDecision{decision: rec.Decision, at: rec.CreatedAt.UTC()}
		}
	}); err != nil {
		return err
	}
	for _, raw := range outcomes {
		agent := strings.TrimSpace(raw.Agent)
		outcome := strings.ToLower(strings.TrimSpace(raw.Outcome))
		if outcome != "submitted" && outcome != "skipped" {
			continue
		}
		decision := strings.ToLower(strings.TrimSpace(raw.Decision))
		reason := strings.ToLower(strings.TrimSpace(raw.Reason))
		if outcome == "submitted" && decision != "approve" && decision != "changes" {
			continue
		}
		if outcome == "skipped" && reason == "" {
			continue
		}
		at := raw.CreatedAt.UTC()
		i, ok := byAgent[agent]
		if !ok {
			// Keep a terminal outcome even if the assignment artifact is missing.
			record := dedicatedReviewer{
				Agent: agent, RequestID: strings.TrimSpace(raw.RequestID),
				Branch: strings.TrimSpace(raw.Branch), Head: strings.TrimSpace(raw.Head), AssignedAt: at,
			}
			byAgent[agent] = len(assignments)
			assignments = append(assignments, record)
			i = byAgent[agent]
		}
		current := assignments[i]
		if current.RecordedAt != nil && at.Before(*current.RecordedAt) {
			continue
		}
		current.Outcome = outcome
		current.RecordedAt = &at
		if outcome == "submitted" {
			current.Decision, current.Reason = decision, ""
		} else {
			current.Decision, current.Reason = "", reason
		}
		assignments[i] = current
	}
	for i := range assignments {
		record := &assignments[i]
		if record.Outcome != "" {
			continue
		}
		key := record.Agent + "\n" + record.RequestID + "\n" + record.Branch + "\n" + record.Head
		if decision, ok := decisions[key]; ok {
			at := decision.at
			record.Outcome, record.Decision, record.RecordedAt = "submitted", decision.decision, &at
		}
	}
	if len(assignments) == 0 {
		return nil
	}
	sort.SliceStable(assignments, func(i, j int) bool {
		if !assignments[i].AssignedAt.Equal(assignments[j].AssignedAt) {
			return assignments[i].AssignedAt.Before(assignments[j].AssignedAt)
		}
		return assignments[i].Agent < assignments[j].Agent
	})
	s.Reviewers = assignments
	for _, record := range assignments {
		assignmentText := fmt.Sprintf("%s · %s · %s at %s", record.Agent, record.RequestID, record.Branch, record.Head)
		s.Events = append(s.Events, event{
			At: record.AssignedAt, Slot: record.Agent, Account: record.Agent,
			Kind: "reviewer", Label: "Dedicated reviewer assigned", Text: assignmentText,
		})
		if record.RecordedAt == nil {
			continue
		}
		label := "Dedicated reviewer skipped (unavailable)"
		switch {
		case record.Outcome == "submitted" && record.Decision == "approve":
			label = "Dedicated reviewer approved"
		case record.Outcome == "submitted" && record.Decision == "changes":
			label = "Dedicated reviewer requested changes"
		case record.Outcome == "skipped":
			label = "Dedicated reviewer skipped (" + record.Reason + ")"
		}
		s.Events = append(s.Events, event{
			At: *record.RecordedAt, Slot: record.Agent, Account: record.Agent,
			Kind: "reviewer", Label: label, Text: assignmentText,
		})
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
		e.Kind, e.Slot, e.Account, e.Label = "merge", r.MergedBySlot, r.MergedByAccount, "Merged into team branch"
		description = fmt.Sprintf("%s → team branch at %.12s", r.Branch, r.Commit)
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
