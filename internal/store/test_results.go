package store

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// TestResult is one bounded result record published by a specialist test agent
// or judge. It is an index only: artifact contents stay in the agent's own test
// directory and are never copied into shared logs or the dashboard.
type TestResult struct {
	Seq      int    `json:"seq"`
	ID       string `json:"id"`
	At       string `json:"at"`
	Agent    string `json:"agent"`
	Skill    string `json:"skill,omitempty"`
	Role     string `json:"role,omitempty"`
	Suite    string `json:"suite"`
	Status   string `json:"status"`
	Summary  string `json:"summary,omitempty"`
	Artifact string `json:"artifact,omitempty"`
	Head     string `json:"head,omitempty"`
}

var (
	testResultStatuses = map[string]bool{
		"passed": true, "failed": true, "error": true, "skipped": true,
	}
	testResultSuites  = regexp.MustCompile(`^[^\x00-\x1f\x7f]{1,120}$`)
	testResultArtifct = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}(/[A-Za-z0-9][A-Za-z0-9._-]{0,127})*$`)
)

func testResultsPath(dir string) string {
	return filepath.Join(RunPaths(dir).Shared, "test-results.jsonl")
}

// ReadTestResults reads shared/test-results.jsonl. Missing files (older runs
// and runs without the tester skill) return an empty slice.
func ReadTestResults(dir string) ([]TestResult, error) {
	return ReadJSONL[TestResult](testResultsPath(dir))
}

// NormalizeTestResult validates a result and fills the fixed fields. Unknown
// free-form content is bounded and normalized so board, message and dashboard
// projections can render it safely.
func NormalizeTestResult(r *TestResult) error {
	r.Agent = strings.TrimSpace(r.Agent)
	if !ValidAgentID(r.Agent) {
		return fmt.Errorf("test result requires a canonical agent identity")
	}
	r.Skill = strings.TrimSpace(r.Skill)
	if r.Skill != "" {
		if err := validateSkillName(r.Skill); err != nil {
			return fmt.Errorf("test result skill: %w", err)
		}
	}
	r.Role = strings.ToLower(strings.TrimSpace(r.Role))
	switch r.Role {
	case "", "tester", "judge":
	default:
		return fmt.Errorf("test result role must be tester or judge")
	}
	r.Suite = strings.TrimSpace(r.Suite)
	if !testResultSuites.MatchString(r.Suite) {
		return fmt.Errorf("test suite must be a nonempty single line of at most 120 characters")
	}
	r.Status = strings.ToLower(strings.TrimSpace(r.Status))
	if !testResultStatuses[r.Status] {
		return fmt.Errorf("test status must be passed, failed, error or skipped")
	}
	r.Summary = strings.TrimSpace(r.Summary)
	if hasActionControl(r.Summary) {
		return fmt.Errorf("test summary must be a single line")
	}
	if utf16Len(r.Summary) > 500 {
		return fmt.Errorf("test summary must be at most 500 characters")
	}
	r.Artifact = strings.TrimSpace(r.Artifact)
	if r.Artifact != "" {
		if strings.HasPrefix(r.Artifact, "/") || strings.Contains(r.Artifact, "..") || !testResultArtifct.MatchString(r.Artifact) {
			return fmt.Errorf("test artifact must be a relative safe path")
		}
		if len(r.Artifact) > 200 {
			return fmt.Errorf("test artifact path must be at most 200 bytes")
		}
	}
	r.Head = strings.TrimSpace(r.Head)
	if r.Head != "" {
		if len(r.Head) > 100 || strings.ContainsAny(r.Head, " \t\r\n\x00") {
			return fmt.Errorf("test head is invalid")
		}
	}
	return nil
}

func validateSkillName(name string) error {
	if name == "system" || strings.HasPrefix(name, "agent-") || !skillNamePattern.MatchString(name) {
		return fmt.Errorf("invalid skill name")
	}
	return nil
}

// AppendTestResult records one validated test result without publishing it to
// board or messages. PublishTestResult wraps this for the full reporting path.
func AppendTestResult(dir string, r TestResult) (TestResult, error) {
	if err := NormalizeTestResult(&r); err != nil {
		return TestResult{}, fmt.Errorf("invalid test result: %w", err)
	}
	err := WithLock(dir, "test-results", func() error {
		records, err := ReadTestResults(dir)
		if err != nil {
			return err
		}
		r.Seq = 1
		if len(records) != 0 {
			r.Seq = records[len(records)-1].Seq + 1
		}
		r.ID = fmt.Sprintf("T%d", r.Seq)
		r.At = timestamp(time.Now())
		return AppendJSONL(testResultsPath(dir), r)
	})
	if err != nil {
		return TestResult{}, err
	}
	return r, nil
}

// PublishTestResult records a result and reports it through the canonical
// board and team-message paths. This is the only write path specialist agents
// use; they never write shared logs directly.
func PublishTestResult(dir string, r TestResult) (TestResult, error) {
	r, err := AppendTestResult(dir, r)
	if err != nil {
		return TestResult{}, err
	}
	evidence := r.Summary
	if evidence == "" {
		evidence = r.Artifact
	}
	if evidence == "" {
		evidence = r.ID
	}
	text := fmt.Sprintf("test suite=%s status=%s | evidence=%s", r.Suite, r.Status, evidence)
	if err := ValidateGist("TEST_RESULT", text); err != nil {
		// Keep the board note bounded while preserving the machine-readable status.
		text = fmt.Sprintf("test suite=%s status=%s | evidence=%s", truncateRunes(r.Suite, 60), r.Status, r.ID)
	}
	if _, err := AppendNote(dir, Note{
		Type: "TEST_RESULT", Text: text, Slot: r.Agent, Account: r.Agent,
		DelegationID: r.ID,
	}); err != nil {
		return r, fmt.Errorf("publish test result board note: %w", err)
	}
	message := fmt.Sprintf("Test result %s: suite=%s status=%s agent=%s", r.ID, r.Suite, r.Status, r.Agent)
	if r.Summary != "" {
		message += " - " + r.Summary
	}
	if r.Artifact != "" {
		message += " [artifact=" + r.Artifact + "]"
	}
	if _, err := AppendMessage(dir, Message{
		From: r.Agent, FromAccount: r.Agent, To: "team", Text: truncateRunes(message, 4000),
	}); err != nil {
		return r, fmt.Errorf("publish test result message: %w", err)
	}
	if actor, ok := ActorFromIdentity(r.Agent, r.Agent); ok {
		payload := map[string]any{"resultId": r.ID, "suite": r.Suite, "status": r.Status, "agent": r.Agent}
		if r.Role != "" {
			payload["role"] = r.Role
		}
		if _, err := AppendEvent(dir, actor, "skill.test_result", payload); err != nil {
			return r, fmt.Errorf("record test result event: %w", err)
		}
	}
	return r, nil
}

func truncateRunes(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	if limit <= 1 {
		return string(runes[:limit])
	}
	return string(runes[:limit-1]) + "…"
}
