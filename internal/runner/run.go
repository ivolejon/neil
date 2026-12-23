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
	Repo          string         `json:"repo"`
	Base          string         `json:"base"`
	InitialAgents int            `json:"initialAgents"`
	MaxAgents     int            `json:"maxAgents"`
	PeerReview    bool           `json:"peerReview"`
	Checks        string         `json:"checks"`
	ClaimTTL      int            `json:"claimTtlSeconds"`
	Status        string         `json:"status"`
	StartedAt     string         `json:"startedAt"`
	Main          string         `json:"main,omitempty"`
	AgentsUsed    int            `json:"agentsUsed"`
	Turns         int            `json:"turns"`
	TurnsByAgent  map[string]int `json:"turnsByAgent"`
	Error         string         `json:"error,omitempty"`
	FinishedAt    string         `json:"finishedAt,omitempty"`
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
	_, err := gitutil.Run(ctx, team, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", repo, base+":refs/heads/main")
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

func executeTurn(ctx context.Context, p *progress, c config, a *agentState, dir, team, bin, task string) error {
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
	p.log("Starting %s turn %d\n", a.id, turn)
	failure := runAdapter(ctx, c.Agent, c.Timeout, a.cwd, dir, bin, a.id, prompt, turnDir)
	a.turns = turn
	record.Status, record.DurationMs = "completed", time.Since(startedAt).Milliseconds()
	if failure != nil {
		message := failure.Error()
		record.Status, record.Error = "failed", &message
	}
	if err := errors.Join(failure, writeJSON(turnFile, record)); err != nil {
		return err
	}
	identity, err := store.GetIdentity(dir, a.id)
	if err != nil {
		return err
	}
	a.retired = identity != nil && identity.Account == a.id && identity.Status == "retired"
	p.log("Finished %s turn %d\n", a.id, turn)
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

func (r *roster) runRounds(ctx context.Context, p *progress, c config, dir, team, bin, task string) error {
	var recruitErr error
	for {
		if err := context.Cause(ctx); err != nil {
			return errors.Join(recruitErr, err)
		}
		var runnable []*agentState
		for _, agent := range r.agents {
			if agent.retired || agent.turns >= c.MaxTurnsPerAgent {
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
			return recruitErr
		}
		failures := make([]error, len(runnable))
		var round sync.WaitGroup
		for i, agent := range runnable {
			round.Add(1)
			go func() {
				defer round.Done()
				if err := wait(ctx, time.Duration(i)*c.WakeStagger); err != nil {
					failures[i] = err
					return
				}
				failures[i] = executeTurn(ctx, p, c, agent, dir, team, bin, task)
			}()
		}
		round.Wait()
		roundErr := errors.Join(recruitErr, errors.Join(failures...), context.Cause(ctx))
		recruitErr = r.processRecruitments(ctx, p, c.MaxAgents, dir, team, roundErr)
		if roundErr != nil {
			return recruitErr
		}
	}
}

// processRecruitments runs after each drained round, with no adapter processes
// still writing requests. Log order, not the scheduler's agent order, decides
// who gets the remaining budget. A request survives its requester's retirement.
func (r *roster) processRecruitments(ctx context.Context, p *progress, maxAgents int, dir, team string, roundErr error) error {
	requests, err := store.ReadRecruitRequests(dir)
	if err != nil {
		return errors.Join(roundErr, fmt.Errorf("read recruit requests: %w", err))
	}
	if len(requests) < r.requestsHandled {
		return errors.Join(roundErr, errors.New("recruit request log was truncated"))
	}
	for _, request := range requests[r.requestsHandled:] {
		decision := store.RecruitDecision{RequestID: request.ID, Status: "rejected"}
		switch {
		case roundErr != nil || ctx.Err() != nil:
			decision.Reason = "run stopped before another round could start"
		case len(r.agents) >= maxAgents:
			decision.Reason = fmt.Sprintf("maxAgents lifetime budget (%d) exhausted", maxAgents)
		default:
			agent, err := r.onboard(ctx, dir, team, &request)
			if err != nil {
				roundErr = fmt.Errorf("recruit for %s: %w", request.ID, err)
				decision.Reason = "unable to prepare an agent: " + err.Error()
			} else {
				decision.Status, decision.Agent = "accepted", agent.id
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
	dir, err := os.MkdirTemp("", "neil-")
	if err != nil {
		return err
	}
	runFile := filepath.Join(dir, "run.json")
	record := runRecord{
		Repo: repo, Base: base, InitialAgents: c.InitialAgents, MaxAgents: c.MaxAgents,
		PeerReview: c.PeerReview, Checks: c.Checks, ClaimTTL: c.ClaimTTL,
		Status: "running", StartedAt: time.Now().UTC().Format(dateFormat), TurnsByAgent: make(map[string]int),
	}
	if err := writeJSON(runFile, record); err != nil {
		return err
	}
	// Close the lifecycle on setup failure. Once finalization has set
	// FinishedAt, do not overwrite its metrics or patch outcome.
	defer func() {
		if result != nil && record.FinishedAt == "" {
			record.Status, record.Error = "failed", result.Error()
			record.FinishedAt = time.Now().UTC().Format(dateFormat)
			if err := writeJSON(runFile, record); err != nil {
				result = errors.Join(result, fmt.Errorf("persist failed run status: %w", err))
			}
		}
	}()
	p := progress{out: out}
	p.log("Run directory: %s\nBase commit: %s\n", dir, base)
	paths, err := store.EnsureSharedLayout(dir)
	if err != nil {
		return err
	}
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
	var team roster
	var runErr error
	for range c.InitialAgents {
		if _, runErr = team.onboard(ctx, dir, paths.TeamGit, nil); runErr != nil {
			break
		}
	}
	if runErr == nil {
		runErr = team.runRounds(ctx, &p, c, dir, paths.TeamGit, paths.Bin, task)
	}
	if runErr == nil {
		runErr = context.Cause(ctx)
	}
	// The round has drained. Give export its own deadline so a timed-out or
	// interrupted run can still publish what reached team main.
	finalCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), finalizationTimeout)
	defer finish()
	return finalizeRun(finalCtx, &p, dir, paths.TeamGit, &record, team.agents, runErr)
}

func savePatch(ctx context.Context, team, patch, base, head string) error {
	tmp, err := os.CreateTemp(filepath.Dir(patch), ".implementation-*.patch")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Close(); err != nil {
		return err
	}
	if _, err := gitutil.Run(ctx, team, "diff", "--binary", "--full-index", "--no-ext-diff", "--no-textconv", "--output="+name, base, head, "--"); err != nil {
		return err
	}
	return os.Rename(name, patch)
}

func finalizeRun(ctx context.Context, p *progress, dir, team string, record *runRecord, agents []*agentState, runErr error) error {
	record.AgentsUsed = len(agents)
	for _, agent := range agents {
		record.TurnsByAgent[agent.id] = agent.turns
		record.Turns += agent.turns
	}
	patch := filepath.Join(dir, "implementation.patch")
	head, exportErr := mainHead(ctx, team)
	if exportErr == nil {
		record.Main = head
		exportErr = savePatch(ctx, team, patch, record.Base, head)
	}
	if exportErr != nil {
		runErr = errors.Join(runErr, fmt.Errorf("export implementation.patch: %w", exportErr))
	}
	record.Status = "completed"
	if runErr != nil {
		record.Status, record.Error = "failed", runErr.Error()
	}
	record.FinishedAt = time.Now().UTC().Format(dateFormat)
	metadataErr := writeJSON(filepath.Join(dir, "run.json"), record)
	if metadataErr != nil {
		metadataErr = fmt.Errorf("finalize run.json: %w", metadataErr)
	}
	if exportErr == nil {
		p.log("Main: %s\nAgents: %d used of %d lifetime budget\nTurns: %d\nPatch: %s\n", record.Main, record.AgentsUsed, record.MaxAgents, record.Turns, patch)
	}
	return errors.Join(runErr, metadataErr)
}
