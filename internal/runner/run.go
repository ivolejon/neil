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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ivolejon/neil/internal/gitutil"
	"github.com/ivolejon/neil/internal/integration"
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
	Repo              string         `json:"repo"`
	Base              string         `json:"base"`
	Workers           int            `json:"workers"`
	MaxAgents         int            `json:"maxAgents"`
	PeerReview        bool           `json:"peerReview"`
	Checks            string         `json:"checks"`
	ClaimTTL          int            `json:"claimTtlSeconds"`
	Status            string         `json:"status"`
	StartedAt         string         `json:"startedAt"`
	Main              string         `json:"main,omitempty"`
	WorkersUsed       int            `json:"workersUsed"`
	WorkerGenerations int            `json:"workerGenerations"`
	Turns             int            `json:"turns"`
	TurnsBySlot       map[string]int `json:"turnsBySlot,omitempty"`
	GenerationsBySlot map[string]int `json:"generationsBySlot,omitempty"`
	Error             string         `json:"error,omitempty"`
	FinishedAt        string         `json:"finishedAt,omitempty"`
}

type slotState struct {
	slot, account, cwd string
	generation, turns  int
	retired, forceWake bool
	fresh              bool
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

func (s *slotState) onboard(ctx context.Context, dir, team string) error {
	generation := s.generation + 1
	account, err := store.OnboardGeneration(dir, s.slot, generation)
	if err != nil {
		return err
	}
	cwd := filepath.Join(dir, "workers", s.slot, "checkout")
	if err := os.RemoveAll(cwd); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(cwd), 0700); err != nil {
		return err
	}
	if _, err := gitutil.Run(ctx, dir, "clone", "--quiet", team, cwd); err != nil {
		return err
	}
	for _, setting := range [][2]string{{"user.name", account}, {"user.email", account + "@neil.local"}, {"commit.gpgsign", "false"}, {"core.hooksPath", "/dev/null"}} {
		if _, err := gitutil.Run(ctx, cwd, "config", setting[0], setting[1]); err != nil {
			return err
		}
	}
	s.account, s.generation, s.cwd = account, generation, cwd
	s.retired, s.forceWake, s.fresh = false, true, true
	return nil
}

func mainHead(ctx context.Context, team string) (string, error) {
	head, err := gitutil.Run(ctx, team, "rev-parse", "refs/heads/main")
	return strings.TrimSpace(head), err
}

func executeTurn(ctx context.Context, p *progress, c config, s *slotState, dir, team, bin, task string) error {
	turn := s.turns + 1
	turnDir := filepath.Join(dir, "turns", s.slot, fmt.Sprintf("g%d-t%d", s.generation, turn))
	if err := os.MkdirAll(turnDir, 0700); err != nil {
		return err
	}
	snapshot, err := store.SnapshotForSlot(dir, s.slot, s.account, s.fresh)
	if err != nil {
		return err
	}
	if err := store.WriteCursor(dir, s.slot, snapshot.NextCursor); err != nil {
		return err
	}
	head, err := mainHead(ctx, team)
	if err != nil {
		return err
	}
	prompt := workerPrompt(task, dir, head, c, s, snapshot)
	s.fresh = false
	startedAt := time.Now()
	turnFile := filepath.Join(turnDir, "turn.json")
	record := struct {
		Slot       string  `json:"slot"`
		Account    string  `json:"account"`
		Generation int     `json:"generation"`
		Turn       int     `json:"turn"`
		Status     string  `json:"status"`
		Error      *string `json:"error"`
		StartedAt  string  `json:"startedAt"`
		DurationMs int64   `json:"durationMs"`
		MainHead   string  `json:"mainHead"`
	}{Slot: s.slot, Account: s.account, Generation: s.generation, Turn: turn, Status: "running", StartedAt: startedAt.UTC().Format(dateFormat), MainHead: head}
	if err := writeJSON(turnFile, record); err != nil {
		return err
	}
	p.log("Starting %s (%s) turn %d\n", s.slot, s.account, turn)
	failure := runAdapter(ctx, c.Agent, c.Timeout, s.cwd, dir, bin, s.slot, s.account, prompt, turnDir)
	s.turns = turn
	record.Status, record.DurationMs = "completed", time.Since(startedAt).Milliseconds()
	if failure != nil {
		message := failure.Error()
		record.Status, record.Error = "failed", &message
	}
	if err := errors.Join(failure, writeJSON(turnFile, record)); err != nil {
		return err
	}
	identity, err := store.GetIdentity(dir, s.slot)
	if err != nil {
		return err
	}
	s.retired = identity != nil && identity.Account == s.account && identity.Status == "retired"
	p.log("Finished %s (%s) turn %d\n", s.slot, s.account, turn)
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

func runRounds(ctx context.Context, p *progress, c config, states []*slotState, dir, team, bin, task string) error {
	generations := len(states)
	for {
		if err := context.Cause(ctx); err != nil {
			return err
		}
		var runnable []*slotState
		for _, state := range states {
			if state.retired || state.turns >= c.MaxTurns {
				continue
			}
			wake := state.forceWake
			if !wake {
				var err error
				wake, err = store.HasUnread(dir, state.slot, state.account)
				if err != nil {
					return err
				}
			}
			if wake {
				runnable = append(runnable, state)
			}
		}
		if len(runnable) == 0 {
			return nil
		}
		failures := make([]error, len(runnable))
		var round sync.WaitGroup
		for i, state := range runnable {
			round.Add(1)
			go func() {
				defer round.Done()
				if err := wait(ctx, time.Duration(i)*c.WakeStagger); err != nil {
					failures[i] = err
					return
				}
				failures[i] = executeTurn(ctx, p, c, state, dir, team, bin, task)
				state.forceWake = false
			}()
		}
		round.Wait()
		if err := errors.Join(failures...); err != nil {
			return err
		}
		replace, active := false, false
		for _, state := range states {
			active = active || !state.retired
			replace = replace || (state.retired && state.turns < c.MaxTurns)
		}
		if !replace {
			continue
		}
		if !active {
			var err error
			active, err = store.HasActiveClaims(dir)
			if err != nil {
				return err
			}
			if !active {
				active, err = integration.HasOpenReviews(dir)
				if err != nil {
					return err
				}
			}
		}
		if !active {
			continue
		}
		for _, state := range states {
			if !state.retired || state.turns >= c.MaxTurns {
				continue
			}
			if generations >= c.MaxAgents {
				p.log("maxAgents %d reached; skipping replacement for %s\n", c.MaxAgents, state.slot)
				continue
			}
			if err := state.onboard(ctx, dir, team); err != nil {
				return err
			}
			generations++
		}
	}
}

// Run starts a run for repo, task and config. executable is the current neil
// binary, which will also serve the worker commands.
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
		Repo: repo, Base: base, Workers: c.Workers, MaxAgents: c.MaxAgents,
		PeerReview: c.PeerReview, Checks: c.Checks, ClaimTTL: c.ClaimTTL,
		Status: "running", StartedAt: time.Now().UTC().Format(dateFormat),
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
	states := make([]*slotState, c.Workers)
	for i := range states {
		state := &slotState{slot: "worker" + strconv.Itoa(i+1)}
		if err := state.onboard(ctx, dir, paths.TeamGit); err != nil {
			return err
		}
		states[i] = state
	}
	runErr := runRounds(ctx, &p, c, states, dir, paths.TeamGit, paths.Bin, task)
	if runErr == nil {
		runErr = context.Cause(ctx)
	}
	// The round has drained. Give export its own deadline so a timed-out or
	// interrupted run can still publish what reached team main.
	finalCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), finalizationTimeout)
	defer finish()
	return finalizeRun(finalCtx, &p, dir, paths.TeamGit, &record, states, runErr)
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

func finalizeRun(ctx context.Context, p *progress, dir, team string, record *runRecord, states []*slotState, runErr error) error {
	record.TurnsBySlot = make(map[string]int, len(states))
	record.GenerationsBySlot = make(map[string]int, len(states))
	for _, state := range states {
		record.TurnsBySlot[state.slot] = state.turns
		record.GenerationsBySlot[state.slot] = state.generation
		if state.turns > 0 {
			record.WorkersUsed++
		}
		record.Turns += state.turns
		record.WorkerGenerations += state.generation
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
		p.log("Main: %s\nWorkers: %d used of %d configured, %d generations\nTurns: %d\nPatch: %s\n", record.Main, record.WorkersUsed, record.Workers, record.WorkerGenerations, record.Turns, patch)
	}
	return errors.Join(runErr, metadataErr)
}
