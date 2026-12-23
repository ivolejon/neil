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
	Repo           string              `json:"repo"`
	Base           string              `json:"base"`
	InitialAgents  int                 `json:"initialAgents"`
	MaxAgents      int                 `json:"maxAgents"`
	AgentLimitMode string              `json:"agentLimitMode"`
	PeerReview     bool                `json:"peerReview"`
	Checks         string              `json:"checks"`
	ClaimTTL       int                 `json:"claimTtlSeconds"`
	Status         string              `json:"status"`
	StartedAt      string              `json:"startedAt"`
	Main           string              `json:"main,omitempty"`
	OutputVersion  int                 `json:"outputVersion"`
	ResultBranch   string              `json:"resultBranch,omitempty"`
	PatchPath      string              `json:"patchPath,omitempty"`
	PullRequestURL string              `json:"pullRequestUrl,omitempty"`
	AgentsUsed     int                 `json:"agentsUsed"`
	Turns          int                 `json:"turns"`
	TurnsByAgent   map[string]int      `json:"turnsByAgent"`
	StopReason     string              `json:"stopReason,omitempty"`
	Usage          *store.UsageSummary `json:"usage,omitempty"`
	Budget         *budgetRunSummary   `json:"budget,omitempty"`
	Error          string              `json:"error,omitempty"`
	FinishedAt     string              `json:"finishedAt,omitempty"`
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

type agentState struct {
	id, cwd string
	turns   int
	retired bool
	request *store.RecruitRequest
}

type roster struct {
	agents          []*agentState
	requestsHandled int
	turns           *turnRegistry
	budget          *budgetPolicy
}

// checkBudget enforces run-level token/cost limits before starting a new turn.
func (r *roster) checkBudget(dir string) error {
	if r.budget == nil || !r.budget.enabled() {
		return nil
	}
	evaluation, err := r.budget.check(dir)
	if err != nil {
		return err
	}
	if evaluation.Exhausted {
		return &budgetExhaustedError{reason: "budget exhausted: " + evaluation.Reason}
	}
	return nil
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
	id := fmt.Sprintf("agent-%d", len(r.agents)+1)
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
	if err := store.OnboardAgent(dir, id); err != nil {
		return nil, err
	}
	agent := &agentState{id: id, cwd: cwd, request: request}
	r.agents = append(r.agents, agent)
	return agent, nil
}

func mainHead(ctx context.Context, team string) (string, error) {
	head, err := gitutil.Run(ctx, team, "rev-parse", "refs/heads/main")
	return strings.TrimSpace(head), err
}

func executeTurn(ctx context.Context, p *progress, c config, a *agentState, dir, team, bin, task string, turns *turnRegistry, budget *budgetPolicy) error {
	turn := a.turns + 1
	turnDir := filepath.Join(dir, "turns", a.id, fmt.Sprintf("t%d", turn))
	if err := os.MkdirAll(turnDir, 0700); err != nil {
		return err
	}
	snapshot, err := store.SnapshotForSlot(dir, a.id, a.id, turn == 1)
	if err != nil {
		return err
	}
	if err := store.WriteCursor(dir, a.id, snapshot.NextCursor); err != nil {
		return err
	}
	head, err := mainHead(ctx, team)
	if err != nil {
		return err
	}
	prompt := agentPrompt(task, dir, head, c, a, snapshot)
	if err := store.RecordMessageDeliveries(dir, a.id, snapshot.Messages); err != nil {
		return fmt.Errorf("record message deliveries for %s: %w", a.id, err)
	}
	startedAt := time.Now()
	turnFile := filepath.Join(turnDir, "turn.json")
	record := struct {
		Slot       string  `json:"slot"`
		Account    string  `json:"account"`
		Turn       int     `json:"turn"`
		Status     string  `json:"status"`
		Error      *string `json:"error"`
		StartedAt  string  `json:"startedAt"`
		DurationMs int64   `json:"durationMs"`
		MainHead   string  `json:"mainHead"`
	}{Slot: a.id, Account: a.id, Turn: turn, Status: "running", StartedAt: startedAt.UTC().Format(dateFormat), MainHead: head}
	if err := writeJSON(turnFile, record); err != nil {
		return err
	}
	turnCtx, cancelTurn := context.WithCancelCause(ctx)
	defer cancelTurn(nil)
	unregister := turns.register(a.id, cancelTurn)
	defer unregister()
	emit := func(typ string, payload any) error {
		if _, err := store.AppendEvent(dir, store.AgentActor(a.id), typ, payload); err != nil {
			return fmt.Errorf("record %s event for %s: %w", typ, a.id, err)
		}
		return nil
	}
	if err := emit("turn.started", map[string]any{"turn": turn}); err != nil {
		return err
	}
	p.log("Starting %s turn %d\n", a.id, turn)
	failure := runAdapter(turnCtx, c.Agent, c.Timeout, a.cwd, dir, bin, a.id, prompt, turnDir)
	a.turns = turn
	// Record what the adapter reported (or an explicit unknown marker) before
	// evaluating the budget. Missing usage must never collapse into zero spend.
	var usageErr error
	stdout, readErr := os.ReadFile(filepath.Join(turnDir, "stdout.txt"))
	if readErr != nil {
		usageErr = fmt.Errorf("read adapter output for usage: %w", readErr)
	} else {
		records := CollectAdapterUsage(c.Agent, stdout, filepath.Join(turnDir, "usage-report.json"), UsageMeta{
			Agent: a.id, Turn: turn, At: record.StartedAt,
		})
		for _, usage := range records {
			if _, err := store.AppendUsage(dir, usage); err != nil {
				usageErr = errors.Join(usageErr, fmt.Errorf("record usage for %s turn %d: %w", a.id, turn, err))
				break
			}
		}
	}
	if budget != nil && budget.enabled() {
		if _, err := budget.check(dir); err != nil {
			usageErr = errors.Join(usageErr, err)
		}
	}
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
	eventErr := emit("turn.finished", map[string]any{"turn": turn, "status": record.Status, "durationMs": record.DurationMs})
	return errors.Join(failure, usageErr, eventErr, writeJSON(turnFile, record))
}

// finishTurn runs only after the round has drained and the turn was recorded
// successfully. An exhausted turn budget is not itself a turn failure.
func finishTurn(p *progress, c config, a *agentState, dir string) error {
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
		if a.turns >= c.MaxTurnsPerAgent {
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

const recruitmentPollInterval = 100 * time.Millisecond

type turnOutcome struct {
	agent *agentState
	err   error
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

func (r *roster) runRounds(ctx context.Context, p *progress, c config, dir, team, bin, task string) error {
	var recruitErr error
	for {
		if err := context.Cause(ctx); err != nil {
			return errors.Join(recruitErr, err)
		}
		var runnable []*agentState
		for _, agent := range r.agents {
			if agent.retired {
				continue
			}
			// Every newly onboarded identity gets a first turn even in the
			// absence of unread notes or any other runnable agents.
			if agent.turns == 0 {
				runnable = append(runnable, agent)
				continue
			}
			// If processing a later request failed, drain the first turns
			// already promised before failing the run.
			if recruitErr != nil {
				continue
			}
			wake, err := store.HasUnread(dir, agent.id, agent.id)
			if err != nil {
				return err
			}
			if wake {
				runnable = append(runnable, agent)
			}
		}
		if len(runnable) == 0 {
			if recruitErr != nil {
				return recruitErr
			}
			// Check for requests queued between the last decision pass and
			// quiescence. Don't wait for requests or defer rejected ones.
			before := len(r.agents)
			recruitErr = r.processRecruitments(ctx, p, c.MaxAgents, dir, team, nil)
			if len(r.agents) == before {
				return recruitErr
			}
			continue
		}
		if err := r.checkBudget(dir); err != nil {
			var stop *budgetExhaustedError
			if errors.As(err, &stop) {
				return r.processRecruitments(ctx, p, c.MaxAgents, dir, team, err)
			}
			return err
		}
		outcomes := make(chan turnOutcome)
		participants := make([]*agentState, 0, len(runnable))
		pending := 0
		launch := func(agent *agentState, delay time.Duration) {
			pending++
			participants = append(participants, agent)
			go func() {
				err := wait(ctx, delay)
				if err == nil {
					err = r.checkBudget(dir)
				}
				if err == nil {
					err = executeTurn(ctx, p, c, agent, dir, team, bin, task, r.turns, r.budget)
				}
				outcomes <- turnOutcome{agent: agent, err: err}
			}()
		}
		for i, agent := range runnable {
			launch(agent, time.Duration(i)*c.WakeStagger)
		}
		results := make(map[*agentState]error, len(runnable))
		poll := time.NewTicker(recruitmentPollInterval)
		ctxDone := ctx.Done()
		for pending > 0 {
			select {
			case outcome := <-outcomes:
				pending--
				results[outcome.agent] = outcome.err
			case <-poll.C:
				if recruitErr != nil || context.Cause(ctx) != nil {
					continue
				}
				if err := r.processAvailableRecruitments(ctx, p, c.MaxAgents, dir, team, func(agent *agentState) {
					launch(agent, 0)
				}); err != nil {
					recruitErr = err
					poll.Stop()
				}
			case <-ctxDone:
				ctxDone = nil
				poll.Stop()
			}
		}
		poll.Stop()
		var roundErrors []error
		var policyStop error
		for _, agent := range participants {
			err := results[agent]
			if err != nil {
				var stop *budgetExhaustedError
				if errors.As(err, &stop) {
					if policyStop == nil {
						policyStop = err
					}
					continue
				}
			}
			if err == nil {
				err = finishTurn(p, c, agent, dir)
			}
			if err != nil {
				roundErrors = append(roundErrors, err)
			}
		}
		roundErr := errors.Join(recruitErr, errors.Join(roundErrors...), context.Cause(ctx))
		if roundErr == nil {
			roundErr = policyStop
		}
		recruitErr = r.processRecruitments(ctx, p, c.MaxAgents, dir, team, roundErr)
		if roundErr != nil {
			return recruitErr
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
		if err := r.checkBudget(dir); err != nil {
			var stop *budgetExhaustedError
			if errors.As(err, &stop) {
				break
			}
			return err
		}
		decision := store.RecruitDecision{RequestID: request.ID, Status: "rejected"}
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

// Run starts a run for repo, task and config. executable is the current neil
// binary, which will also serve the agent commands.
func Run(ctx context.Context, args []string, out io.Writer, executable string) (result error) {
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
	tempRoot, err := filepath.Abs(os.TempDir())
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(tempRoot, "neil-")
	if err != nil {
		return err
	}
	output, err := c.Output.resolve(ctx, repo, dir)
	if err != nil {
		return errors.Join(err, os.Remove(dir))
	}
	runFile := filepath.Join(dir, "run.json")
	record := runRecord{
		Repo: repo, Base: base, InitialAgents: c.InitialAgents, MaxAgents: c.MaxAgents, AgentLimitMode: "concurrent",
		PeerReview: c.PeerReview, Checks: c.Checks, ClaimTTL: c.ClaimTTL,
		Status: "running", StartedAt: time.Now().UTC().Format(dateFormat), TurnsByAgent: make(map[string]int), OutputVersion: 1,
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
	limits := store.BudgetLimits{MaxTokens: c.Budget.MaxTokens, MaxCostUSD: c.Budget.MaxCostUSD, WarnAtPercent: c.Budget.WarnAtPercent}
	team := roster{turns: newTurnRegistry(), budget: newBudgetPolicy(limits)}
	var runErr error
	for range c.InitialAgents {
		if _, runErr = team.onboard(ctx, dir, paths.TeamGit, nil); runErr != nil {
			break
		}
	}
	var skillCancel context.CancelFunc
	var skillWG sync.WaitGroup
	if runErr == nil && c.skillsEnabled() {
		skillCtx, cancel := context.WithCancel(ctx)
		skillCancel = cancel
		rt := newSkillRuntime(c, dir, repo, &p, team.turns)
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
			baseBranch, baseErr := targetBaseBranch(ctx, record.Repo)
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

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
