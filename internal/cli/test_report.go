package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/ivolejon/neil/internal/store"
)

const TestUsage = `Usage: neil test report --suite <name> --status <passed|failed|error|skipped>
                        [--summary <text>] [--artifact <relative-path>]
                        [--skill <name>] [--role <tester|judge>] [--head <commit>]
       neil test list`

// test reports and lists bounded specialist test results. Reporting goes
// through the same store path used by runner-published results, so board
// notes, team messages and events are written by the canonical action layer.
func (w session) test(argv []string) (string, error) {
	command, args := subcommand(argv)
	switch command {
	case "report":
		if err := w.assertActive(); err != nil {
			return "", err
		}
		pos, flags, err := parseOptions(args, "suite", "status", "summary", "artifact", "skill", "role", "head")
		if err != nil {
			return "", err
		}
		if len(pos) != 0 {
			return "", errors.New("test report takes flags only; run 'neil test report --suite <name> --status <status>'")
		}
		if strings.TrimSpace(flags["suite"]) == "" {
			return "", errors.New("test report requires --suite")
		}
		if strings.TrimSpace(flags["status"]) == "" {
			return "", errors.New("test report requires --status")
		}
		skill := flags["skill"]
		if strings.TrimSpace(skill) == "" {
			identity, err := store.GetIdentity(w.runDir, w.slot)
			if err != nil {
				return "", err
			}
			if identity != nil {
				skill = identity.SkillName
			}
		}
		result, err := store.PublishTestResult(w.runDir, store.TestResult{
			Agent: w.account, Skill: skill, Role: flags["role"],
			Suite: flags["suite"], Status: flags["status"], Summary: flags["summary"],
			Artifact: flags["artifact"], Head: flags["head"],
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("recorded test result %s: suite=%s status=%s", result.ID, result.Suite, result.Status), nil
	case "list":
		pos, _, err := parseOptions(args)
		if err != nil {
			return "", err
		}
		if len(pos) != 0 {
			return "", errors.New("test list takes no arguments")
		}
		results, err := store.ReadTestResults(w.runDir)
		if err != nil {
			return "", err
		}
		if len(results) == 0 {
			return "(no test results)", nil
		}
		lines := make([]string, 0, len(results))
		for _, r := range results {
			line := fmt.Sprintf("[%s %s] suite=%s status=%s agent=%s", r.ID, r.At, r.Suite, r.Status, r.Agent)
			if r.Role != "" {
				line += " role=" + r.Role
			}
			if r.Summary != "" {
				line += " - " + r.Summary
			}
			if r.Artifact != "" {
				line += " artifact=" + r.Artifact
			}
			lines = append(lines, line)
		}
		return strings.Join(lines, "\n"), nil
	default:
		return "", fmt.Errorf("unknown test command: %s", command)
	}
}
