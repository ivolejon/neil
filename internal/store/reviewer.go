package store

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// AutoReviewer records a dedicated reviewer recruited by the runner for one
// exact branch head. It is advisory state that lets the CLI keep a reviewer
// from modifying code or merging.
type AutoReviewer struct {
	Seq       int    `json:"seq"`
	Agent     string `json:"agent"`
	RequestID string `json:"requestId"`
	Branch    string `json:"branch"`
	Head      string `json:"head"`
	CreatedAt string `json:"createdAt"`
}

// ReviewerOutcome is the durable terminal outcome of one dedicated reviewer
// assignment. Submitted outcomes carry the reviewer's decision; skipped
// outcomes carry a bounded reason code. It never contains prompts or output.
type ReviewerOutcome struct {
	Seq       int    `json:"seq"`
	Agent     string `json:"agent"`
	RequestID string `json:"requestId"`
	Branch    string `json:"branch"`
	Head      string `json:"head"`
	Outcome   string `json:"outcome"`
	Decision  string `json:"decision,omitempty"`
	Reason    string `json:"reason,omitempty"`
	CreatedAt string `json:"createdAt"`
}

func autoReviewersPath(dir string) string {
	return filepath.Join(RunPaths(dir).Shared, "auto-reviewers.jsonl")
}

func autoReviewerOutcomesPath(dir string) string {
	return filepath.Join(RunPaths(dir).Shared, "auto-reviewer-outcomes.jsonl")
}

func ReadAutoReviewers(dir string) ([]AutoReviewer, error) {
	return ReadJSONL[AutoReviewer](autoReviewersPath(dir))
}

func AutoReviewerFor(dir, agent string) (*AutoReviewer, error) {
	records, err := ReadAutoReviewers(dir)
	if err != nil {
		return nil, err
	}
	for i := len(records) - 1; i >= 0; i-- {
		if records[i].Agent == agent {
			return &records[i], nil
		}
	}
	return nil, nil
}

func IsAutoReviewer(dir, agent string) (bool, error) {
	record, err := AutoReviewerFor(dir, agent)
	return record != nil, err
}

func AppendAutoReviewer(dir string, record AutoReviewer) error {
	if !ValidAgentID(record.Agent) {
		return fmt.Errorf("auto reviewer requires a canonical agent identity")
	}
	record.RequestID = strings.TrimSpace(record.RequestID)
	record.Branch = strings.TrimSpace(record.Branch)
	record.Head = strings.TrimSpace(record.Head)
	if record.RequestID == "" || record.Branch == "" || record.Head == "" {
		return fmt.Errorf("auto reviewer requires request, branch and head")
	}
	return WithLock(dir, "reviews", func() error {
		records, err := ReadAutoReviewers(dir)
		if err != nil {
			return err
		}
		for _, existing := range records {
			if existing.Agent == record.Agent {
				return fmt.Errorf("agent %s is already recorded as an auto reviewer", record.Agent)
			}
		}
		seq := len(records) + 1
		if len(records) != 0 {
			seq = records[len(records)-1].Seq + 1
		}
		record.Seq = seq
		record.CreatedAt = timestamp(time.Now())
		return AppendJSONL(autoReviewersPath(dir), record)
	})
}

func ReadReviewerOutcomes(dir string) ([]ReviewerOutcome, error) {
	return ReadJSONL[ReviewerOutcome](autoReviewerOutcomesPath(dir))
}

func ReviewerOutcomeFor(dir, agent string) (*ReviewerOutcome, error) {
	records, err := ReadReviewerOutcomes(dir)
	if err != nil {
		return nil, err
	}
	for i := len(records) - 1; i >= 0; i-- {
		if records[i].Agent == agent {
			return &records[i], nil
		}
	}
	return nil, nil
}

// AppendReviewerOutcome records one terminal outcome for a dedicated reviewer
// assignment. Both accepted outcomes and skipped reasons are machine-readable
// codes, so the dashboard and replay never need prompts or process output.
func AppendReviewerOutcome(dir string, record ReviewerOutcome) error {
	if !ValidAgentID(record.Agent) {
		return fmt.Errorf("reviewer outcome requires a canonical agent identity")
	}
	record.RequestID = strings.TrimSpace(record.RequestID)
	record.Branch = strings.TrimSpace(record.Branch)
	record.Head = strings.TrimSpace(record.Head)
	if record.RequestID == "" || record.Branch == "" || record.Head == "" {
		return fmt.Errorf("reviewer outcome requires request, branch and head")
	}
	switch record.Outcome {
	case "submitted":
		if record.Decision != "approve" && record.Decision != "changes" {
			return fmt.Errorf("submitted reviewer outcome requires decision approve or changes")
		}
		record.Reason = ""
	case "skipped":
		if record.Decision != "" {
			return fmt.Errorf("skipped reviewer outcome cannot carry a decision")
		}
		switch record.Reason {
		case "resolved", "superseded", "unavailable":
		default:
			return fmt.Errorf("skipped reviewer outcome requires reason resolved, superseded or unavailable")
		}
	default:
		return fmt.Errorf("invalid reviewer outcome %q", record.Outcome)
	}
	return WithLock(dir, "reviewer-outcomes", func() error {
		records, err := ReadReviewerOutcomes(dir)
		if err != nil {
			return err
		}
		for _, existing := range records {
			if existing.Agent == record.Agent {
				return fmt.Errorf("agent %s already has a recorded reviewer outcome", record.Agent)
			}
		}
		seq := len(records) + 1
		if len(records) != 0 {
			seq = records[len(records)-1].Seq + 1
		}
		record.Seq = seq
		record.CreatedAt = timestamp(time.Now())
		return AppendJSONL(autoReviewerOutcomesPath(dir), record)
	})
}
