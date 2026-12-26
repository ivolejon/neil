// Package integration manages review records and integration into the local team main.
package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ivolejon/neil/internal/gitutil"
	"github.com/ivolejon/neil/internal/store"
)

type event struct {
	Seq             int    `json:"seq"`
	Kind            string `json:"kind"`
	ID              string `json:"id,omitempty"`
	RequestID       string `json:"requestId,omitempty"`
	Branch          string `json:"branch"`
	Head            string `json:"head"`
	AuthorSlot      string `json:"authorSlot,omitempty"`
	AuthorAccount   string `json:"authorAccount,omitempty"`
	ReviewerSlot    string `json:"reviewerSlot,omitempty"`
	ReviewerAccount string `json:"reviewerAccount,omitempty"`
	Decision        string `json:"decision,omitempty"`
	Note            string `json:"note"`
	DelegationID    string `json:"delegationId,omitempty"`
	Commit          string `json:"commit,omitempty"`
	MergedBySlot    string `json:"mergedBySlot,omitempty"`
	MergedByAccount string `json:"mergedByAccount,omitempty"`
	CreatedAt       string `json:"createdAt"`
}

func readEvents(runDir string) ([]event, error) {
	return store.ReadJSONL[event](store.RunPaths(runDir).Reviews)
}

// appendEvent requires the reviews lock and the current list of events.
func appendEvent(runDir string, events []event, e event) error {
	e.Seq = 1
	if len(events) > 0 {
		e.Seq = events[len(events)-1].Seq + 1
	}
	e.CreatedAt = time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	return store.AppendJSONL(store.RunPaths(runDir).Reviews, e)
}

func lookup(events []event, kind, id string) (event, bool) {
	for _, e := range events {
		if e.Kind == kind && (kind == "request" && e.ID == id || kind != "request" && e.RequestID == id) {
			return e, true
		}
	}
	return event{}, false
}

func remoteHead(cwd, branch string) (string, error) {
	if branch == "" || strings.HasPrefix(branch, "-") {
		return "", fmt.Errorf("branch name is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ref := "refs/heads/" + branch
	if _, err := gitutil.Run(ctx, cwd, "check-ref-format", ref); err != nil {
		return "", fmt.Errorf("invalid branch name %q: %w", branch, err)
	}
	output, err := gitutil.Run(ctx, cwd, "ls-remote", "--heads", "origin", ref)
	if err != nil {
		return "", fmt.Errorf("cannot read remote branches: %w", err)
	}
	for _, line := range strings.Split(output, "\n") {
		head, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if ok && name == ref && head != "" {
			return head, nil
		}
	}
	return "", fmt.Errorf("branch %s not found on origin; push it first", branch)
}

// BranchHasChangesDecision reports whether any review on branch requested
// changes. The review scheduler uses this to allow a fresh dedicated reviewer
// for a re-reviewed head after the previous reviewer already retired.
func BranchHasChangesDecision(runDir, branch string) (bool, error) {
	found := false
	err := store.WithLock(runDir, "reviews", func() error {
		events, err := readEvents(runDir)
		if err != nil {
			return err
		}
		for _, e := range events {
			if e.Kind == "review" && e.Branch == branch && e.Decision == "changes" {
				found = true
				return nil
			}
		}
		return nil
	})
	return found, err
}

// RequestDelegation returns the author claim delegation captured on the
// latest review request for branch, or an empty string when none was recorded.
func RequestDelegation(runDir, branch string) string {
	delegation := ""
	_ = store.WithLock(runDir, "reviews", func() error {
		events, err := readEvents(runDir)
		if err != nil {
			return err
		}
		for i := len(events) - 1; i >= 0; i-- {
			if events[i].Kind == "request" && events[i].Branch == branch {
				delegation = events[i].DelegationID
				return nil
			}
		}
		return nil
	})
	return delegation
}

func Request(runDir, cwd, slot, account, branch, note string) (string, error) {
	head, err := remoteHead(cwd, branch)
	if err != nil {
		return "", err
	}
	req := event{Kind: "request", Branch: branch, Head: head, AuthorSlot: slot, AuthorAccount: account, Note: strings.TrimSpace(note), DelegationID: store.LatestOpenDelegation(runDir, account)}
	if err := store.WithLock(runDir, "reviews", func() error {
		events, err := readEvents(runDir)
		if err != nil {
			return err
		}
		n := 1
		for _, e := range events {
			if e.Kind == "request" {
				n++
			}
		}
		req.ID = "R" + strconv.Itoa(n)
		if err := appendEvent(runDir, events, req); err != nil {
			return err
		}
		if actor, ok := store.ActorFromIdentity(slot, account); ok {
			if _, err := store.AppendEvent(runDir, actor, "review.requested", map[string]any{"reviewId": req.ID, "branch": req.Branch, "head": req.Head}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return "", err
	}
	text := fmt.Sprintf("Review requested: %s %s at %.12s", req.ID, branch, head)
	if req.Note != "" {
		text += " - " + req.Note
	}
	if _, err := store.AppendMessage(runDir, store.Message{From: slot, FromAccount: account, To: "team", Text: text}); err != nil {
		return "", err
	}
	return fmt.Sprintf("requested %s %s at %s", req.ID, branch, head), nil
}

func Respond(runDir, cwd, slot, account, id, decision, note string) (string, error) {
	if decision != "approve" && decision != "changes" {
		return "", fmt.Errorf("decision must be approve or changes")
	}
	note = strings.TrimSpace(note)
	if decision == "changes" && note == "" {
		return "", fmt.Errorf("requesting changes requires --note")
	}
	var req event
	var dedicated *store.AutoReviewer
	if err := store.WithLock(runDir, "reviews", func() error {
		events, err := readEvents(runDir)
		if err != nil {
			return err
		}
		var ok bool
		req, ok = lookup(events, "request", id)
		if !ok {
			return fmt.Errorf("unknown review request %s", id)
		}
		if _, merged := lookup(events, "merged", id); merged {
			return fmt.Errorf("review request %s is already merged", id)
		}
		if req.AuthorAccount == account {
			return fmt.Errorf("cannot review your own branch")
		}
		if reviewer, err := store.AutoReviewerFor(runDir, account); err != nil {
			return err
		} else if reviewer != nil {
			dedicated = reviewer
			if reviewer.RequestID != req.ID || reviewer.Branch != req.Branch || reviewer.Head != req.Head {
				return fmt.Errorf("auto-recruited reviewer may only review assigned request %s for branch %s at head %s", reviewer.RequestID, reviewer.Branch, reviewer.Head)
			}
			for _, later := range events {
				if later.Kind == "request" && later.Branch == req.Branch && later.Seq > req.Seq && later.Head != req.Head {
					return fmt.Errorf("review request %s was superseded by %s", req.ID, later.ID)
				}
			}
			for _, prior := range events {
				if prior.Kind == "review" && prior.RequestID == req.ID && prior.Head == req.Head &&
					(prior.Decision == "approve" || prior.Decision == "changes") && prior.ReviewerAccount != account {
					return fmt.Errorf("review request %s at head %s is already resolved by %s", req.ID, req.Head, prior.ReviewerAccount)
				}
			}
			existing, err := store.ReviewerOutcomeFor(runDir, account)
			if err != nil {
				return err
			}
			if existing != nil {
				return fmt.Errorf("dedicated reviewer %s already recorded an outcome for %s", account, reviewer.RequestID)
			}
		}
		head, err := remoteHead(cwd, req.Branch)
		if err != nil {
			return err
		}
		if head != req.Head {
			return fmt.Errorf("branch %s head changed since %s (request superseded); request a new review", req.Branch, id)
		}
		if err := appendEvent(runDir, events, event{Kind: "review", RequestID: id, Branch: req.Branch, Head: head, ReviewerSlot: slot, ReviewerAccount: account, Decision: decision, Note: note}); err != nil {
			return err
		}
		if actor, ok := store.ActorFromIdentity(slot, account); ok {
			if _, err := store.AppendEvent(runDir, actor, "review.responded", map[string]any{"reviewId": req.ID, "decision": decision, "head": head}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return "", err
	}
	if dedicated != nil {
		if err := store.AppendReviewerOutcome(runDir, store.ReviewerOutcome{
			Agent: dedicated.Agent, RequestID: dedicated.RequestID, Branch: dedicated.Branch, Head: dedicated.Head,
			Outcome: "submitted", Decision: decision,
		}); err != nil {
			return "", fmt.Errorf("record auto-reviewer outcome for %s: %w", dedicated.Agent, err)
		}
		if _, err := store.AppendEvent(runDir, store.SystemActor(), "review.auto_outcome", map[string]any{
			"agent": dedicated.Agent, "requestId": dedicated.RequestID, "branch": dedicated.Branch,
			"head": dedicated.Head, "outcome": "submitted", "decision": decision,
		}); err != nil {
			return "", fmt.Errorf("record auto-reviewer outcome event for %s: %w", dedicated.Agent, err)
		}
	}
	prefix, result := "Changes requested", "changes requested "
	if decision == "approve" {
		prefix, result = "Review approved", "approved "
		if note == "" {
			note = "approved"
		}
	}
	// With autoMerge enabled the runner performs the deterministic merge and
	// only wakes the author if that merge fails or leaves other work. Suppress
	// the approval message so a successful auto-merge does not wake an idle author.
	if decision != "approve" || !autoMergeEnabled(runDir) {
		text := fmt.Sprintf("%s for %s (%s): %s", prefix, id, req.Branch, note)
		if _, err := store.AppendMessage(runDir, store.Message{From: slot, FromAccount: account, To: req.AuthorSlot, Text: text}); err != nil {
			return "", err
		}
	}
	return result + id, nil
}

// autoMergeEnabled reads the durable run setting. Legacy run directories
// without the field keep the historical behavior where the author wakes and
// merges itself.
func autoMergeEnabled(runDir string) bool {
	data, err := os.ReadFile(filepath.Join(runDir, "run.json"))
	if err != nil {
		return false
	}
	var config struct {
		AutoMerge *bool `json:"autoMerge"`
	}
	if json.Unmarshal(data, &config) != nil || config.AutoMerge == nil {
		return false
	}
	return *config.AutoMerge
}

type summary struct {
	reviews   []event
	approvers []event
	changes   []event
}

func summarize(events []event, req event) summary {
	var s summary
	var latest []event
	positions := map[string]int{}
	for _, e := range events {
		if e.Kind == "review" && e.RequestID == req.ID && e.Head == req.Head {
			s.reviews = append(s.reviews, e)
			if i, ok := positions[e.ReviewerAccount]; ok {
				latest[i] = e
			} else {
				positions[e.ReviewerAccount] = len(latest)
				latest = append(latest, e)
			}
		}
	}
	for _, e := range latest {
		if e.ReviewerAccount == req.AuthorAccount {
			continue
		}
		if e.Decision == "approve" {
			s.approvers = append(s.approvers, e)
		} else {
			s.changes = append(s.changes, e)
		}
	}
	return s
}

func openRequests(events []event) []event {
	var latest []event
	positions := map[string]int{}
	merged := map[string]bool{}
	for _, e := range events {
		switch e.Kind {
		case "request":
			if i, ok := positions[e.Branch]; ok {
				latest[i] = e
			} else {
				positions[e.Branch] = len(latest)
				latest = append(latest, e)
			}
		case "merged":
			merged[e.RequestID] = true
		}
	}
	open := latest[:0]
	for _, e := range latest {
		if !merged[e.ID] {
			open = append(open, e)
		}
	}
	return open
}

// RequestInfo is the durable identity of one unmerged review request.
type RequestInfo struct {
	ID            string
	Branch        string
	Head          string
	AuthorSlot    string
	AuthorAccount string
	Note          string
	DelegationID  string
}

// UnmergedRequests returns the latest request per branch that has not been merged.
func UnmergedRequests(runDir string) ([]RequestInfo, error) {
	var requests []RequestInfo
	err := store.WithLock(runDir, "reviews", func() error {
		events, err := readEvents(runDir)
		if err != nil {
			return err
		}
		for _, e := range openRequests(events) {
			requests = append(requests, RequestInfo{ID: e.ID, Branch: e.Branch, Head: e.Head, AuthorSlot: e.AuthorSlot, AuthorAccount: e.AuthorAccount, Note: e.Note, DelegationID: e.DelegationID})
		}
		return nil
	})
	return requests, err
}

// ApprovedRequests returns the latest unmerged requests that currently satisfy
// the exact-head approval gate. The runner uses this to auto-merge them.
func ApprovedRequests(runDir string) ([]RequestInfo, error) {
	var approved []RequestInfo
	err := store.WithLock(runDir, "reviews", func() error {
		events, err := readEvents(runDir)
		if err != nil {
			return err
		}
		for _, e := range openRequests(events) {
			if _, err := approvedRequest(events, e.Branch, e.Head); err != nil {
				continue
			}
			approved = append(approved, RequestInfo{ID: e.ID, Branch: e.Branch, Head: e.Head, AuthorSlot: e.AuthorSlot, AuthorAccount: e.AuthorAccount, Note: e.Note, DelegationID: e.DelegationID})
		}
		return nil
	})
	return approved, err
}

// OpenRequest is the durable identity of a review request that still needs a
// reviewer. The author fields let callers keep the author from reviewing their
// own branch.
type OpenRequest struct {
	ID            string
	Branch        string
	Head          string
	AuthorSlot    string
	AuthorAccount string
}

// OpenRequests returns the latest review request per branch that is still open:
// it has no review decision for its head and has not been merged. Older requests
// on the same branch are superseded, even when their head differs.
func OpenRequests(runDir string) ([]OpenRequest, error) {
	var open []OpenRequest
	err := store.WithLock(runDir, "reviews", func() error {
		events, err := readEvents(runDir)
		if err != nil {
			return err
		}
		open = detectOpenRequests(events)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return open, nil
}

// RequestState checks the durable review log for one exact dedicated-reviewer
// assignment. It returns an empty reason when the assignment is still
// actionable, otherwise one of resolved, superseded or unavailable.
func RequestState(runDir, requestID, branch, head string) (bool, string, error) {
	var actionable bool
	var reason string
	err := store.WithLock(runDir, "reviews", func() error {
		events, err := readEvents(runDir)
		if err != nil {
			return err
		}
		actionable, reason = requestState(events, requestID, branch, head)
		return nil
	})
	return actionable, reason, err
}

func requestState(events []event, id, branch, head string) (bool, string) {
	req, ok := lookup(events, "request", id)
	if !ok || req.Branch != branch || req.Head != head {
		return false, "unavailable"
	}
	latest := req
	for _, e := range events {
		if e.Kind == "request" && e.Branch == req.Branch && e.Seq > latest.Seq {
			latest = e
		}
	}
	for _, e := range events {
		if e.Kind == "merged" && (e.RequestID == id || (e.Branch == branch && e.Head == head)) {
			return false, "resolved"
		}
	}
	for _, e := range events {
		if e.Kind == "review" && e.Head == head && (e.Decision == "approve" || e.Decision == "changes") {
			if e.RequestID == id || (latest.ID != req.ID && e.RequestID == latest.ID) {
				return false, "resolved"
			}
		}
	}
	if latest.Seq > req.Seq && latest.Head != req.Head {
		return false, "superseded"
	}
	return true, ""
}

// LocalHead reads a branch head from the local team repository without
// modifying it. It lets the scheduler avoid recruiting when a branch moved
// before its review request was recorded or processed.
func LocalHead(cwd, branch string) (string, error) {
	if branch == "" || strings.HasPrefix(branch, "-") {
		return "", fmt.Errorf("branch name is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ref := "refs/heads/" + branch
	if _, err := gitutil.Run(ctx, cwd, "check-ref-format", ref); err != nil {
		return "", fmt.Errorf("invalid branch name %q: %w", branch, err)
	}
	output, err := gitutil.Run(ctx, cwd, "rev-parse", "--verify", ref)
	if err != nil {
		return "", fmt.Errorf("cannot read branch %s: %w", branch, err)
	}
	return strings.TrimSpace(output), nil
}

// RequestActionable combines the durable review log with the current remote
// branch head. A branch that moved without a new request is superseded; a
// missing branch or assignment is unavailable. Invalid local metadata returns
// an error rather than silently retiring a reviewer.
func RequestActionable(runDir, cwd, requestID, branch, head string) (bool, string, error) {
	actionable, reason, err := RequestState(runDir, requestID, branch, head)
	if err != nil || !actionable {
		return actionable, reason, err
	}
	if cwd == "" {
		return true, "", nil
	}
	remote, err := remoteHead(cwd, branch)
	if err != nil {
		return false, "unavailable", nil
	}
	if remote != head {
		return false, "superseded", nil
	}
	return true, "", nil
}

func detectOpenRequests(events []event) []OpenRequest {
	latest := map[string]event{}
	var branches []string
	merged := map[string]bool{}
	decided := map[string]bool{}
	for _, e := range events {
		switch e.Kind {
		case "request":
			if _, ok := latest[e.Branch]; !ok {
				branches = append(branches, e.Branch)
			}
			latest[e.Branch] = e
		case "review":
			if e.RequestID != "" && e.Decision != "" {
				decided[e.RequestID] = true
			}
		case "merged":
			if e.RequestID != "" {
				merged[e.RequestID] = true
			}
		}
	}
	var open []OpenRequest
	for _, branch := range branches {
		req := latest[branch]
		if merged[req.ID] || decided[req.ID] {
			continue
		}
		open = append(open, OpenRequest{
			ID:            req.ID,
			Branch:        req.Branch,
			Head:          req.Head,
			AuthorSlot:    req.AuthorSlot,
			AuthorAccount: req.AuthorAccount,
		})
	}
	return open
}

func HasOpenReviews(runDir string) (bool, error) {
	events, err := readEvents(runDir)
	return len(openRequests(events)) > 0, err
}

func noteSuffix(note string) string {
	if note == "" {
		return ""
	}
	encoded, _ := json.Marshal(note)
	return " note=" + string(encoded)
}

func List(runDir string) (string, error) {
	events, err := readEvents(runDir)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, req := range openRequests(events) {
		s := summarize(events, req)
		status, approvals := "pending", "-"
		if len(s.approvers) > 0 {
			status = "approved"
			var accounts []string
			for _, e := range s.approvers {
				accounts = append(accounts, e.ReviewerAccount)
			}
			approvals = strings.Join(accounts, ",")
		}
		lines = append(lines, fmt.Sprintf("%s branch=%s head=%s author=%s status=%s approvals=%s changes=%d%s", req.ID, req.Branch, req.Head, req.AuthorAccount, status, approvals, len(s.changes), noteSuffix(req.Note)))
	}
	if len(lines) == 0 {
		return "(no open review requests)", nil
	}
	return strings.Join(lines, "\n"), nil
}

func Show(runDir, id string) (string, error) {
	events, err := readEvents(runDir)
	if err != nil {
		return "", err
	}
	req, ok := lookup(events, "request", id)
	if !ok {
		return "", fmt.Errorf("unknown review request %s", id)
	}
	s := summarize(events, req)
	people := func(list []event) string {
		var entries []string
		for _, e := range list {
			entry := e.ReviewerAccount
			if e.Note != "" {
				entry += " (" + e.Note + ")"
			}
			entries = append(entries, entry)
		}
		if len(entries) == 0 {
			return "-"
		}
		return strings.Join(entries, ", ")
	}
	note := req.Note
	if note == "" {
		note = "(none)"
	}
	lines := []string{
		fmt.Sprintf("request %s branch=%s head=%s author=%s", id, req.Branch, req.Head, req.AuthorAccount),
		"note: " + note,
		"approvers: " + people(s.approvers),
		"changes requested: " + people(s.changes),
	}
	for _, e := range s.reviews {
		lines = append(lines, fmt.Sprintf("review %s %s head=%s%s", e.ReviewerAccount, e.Decision, e.Head, noteSuffix(e.Note)))
	}
	status := "not merged"
	if e, ok := lookup(events, "merged", id); ok {
		status = "merged commit=" + e.Commit
	}
	return strings.Join(append(lines, status), "\n"), nil
}

func approvedRequest(events []event, branch, head string) (event, error) {
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		if e.Kind != "request" || e.Branch != branch {
			continue
		}
		if e.Head != head {
			return event{}, fmt.Errorf("branch head changed since review request %s; request a new review", e.ID)
		}
		if _, merged := lookup(events, "merged", e.ID); merged {
			return event{}, fmt.Errorf("review request %s is already merged", e.ID)
		}
		if len(summarize(events, e).approvers) == 0 {
			return event{}, fmt.Errorf("review request %s needs an approval from another worker", e.ID)
		}
		return e, nil
	}
	return event{}, fmt.Errorf("no review request for branch %s; run neil review request %s", branch, branch)
}
