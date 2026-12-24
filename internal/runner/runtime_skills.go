package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ivolejon/neil/internal/gitutil"
	"github.com/ivolejon/neil/internal/store"
)

const (
	skillBatchLimit = 64
	hookStderrLimit = 8192
)

var (
	errHookTimeout = errors.New("hook timed out")
	errHookOutput  = errors.New("hook output exceeded limit")
)

// skillSubscriber is one configured Go builtin skill or external hook command.
// It receives subscribed events from the append-only event log and returns
// actions that only the runner applies.
type skillSubscriber struct {
	kind               string // "skill" or "hook"
	name               string
	events             []string
	command            []string
	builtin            string
	interval           time.Duration
	timeout            time.Duration
	maxOutputBytes     int
	livenessThreshold  time.Duration
	livenessCooldown   time.Duration
	livenessMaxActions int
	livenessRecords    map[string]livenessRecord
	progress           progressLivenessState
	cursor             int
	next               time.Time
	maxTurns           int
	judge              bool
	judgeTurns         int
	turnTimeout        time.Duration
}

type skillRuntime struct {
	c              config
	dir            string
	repo           string
	p              *progress
	turns          *turnRegistry
	deadline       time.Time
	subs           []*skillSubscriber
	cycles         int
	hookRuns       int
	actionsApplied int
	once           map[string]bool
	// Specialist skill state. slots bounds concurrently running skill
	// orchestrations; agentCtx outlives the periodic loop so an in-flight test
	// agent can finish after regular rounds drain.
	task              string
	team              string
	bin               string
	budget            *budgetPolicy
	ids               *agentAllocator
	slots             chan struct{}
	agentCtx          context.Context
	agentCancel       context.CancelFunc
	agentWG           sync.WaitGroup
	specialistMu      sync.Mutex
	skillAgentsUsed   int
	skillTurns        int
	skillTurnsByAgent map[string]int
}

type hookInput struct {
	Hook   string        `json:"hook"`
	Actor  store.Actor   `json:"actor"`
	Tick   bool          `json:"tick"`
	Events []store.Event `json:"events"`
}

func newSkillRuntime(ctx context.Context, c config, dir, repo, task, team, bin string, p *progress, turns *turnRegistry, budget *budgetPolicy, ids *agentAllocator) *skillRuntime {
	agentCtx, agentCancel := context.WithCancel(ctx)
	rt := &skillRuntime{
		c: c, dir: dir, repo: repo, p: p, turns: turns, once: make(map[string]bool),
		task: task, team: team, bin: bin, budget: budget, ids: ids,
		agentCtx: agentCtx, agentCancel: agentCancel, skillTurnsByAgent: make(map[string]int),
	}
	if c.SkillAgents > 0 {
		rt.slots = make(chan struct{}, c.SkillAgents)
	}
	for _, entry := range c.Skills.Entries {
		rt.subs = append(rt.subs, &skillSubscriber{
			kind: "skill", name: entry.Name, events: entry.Events, command: entry.Command,
			builtin: entry.Builtin, interval: entry.Interval, timeout: entry.Timeout, maxOutputBytes: entry.MaxOutputBytes,
			livenessThreshold: entry.Threshold, livenessCooldown: entry.Cooldown, livenessMaxActions: entry.MaxActions,
			maxTurns: entry.MaxTurns, judge: entry.Judge, judgeTurns: entry.JudgeTurns, turnTimeout: entry.TurnTimeout,
		})
	}
	for _, entry := range c.Hooks {
		rt.subs = append(rt.subs, &skillSubscriber{
			kind: "hook", name: entry.Name, events: entry.Events, command: entry.Command,
			timeout: entry.Timeout, maxOutputBytes: entry.MaxOutputBytes,
		})
	}
	for _, sub := range rt.subs {
		if sub.builtin == "" {
			p.log("Warning: external hooks/skills execute local commands from your config with your user permissions; only enable them from trusted config\n")
			break
		}
	}
	return rt
}

// run is the Go skill loop. The wake ticker polls the append-only event log
// (the event subscription) and drives due skills; every cycle dispatches
// matching pending events to subscribed skills and hooks. Context
// cancellation from the runner ends the loop.
// finalDrain delivers event batches already recorded once the loop goroutine
// has stopped. It performs one event-driven pass without periodic ticks or
// liveness builtins, so events emitted at the end of the last round (for
// example merge, review, retire or turn completion) are still observed by
// event-driven hooks. Actions produced during this pass are not fed back into
// another pass.
func (rt *skillRuntime) finalDrain(ctx context.Context) {
	if ctx.Err() != nil || rt.cycles >= rt.c.Budget.MaxCycles {
		return
	}
	events, err := store.ReadEvents(rt.dir)
	if err != nil {
		rt.logOnce("read-error", "Skill loop: read events: %v\n", err)
		return
	}
	type job struct {
		sub    *skillSubscriber
		events []store.Event
		cursor int
	}
	var jobs []job
	for _, sub := range rt.subs {
		if _, isLiveness := livenessBuiltins[sub.builtin]; isLiveness {
			continue
		}
		if sub.builtin == "tester" {
			// Do not start new specialist work during shutdown.
			continue
		}
		batch, cursor := rt.pendingFor(sub, events)
		if len(batch) == 0 {
			continue
		}
		jobs = append(jobs, job{sub: sub, events: batch, cursor: cursor})
	}
	if len(jobs) == 0 {
		return
	}
	rt.cycles++
	for _, j := range jobs {
		if ctx.Err() != nil {
			return
		}
		j.sub.cursor = j.cursor
		rt.invoke(ctx, j.sub, j.events, false)
	}
}

func (rt *skillRuntime) run(ctx context.Context) {
	interval := rt.c.Wake.Ticker
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	rt.cycle(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			rt.cycle(ctx)
		}
	}
}

func (rt *skillRuntime) cycle(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	if rt.cycles >= rt.c.Budget.MaxCycles {
		rt.logOnce("cycles", "Skill loop stopped: budget.maxSkillCycles (%d) reached\n", rt.c.Budget.MaxCycles)
		return
	}
	events, err := store.ReadEvents(rt.dir)
	if err != nil {
		rt.logOnce("read-error", "Skill loop: read events: %v\n", err)
		return
	}
	now := time.Now()
	type job struct {
		sub    *skillSubscriber
		events []store.Event
		cursor int
		tick   bool
	}
	var jobs []job
	for _, sub := range rt.subs {
		if ctx.Err() != nil {
			return
		}
		due := sub.kind == "skill" && sub.interval > 0 && !now.Before(sub.next)
		if _, isLiveness := livenessBuiltins[sub.builtin]; isLiveness {
			if sub.builtin == "publish_nudge" {
				if cursor, finished := pendingPublication(sub.cursor, events); finished {
					jobs = append(jobs, job{sub: sub, events: events, cursor: cursor})
				} else {
					sub.cursor = cursor
				}
			} else if due {
				jobs = append(jobs, job{sub: sub, events: events, tick: true})
			}
			continue
		}
		batch, cursor := rt.pendingFor(sub, events)
		if len(batch) == 0 && !due {
			continue
		}
		jobs = append(jobs, job{sub: sub, events: batch, cursor: cursor, tick: due})
	}
	if len(jobs) == 0 {
		return
	}
	rt.cycles++
	for _, j := range jobs {
		if ctx.Err() != nil {
			return
		}
		if j.sub.kind == "skill" && j.sub.interval > 0 {
			j.sub.next = time.Now().Add(j.sub.interval)
		}
		// Events are consumed even if the subscriber fails so a broken hook
		// cannot replay the same batch forever.
		j.sub.cursor = j.cursor
		rt.invoke(ctx, j.sub, j.events, j.tick)
	}
}

// pendingPublication checks for a finished turn after the delivery cursor.
// Publication analysis receives the full log so event filters cannot hide
// board notes written during that turn.
func pendingPublication(cursor int, events []store.Event) (int, bool) {
	if len(events) == 0 || events[len(events)-1].Seq <= cursor {
		return cursor, false
	}
	last := events[len(events)-1].Seq
	for i := len(events) - 1; i >= 0 && events[i].Seq > cursor; i-- {
		if events[i].Type == "turn.finished" {
			return last, true
		}
	}
	return last, false
}

// flushPublication runs after joining the skill loop and draining all turns.
// A fast final turn may finish between polls. Do not run periodic skills or
// external hooks during shutdown: only passive publication notes are allowed.
func (rt *skillRuntime) flushPublication() {
	if rt.cycles >= rt.c.Budget.MaxCycles {
		return
	}
	for _, sub := range rt.subs {
		if sub.builtin != "publish_nudge" {
			continue
		}
		events, err := store.ReadEvents(rt.dir)
		if err != nil {
			rt.logOnce("read-error", "Skill loop: read events: %v\n", err)
			return
		}
		if cursor, finished := pendingPublication(sub.cursor, events); finished {
			rt.cycles++
			sub.cursor = cursor
			rt.invoke(context.Background(), sub, events, false)
		}
		return // Config allows only one publish_nudge subscriber.
	}
}

// pendingFor returns the next bounded batch of subscribed events for one
// subscriber and the cursor to commit once the subscriber actually runs.
// Internal skill-loop events (action/hook/skill namespaces) are excluded by
// default so hooks cannot trigger themselves.
func (rt *skillRuntime) pendingFor(sub *skillSubscriber, events []store.Event) ([]store.Event, int) {
	batch := []store.Event{}
	cursor := sub.cursor
	for _, event := range events {
		if event.Seq <= sub.cursor {
			continue
		}
		if !eventMatches(rt.c.Wake.Events, event.Type) || !eventMatches(sub.events, event.Type) {
			cursor = event.Seq
			continue
		}
		if len(batch) >= skillBatchLimit {
			break
		}
		batch = append(batch, event)
		cursor = event.Seq
	}
	return batch, cursor
}

func eventMatches(filters []string, typ string) bool {
	namespace, _, _ := strings.Cut(typ, ".")
	if len(filters) == 0 {
		switch namespace {
		case "action", "hook", "skill":
			return false
		}
		return true
	}
	for _, filter := range filters {
		if filter == typ || filter == namespace {
			return true
		}
	}
	return false
}

func (rt *skillRuntime) invoke(ctx context.Context, sub *skillSubscriber, events []store.Event, tick bool) {
	actor, err := store.SkillActor(sub.name)
	if err != nil {
		rt.logOnce("actor:"+sub.name, "Skill %s has an invalid identity: %v\n", sub.name, err)
		return
	}
	principal, err := store.SkillPrincipal(sub.name)
	if err != nil {
		rt.logOnce("principal:"+sub.name, "Skill %s has an invalid principal: %v\n", sub.name, err)
		return
	}
	if sub.builtin != "" {
		rt.invokeBuiltin(principal, sub, events, tick, time.Now())
		return
	}
	if rt.hookRuns >= rt.c.Budget.MaxHookRuns {
		rt.logOnce("hook-runs", "Skill hook run budget exhausted (%d); skipping further runs\n", rt.c.Budget.MaxHookRuns)
		return
	}
	rt.hookRuns++
	input, err := json.Marshal(hookInput{Hook: sub.name, Actor: actor, Tick: tick, Events: events})
	if err != nil {
		rt.logOnce("encode:"+sub.name, "Skill %s input could not be encoded: %v\n", sub.name, err)
		return
	}
	stdout, failure := rt.runSubscriber(ctx, sub, input)
	if failure != "" {
		rt.p.log("Skill %s (%s) failed: %s\n", sub.name, sub.kind, failure)
		if err := rt.emit(actor, "hook.failed", map[string]any{"hook": sub.name, "reason": failure}); err != nil {
			rt.p.log("Skill loop: record hook.failed for %s: %v\n", sub.name, err)
		}
		return
	}
	applied := rt.applyOutput(ctx, principal, stdout)
	if err := rt.emit(actor, "hook.completed", map[string]any{
		"hook": sub.name, "events": len(events), "actions": applied,
	}); err != nil {
		rt.p.log("Skill loop: record hook.completed for %s: %v\n", sub.name, err)
	}
}

// invokeBuiltin runs an in-process Go skill. The builtin "log" skill emits one
// runner-owned log action per invocation, never writing to logs directly.
func (rt *skillRuntime) invokeBuiltin(principal store.Principal, sub *skillSubscriber, events []store.Event, tick bool, now time.Time) {
	switch sub.builtin {
	case "log":
		rt.applyAction(principal, store.Action{
			Action:  "log",
			Message: fmt.Sprintf("skill %s ran with %d event(s)", sub.name, len(events)),
		})
	case "tester":
		rt.startTester(principal, sub)
	case "idle_watchdog", "silence_watchdog":
		if err := rt.runWatchdog(principal, sub, events, now); err != nil {
			rt.logOnce("watchdog:"+sub.name, "Skill %s: %v\n", sub.name, err)
		}
	case "deadline", "publish_nudge", "progress_digest":
		if err := sub.progress.run(sub.builtin, sub.livenessThreshold, rt.dir, rt.deadline, events, tick, now,
			func(target, text, detail string) { rt.livenessNote(principal, sub, target, text, detail, now) }); err != nil {
			rt.logOnce("progress:"+sub.name, "Skill %s: %v\n", sub.name, err)
		}
	default:
		rt.logOnce("builtin:"+sub.name, "Skill %s has unsupported builtin %q\n", sub.name, sub.builtin)
	}
}

// applyOutput parses JSON Lines actions line by line. Malformed lines are
// rejected individually and never abort the rest of the output or the run.
func (rt *skillRuntime) applyOutput(ctx context.Context, principal store.Principal, stdout []byte) int {
	processed, applied := 0, 0
	for _, line := range bytes.Split(stdout, []byte{'\n'}) {
		if ctx.Err() != nil {
			break
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if processed >= store.MaxActionsPerPayload {
			rt.logOnce("output-lines:"+principal.Actor.ID, "Skill %s returned more than %d action lines; extra lines ignored\n", principal.Actor.ID, store.MaxActionsPerPayload)
			break
		}
		processed++
		action, err := store.ParseActionLine(line)
		if err != nil {
			rt.rejectAction(principal, "", errors.New("invalid action JSON"))
			continue
		}
		if rt.applyAction(principal, action) {
			applied++
		}
	}
	return applied
}

func (rt *skillRuntime) runSubscriber(ctx context.Context, sub *skillSubscriber, input []byte) ([]byte, string) {
	timeout := sub.timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	limit := sub.maxOutputBytes
	if limit <= 0 {
		limit = 65536
	}
	hookCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	timer := time.AfterFunc(timeout, func() { cancel(errHookTimeout) })
	defer timer.Stop()
	cmd := exec.Command(sub.command[0], sub.command[1:]...)
	cmd.Dir = rt.repo
	cmd.Env = hookEnvironment(sub.name, rt.repo)
	cmd.Stdin = bytes.NewReader(input)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out := newCappedBuffer(limit, func() { cancel(errHookOutput) })
	errOut := newCappedBuffer(min(limit, hookStderrLimit), func() { cancel(errHookOutput) })
	cmd.Stdout, cmd.Stderr = out, errOut
	if err := cmd.Start(); err != nil {
		return nil, "start"
	}
	killGroup := func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	defer killGroup()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var waitErr error
	select {
	case waitErr = <-done:
	case <-hookCtx.Done():
		killGroup()
		waitErr = <-done
	}
	cause := context.Cause(hookCtx)
	if errors.Is(cause, errHookOutput) {
		return nil, "output"
	}
	if waitErr == nil {
		return out.Bytes(), ""
	}
	if errors.Is(cause, errHookTimeout) {
		return nil, "timeout"
	}
	if ctx.Err() != nil {
		return nil, "cancelled"
	}
	return nil, "exit"
}

// hookEnvironment exposes only safe identifiers: NEIL_SKILL/NEIL_REPO plus the
// legacy NEIL_HOOK alias. It deliberately strips every inherited NEIL_*
// variable, including NEIL_RUN, NEIL_AGENT, NEIL_SLOT, NEIL_ACCOUNT and
// NEIL_USAGE_FILE: a hook cannot invoke the agent CLI or write shared run state
// directly. Actions returned on stdout are applied by the runner under the
// hook's skill identity.
func hookEnvironment(name, repo string) []string {
	env := make([]string, 0, len(gitutil.Env())+4)
	for _, entry := range gitutil.Env() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "NEIL_") || key == "PWD" {
			continue
		}
		env = append(env, entry)
	}
	return append(env,
		"NEIL_SKILL="+name,
		"NEIL_HOOK="+name, // preserved alias for existing hook scripts.
		"NEIL_REPO="+repo,
		"PWD="+repo,
	)
}

func (rt *skillRuntime) emit(actor store.Actor, typ string, payload any) error {
	_, err := store.AppendEvent(rt.dir, actor, typ, payload)
	return err
}

func (rt *skillRuntime) logOnce(key, format string, args ...any) {
	if rt.once == nil {
		rt.once = make(map[string]bool)
	}
	if rt.once[key] {
		return
	}
	rt.once[key] = true
	rt.p.log(format, args...)
}

// cappedBuffer keeps at most limit bytes and cancels the hook context when
// output exceeds the bound, so a noisy hook is killed instead of buffered.
type cappedBuffer struct {
	mu         sync.Mutex
	buf        bytes.Buffer
	limit      int
	overflow   bool
	onOverflow func()
}

func newCappedBuffer(limit int, onOverflow func()) *cappedBuffer {
	return &cappedBuffer{limit: limit, onOverflow: onOverflow}
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	if b.overflow {
		b.mu.Unlock()
		return len(p), nil
	}
	if b.buf.Len()+len(p) > b.limit {
		remaining := b.limit - b.buf.Len()
		if remaining > 0 {
			_, _ = b.buf.Write(p[:remaining])
		}
		b.overflow = true
		callback := b.onOverflow
		b.mu.Unlock()
		if callback != nil {
			callback()
		}
		return len(p), nil
	}
	_, _ = b.buf.Write(p)
	b.mu.Unlock()
	return len(p), nil
}

func (b *cappedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf.Bytes()...)
}
