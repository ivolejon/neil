package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ivolejon/neil/internal/gitutil"
	"github.com/ivolejon/neil/internal/store"
)

// agentAllocator gives regular recruits and specialist skill agents a single
// monotonic agent-N namespace. Specialist agents never enter the regular
// roster, so without a shared allocator their IDs could collide with a later
// recruit.
type agentAllocator struct {
	mu   sync.Mutex
	next int
}

func newAgentAllocator() *agentAllocator {
	return &agentAllocator{next: 1}
}

func (a *agentAllocator) nextID() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	id := fmt.Sprintf("agent-%d", a.next)
	a.next++
	a.mu.Unlock()
	return id
}

type specialistResult struct {
	AgentID  string
	TestDir  string
	Checkout string
	Turns    int
}

func (rt *skillRuntime) startTester(principal store.Principal, sub *skillSubscriber) {
	if rt.agentCtx == nil || rt.agentCtx.Err() != nil {
		return
	}
	if rt.slots == nil {
		rt.p.log("Skill %s skipped specialist agent: skillAgents cap is 0\n", sub.name)
		_ = rt.emit(principal.Actor, "skill.skipped", map[string]any{"skill": sub.name, "reason": "skillAgents cap is 0"})
		return
	}
	select {
	case rt.slots <- struct{}{}:
	default:
		rt.p.log("Skill %s skipped specialist agent: skillAgents cap (%d) reached\n", sub.name, rt.c.SkillAgents)
		_ = rt.emit(principal.Actor, "skill.skipped", map[string]any{"skill": sub.name, "reason": "skillAgents cap reached"})
		return
	}
	rt.agentWG.Add(1)
	go func() {
		defer rt.agentWG.Done()
		defer func() { <-rt.slots }()
		rt.runTesterOrchestration(principal, sub)
	}()
}

func (rt *skillRuntime) runTesterOrchestration(principal store.Principal, sub *skillSubscriber) {
	result, err := rt.runSpecialist(principal, sub, "test", sub.maxTurns, nil)
	if err != nil {
		rt.p.log("Skill %s test agent failed: %v\n", sub.name, err)
	}
	if !sub.judge || rt.agentCtx.Err() != nil {
		return
	}
	if _, err := rt.runSpecialist(principal, sub, "judge", sub.judgeTurns, result); err != nil {
		rt.p.log("Skill %s judge agent failed: %v\n", sub.name, err)
	}
}

const specialistShutdownGrace = 5 * time.Second

// waitSpecialists gives in-flight specialist agents a bounded grace period
// after regular rounds drain, then cancels them. A slow or broken specialist
// must never extend the regular run into its timeout or fail it.
func (rt *skillRuntime) waitSpecialists(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		rt.agentWG.Wait()
		close(done)
	}()
	grace := specialistShutdownGrace
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok {
			if remaining := time.Until(deadline); remaining < grace*2 {
				grace = remaining / 2
			}
		}
	}
	if grace < 0 {
		grace = 0
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-done:
		return
	case <-timer.C:
	}
	rt.cancelSpecialists()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func (rt *skillRuntime) cancelSpecialists() {
	if rt.agentCancel != nil {
		rt.agentCancel()
	}
}

func (rt *skillRuntime) specialistStats() (agents, turns int, byAgent map[string]int) {
	rt.specialistMu.Lock()
	defer rt.specialistMu.Unlock()
	byAgent = make(map[string]int, len(rt.skillTurnsByAgent))
	for id, n := range rt.skillTurnsByAgent {
		byAgent[id] = n
	}
	return rt.skillAgentsUsed, rt.skillTurns, byAgent
}

func (rt *skillRuntime) recordSpecialistAgent() {
	rt.specialistMu.Lock()
	rt.skillAgentsUsed++
	rt.specialistMu.Unlock()
}

func (rt *skillRuntime) recordSpecialistTurn(id string) {
	rt.specialistMu.Lock()
	rt.skillTurns++
	rt.skillTurnsByAgent[id]++
	rt.specialistMu.Unlock()
}

func specialistFailureReason(err error, ctx context.Context) string {
	if ctx != nil && ctx.Err() != nil {
		return "cancelled"
	}
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "cancelled"
	}
	var stop *budgetExhaustedError
	if errors.As(err, &stop) {
		return "budget exhausted"
	}
	text := err.Error()
	switch {
	case strings.Contains(text, "timed out"):
		return "turn timeout"
	case strings.Contains(text, "exited with"), strings.Contains(text, "exit status"):
		return "adapter failure"
	default:
		return "specialist failure"
	}
}

func (rt *skillRuntime) runSpecialist(principal store.Principal, sub *skillSubscriber, role string, maxTurns int, previous *specialistResult) (*specialistResult, error) {
	if maxTurns < 1 {
		maxTurns = 1
	}
	result, err := rt.runSpecialistTurns(principal, sub, role, maxTurns, previous)
	if result != nil {
		if err != nil {
			reason := specialistFailureReason(err, rt.agentCtx)
			_ = rt.emit(principal.Actor, "skill.failed", map[string]any{
				"skill": sub.name, "role": role, "agent": result.AgentID, "reason": reason,
			})
		} else {
			_ = rt.emit(principal.Actor, "skill.finished", map[string]any{
				"skill": sub.name, "role": role, "agent": result.AgentID, "turns": result.Turns,
			})
		}
	}
	return result, err
}

func (rt *skillRuntime) runSpecialistTurns(principal store.Principal, sub *skillSubscriber, role string, maxTurns int, previous *specialistResult) (*specialistResult, error) {
	ctx := rt.agentCtx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id := rt.ids.nextID()
	if id == "" {
		return nil, errors.New("agent ID allocator is not configured")
	}
	root := filepath.Join(rt.dir, "skill-agents", id)
	cwd := filepath.Join(root, "checkout")
	testDir := filepath.Join(root, "tests")
	result := &specialistResult{AgentID: id, TestDir: testDir, Checkout: cwd}
	if err := os.MkdirAll(root, 0700); err != nil {
		return result, err
	}
	if _, err := gitutil.Run(ctx, rt.dir, "clone", "--quiet", rt.team, cwd); err != nil {
		_ = os.RemoveAll(root)
		return result, err
	}
	for _, setting := range [][2]string{
		{"user.name", id}, {"user.email", id + "@neil.local"},
		{"commit.gpgsign", "false"}, {"core.hooksPath", "/dev/null"},
		// Specialist agents may inspect and test their own checkout, but they
		// cannot push code or advance team main. All reporting goes through
		// the normal CLI board/message action path.
		{"remote.origin.pushurl", "file:///nonexistent/neil-skill-readonly"},
	} {
		if _, err := gitutil.Run(ctx, cwd, "config", setting[0], setting[1]); err != nil {
			_ = os.RemoveAll(root)
			return result, err
		}
	}
	if err := os.MkdirAll(testDir, 0700); err != nil {
		_ = os.RemoveAll(root)
		return result, err
	}
	if err := store.OnboardAgentWithOptions(rt.dir, id, store.OnboardOptions{SkillName: sub.name}); err != nil {
		_ = os.RemoveAll(root)
		return result, err
	}
	rt.recordSpecialistAgent()
	_ = rt.emit(principal.Actor, "skill.started", map[string]any{
		"skill": sub.name, "role": role, "agent": id,
	})
	defer func() {
		identity, err := store.GetIdentity(rt.dir, id)
		if err != nil || identity == nil || identity.Status != "active" {
			return
		}
		reason := fmt.Sprintf("Completed specialist %s agent %s (%d turn(s))", role, id, result.Turns)
		if _, _, err := store.RetireIdentity(rt.dir, id, id, reason); err != nil {
			rt.p.log("Skill %s could not retire specialist %s: %v\n", sub.name, id, err)
		}
	}()

	head, headErr := mainHead(ctx, rt.team)
	if headErr != nil {
		head = ""
	}
	turnTimeout := sub.turnTimeout
	if turnTimeout <= 0 {
		turnTimeout = rt.c.Timeout
	}
	var lastFailure error
	for turn := 1; turn <= maxTurns; turn++ {
		if err := ctx.Err(); err != nil {
			lastFailure = err
			break
		}
		identity, err := store.GetIdentity(rt.dir, id)
		if err != nil {
			lastFailure = err
			break
		}
		if identity == nil || identity.Status != "active" {
			break
		}
		if rt.budget != nil {
			if err := rt.budget.checkTurnBudget(rt.dir); err != nil {
				lastFailure = err
				break
			}
		}
		prompt := specialistPrompt(role, sub, rt.task, rt.dir, head, id, cwd, testDir, turn, maxTurns, previous)
		turnDir := filepath.Join(rt.dir, "turns", id, fmt.Sprintf("t%d", turn))
		if err := os.MkdirAll(turnDir, 0700); err != nil {
			lastFailure = err
			break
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
		}{Slot: id, Account: id, Turn: turn, Status: "running", StartedAt: startedAt.UTC().Format(dateFormat), MainHead: head}
		if err := writeJSON(turnFile, record); err != nil {
			lastFailure = err
			break
		}
		turnCtx, cancelTurn := context.WithCancelCause(ctx)
		unregister := rt.turns.register(id, cancelTurn, startedAt, turnDir)
		emit := func(typ string, payload any) error {
			_, err := store.AppendEvent(rt.dir, store.AgentActor(id), typ, payload)
			return err
		}
		if err := emit("turn.started", map[string]any{"turn": turn}); err != nil {
			unregister()
			cancelTurn(nil)
			lastFailure = err
			break
		}
		rt.p.log("Starting specialist %s %s turn %d\n", role, id, turn)
		appendUsage := func(usage store.UsageRecord) error {
			_, err := store.AppendUsage(rt.dir, usage)
			return err
		}
		var live piUsageResult
		var stopFollowing func() piUsageResult
		if piJSONMode(rt.c.Agent) {
			stopFollowing = followPiUsage(filepath.Join(turnDir, "stdout.txt"), UsageMeta{Agent: id, Turn: turn}, appendUsage)
		}
		failure := runAdapter(turnCtx, rt.c.Agent, turnTimeout, cwd, rt.dir, rt.bin, id, prompt, turnDir, rt.c.buildCacheDir)
		if stopFollowing != nil {
			live = stopFollowing()
		}
		usageErr := live.err
		if !live.reported && usageErr == nil {
			meta := UsageMeta{Agent: id, Turn: turn, At: record.StartedAt}
			for _, usage := range collectUsageFile(filepath.Join(turnDir, "usage-report.json"), meta) {
				if usageErr = appendUsage(usage); usageErr != nil {
					break
				}
			}
		}
		if rt.budget != nil && rt.budget.enabled() {
			if _, err := rt.budget.check(rt.dir); err != nil {
				usageErr = errors.Join(usageErr, err)
			}
		}
		record.Status, record.DurationMs = "completed", time.Since(startedAt).Milliseconds()
		if failure != nil && (errors.Is(failure, errTurnStopped) || errors.Is(context.Cause(turnCtx), errTurnStopped)) {
			record.Status = "stopped"
			failure = nil
		} else if failure != nil {
			message := failure.Error()
			record.Status, record.Error = "failed", &message
		}
		eventErr := emit("turn.finished", map[string]any{"turn": turn, "status": record.Status, "durationMs": record.DurationMs})
		unregister()
		cancelTurn(nil)
		writeErr := writeJSON(turnFile, record)
		result.Turns++
		rt.recordSpecialistTurn(id)
		if err := errors.Join(failure, usageErr, eventErr, writeErr); err != nil {
			lastFailure = err
			break
		}
		if record.Status == "stopped" {
			break
		}
		if ctx.Err() != nil {
			lastFailure = ctx.Err()
			break
		}
	}
	return result, lastFailure
}

func specialistPrompt(role string, sub *skillSubscriber, task, dir, head, id, cwd, testDir string, turn, maxTurns int, previous *specialistResult) string {
	roleTitle := "test agent"
	roleInstructions := `Inspect the team main commit in your own checkout and run the relevant test suite or
independent verification for the overall goal. You may create files only in your own
checkout and own test directory. Report the suite and result clearly through the allowed
actions below, including pass/fail status and any relevant evidence.`
	if role == "judge" {
		roleTitle = "judge agent"
		previousText := "The test agent did not leave an artifact directory."
		if previous != nil {
			previousText = fmt.Sprintf(`Inspect the test agent's artifacts and published results:
- Test agent: %s
- Test artifact directory: %s
- Test agent checkout: %s`, previous.AgentID, previous.TestDir, previous.Checkout)
		}
		roleInstructions = fmt.Sprintf(`Review the independent test work and decide whether it verifies the overall goal.
%s
Do not modify repository code. Publish a clear judge verdict on the board and by message.`, previousText)
	}
	return fmt.Sprintf(`You are a specialist %[1]s for skill %[2]s, started separately from the regular team.
You do not count against the regular team's maxAgents.

## Overall goal

%[3]s

## Workspace and limits

- Run directory: %[4]s
- Team main at start: %[5]s
- Your agent identity: %[6]s
- Your own checkout (working directory): %[7]s
- Your own test directory: %[8]s
- Turn budget: %[9]d turn(s); this is turn %[10]d of %[9]d.

## Rules

- You may read, run tests, and write artifacts only in your own checkout and own test
  directory. Do not modify team checkouts, team main, or shared log files directly.
- Pushing, merging, claiming, recruiting, requesting review, and submitting review
  decisions are disabled for specialist agents.
- Report results through the allowed action path. Prefer structured reporting:
  'neil test report --suite <name> --status <passed|failed|error|skipped> --summary "<text>"
  --artifact <relative-path> --skill %[2]s --role <tester|judge>'. This writes a bounded
  test result, board note and team message. You may also use 'neil board write ...'
  and 'neil msg send team "..."' for additional concise status. Board text is single-line.
- Put test artifacts in your own test directory and pass their path relative to the run
  directory (for example skill-agents/<agent>/tests/result.txt) to 'neil test report'.
- Retire with 'neil retire --reason "..."' when finished. Your process and turns are
  bounded by the configured turn budget and timeout.

## Your task

%[11]s

## Before finishing

1. Publish one clear structured result with 'neil test report' (or board/message actions).
2. Keep any artifact files under %[8]s.
`, roleTitle, sub.name, task, dir, head, id, cwd, testDir, maxTurns, turn, roleInstructions)
}
