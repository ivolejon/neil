package store

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// CheckResult records one passing run of the configured check for an exact
// repository tree. Merge may reuse it for the same tree and exact command,
// while a changed tree always runs the check again.
type CheckResult struct {
	Seq       int    `json:"seq"`
	Tree      string `json:"tree"`
	Checks    string `json:"checks"`
	Head      string `json:"head"`
	Agent     string `json:"agent"`
	CreatedAt string `json:"createdAt"`
}

var checkObjectID = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

func checkResultsPath(dir string) string {
	return filepath.Join(RunPaths(dir).Shared, "check-results.jsonl")
}

func ReadCheckResults(dir string) ([]CheckResult, error) {
	return ReadJSONL[CheckResult](checkResultsPath(dir))
}

// FindPassingCheck returns a recorded passing result for the exact tree and
// trimmed check command, or nil when the tree has not been checked.
func FindPassingCheck(dir, tree, checks string) (*CheckResult, error) {
	tree = strings.TrimSpace(tree)
	checks = strings.TrimSpace(checks)
	if tree == "" || checks == "" {
		return nil, nil
	}
	records, err := ReadCheckResults(dir)
	if err != nil {
		return nil, err
	}
	for i := len(records) - 1; i >= 0; i-- {
		if records[i].Tree == tree && records[i].Checks == checks {
			result := records[i]
			return &result, nil
		}
	}
	return nil, nil
}

// AppendPassingCheck records a validated passing result for one exact tree.
func AppendPassingCheck(dir string, result CheckResult) error {
	result.Tree = strings.TrimSpace(result.Tree)
	result.Head = strings.TrimSpace(result.Head)
	result.Agent = strings.TrimSpace(result.Agent)
	result.Checks = strings.TrimSpace(result.Checks)
	if !checkObjectID.MatchString(result.Tree) {
		return fmt.Errorf("check result requires an exact tree object id")
	}
	if !checkObjectID.MatchString(result.Head) {
		return fmt.Errorf("check result requires an exact head object id")
	}
	if result.Checks == "" || len(result.Checks) > 16*1024 || strings.ContainsRune(result.Checks, 0) {
		return fmt.Errorf("check result requires a bounded check command")
	}
	if result.Agent == "" || len(result.Agent) > 100 || strings.ContainsAny(result.Agent, " \t\r\n\x00") {
		return fmt.Errorf("check result requires an agent identity")
	}
	return WithLock(dir, "check-results", func() error {
		records, err := ReadCheckResults(dir)
		if err != nil {
			return err
		}
		for _, existing := range records {
			if existing.Tree == result.Tree && existing.Checks == result.Checks {
				return nil
			}
		}
		result.Seq = 1
		if len(records) != 0 {
			result.Seq = records[len(records)-1].Seq + 1
		}
		result.CreatedAt = timestamp(time.Now())
		return AppendJSONL(checkResultsPath(dir), result)
	})
}
