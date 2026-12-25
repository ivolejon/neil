package store

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// PatchSummaryText fits a factual patch summary into the bounded board gist
// without ever leaving a required field empty or over the 300-character cap.
func PatchSummaryText(files []string, idea, checks string) string {
	fileText := "(none)"
	if len(files) > 0 {
		fileText = strings.Join(files, ",")
	}
	evidence := "merged without configured checks"
	if checks = strings.TrimSpace(checks); checks != "" {
		evidence = "checks passed: " + checks
	}
	clip := func(value string, limit int) string {
		runes := []rune(strings.TrimSpace(value))
		if len(runes) <= limit {
			return string(runes)
		}
		if limit <= 1 {
			return string(runes[:limit])
		}
		return string(runes[:limit-1]) + "…"
	}
	// Leave room for the field names and separators inside the 300-rune cap.
	for _, limits := range [][3]int{{130, 90, 40}, {90, 70, 30}, {50, 40, 20}} {
		text := fmt.Sprintf("files=%s | idea=%s | evidence=%s", clip(fileText, limits[0]), clip(idea, limits[1]), clip(evidence, limits[2]))
		if len([]rune(text)) <= 300 {
			return text
		}
	}
	return clip(fmt.Sprintf("files=%s | idea=%s | evidence=merged", clip(fileText, 50), clip(idea, 40)), 300)
}

// LatestOpenDelegation keeps a finished agent's patch summary attached to its
// latest open claim so the claim folds instead of lingering until its TTL.
func LatestOpenDelegation(dir, account string) string {
	entries, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		return ""
	}
	claims := OpenClaims(entries, time.Now())
	for i := len(claims) - 1; i >= 0; i-- {
		if claims[i].Account == account && claims[i].DelegationID != "" {
			return claims[i].DelegationID
		}
	}
	return ""
}

// CompleteClaimedWorkItems marks every work item currently claimed by actor
// as done and returns the completed IDs plus any per-item errors.
func CompleteClaimedWorkItems(dir string, actor Actor) ([]string, error) {
	items, err := ReadWorkItems(dir)
	if err != nil {
		return nil, err
	}
	var completed []string
	var errs error
	for _, item := range items {
		if item.Status != WorkItemClaimed || item.Owner != actor.ID {
			continue
		}
		if _, err := CompleteWorkItem(dir, actor, item.ID); err != nil {
			errs = errors.Join(errs, fmt.Errorf("complete work item %s: %w", item.ID, err))
			continue
		}
		completed = append(completed, item.ID)
	}
	return completed, errs
}
