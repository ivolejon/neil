package store

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxRecruitTaskBytes = 4000

type RecruitRequest struct {
	Seq       int    `json:"seq"`
	ID        string `json:"id"`
	Requester string `json:"requester"`
	Task      string `json:"task"`
	CreatedAt string `json:"createdAt"`
}

type RecruitDecision struct {
	RequestID string `json:"requestId"`
	Status    string `json:"status"`
	Agent     string `json:"agent,omitempty"`
	Reason    string `json:"reason,omitempty"`
	CreatedAt string `json:"createdAt"`
}

// ReadRecruitRequests returns requests in their durable queue order.
func ReadRecruitRequests(dir string) ([]RecruitRequest, error) {
	return ReadJSONL[RecruitRequest](RunPaths(dir).RecruitRequests)
}

// AppendRecruitRequest atomically queues one request, without deduplication.
// Only the runner can make a budget decision, after the current round drains.
func AppendRecruitRequest(dir, requester, task string) (RecruitRequest, error) {
	if len(task) > MaxRecruitTaskBytes {
		return RecruitRequest{}, fmt.Errorf("recruit task must be at most %d bytes", MaxRecruitTaskBytes)
	}
	task = strings.TrimSpace(task)
	if task == "" {
		return RecruitRequest{}, fmt.Errorf("recruit task must not be empty; describe one concrete task")
	}
	if !utf8.ValidString(task) || strings.ContainsRune(task, 0) {
		return RecruitRequest{}, fmt.Errorf("recruit task must be valid UTF-8 without NUL")
	}
	var request RecruitRequest
	// The same lock as retirement makes the active check and append one operation.
	err := WithLock(dir, "lifecycle", func() error {
		if err := activeAgent(dir, requester); err != nil {
			return err
		}
		entries, err := ReadRecruitRequests(dir)
		if err != nil {
			return err
		}
		seq := 1
		if len(entries) != 0 {
			seq = entries[len(entries)-1].Seq + 1
		}
		request = RecruitRequest{Seq: seq, ID: fmt.Sprintf("RQ%d", seq), Requester: requester, Task: task, CreatedAt: timestamp(time.Now())}
		return AppendJSONL(RunPaths(dir).RecruitRequests, request)
	})
	if err != nil {
		return RecruitRequest{}, err
	}
	return request, nil
}

func ReadRecruitDecisions(dir string) ([]RecruitDecision, error) {
	return ReadJSONL[RecruitDecision](RunPaths(dir).RecruitDecisions)
}

// AppendRecruitDecision records a terminal outcome once per queued request.
func AppendRecruitDecision(dir string, decision RecruitDecision) error {
	switch decision.Status {
	case "accepted":
		if !ValidAgentID(decision.Agent) {
			return fmt.Errorf("accepted recruitment requires an agent ID")
		}
	case "rejected":
		if decision.Agent != "" || strings.TrimSpace(decision.Reason) == "" {
			return fmt.Errorf("rejected recruitment requires a reason and no agent ID")
		}
	default:
		return fmt.Errorf("invalid recruitment status %q", decision.Status)
	}
	return WithLock(dir, "recruit-decisions", func() error {
		requests, err := ReadRecruitRequests(dir)
		if err != nil {
			return err
		}
		found := false
		for _, request := range requests {
			if request.ID == decision.RequestID {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("unknown recruit request %q", decision.RequestID)
		}
		decisions, err := ReadRecruitDecisions(dir)
		if err != nil {
			return err
		}
		for _, prior := range decisions {
			if prior.RequestID == decision.RequestID {
				return fmt.Errorf("recruit request %s already has a decision", decision.RequestID)
			}
		}
		if decision.CreatedAt == "" {
			decision.CreatedAt = timestamp(time.Now())
		}
		return AppendJSONL(RunPaths(dir).RecruitDecisions, decision)
	})
}
