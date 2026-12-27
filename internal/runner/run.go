// Package runner executes bounded turns in an isolated local team repository.
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ivolejon/neil/internal/gitutil"
	"github.com/ivolejon/neil/internal/integration"
	"github.com/ivolejon/neil/internal/sandbox"
	"github.com/ivolejon/neil/internal/store"
)

const (
	dateFormat          = "2006-01-02T15:04:05.000Z"
	finalizationTimeout = 30 * time.Second
)

type progress struct {
	mu  sync.Mutex
	out io.Writer
}

func (p *progress) log(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprintf(p.out, format, args...)
}

type runRecord struct {
	Repo                   string              `json:"repo"`
	Base                   string              `json:"base"`
	InitialAgents          int                 `json:"initialAgents"`
	PartitionInitialAgents bool                `json:"partitionInitialAgents,omitempty"`
	MaxAgents              int                 `json:"maxAgents"`
	AgentLimitMode         string              `json:"agentLimitMode"`
	PeerReview             bool                `json:"peerReview"`
	AutoMerge              bool                `json:"autoMerge"`
	Checks                 string              `json:"checks"`
	BuildCache             bool                `json:"buildCache,omitempty"`
	Sandbox                *sandbox.Record     `json:"sandbox,omitempty"`
	SandboxBlocked         int                 `json:"sandboxBlockedAttempts,omitempty"`
	ClaimTTL               int                 `json:"claimTtlSeconds"`
	Status                 string              `json:"status"`
	StartedAt              string              `json:"startedAt"`
	Main                   string              `json:"main,omitempty"`
	OutputVersion          int                 `json:"outputVersion"`
	ResultBranch           string              `json:"resultBranch,omitempty"`
	PatchPath              string              `json:"patchPath,omitempty"`
	PullRequestURL         string              `json:"pullRequestUrl,omitempty"`
	AgentsUsed             int                 `json:"agentsUsed"`
	Turns                  int                 `json:"turns"`
	TurnsByAgent           map[string]int      `json:"turnsByAgent"`
	SkillAgents            int                 `json:"skillAgents,omitempty"`
	SkillAgentsUsed        int                 `json:"skillAgentsUsed,omitempty"`
	SkillTurns             int                 `json:"skillTurns,omitempty"`
	SkillTurnsByAgent      map[string]int      `json:"skillTurnsByAgent,omitempty"`
	StopReason             string              `json:"stopReason,omitempty"`
	Usage                  *store.UsageSummary `json:"usage,omitempty"`
	Phases                 *phaseSummary       `json:"phases,omitempty"`
	Budget                 *budgetRunSummary   `json:"budget,omitempty"`
	Error                  string              `json:"error,omitempty"`
	FinishedAt             string              `json:"finishedAt,omitempty"`

	// baseBranch is the target repository's checked-out branch captured when
	// the run starts. Pull request publication must not derive it from the
	// branch checked out at finish time, which may have changed during the run.
	baseBranch string
}

// phaseSummary aggregates measured queue, adapter, check, review and merge
// phases for logs and the dashboard. Model/tool split comes from Pi JSON
// execution events; other adapters report adapter time only.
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

type budgetRunSummary struct {
	MaxTokens     int64   `json:"maxTokens,omitempty"`
	MaxCostUSD    float64 `json:"maxCostUsd,omitempty"`
	WarnAtPercent float64 `json:"warnAtPercent,omitempty"`
	Percent       float64 `json:"percent"`
	Exhausted     bool    `json:"exhausted,omitempty"`
	Reason        string  `json:"reason,omitempty"`
}

// budgetExhaustedError marks a run-policy stop, not an agent or adapter
// failure. Run converts it into a completed run with StopReason.
type budgetExhaustedError struct{ reason string }

func (e *budgetExhaustedError) Error() string { return e.reason }

// policyStopReason extracts a policy stop only when the entire error tree is
// that stop. Any genuine failure mixed in still fails the run.
func policyStopReason(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	if stop, ok := err.(*budgetExhaustedError); ok {
		return stop.reason, true
	}
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		reason := ""
		for _, child := range multi.Unwrap() {
			if child == nil {
				continue
			}
			r, ok := policyStopReason(child)
			if !ok {
				return "", false
			}
			if reason == "" {
				reason = r
			}
		}
		return reason, reason != ""
	}
	if inner := errors.Unwrap(err); inner != nil {
		return policyStopReason(inner)
	}
	return "", false
}

type reviewAssignment struct {
	RequestID string
	Branch    string
	Head      string
}

type agentState struct {
	id, cwd       string
	turns         int
	retired       bool
	running       bool
	request       *store.RecruitRequest
	review        *reviewAssignment
	notice        *reviewAssignment
	reviewOnly    bool
	partitionWait bool
	assignedItem  *store.WorkItem
}

type roster struct {
	agents                 []*agentState
	requestsHandled        int
	turns                  *turnRegistry
	budget                 *budgetPolicy
	ids                    *agentAllocator
	reviewDispatched       map[string]bool
	autoReviewerBranches   map[string]bool
	autoMergeHandled       map[string]bool
	pendingAutoMergeAgents map[string]bool
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return store.AtomicWrite(path, append(data, '\n'))
}

func setupTeam(ctx context.Context, dir, team, repo, base string) error {
	if _, err := gitutil.Run(ctx, dir, "init", "--bare", "--quiet", team); err != nil {
		return err
	}
	if _, err := gitutil.Run(ctx, team, "symbolic-ref", "HEAD", "refs/heads/main"); err != nil {
		return err
	}
	_, err := gitutil.RunLocal(ctx, team, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", repo, base+":refs/heads/main")
	return err
}

func (r *roster) onboard(ctx context.Context, dir, team string, request *store.RecruitRequest) (*agentState, error) {
	return r.onboardWithOptions(ctx, dir, team, request, store.OnboardOptions{})
}

func (r *roster) onboardWithOptions(ctx context.Context, dir, team string, request *store.RecruitRequest, opts store.OnboardOptions) (*agentState, error) {
	id := ""
	if r.ids != nil {
		id = r.ids.nextID()
	} else {
		id = fmt.Sprintf("agent-%d", len(r.agents)+1)
	}
	cwd := filepath.Join(dir, "agents", id, "checkout")
	if err := os.MkdirAll(filepath.Dir(cwd), 0700); err != nil {
		return nil, err
	}
	if _, err := gitutil.Run(ctx, dir, "clone", "--quiet", team, cwd); err != nil {
		return nil, err
	}
	for _, setting := range [][2]string{{"user.name", id}, {"user.email", id + "@neil.local"}, {"commit.gpgsign", "false"}, {"core.hooksPath", "/dev/null"}} {
		if _, err := gitutil.Run(ctx, cwd, "config", setting[0], setting[1]); err != nil {
			return nil, err
		}
	}
	if opts.ReviewOnly {
		// A dedicated reviewer may fetch/test the branch but cannot push code.
		if _, err := gitutil.Run(ctx, cwd, "config", "remote.origin.pushurl", "file:///nonexistent/neil-review-readonly"); err != nil {
			return nil, err
		}
	}
	if err := store.OnboardAgentWithOptions(dir, id, opts); err != nil {
		return nil, err
	}
	agent := &agentState{id: id, cwd: cwd, request: request, reviewOnly: opts.ReviewOnly}
	if opts.ReviewOnly {
		agent.review = &reviewAssignment{RequestID: opts.ReviewRequestID, Branch: opts.ReviewBranch, Head: opts.ReviewHead}
	}
	r.agents = append(r.agents, agent)
	return agent, nil
}

func mainHead(ctx context.Context, team string) (string, error) {
	head, err := gitutil.Run(ctx, team, "rev-parse", "refs/heads/main")
	return strings.TrimSpace(head), err
}

func executeTurn(ctx context.Context, p *progress, c config, id, cwd string, turn int, queuedAt time.Time, request *store.RecruitRequest, review, notice *reviewAssignment, assigned *store.WorkItem, partitionPeers int, dir, team, bin, task string, gate *wakeGate, turns *turnRegistry, budget *budgetPolicy) (bool, error) {
	snapshot, err := store.SnapshotForSlot(dir, id, id, turn == 1)
	if err != nil {
		return false, err
	}
	head, err := mainHead(ctx, team)
	if err != nil {
		return false, err
	}
	reviewContext := ""
	if review != nil {
		reviewContext = buildReviewDiffContext(ctx, team, head, review.Branch, review.Head)
	} else if notice != nil {
		reviewContext = buildReviewDiffContext(ctx, team, head, notice.Branch, notice.Head)
	}
	preloadContext := ""
	if turn == 1 && review == nil && notice == nil {
		preloadContext = buildPreloadedFilesContext(ctx, team, head, task)
	}
	rosterContext := ""
	if review == nil {
		coordinator := ""
		if assigned != nil {
			coordinator = assigned.CreatedBy
		} else if request != nil {
			coordinator = request.Requester
		}
		rosterContext = buildTeamRosterContext(dir, id, coordinator)
	}
	prompt := agentPrompt(task, dir, head, c, id, cwd, turn == 1, request, review, notice, reviewContext, preloadContext, rosterContext, assigned, partitionPeers, snapshot)
	// Read live usage after preparation, before committing to launch. A peer
	// can exhaust the budget while this turn waits for Git or reads its prompt.
	if err := budget.checkTurnBudget(dir); err != nil {
		return false, err
	}
	turnDir := filepath.Join(dir, "turns", id, fmt.Sprintf("t%d", turn))
	if err := os.MkdirAll(turnDir, 0700); err != nil {
		return false, err
	}
	if err := store.WriteCursor(dir, id, snapshot.NextCursor); err != nil {
		return false, err
	}
	if err := store.RecordMessageDeliveries(dir, id, snapshot.Messages); err != nil {
		return false, fmt.Errorf("record message deliveries for %s: %w", id, err)
	}
	startedAt := time.Now()
	turnFile := filepath.Join(turnDir, "turn.json")
	record := struct {
		Slot        string  `json:"slot"`
		Account     string  `json:"account"`
		Turn        int     `json:"turn"`
		Status      string  `json:"status"`
		Error       *string `json:"error"`
		StartedAt   string  `json:"startedAt"`
		DurationMs  int64   `json:"durationMs"`
		QueueMs     int64   `json:"queueMs"`
		AdapterMs   int64   `json:"adapterMs,omitempty"`
		ModelMs     int64   `json:"modelMs,omitempty"`
		ToolMs      int64   `json:"toolMs,omitempty"`
		ModelRounds int     `json:"modelRounds,omitempty"`
		ToolCalls   int     `json:"toolCalls,omitempty"`
		MainHead    string  `json:"mainHead"`
	}{Slot: id, Account: id, Turn: turn, Status: "running", StartedAt: startedAt.UTC().Format(dateFormat), QueueMs: startedAt.Sub(queuedAt).Milliseconds(), MainHead: head}
	if err := writeJSON(turnFile, record); err != nil {
		return false, err
	}
	turnCtx, cancelTurn := context.WithCancelCause(ctx)
	defer cancelTurn(nil)
	unregister := turns.register(id, cancelTurn, startedAt, turnDir)
	defer unregister()
	if review != nil {
		// A dedicated reviewer is only useful for an open assignment. If another
		// agent resolves or supersedes it while the adapter runs, stop the turn
		// promptly instead of waiting for it to finish and recording a skipped
		// outcome after a full wasted turn.
		monitorDone := make(chan struct{})
		defer close(monitorDone)
		go monitorReviewActionability(turnCtx, cancelTurn, monitorDone, dir, team, review)
	}
	emit := func(typ string, payload any) error {
		if _, err := store.AppendEvent(dir, store.AgentActor(id), typ, payload); err != nil {
			return fmt.Errorf("record %s event for %s: %w", typ, id, err)
		}
		return nil
	}
	if err := emit("turn.started", map[string]any{"turn": turn}); err != nil {
		return false, err
	}
	p.log("Starting %s turn %d\n", id, turn)
	appendUsage := func(usage store.UsageRecord) error {
		if _, err := store.AppendUsage(dir, usage); err != nil {
			return fmt.Errorf("record usage for %s turn %d: %w", id, turn, err)
		}
		return nil
	}
	// A configured wake backoff enables bounded retries within the same turn,
	// so the agent identity and turn registry are never started twice. Every
	// wait (including a global backoff caused by another agent) is bound to the
	// turn context, which carries run timeout and cancellation.
	attempts := 1
	if c.Wake.Backoff > 0 {
		attempts = maxWakeRetryAttempts
	}
	var failure error
	var live piUsageResult
	var adapterElapsed time.Duration
	for attempt := 1; ; attempt++ {
		if attempt > 1 && gate != nil {
			if waitErr := gate.wait(turnCtx); waitErr != nil {
				failure = waitErr
				break
			}
		}
		var stopFollowing func() piUsageResult
		if piJSONMode(c.Agent) {
			// Use the observation time for live events, not the turn's start time.
			stopFollowing = followPiUsage(filepath.Join(turnDir, "stdout.txt"), UsageMeta{Agent: id, Turn: turn}, appendUsage)
		}
		attemptStarted := time.Now()
		attemptFailure := c.runAdapter(turnCtx, c.Agent, c.Timeout, cwd, dir, bin, id, prompt, turnDir)
		adapterElapsed += time.Since(attemptStarted)
		var attemptLive piUsageResult
		if stopFollowing != nil {
			attemptLive = stopFollowing()
		}
		live.modelMs += attemptLive.modelMs
		live.toolMs += attemptLive.toolMs
		live.modelRounds += attemptLive.modelRounds
		live.toolCalls += attemptLive.toolCalls
		if attemptLive.reported {
			live.reported = true
		}
		if attemptLive.err != nil && live.err == nil {
			live.err = attemptLive.err
		}
		failure = attemptFailure
		if failure == nil || attempt >= attempts {
			break
		}
		if errors.Is(failure, errTurnStopped) || errors.Is(context.Cause(turnCtx), errTurnStopped) {
			break
		}
		if context.Cause(turnCtx) != nil {
			break
		}
		// A turn timeout is a bounded attempt outcome, not a rate-limit signal.
		if strings.Contains(failure.Error(), "timed out") {
			break
		}
		delay := c.wakeBackoff(attempt)
		if delay <= 0 {
			break
		}
		if gate != nil {
			gate.blockUntil(time.Now().Add(delay))
		}
		rateLimited := wakeRateLimited(adapterFailureOutput(turnDir) + "\n" + failure.Error())
		if err := emit("turn.backoff", map[string]any{
			"turn": turn, "attempt": attempt, "delayMs": delay.Milliseconds(), "rateLimited": rateLimited,
		}); err != nil {
			return false, err
		}
		reason := "adapter failure"
		if rateLimited {
			reason = "rate limit"
		}
		p.log("Backing off %s turn %d for %s (%s, attempt %d)\n", id, turn, delay, reason, attempt)
	}
	// Use the end-of-turn report (or an explicit unknown marker) only if
	// there was no live Pi usage. Never read and count the stdout again.
	usageErr := live.err
	if !live.reported && usageErr == nil {
		meta := UsageMeta{Agent: id, Turn: turn, At: record.StartedAt}
		for _, usage := range collectUsageFile(filepath.Join(turnDir, "usage-report.json"), meta) {
			if usageErr = appendUsage(usage); usageErr != nil {
				break
			}
		}
	}
	if budget != nil && budget.enabled() {
		if _, err := budget.check(dir); err != nil {
			usageErr = errors.Join(usageErr, err)
		}
	}
	record.AdapterMs = adapterElapsed.Milliseconds()
	record.ModelMs, record.ToolMs = live.modelMs, live.toolMs
	record.ModelRounds, record.ToolCalls = live.modelRounds, live.toolCalls
	record.Status, record.DurationMs = "completed", time.Since(startedAt).Milliseconds()
	if failure != nil && (errors.Is(failure, errTurnStopped) || errors.Is(context.Cause(turnCtx), errTurnStopped)) {
		// A stop_turn action ended this turn early. It is a graceful stop,
		// not a run failure, and the turn still counts against the budget.
		record.Status = "stopped"
		failure = nil
	} else if failure != nil {
		message := failure.Error()
		record.Status, record.Error = "failed", &message
	}
	eventPayload := map[string]any{
		"turn": turn, "status": record.Status, "durationMs": record.DurationMs,
		"queueMs": record.QueueMs, "adapterMs": record.AdapterMs,
	}
	if record.ModelRounds > 0 || record.ToolCalls > 0 {
		eventPayload["modelMs"] = record.ModelMs
		eventPayload["toolMs"] = record.ToolMs
		eventPayload["modelRounds"] = record.ModelRounds
		eventPayload["toolCalls"] = record.ToolCalls
	}
	eventErr := emit("turn.finished", eventPayload)
	return true, errors.Join(failure, usageErr, eventErr, writeJSON(turnFile, record))
}

func monitorReviewActionability(ctx context.Context, cancel context.CancelCauseFunc, done <-chan struct{}, dir, team string, review *reviewAssignment) {
	ticker := time.NewTicker(reviewActionabilityPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-ticker.C:
			actionable, _, err := integration.RequestState(dir, review.RequestID, review.Branch, review.Head)
			if err == nil && actionable {
				head, headErr := integration.LocalHead(team, review.Branch)
				actionable = headErr != nil || head == review.Head
			}
			if err == nil && !actionable {
				cancel(errTurnStopped)
				return
			}
		}
	}
}

// finishTurn runs only after the agent's turn has actually ended and was
// recorded successfully. An exhausted turn budget or a completed dedicated
// review assignment is retired immediately so capacity is freed safely.
func finishTurn(p *progress, c config, a *agentState, dir string) error {
	if a.reviewOnly && a.review != nil {
		if err := ensureReviewerFinalOutcome(p, dir, a); err != nil {
			return err
		}
	}
	identity, err := store.GetIdentity(dir, a.id)
	if err != nil {
		return fmt.Errorf("read identity for %s: %w", a.id, err)
	}
	if identity == nil || identity.Account != a.id || identity.Generation != 0 {
		return fmt.Errorf("missing or mismatched identity for %s", a.id)
	}
	switch identity.Status {
	case "retired":
		a.retired = true
	case "active":
		if a.reviewOnly {
			if _, _, err := store.RetireIdentity(dir, a.id, a.id, "Completed dedicated review assignment"); err != nil {
				return fmt.Errorf("retire dedicated reviewer %s: %w", a.id, err)
			}
			a.retired = true
		} else if a.turns >= c.MaxTurnsPerAgent {
			reason := fmt.Sprintf("Reached maxTurnsPerAgent (%d)", c.MaxTurnsPerAgent)
			if _, _, err := store.RetireIdentity(dir, a.id, a.id, reason); err != nil {
				return fmt.Errorf("retire %s after its final turn: %w", a.id, err)
			}
			a.retired = true
		}
	default:
		return fmt.Errorf("unexpected identity status for %s: %q", a.id, identity.Status)
	}
	p.log("Finished %s turn %d\n", a.id, a.turns)
	return nil
}

// adapterFailureOutput reads a bounded slice of the current attempt output for
// rate-limit classification. It never enters events or prompts.
func adapterFailureOutput(turnDir string) string {
	var output strings.Builder
	for _, name := range []string{"stderr.txt", "stdout.txt"} {
		f, err := os.Open(filepath.Join(turnDir, name))
		if err != nil {
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(f, 64<<10))
		f.Close()
		if len(data) == 0 {
			continue
		}
		if output.Len() > 0 {
			output.WriteByte('\n')
		}
		output.Write(data)
	}
	return output.String()
}

// wakeGate distributes a global backoff deadline without cancelling in-flight
// turns. Waiters stop immediately on run timeout or context cancellation.
type wakeGate struct {
	mu    sync.Mutex
	until time.Time
}

func (g *wakeGate) blockUntil(deadline time.Time) {
	g.mu.Lock()
	if deadline.After(g.until) {
		g.until = deadline
	}
	g.mu.Unlock()
}

func (g *wakeGate) wait(ctx context.Context) error {
	for {
		g.mu.Lock()
		until := g.until
		g.mu.Unlock()
		if delay := time.Until(until); delay > 0 {
			if err := wait(ctx, delay); err != nil {
				return err
			}
			continue
		}
		return context.Cause(ctx)
	}
}

func wait(ctx context.Context, delay time.Duration) error {
	if delay == 0 {
		return context.Cause(ctx)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
	return context.Cause(ctx)
}

const (
	recruitmentPollInterval = 100 * time.Millisecond
	// A dedicated reviewer's turn is stopped if its review request is resolved
	// or superseded while the adapter is still running.
	reviewActionabilityPollInterval = 250 * time.Millisecond
)

type reviewerSkip struct {
	reason string
}

type turnOutcome struct {
	agent    *agentState
	turn     int
	executed bool
	skipped  *reviewerSkip
	err      error
}

type autoMergeOutcome struct {
	agent   *agentState
	request integration.RequestInfo
	result  integration.MergeResult
	err     error
}

func (r *roster) activeCount() int {
	active := 0
	for _, agent := range r.agents {
		if !agent.retired {
			active++
		}
	}
	return active
}

func reviewDispatchKey(branch, head string) string {
	return branch + "\x00" + head
}

func (r *roster) eligibleIdleReviewer(req integration.OpenRequest) *agentState {
	for _, agent := range r.agents {
		if agent.retired || agent.running || agent.reviewOnly || agent.partitionWait || r.pendingAutoMergeAgents[agent.id] {
			continue
		}
		if agent.id == req.AuthorAccount || (req.AuthorSlot != "" && agent.id == req.AuthorSlot) {
			continue
		}
		return agent
	}
	return nil
}

func sameReviewAssignment(a *reviewAssignment, req integration.OpenRequest) bool {
	return a != nil && a.RequestID == req.ID && a.Branch == req.Branch && a.Head == req.Head
}

// handlingReviewer reports whether an active agent is already working on this
// exact request/head: either a scheduled notice dispatched to an ordinary
// agent or a dedicated reviewer currently running its assigned turn.
func (r *roster) handlingReviewer(req integration.OpenRequest) *agentState {
	for _, agent := range r.agents {
		if agent.retired || !agent.running {
			continue
		}
		if agent.reviewOnly {
			if sameReviewAssignment(agent.review, req) {
				return agent
			}
			continue
		}
		if agent.id == req.AuthorAccount || (req.AuthorSlot != "" && agent.id == req.AuthorSlot) {
			continue
		}
		if sameReviewAssignment(agent.notice, req) {
			return agent
		}
	}
	return nil
}

func reviewSkipText(reason string) string {
	switch reason {
	case "resolved":
		return "review request is already resolved"
	case "superseded":
		return "review request was superseded by a newer head"
	case "unavailable":
		return "review request is unavailable"
	default:
		return "review request is no longer actionable"
	}
}

func recordReviewerOutcome(p *progress, dir string, a *agentState, outcome, decision, reason string) error {
	if a.review == nil {
		return fmt.Errorf("auto-reviewer %s has no assigned review request", a.id)
	}
	existing, err := store.ReviewerOutcomeFor(dir, a.id)
	if err != nil {
		return fmt.Errorf("read reviewer outcome for %s: %w", a.id, err)
	}
	if existing != nil {
		return nil
	}
	record := store.ReviewerOutcome{
		Agent: a.id, RequestID: a.review.RequestID, Branch: a.review.Branch, Head: a.review.Head,
		Outcome: outcome, Decision: decision, Reason: reason,
	}
	if err := store.AppendReviewerOutcome(dir, record); err != nil {
		return fmt.Errorf("record reviewer outcome for %s: %w", a.id, err)
	}
	payload := map[string]any{
		"agent": a.id, "requestId": a.review.RequestID, "branch": a.review.Branch,
		"head": a.review.Head, "outcome": outcome,
	}
	if decision != "" {
		payload["decision"] = decision
	}
	if reason != "" {
		payload["reason"] = reason
	}
	if _, err := store.AppendEvent(dir, store.SystemActor(), "review.auto_outcome", payload); err != nil {
		return fmt.Errorf("record reviewer outcome event for %s: %w", a.id, err)
	}
	if outcome == "skipped" {
		p.log("Auto-reviewer %s skipped %s branch=%s head=%s: %s\n", a.id, a.review.RequestID, a.review.Branch, a.review.Head, reviewSkipText(reason))
	} else {
		p.log("Auto-reviewer %s submitted %s for %s branch=%s head=%s\n", a.id, decision, a.review.RequestID, a.review.Branch, a.review.Head)
	}
	return nil
}

func ensureReviewerFinalOutcome(p *progress, dir string, a *agentState) error {
	existing, err := store.ReviewerOutcomeFor(dir, a.id)
	if err != nil {
		return fmt.Errorf("read reviewer outcome for %s: %w", a.id, err)
	}
	if existing != nil {
		return nil
	}
	actionable, reason, err := integration.RequestActionable(dir, a.cwd, a.review.RequestID, a.review.Branch, a.review.Head)
	if err != nil {
		return fmt.Errorf("check assignment for dedicated reviewer %s: %w", a.id, err)
	}
	if actionable {
		reason = "unavailable"
	}
	return recordReviewerOutcome(p, dir, a, "skipped", "", reason)
}

// retireSkippedReviewer records why a dedicated reviewer never started its
// turn and retires its identity without running an adapter or touching code.
func (r *roster) retireSkippedReviewer(p *progress, dir string, a *agentState, reason string) error {
	if a.review == nil {
		return fmt.Errorf("auto-reviewer %s has no assigned review request", a.id)
	}
	if err := recordReviewerOutcome(p, dir, a, "skipped", "", reason); err != nil {
		return err
	}
	identity, err := store.GetIdentity(dir, a.id)
	if err != nil {
		return fmt.Errorf("read identity for %s: %w", a.id, err)
	}
	if identity != nil && identity.Status == "active" {
		if _, _, err := store.RetireIdentity(dir, a.id, a.id, "Skipped dedicated review assignment: "+reviewSkipText(reason)); err != nil {
			return fmt.Errorf("retire skipped dedicated reviewer %s: %w", a.id, err)
		}
	}
	a.retired = true
	return nil
}

// hasActiveAutoReviewerForBranch reports whether a dedicated reviewer for this
// branch is still active on any head. Once that reviewer retires (for example
// after requesting changes), a later head may recruit a fresh reviewer.
func (r *roster) hasActiveAutoReviewerForBranch(branch string) bool {
	for _, agent := range r.agents {
		if agent.retired || !agent.reviewOnly || agent.review == nil {
			continue
		}
		if agent.review.Branch == branch {
			return true
		}
	}
	return false
}

// hasOtherActiveReviewer reports whether any non-author ordinary agent is
// still active, even if busy. Active peers are preferred over dedicated
// fallback reviewers; fallback recruitment is only for the case where no
// other ordinary agent exists at all. Idle peers are woken for the request
// and busy peers can pick it up when their turn ends.
func (r *roster) hasOtherActiveReviewer(req integration.OpenRequest) bool {
	for _, agent := range r.agents {
		if agent.retired || agent.reviewOnly {
			continue
		}
		if agent.id == req.AuthorAccount || (req.AuthorSlot != "" && agent.id == req.AuthorSlot) {
			continue
		}
		return true
	}
	return false
}

func autoReviewerTask(req integration.OpenRequest) string {
	return fmt.Sprintf(
		"Review branch %s at exact head %s (review request %s). Fetch the branch, inspect the diff, and run relevant tests. Then approve with 'neil review approve %s --note \"...\"' or request changes with 'neil review changes %s --note \"...\"'. Do not modify repository code, do not edit, do not commit, do not push, do not claim work, and do not merge. If the branch head moved or the request was superseded, do not approve it. Retire with 'neil retire --reason \"...\"' after reporting your decision.",
		req.Branch, req.Head, req.ID, req.ID, req.ID,
	)
}

// recruitAutoReviewer queues and accepts one dedicated, read-only reviewer for
// an open request. Callers deduplicate per branch/head before invoking it.
func (r *roster) recruitAutoReviewer(ctx context.Context, p *progress, c config, dir, team string, req integration.OpenRequest, launch func(*agentState)) error {
	request, err := store.AppendRecruitRequestFrom(dir, store.SystemActor(), autoReviewerTask(req))
	if err != nil {
		return fmt.Errorf("queue auto-reviewer for %s: %w", req.ID, err)
	}
	decision := store.RecruitDecision{RequestID: request.ID, Status: "rejected"}
	agent, err := r.onboardWithOptions(ctx, dir, team, &request, store.OnboardOptions{
		ReviewOnly: true, ReviewRequestID: req.ID, ReviewBranch: req.Branch, ReviewHead: req.Head,
	})
	if err != nil {
		decision.Reason = "unable to prepare an agent: " + err.Error()
		r.requestsHandled++
		if appendErr := store.AppendRecruitDecision(dir, decision); appendErr != nil {
			return errors.Join(fmt.Errorf("auto-reviewer for %s: %w", req.ID, err), fmt.Errorf("record recruit decision %s: %w", request.ID, appendErr))
		}
		p.log("Auto-reviewer for %s rejected: %s\n", req.ID, decision.Reason)
		return fmt.Errorf("auto-reviewer for %s: %w", req.ID, err)
	}
	decision.Status, decision.Agent = "accepted", agent.id
	if err := store.AppendRecruitDecision(dir, decision); err != nil {
		return fmt.Errorf("record recruit decision %s: %w", request.ID, err)
	}
	if err := store.AppendAutoReviewer(dir, store.AutoReviewer{
		Agent: agent.id, RequestID: req.ID, Branch: req.Branch, Head: req.Head,
	}); err != nil {
		return fmt.Errorf("record auto-reviewer %s: %w", agent.id, err)
	}
	r.requestsHandled++
	if _, err := store.AppendEvent(dir, store.SystemActor(), "review.auto_recruited", map[string]any{
		"agent": agent.id, "requestId": req.ID, "branch": req.Branch, "head": req.Head,
	}); err != nil {
		return fmt.Errorf("record auto-reviewer event for %s: %w", agent.id, err)
	}
	p.log("Auto-reviewer %s recruited for %s branch=%s head=%s (recruit request %s)\n", agent.id, req.ID, req.Branch, req.Head, request.ID)
	launch(agent)
	return nil
}

func (r *roster) agentByID(id string) *agentState {
	for _, agent := range r.agents {
		if agent.id == id && !agent.retired {
			return agent
		}
	}
	return nil
}

// autoMergeHasRemainingWork reports whether the author still owns unmerged
// review work, open claims or claimed work items after an auto-merge.
func autoMergeHasRemainingWork(dir, agentID string) bool {
	if requests, err := integration.UnmergedRequests(dir); err == nil {
		for _, req := range requests {
			if req.AuthorAccount == agentID || (req.AuthorSlot != "" && req.AuthorSlot == agentID) {
				return true
			}
		}
	}
	if notes, err := store.ReadJSONL[store.Note](store.RunPaths(dir).Board); err == nil {
		for _, claim := range store.OpenClaims(notes, time.Now()) {
			if claim.Account == agentID {
				return true
			}
		}
	}
	if items, err := store.ReadWorkItems(dir); err == nil {
		for _, item := range items {
			if item.Status == store.WorkItemClaimed && item.Owner == agentID {
				return true
			}
		}
	}
	return false
}

func boundAutoMergeError(err error) string {
	text := strings.TrimSpace(err.Error())
	runes := []rune(text)
	if len(runes) > 1200 {
		return string(runes[:1199]) + "…"
	}
	return text
}

func (r *roster) runRounds(ctx context.Context, p *progress, c config, dir, team, bin, task string) error {
	if r.reviewDispatched == nil {
		r.reviewDispatched = make(map[string]bool)
	}
	if r.autoReviewerBranches == nil {
		r.autoReviewerBranches = make(map[string]bool)
	}
	if r.autoMergeHandled == nil {
		r.autoMergeHandled = make(map[string]bool)
	}
	if r.pendingAutoMergeAgents == nil {
		r.pendingAutoMergeAgents = make(map[string]bool)
	}
	outcomes := make(chan turnOutcome)
	mergeOutcomes := make(chan autoMergeOutcome, 256)
	pendingMerges := make(map[string]bool)
	gate := &wakeGate{}
	poll := time.NewTicker(recruitmentPollInterval)
	defer poll.Stop()
	var failureErr, policyStop error
	recordError := func(err error) {
		if _, ok := err.(*budgetExhaustedError); ok {
			policyStop = err
		} else {
			failureErr = errors.Join(failureErr, err)
		}
	}
	running := 0
	var nextLaunch time.Time
	ctxDone := ctx.Done()
	reviewReadLogged := false
	recruitPoll := false

	startTurn := func(agent *agentState, notice *reviewAssignment) {
		queuedAt := time.Now()
		agent.running = true
		agent.notice = notice
		running++
		turn := agent.turns + 1
		request := agent.request
		review := agent.review
		assigned := agent.assignedItem
		agent.assignedItem = nil
		partitionPeers := 0
		if assigned == nil && request == nil && review == nil && turn == 1 {
			for _, peer := range r.agents {
				if peer.partitionWait && !peer.retired {
					partitionPeers++
				}
			}
		}
		id, cwd := agent.id, agent.cwd
		reviewOnly := agent.reviewOnly
		delay := time.Duration(0)
		now := time.Now()
		if now.Before(nextLaunch) {
			delay = nextLaunch.Sub(now)
		}
		// Ramp adds launch spacing only above the configured team threshold;
		// it never changes agent permissions, claims, review, or merge rules.
		nextLaunch = now.Add(delay).Add(c.WakeStagger).Add(c.wakeRampSpacing(r.activeCount()))
		go func() {
			executed := false
			err := wait(ctx, delay)
			if err == nil && gate != nil {
				err = gate.wait(ctx)
			}
			if err == nil && reviewOnly && review != nil {
				// Re-check right before a dedicated reviewer starts its turn; a
				// peer may have resolved or superseded the request while it was
				// queued or staggered. Skip without running an adapter.
				actionable, reason, checkErr := integration.RequestActionable(dir, cwd, review.RequestID, review.Branch, review.Head)
				if checkErr != nil {
					err = fmt.Errorf("check auto-reviewer assignment for %s: %w", id, checkErr)
				} else if !actionable {
					outcomes <- turnOutcome{agent: agent, turn: turn, skipped: &reviewerSkip{reason: reason}}
					return
				}
			}
			if err == nil {
				executed, err = executeTurn(ctx, p, c, id, cwd, turn, queuedAt, request, review, notice, assigned, partitionPeers, dir, team, bin, task, gate, r.turns, r.budget)
			}
			outcomes <- turnOutcome{agent: agent, turn: turn, executed: executed, err: err}
		}()
	}

	startAutoMerge := func(agent *agentState, req integration.RequestInfo) {
		key := reviewDispatchKey(req.Branch, req.Head)
		if pendingMerges[key] || r.autoMergeHandled[key] || r.pendingAutoMergeAgents[agent.id] {
			return
		}
		r.autoMergeHandled[key] = true
		pendingMerges[key] = true
		r.pendingAutoMergeAgents[agent.id] = true
		p.log("Auto-merging approved %s branch=%s head=%s for %s\n", req.ID, req.Branch, req.Head, agent.id)
		go func() {
			result, err := integration.MergeWithResultWithSandbox(ctx, dir, agent.cwd, agent.id, agent.id, req.Branch, c.PeerReview, c.Checks, c.buildCacheDir, c.sandboxRuntime)
			// Always deliver the outcome so a cancelled run cannot leave a
			// pending merge blocking quiescence.
			mergeOutcomes <- autoMergeOutcome{agent: agent, request: req, result: result, err: err}
		}()
	}

	handleAutoMerge := func(out autoMergeOutcome) {
		key := reviewDispatchKey(out.request.Branch, out.request.Head)
		delete(pendingMerges, key)
		delete(r.pendingAutoMergeAgents, out.agent.id)
		if out.err != nil {
			p.log("Auto-merge failed for %s branch=%s: %v\n", out.request.ID, out.request.Branch, out.err)
			if context.Cause(ctx) != nil {
				return
			}
			if active := r.agentByID(out.agent.id); active != nil {
				text := fmt.Sprintf("Auto-merge failed for %s (%s): %s. Resolve the issue, push the updated branch and request review again.", out.request.ID, out.request.Branch, boundAutoMergeError(out.err))
				if _, err := store.AppendMessage(dir, store.Message{From: "system", FromAccount: "system", To: active.id, Text: text}); err != nil {
					recordError(fmt.Errorf("record auto-merge failure for %s: %w", active.id, err))
				}
			}
			return
		}
		delegation := out.request.DelegationID
		if delegation == "" {
			delegation = store.LatestOpenDelegation(dir, out.agent.id)
		}
		idea := strings.TrimSpace(out.request.Note)
		if idea == "" {
			idea = "Auto-finished " + out.request.Branch
		}
		note, err := store.AppendNote(dir, store.Note{
			Type: "PATCH_SUMMARY", Text: store.PatchSummaryText(out.result.Files, idea, c.Checks),
			Slot: out.agent.id, Account: out.agent.id, DelegationID: delegation,
		})
		if err != nil {
			recordError(fmt.Errorf("auto-merge patch summary for %s: %w", out.agent.id, err))
			return
		}
		completed, workErr := store.CompleteClaimedWorkItems(dir, store.AgentActor(out.agent.id))
		if workErr != nil {
			p.log("Auto-merge %s completed work items with warnings: %v\n", out.request.ID, workErr)
		}
		if autoMergeHasRemainingWork(dir, out.agent.id) {
			text := fmt.Sprintf("Auto-merged %s (%s) into main and wrote %s. Continue with your remaining work.", out.request.ID, out.request.Branch, note.Label)
			if _, err := store.AppendMessage(dir, store.Message{From: "system", FromAccount: "system", To: out.agent.id, Text: text}); err != nil {
				recordError(fmt.Errorf("record auto-merge continuation for %s: %w", out.agent.id, err))
			}
		} else {
			if _, _, err := store.RetireIdentity(dir, out.agent.id, out.agent.id, "Auto-merged approved review "+out.request.ID+" for "+out.request.Branch); err != nil {
				recordError(fmt.Errorf("retire %s after auto-merge: %w", out.agent.id, err))
			} else {
				out.agent.retired = true
			}
		}
		p.log("Auto-merged %s branch=%s commit=%s for %s (patch summary %s", out.request.ID, out.request.Branch, out.result.Commit, out.agent.id, note.Label)
		if len(completed) > 0 {
			p.log(", completed %s", strings.Join(completed, ","))
		}
		p.log(")\n")
	}

	retireWaitingPartition := func(agent *agentState, reason string) error {
		if agent.retired || !agent.partitionWait {
			return nil
		}
		if _, _, err := store.RetireIdentity(dir, agent.id, agent.id, reason); err != nil {
			return fmt.Errorf("retire waiting starter %s: %w", agent.id, err)
		}
		agent.retired, agent.partitionWait = true, false
		p.log("Retired %s (%s)\n", agent.id, reason)
		return nil
	}

	releasePartitionedAgents := func() (bool, error) {
		waiting := false
		for _, agent := range r.agents {
			if agent.partitionWait && !agent.retired {
				waiting = true
				break
			}
		}
		if !waiting {
			return false, nil
		}
		items, err := store.ReadWorkItems(dir)
		if err != nil {
			return false, fmt.Errorf("read work items for initial partition: %w", err)
		}
		byID := make(map[string]store.WorkItem, len(items))
		hasClaimed := false
		var candidates []store.WorkItem
		for _, item := range items {
			byID[item.ID] = item
			if item.Status == store.WorkItemClaimed {
				hasClaimed = true
			}
		}
		for _, item := range items {
			if item.Status == store.WorkItemOpen && len(store.WorkItemBlockedBy(item, byID)) == 0 {
				candidates = append(candidates, item)
			}
		}
		primaryActive := false
		for _, agent := range r.agents {
			if !agent.partitionWait && !agent.retired && !agent.reviewOnly {
				primaryActive = true
				break
			}
		}
		if len(items) == 0 {
			if primaryActive {
				return false, nil
			}
			retiredAny := false
			for _, agent := range r.agents {
				if agent.partitionWait && !agent.retired {
					if err := retireWaitingPartition(agent, "No partitioned work remained"); err != nil {
						return false, err
					}
					retiredAny = true
				}
			}
			return retiredAny, nil
		}
		// Wait until the primary agent has claimed its own unit before handing
		// remaining items to waiting starters, avoiding a race over the first item.
		if len(candidates) > 0 && !hasClaimed && primaryActive {
			return false, nil
		}
		released := false
		for _, agent := range r.agents {
			if agent.retired || !agent.partitionWait || agent.running {
				continue
			}
			if len(candidates) == 0 {
				break
			}
			for i, item := range candidates {
				claimed, err := store.ClaimWorkItem(dir, store.AgentActor(agent.id), item.ID)
				if err != nil {
					continue
				}
				candidates = append(candidates[:i], candidates[i+1:]...)
				agent.partitionWait = false
				agent.assignedItem = &claimed
				p.log("Assigned work item %s to %s (%s)\n", claimed.ID, agent.id, claimed.Title)
				released = true
				break
			}
		}
		return released, nil
	}

	for {
		wakeAtBoundary := running == 0
		if failureErr == nil {
			if cause := context.Cause(ctx); cause != nil {
				failureErr = cause
			}
		}
		if failureErr == nil && policyStop == nil {
			if err := r.budget.checkTurnBudget(dir); err != nil {
				recordError(err)
			}
		}
		partitionReleased := false
		if failureErr == nil && policyStop == nil && c.partitionInitialAgentsEnabled() {
			var err error
			partitionReleased, err = releasePartitionedAgents()
			if err != nil {
				recordError(err)
			}
		}
		wakeIdleNow := wakeAtBoundary || partitionReleased
		// Keep regular recruitment on its own poll during active turns. A
		// completed turn can free capacity while a failed outcome is in flight.
		if failureErr == nil && policyStop == nil && (wakeAtBoundary || recruitPoll) {
			beforeAgents := len(r.agents)
			if err := r.processAvailableRecruitments(ctx, p, c.MaxAgents, dir, team, func(agent *agentState) {
				startTurn(agent, nil)
			}); err != nil {
				failureErr = errors.Join(failureErr, err)
			}
			if len(r.agents) > beforeAgents {
				// A new onboarding note is fresh context for idle peers; let
				// them observe it even if they are not woken for other reasons.
				wakeIdleNow = true
			}
		}

		recruitPoll = false
		if failureErr == nil && policyStop == nil {
			if c.autoMergeEnabled() {
				approved, err := integration.ApprovedRequests(dir)
				if err != nil {
					recordError(fmt.Errorf("read approved review requests: %w", err))
				} else {
					for _, req := range approved {
						authorID := req.AuthorAccount
						if authorID == "" {
							authorID = req.AuthorSlot
						}
						author := r.agentByID(authorID)
						if author == nil || author.reviewOnly || author.running || r.pendingAutoMergeAgents[author.id] {
							continue
						}
						startAutoMerge(author, req)
					}
				}
			}
			var open []integration.OpenRequest
			if c.wakeIdleEnabled() || c.autoReviewerEnabled() {
				requests, err := integration.OpenRequests(dir)
				if err != nil {
					if !reviewReadLogged {
						reviewReadLogged = true
						p.log("Review scheduler: read open review requests: %v\n", err)
					}
				} else {
					open = requests
				}
			}
			for _, req := range open {
				if failureErr != nil {
					break
				}
				key := reviewDispatchKey(req.Branch, req.Head)
				if r.reviewDispatched[key] {
					continue
				}
				if handler := r.handlingReviewer(req); handler != nil {
					continue
				}
				if idle := r.eligibleIdleReviewer(req); idle != nil {
					if c.wakeIdleEnabled() {
						r.reviewDispatched[key] = true
						startTurn(idle, &reviewAssignment{RequestID: req.ID, Branch: req.Branch, Head: req.Head})
					}
					continue
				}
				// No idle eligible agent exists. Recruit a dedicated reviewer as
				// fallback when capacity allows; at the cap the request stays
				// available for active agents without spawning another one.
				allowAutoReviewer := !r.autoReviewerBranches[req.Branch]
				if !allowAutoReviewer && c.autoReviewerEnabled() {
					if changed, err := integration.BranchHasChangesDecision(dir, req.Branch); err != nil {
						failureErr = errors.Join(failureErr, fmt.Errorf("check prior review changes for %s: %w", req.ID, err))
						continue
					} else {
						allowAutoReviewer = changed
					}
				}
				if c.autoReviewerEnabled() && allowAutoReviewer && !r.hasActiveAutoReviewerForBranch(req.Branch) && r.activeCount() < c.MaxAgents && !r.hasOtherActiveReviewer(req) {
					actionable, reason, checkErr := integration.RequestState(dir, req.ID, req.Branch, req.Head)
					if checkErr != nil {
						failureErr = errors.Join(failureErr, fmt.Errorf("check review request %s: %w", req.ID, checkErr))
						continue
					}
					if actionable {
						head, headErr := integration.LocalHead(team, req.Branch)
						if headErr != nil {
							actionable, reason = false, "unavailable"
						} else if head != req.Head {
							actionable, reason = false, "superseded"
						}
					}
					if !actionable {
						r.reviewDispatched[key] = true
						p.log("Review scheduler: %s branch=%s head=%s no longer actionable (%s); not recruiting\n", req.ID, req.Branch, req.Head, reason)
						continue
					}
					r.autoReviewerBranches[req.Branch] = true
					r.reviewDispatched[key] = true
					if err := r.recruitAutoReviewer(ctx, p, c, dir, team, req, func(agent *agentState) {
						startTurn(agent, nil)
					}); err != nil {
						failureErr = errors.Join(failureErr, err)
					}
				}
			}

			if failureErr == nil && (c.wakeIdleEnabled() || wakeIdleNow) {
				for _, agent := range r.agents {
					if failureErr != nil {
						break
					}
					if agent.retired || agent.running || agent.partitionWait || r.pendingAutoMergeAgents[agent.id] {
						continue
					}
					runnable := agent.turns == 0
					if !runnable {
						wake, err := store.HasUnread(dir, agent.id, agent.id)
						if err != nil {
							failureErr = errors.Join(failureErr, err)
							break
						}
						runnable = wake
					}
					if runnable {
						startTurn(agent, nil)
					}
				}
			}
		}

		if running == 0 && len(pendingMerges) == 0 {
			if failureErr != nil {
				return r.processRecruitments(ctx, p, c.MaxAgents, dir, team, failureErr)
			}
			if policyStop != nil {
				return r.processRecruitments(ctx, p, c.MaxAgents, dir, team, policyStop)
			}
			for _, agent := range r.agents {
				if agent.partitionWait && !agent.retired {
					if err := retireWaitingPartition(agent, "No partitioned work was assigned"); err != nil {
						failureErr = errors.Join(failureErr, err)
					}
				}
			}
			if failureErr != nil {
				return r.processRecruitments(ctx, p, c.MaxAgents, dir, team, failureErr)
			}
			// Check for requests queued between the last decision pass and
			// quiescence. Don't wait for requests or defer rejected ones.
			beforeAgents, beforeHandled := len(r.agents), r.requestsHandled
			recruitErr := r.processRecruitments(ctx, p, c.MaxAgents, dir, team, nil)
			if recruitErr != nil {
				return recruitErr
			}
			if len(r.agents) > beforeAgents || r.requestsHandled > beforeHandled {
				continue
			}
			return nil
		}

		var pollC <-chan time.Time
		if failureErr == nil && policyStop == nil {
			pollC = poll.C
		}
		select {
		case out := <-outcomes:
			running--
			out.agent.running = false
			out.agent.notice = nil
			if out.executed {
				out.agent.turns = out.turn
			}
			if out.skipped != nil {
				if err := r.retireSkippedReviewer(p, dir, out.agent, out.skipped.reason); err != nil {
					failureErr = errors.Join(failureErr, err)
				}
			} else if out.err == nil {
				if err := finishTurn(p, c, out.agent, dir); err != nil {
					failureErr = errors.Join(failureErr, err)
				}
			} else {
				recordError(out.err)
			}
		case out := <-mergeOutcomes:
			handleAutoMerge(out)
		case <-pollC:
			recruitPoll = true
		case <-ctxDone:
			ctxDone = nil
			if failureErr == nil {
				failureErr = context.Cause(ctx)
			}
		}
	}
}

// processAvailableRecruitments accepts queued requests while a round is still
// running whenever active capacity is free. Remaining requests stay queued for
// the post-round pass so retirement at the boundary can free capacity.
func (r *roster) processAvailableRecruitments(ctx context.Context, p *progress, maxAgents int, dir, team string, launch func(*agentState)) error {
	requests, err := store.ReadRecruitRequests(dir)
	if err != nil {
		return fmt.Errorf("read recruit requests: %w", err)
	}
	if len(requests) < r.requestsHandled {
		return errors.New("recruit request log was truncated")
	}
	for _, request := range requests[r.requestsHandled:] {
		if context.Cause(ctx) != nil || r.activeCount() >= maxAgents {
			break
		}
		if err := r.budget.checkTurnBudget(dir); err != nil {
			var stop *budgetExhaustedError
			if errors.As(err, &stop) {
				break
			}
			return err
		}
		decision := store.RecruitDecision{RequestID: request.ID, Status: "rejected"}
		conflict, checkErr := store.FindRecruitConflict(dir, request)
		if checkErr != nil {
			return fmt.Errorf("check duplicate for recruit request %s: %w", request.ID, checkErr)
		}
		if conflict != nil {
			decision.Reason = conflict.Reason()
			if err := store.AppendRecruitDecision(dir, decision); err != nil {
				return fmt.Errorf("record recruit decision %s: %w", request.ID, err)
			}
			r.requestsHandled++
			p.log("Recruit request %s from %s rejected: %s\n", request.ID, request.Requester, decision.Reason)
			continue
		}
		agent, err := r.onboard(ctx, dir, team, &request)
		if err != nil {
			decision.Reason = "unable to prepare an agent: " + err.Error()
			if appendErr := store.AppendRecruitDecision(dir, decision); appendErr != nil {
				return errors.Join(fmt.Errorf("recruit for %s: %w", request.ID, err), fmt.Errorf("record recruit decision %s: %w", request.ID, appendErr))
			}
			r.requestsHandled++
			p.log("Recruit request %s from %s rejected: %s\n", request.ID, request.Requester, decision.Reason)
			return fmt.Errorf("recruit for %s: %w", request.ID, err)
		}
		decision.Status, decision.Agent = "accepted", agent.id
		if err := store.AppendRecruitDecision(dir, decision); err != nil {
			return fmt.Errorf("record recruit decision %s: %w", request.ID, err)
		}
		r.requestsHandled++
		p.log("Recruit request %s from %s accepted: %s\n", request.ID, request.Requester, decision.Agent)
		launch(agent)
	}
	return nil
}

// processRecruitments decides the requests left after a drained round. Mid-round
// requests with free capacity are handled by processAvailableRecruitments;
// remaining ones are decided in log order here. A request survives its requester's retirement.
func (r *roster) processRecruitments(ctx context.Context, p *progress, maxAgents int, dir, team string, roundErr error) error {
	requests, err := store.ReadRecruitRequests(dir)
	if err != nil {
		return errors.Join(roundErr, fmt.Errorf("read recruit requests: %w", err))
	}
	if len(requests) < r.requestsHandled {
		return errors.Join(roundErr, errors.New("recruit request log was truncated"))
	}
	active := 0
	for _, agent := range r.agents {
		if !agent.retired {
			active++
		}
	}
	for _, request := range requests[r.requestsHandled:] {
		decision := store.RecruitDecision{RequestID: request.ID, Status: "rejected"}
		switch {
		case roundErr != nil || ctx.Err() != nil:
			decision.Reason = "run stopped before another round could start"
		case active >= maxAgents:
			decision.Reason = fmt.Sprintf("maxAgents concurrent limit (%d) reached", maxAgents)
		default:
			conflict, checkErr := store.FindRecruitConflict(dir, request)
			if checkErr != nil {
				roundErr = fmt.Errorf("check duplicate for recruit request %s: %w", request.ID, checkErr)
				decision.Reason = "unable to check duplicate work"
				break
			}
			if conflict != nil {
				decision.Reason = conflict.Reason()
				break
			}
			agent, err := r.onboard(ctx, dir, team, &request)
			if err != nil {
				roundErr = fmt.Errorf("recruit for %s: %w", request.ID, err)
				decision.Reason = "unable to prepare an agent: " + err.Error()
			} else {
				decision.Status, decision.Agent = "accepted", agent.id
				active++
			}
		}
		if err := store.AppendRecruitDecision(dir, decision); err != nil {
			return errors.Join(roundErr, fmt.Errorf("record recruit decision %s: %w", request.ID, err))
		}
		r.requestsHandled++
		if decision.Status == "accepted" {
			p.log("Recruit request %s from %s accepted: %s\n", request.ID, request.Requester, decision.Agent)
		} else {
			p.log("Recruit request %s from %s rejected: %s\n", request.ID, request.Requester, decision.Reason)
		}
	}
	return roundErr
}

// runAdapter dispatches an agent turn to the sandbox container when enabled,
// otherwise to the historical local process runner.
func (c config) runAdapter(ctx context.Context, args []string, timeout time.Duration, cwd, runDir, binDir, agent, prompt, logDir string) error {
	if c.sandboxRuntime != nil {
		return c.sandboxRuntime.RunAdapter(ctx, args, timeout, cwd, runDir, binDir, agent, prompt, logDir, c.buildCacheDir)
	}
	return runAdapter(ctx, args, timeout, cwd, runDir, binDir, agent, prompt, logDir, c.buildCacheDir)
}

// Run starts a run for repo, task and config. executable is the current neil
// binary, which will also serve the agent commands.
func Run(ctx context.Context, args []string, out io.Writer, executable, version string) (result error) {
	if len(args) != 3 {
		return errors.New("usage: neil run <repo> <task.md> <config.json>")
	}
	data, err := os.ReadFile(args[2])
	if err != nil {
		return err
	}
	c, err := parseConfig(data)
	if err != nil {
		return err
	}
	c.Agent = inheritPiAgentDefaults(c.Agent, os.Getenv)
	taskData, err := os.ReadFile(args[1])
	if err != nil {
		return err
	}
	task := strings.TrimSpace(string(taskData))
	if task == "" {
		return errors.New("Task file must not be empty")
	}
	ctx, cancel := context.WithTimeoutCause(ctx, c.RunTimeout, errors.New("run timed out"))
	defer cancel()
	root, err := gitutil.Run(ctx, args[0], "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	repo := strings.TrimSuffix(root, "\n")
	head, err := gitutil.Run(ctx, repo, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return err
	}
	base := strings.TrimSpace(head)
	baseBranch, _ := targetBaseBranch(ctx, repo)
	tempRoot, err := filepath.Abs(os.TempDir())
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(tempRoot, "neil-")
	if err != nil {
		return err
	}
	cacheDir, err := resolveBuildCacheDir(repo, dir, c.BuildCacheDir)
	if err != nil {
		return errors.Join(err, os.Remove(dir))
	}
	c.buildCacheDir = cacheDir
	output, err := c.Output.resolve(ctx, repo, dir)
	if err != nil {
		return errors.Join(err, os.Remove(dir))
	}
	runFile := filepath.Join(dir, "run.json")
	record := runRecord{
		Repo: repo, Base: base, baseBranch: baseBranch, InitialAgents: c.InitialAgents, MaxAgents: c.MaxAgents, AgentLimitMode: "concurrent",
		PartitionInitialAgents: c.partitionInitialAgentsEnabled() && c.InitialAgents > 1,
		PeerReview:             c.PeerReview, AutoMerge: c.autoMergeEnabled(), Checks: c.Checks, BuildCache: c.buildCacheDir != "", Sandbox: c.Sandbox.Record(), ClaimTTL: c.ClaimTTL,
		Status: "running", StartedAt: time.Now().UTC().Format(dateFormat), TurnsByAgent: make(map[string]int), OutputVersion: 1,
	}
	for _, entry := range c.Skills.Entries {
		if entry.Builtin == "tester" {
			record.SkillAgents = c.SkillAgents
			break
		}
	}
	if err := writeJSON(runFile, record); err != nil {
		return err
	}
	runStarted := false
	// Close the lifecycle on setup failure. Once finalization has set
	// FinishedAt, do not overwrite its metrics or artifact outcomes.
	defer func() {
		if result != nil && record.FinishedAt == "" {
			record.Status, record.Error = "failed", result.Error()
			record.FinishedAt = time.Now().UTC().Format(dateFormat)
			if err := writeJSON(runFile, record); err != nil {
				result = errors.Join(result, fmt.Errorf("persist failed run status: %w", err))
			}
		}
		if runStarted && record.FinishedAt != "" {
			if _, err := store.AppendEvent(dir, store.SystemActor(), "run.finished", map[string]any{"status": record.Status}); err != nil {
				result = errors.Join(result, fmt.Errorf("record run.finished event: %w", err))
			}
		}
	}()
	p := progress{out: out}
	p.log("Run directory: %s\nBase commit: %s\n", dir, base)
	if c.buildCacheDir != "" {
		p.log("Build cache: %s\n", c.buildCacheDir)
	}
	if c.Sandbox.Enabled() {
		rt, sandboxErr := sandbox.NewRuntime(ctx, c.Sandbox, dir, repo, version, p.log)
		if sandboxErr != nil {
			return sandboxErr
		}
		c.sandboxRuntime = rt
		record.Sandbox = rt.Record()
		if record.Sandbox.DockerDesktop != "" {
			// Publish the checked lock protocol before any agent commands can
			// open the run. The initial (unverified) setup record stays false
			// if the mount probe fails.
			if err := writeJSON(runFile, record); err != nil {
				return err
			}
		}
		p.log("Sandbox: image=%s network=%s cpus=%d memoryMb=%d pidsLimit=%d\n", c.Sandbox.Image, c.Sandbox.Network, c.Sandbox.CPUs, c.Sandbox.MemoryMB, c.Sandbox.PidsLimit)
	}
	paths, err := store.EnsureSharedLayout(dir)
	if err != nil {
		return err
	}
	if _, err := store.AppendEvent(dir, store.SystemActor(), "run.started", map[string]any{
		"base": base, "maxAgents": c.MaxAgents, "initialAgents": c.InitialAgents, "peerReview": c.PeerReview,
	}); err != nil {
		return fmt.Errorf("record run.started event: %w", err)
	}
	runStarted = true
	if err := setupTeam(ctx, dir, paths.TeamGit, repo, base); err != nil {
		return err
	}
	if err := os.MkdirAll(paths.Bin, 0700); err != nil {
		return err
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return err
	}
	if err := os.Symlink(executable, filepath.Join(paths.Bin, "neil")); err != nil {
		return err
	}
	if c.sandboxRuntime != nil {
		if err := c.sandboxRuntime.StartForRun(ctx); err != nil {
			return err
		}
		defer c.sandboxRuntime.Close()
	}
	limits := store.BudgetLimits{MaxTokens: c.Budget.MaxTokens, MaxCostUSD: c.Budget.MaxCostUSD, WarnAtPercent: c.Budget.WarnAtPercent}
	ids := newAgentAllocator()
	team := roster{turns: newTurnRegistry(), budget: newBudgetPolicy(limits), ids: ids}
	var runErr error
	partitionStarters := c.partitionInitialAgentsEnabled() && c.InitialAgents > 1
	for i := range c.InitialAgents {
		var agent *agentState
		if agent, runErr = team.onboard(ctx, dir, paths.TeamGit, nil); runErr != nil {
			break
		}
		if partitionStarters && i > 0 {
			agent.partitionWait = true
		}
	}
	var skillCancel context.CancelFunc
	var skillWG sync.WaitGroup
	var rt *skillRuntime
	if runErr == nil && c.skillsEnabled() {
		skillCtx, cancel := context.WithCancel(ctx)
		skillCancel = cancel
		rt = newSkillRuntime(ctx, c, dir, repo, task, paths.TeamGit, paths.Bin, &p, team.turns, team.budget, ids)
		rt.deadline, _ = ctx.Deadline()
		skillWG.Add(1)
		go func() {
			defer skillWG.Done()
			rt.run(skillCtx)
		}()
	}
	if runErr == nil {
		runErr = team.runRounds(ctx, &p, c, dir, paths.TeamGit, paths.Bin, task)
	}
	if skillCancel != nil {
		skillCancel()
		skillWG.Wait()
		if rt != nil {
			if runErr != nil || ctx.Err() != nil {
				rt.cancelSpecialists()
			}
			rt.waitSpecialists(ctx)
			rt.cancelSpecialists()
			// The loop goroutine has stopped and in-flight specialists have
			// finished; drain pending event-driven hooks synchronously so
			// end-of-round events are not lost.
			rt.finalDrain(ctx)
			rt.flushPublication()
		}
	}
	if rt != nil {
		if used, turns, byAgent := rt.specialistStats(); used > 0 || turns > 0 {
			record.SkillAgents = c.SkillAgents
			record.SkillAgentsUsed = used
			record.SkillTurns = turns
			record.SkillTurnsByAgent = byAgent
		}
	}
	if runErr == nil {
		runErr = context.Cause(ctx)
	}
	if reason, ok := policyStopReason(runErr); ok && ctx.Err() == nil {
		record.StopReason = reason
		runErr = nil
	}
	if records, usageErr := store.ReadUsage(dir); usageErr != nil {
		runErr = errors.Join(runErr, fmt.Errorf("read usage: %w", usageErr))
	} else if len(records) > 0 || c.Budget.MaxTokens > 0 || c.Budget.MaxCostUSD > 0 {
		summary := store.SummarizeUsage(records)
		record.Usage = &summary
		if c.Budget.MaxTokens > 0 || c.Budget.MaxCostUSD > 0 {
			evaluation := store.EvaluateBudget(limits, summary)
			record.Budget = &budgetRunSummary{
				MaxTokens: limits.MaxTokens, MaxCostUSD: limits.MaxCostUSD, WarnAtPercent: limits.WarnAtPercent,
				Percent: evaluation.Percent, Exhausted: evaluation.Exhausted, Reason: evaluation.Reason,
			}
			if evaluation.Exhausted && runErr == nil && record.StopReason == "" {
				record.StopReason = "budget exhausted: " + evaluation.Reason
			}
		}
	}
	// The round has drained. Give recovery its own deadline so a timed-out
	// or interrupted run can still report team main and export a requested patch.
	finalCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), finalizationTimeout)
	defer finish()
	return finalizeRun(finalCtx, ctx, &p, dir, paths.TeamGit, output, &record, team.agents, task, runErr)
}

func finalizeRun(ctx, runCtx context.Context, p *progress, dir, team string, output runOutput, record *runRecord, agents []*agentState, task string, runErr error) error {
	return finalizeRunWith(ctx, runCtx, p, dir, team, output, record, agents, task, runErr, writeJSON, publishBranch, rollbackBranch)
}

// finalizeRunWith keeps the publication and metadata steps explicit so failure
// paths around creating a result branch can be exercised deterministically.
func finalizeRunWith(ctx, runCtx context.Context, p *progress, dir, team string, output runOutput, record *runRecord, agents []*agentState, task string, runErr error,
	writeMetadata func(string, any) error, publish func(context.Context, context.Context, string, string, string, string) error, rollback func(context.Context, string, string, string) error) error {
	record.AgentsUsed = len(agents)
	for _, agent := range agents {
		record.TurnsByAgent[agent.id] = agent.turns
		record.Turns += agent.turns
	}
	head, err := mainHead(ctx, team)
	if err != nil {
		runErr = errors.Join(runErr, fmt.Errorf("read final team main: %w", err))
	} else {
		record.Main = head
		if output.patch != "" {
			if err := savePatch(ctx, team, output.patch, record.Base, head); err != nil {
				runErr = errors.Join(runErr, fmt.Errorf("export %s: %w", filepath.Base(output.patch), err))
			} else {
				record.PatchPath = output.patch
			}
		}
	}
	if runErr == nil {
		runErr = context.Cause(runCtx)
	}
	runFile := filepath.Join(dir, "run.json")
	if runErr == nil && output.branch != "" {
		// Verify the metadata destination before creating a branch. The final
		// write after publication is still checked and rolled back below if it fails.
		if err := writeMetadata(runFile, record); err != nil {
			runErr = fmt.Errorf("prepare run metadata: %w", err)
		} else if err := publish(ctx, runCtx, record.Repo, team, output.branch, head); err != nil {
			runErr = fmt.Errorf("publish branch %q (team repo retained at %s): %w", output.branch, team, err)
		} else {
			record.ResultBranch = output.branch
		}
	}
	pullRequestSkipped := ""
	if runErr == nil && output.pullRequest != "" && record.ResultBranch != "" {
		_, hasOrigin, err := originRemote(ctx, record.Repo)
		switch {
		case err != nil:
			runErr = fmt.Errorf("resolve origin remote: %w", err)
		case !hasOrigin:
			pullRequestSkipped = "no origin remote"
		default:
			baseBranch, baseErr := record.baseBranch, error(nil)
			if baseBranch == "" {
				baseBranch, baseErr = targetBaseBranch(ctx, record.Repo)
			}
			if baseErr == nil {
				var url string
				url, baseErr = createPullRequest(ctx, record.Repo, record.ResultBranch, baseBranch, pullRequestTitle(task, record.ResultBranch), pullRequestBody(dir, record.ResultBranch, record.Base, record.Checks, record.AgentsUsed, record.Turns, task), output.pullRequest)
				if baseErr == nil {
					record.PullRequestURL = url
				}
			}
			if baseErr != nil {
				runErr = fmt.Errorf("create pull request for %q: %w", record.ResultBranch, baseErr)
				if rollbackErr := rollback(ctx, record.Repo, record.ResultBranch, record.Main); rollbackErr != nil {
					runErr = errors.Join(runErr, fmt.Errorf("roll back result branch %q: %w", record.ResultBranch, rollbackErr))
				} else {
					record.ResultBranch = ""
				}
			}
		}
	}
	record.Status = "completed"
	if runErr != nil {
		record.Status, record.Error = "failed", runErr.Error()
	}
	record.Phases = collectPhases(dir)
	if record.Sandbox != nil {
		if blocked := sandbox.BlockedCount(dir); blocked > 0 {
			record.SandboxBlocked = blocked
			p.log("Sandbox: %d blocked network attempt(s) recorded in shared/sandbox-network.jsonl\n", blocked)
		}
	}
	record.FinishedAt = time.Now().UTC().Format(dateFormat)
	metadataErr := writeMetadata(runFile, record)
	if metadataErr != nil {
		metadataErr = fmt.Errorf("finalize run.json: %w", metadataErr)
		if record.ResultBranch != "" {
			if err := rollback(ctx, record.Repo, record.ResultBranch, record.Main); err != nil {
				metadataErr = errors.Join(metadataErr, fmt.Errorf("roll back result branch %q: %w", record.ResultBranch, err))
			} else {
				record.ResultBranch = ""
			}
		}
	}
	p.log("Main: %s\nAgents: %d total used (concurrent limit: %d)\nTurns: %d\n", record.Main, record.AgentsUsed, record.MaxAgents, record.Turns)
	if record.Phases != nil {
		p.log("Phases: queue=%.2fs adapter=%.2fs model=%.2fs tools=%.2fs check=%.2fs reviewWait=%.2fs merge=%.2fs rounds=%d toolCalls=%d\n",
			float64(record.Phases.QueueMs)/1000, float64(record.Phases.AdapterMs)/1000, float64(record.Phases.ModelMs)/1000,
			float64(record.Phases.ToolMs)/1000, float64(record.Phases.CheckMs)/1000, float64(record.Phases.ReviewWaitMs)/1000,
			float64(record.Phases.MergeMs)/1000, record.Phases.ModelRounds, record.Phases.ToolCalls)
	}
	if metadataErr == nil && record.ResultBranch != "" {
		p.log("Branch: %s\n", record.ResultBranch)
	}
	if record.PatchPath != "" {
		p.log("Patch: %s\n", record.PatchPath)
	}
	if metadataErr == nil && record.PullRequestURL != "" {
		p.log("Pull request: %s\n", record.PullRequestURL)
	} else if metadataErr == nil && pullRequestSkipped != "" {
		p.log("Pull request: skipped (%s)\n", pullRequestSkipped)
	}
	if metadataErr == nil && record.ResultBranch != "" {
		repo := shellQuote(record.Repo)
		p.log("\nReview:\n  git -C %s log --oneline %s..%s\n  git -C %s diff %s..%s\n", repo, record.Base, record.ResultBranch, repo, record.Base, record.ResultBranch)
	}
	if record.FinishedAt != "" {
		p.log("Dashboard:\n  neil dashboard %s\n", shellQuote(dir))
	}
	return errors.Join(runErr, metadataErr)
}

// collectPhases derives durable phase totals from turn records and the event
// log. Missing or legacy records simply contribute zero.
func collectPhases(dir string) *phaseSummary {
	phases := &phaseSummary{}
	turnFiles, _ := filepath.Glob(filepath.Join(dir, "turns", "*", "*", "turn.json"))
	for _, path := range turnFiles {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var turn struct {
			QueueMs     int64 `json:"queueMs"`
			AdapterMs   int64 `json:"adapterMs"`
			ModelMs     int64 `json:"modelMs"`
			ToolMs      int64 `json:"toolMs"`
			ModelRounds int   `json:"modelRounds"`
			ToolCalls   int   `json:"toolCalls"`
		}
		if json.Unmarshal(data, &turn) != nil {
			continue
		}
		phases.QueueMs += turn.QueueMs
		phases.AdapterMs += turn.AdapterMs
		phases.ModelMs += turn.ModelMs
		phases.ToolMs += turn.ToolMs
		phases.ModelRounds += turn.ModelRounds
		phases.ToolCalls += turn.ToolCalls
	}
	events, err := store.ReadEvents(dir)
	if err != nil {
		return phases
	}
	requested := map[string]time.Time{}
	decided := map[string]bool{}
	for _, event := range events {
		at, _ := time.Parse(time.RFC3339Nano, event.At)
		var payload map[string]any
		_ = json.Unmarshal(event.Payload, &payload)
		stringField := func(key string) string {
			value, _ := payload[key].(string)
			return value
		}
		numberField := func(key string) int64 {
			value, _ := payload[key].(float64)
			return int64(value)
		}
		switch event.Type {
		case "review.requested":
			if id := stringField("reviewId"); id != "" && !at.IsZero() {
				requested[id] = at
			}
		case "review.responded":
			if id := stringField("reviewId"); id != "" && !decided[id] {
				if start, ok := requested[id]; ok && !at.IsZero() && !at.Before(start) {
					phases.ReviewWaitMs += at.Sub(start).Milliseconds()
					decided[id] = true
				}
			}
		case "merge.completed":
			phases.CheckMs += numberField("checkMs")
			phases.MergeMs += numberField("durationMs")
		}
	}
	return phases
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
