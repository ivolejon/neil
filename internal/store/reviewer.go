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

func autoReviewersPath(dir string) string {
	return filepath.Join(RunPaths(dir).Shared, "auto-reviewers.jsonl")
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
