package store

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	WorkItemOpen    = "open"
	WorkItemClaimed = "claimed"
	WorkItemDone    = "done"
)

// WorkItem is one structured unit of work on the shared board. The file is an
// append-only log of snapshots; ReadWorkItems collapses each ID to its latest
// state.
type WorkItem struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Files     []string `json:"files,omitempty"`
	Depends   []string `json:"depends,omitempty"`
	Owner     string   `json:"owner,omitempty"`
	Status    string   `json:"status"`
	CreatedBy string   `json:"createdBy"`
	CreatedAt string   `json:"createdAt"`
	UpdatedAt string   `json:"updatedAt"`
	ClaimedAt string   `json:"claimedAt,omitempty"`
	DoneAt    string   `json:"doneAt,omitempty"`
}

func readWorkItemRecords(dir string) ([]WorkItem, error) {
	return ReadJSONL[WorkItem](RunPaths(dir).WorkItems)
}

// ReadWorkItems returns the latest snapshot for each work item, ordered by ID.
func ReadWorkItems(dir string) ([]WorkItem, error) {
	records, err := readWorkItemRecords(dir)
	if err != nil {
		return nil, err
	}
	latest := make(map[string]WorkItem)
	for _, record := range records {
		latest[record.ID] = record
	}
	items := make([]WorkItem, 0, len(latest))
	for _, item := range latest {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return workItemIDNumber(items[i].ID) < workItemIDNumber(items[j].ID) })
	return items, nil
}

func workItemIDNumber(id string) int {
	if !strings.HasPrefix(id, "W") {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimPrefix(id, "W"))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func validateWorkTitle(title string) (string, error) {
	title = strings.TrimSpace(title)
	switch {
	case title == "":
		return "", fmt.Errorf("work item title must not be empty")
	case strings.ContainsAny(title, "\r\n"):
		return "", fmt.Errorf("work item title must be a single line")
	case strings.ContainsRune(title, 0) || !utf8.ValidString(title):
		return "", fmt.Errorf("work item title must be valid UTF-8 without NUL")
	case len([]rune(title)) > 120:
		return "", fmt.Errorf("work item title must be at most 120 characters")
	}
	return title, nil
}

func normalizeWorkFiles(files []string) ([]string, error) {
	if len(files) > 20 {
		return nil, fmt.Errorf("a work item may name at most 20 files")
	}
	seen := make(map[string]bool)
	out := make([]string, 0, len(files))
	for _, raw := range files {
		value := strings.TrimSpace(filepath.ToSlash(raw))
		if value == "" {
			continue
		}
		if strings.ContainsAny(value, "\r\n\x00") || !utf8.ValidString(value) {
			return nil, fmt.Errorf("work item file must be valid UTF-8 without control characters")
		}
		if len(value) > 200 {
			return nil, fmt.Errorf("work item file path must be at most 200 characters")
		}
		clean := filepath.ToSlash(filepath.Clean(value))
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
			return nil, fmt.Errorf("work item file must be a relative path inside the repository: %q", raw)
		}
		if strings.HasPrefix(clean, "*") || strings.Contains(clean, "**") {
			return nil, fmt.Errorf("work item file must name a file or directory prefix, not a glob: %q", raw)
		}
		if !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	return out, nil
}

func normalizeWorkDepends(depends []string) ([]string, error) {
	if len(depends) > 20 {
		return nil, fmt.Errorf("a work item may depend on at most 20 items")
	}
	seen := make(map[string]bool)
	out := make([]string, 0, len(depends))
	for _, raw := range depends {
		id := strings.ToUpper(strings.TrimSpace(raw))
		if id == "" {
			continue
		}
		if workItemIDNumber(id) == 0 || !strings.HasPrefix(id, "W") {
			return nil, fmt.Errorf("invalid work item dependency %q; expected W<n>", raw)
		}
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out, nil
}

func requireActiveAgent(dir string, actor Actor) error {
	if err := ValidateActor(actor); err != nil {
		return err
	}
	if actor.Kind != "agent" || !ValidAgentID(actor.ID) {
		return fmt.Errorf("work items can only be changed by an agent identity")
	}
	return activeAgent(dir, actor.ID)
}

func appendWorkItem(dir string, item WorkItem) error {
	return AppendJSONL(RunPaths(dir).WorkItems, item)
}

// CreateWorkItem adds one independent work item with optional file ownership
// and dependencies.
func CreateWorkItem(dir string, actor Actor, title string, files, depends []string) (WorkItem, error) {
	title, err := validateWorkTitle(title)
	if err != nil {
		return WorkItem{}, err
	}
	files, err = normalizeWorkFiles(files)
	if err != nil {
		return WorkItem{}, err
	}
	depends, err = normalizeWorkDepends(depends)
	if err != nil {
		return WorkItem{}, err
	}
	var item WorkItem
	err = WithLock(dir, "lifecycle", func() error {
		if err := requireActiveAgent(dir, actor); err != nil {
			return err
		}
		return WithLock(dir, "work-items", func() error {
			items, err := ReadWorkItems(dir)
			if err != nil {
				return err
			}
			byID := make(map[string]WorkItem, len(items))
			maxID := 0
			for _, existing := range items {
				byID[existing.ID] = existing
				if n := workItemIDNumber(existing.ID); n > maxID {
					maxID = n
				}
			}
			for _, dep := range depends {
				if _, ok := byID[dep]; !ok {
					return fmt.Errorf("unknown work item dependency %q", dep)
				}
			}
			now := timestamp(time.Now())
			item = WorkItem{
				ID: fmt.Sprintf("W%d", maxID+1), Title: title, Files: files, Depends: depends,
				Status: WorkItemOpen, CreatedBy: actor.ID, CreatedAt: now, UpdatedAt: now,
			}
			return appendWorkItem(dir, item)
		})
	})
	if err != nil {
		return WorkItem{}, err
	}
	return item, nil
}

// WorkItemBlockedBy lists dependencies that are not done yet.
func WorkItemBlockedBy(item WorkItem, byID map[string]WorkItem) []string {
	var blocked []string
	for _, dep := range item.Depends {
		if existing, ok := byID[dep]; !ok || existing.Status != WorkItemDone {
			blocked = append(blocked, dep)
		}
	}
	return blocked
}

func workPathsOverlap(a, b string) bool {
	a = strings.TrimSuffix(filepath.ToSlash(filepath.Clean(a)), "/*")
	b = strings.TrimSuffix(filepath.ToSlash(filepath.Clean(b)), "/*")
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func workItemFileConflict(item WorkItem, existing WorkItem) string {
	for _, a := range item.Files {
		for _, b := range existing.Files {
			if workPathsOverlap(a, b) {
				return a
			}
		}
	}
	return ""
}

// ClaimWorkItem assigns an open, unblocked work item to one active agent. A
// claimed item with overlapping file paths blocks another owner's claim.
func ClaimWorkItem(dir string, actor Actor, id string) (WorkItem, error) {
	id = strings.ToUpper(strings.TrimSpace(id))
	var claimed WorkItem
	err := WithLock(dir, "lifecycle", func() error {
		if err := requireActiveAgent(dir, actor); err != nil {
			return err
		}
		return WithLock(dir, "work-items", func() error {
			items, err := ReadWorkItems(dir)
			if err != nil {
				return err
			}
			byID := make(map[string]WorkItem, len(items))
			for _, item := range items {
				byID[item.ID] = item
			}
			item, ok := byID[id]
			if !ok {
				return fmt.Errorf("unknown work item %q", id)
			}
			switch item.Status {
			case WorkItemDone:
				return fmt.Errorf("work item %s is already done", id)
			case WorkItemClaimed:
				if item.Owner == actor.ID {
					return nil
				}
				return fmt.Errorf("work item %s is already claimed by %s", id, item.Owner)
			}
			if blocked := WorkItemBlockedBy(item, byID); len(blocked) > 0 {
				return fmt.Errorf("work item %s is blocked by %s", id, strings.Join(blocked, ", "))
			}
			for _, other := range items {
				if other.ID == item.ID || other.Status != WorkItemClaimed || other.Owner == "" || other.Owner == actor.ID {
					continue
				}
				if file := workItemFileConflict(item, other); file != "" {
					return fmt.Errorf("work item %s overlaps file %s already claimed by %s in %s", id, file, other.Owner, other.ID)
				}
			}
			claimed = item
			now := timestamp(time.Now())
			claimed.Owner, claimed.Status, claimed.UpdatedAt, claimed.ClaimedAt = actor.ID, WorkItemClaimed, now, now
			return appendWorkItem(dir, claimed)
		})
	})
	if err != nil {
		return WorkItem{}, err
	}
	return claimed, nil
}

// CompleteWorkItem marks the caller's claimed item done so dependants become
// unblocked.
func CompleteWorkItem(dir string, actor Actor, id string) (WorkItem, error) {
	id = strings.ToUpper(strings.TrimSpace(id))
	var done WorkItem
	err := WithLock(dir, "lifecycle", func() error {
		if err := requireActiveAgent(dir, actor); err != nil {
			return err
		}
		return WithLock(dir, "work-items", func() error {
			items, err := ReadWorkItems(dir)
			if err != nil {
				return err
			}
			for _, item := range items {
				if item.ID != id {
					continue
				}
				if item.Status == WorkItemDone {
					done = item
					return nil
				}
				if item.Owner != actor.ID {
					return fmt.Errorf("work item %s is not claimed by %s", id, actor.ID)
				}
				done = item
				now := timestamp(time.Now())
				done.Status, done.UpdatedAt, done.DoneAt = WorkItemDone, now, now
				return appendWorkItem(dir, done)
			}
			return fmt.Errorf("unknown work item %q", id)
		})
	})
	if err != nil {
		return WorkItem{}, err
	}
	return done, nil
}

// FormatWorkItems renders work item state for CLI status, including blocked
// dependencies and file ownership.
func FormatWorkItems(items []WorkItem) []string {
	byID := make(map[string]WorkItem, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	lines := make([]string, 0, len(items))
	for _, item := range items {
		parts := []string{fmt.Sprintf("%s [%s] %s", item.ID, item.Status, item.Title)}
		if len(item.Files) > 0 {
			parts = append(parts, "files="+strings.Join(item.Files, ","))
		}
		if len(item.Depends) > 0 {
			dep := "depends=" + strings.Join(item.Depends, ",")
			if blocked := WorkItemBlockedBy(item, byID); len(blocked) > 0 {
				dep += " (blocked by " + strings.Join(blocked, ",") + ")"
			}
			parts = append(parts, dep)
		}
		if item.Owner != "" {
			parts = append(parts, "owner="+item.Owner)
		}
		lines = append(lines, "- "+strings.Join(parts, " | "))
	}
	return lines
}
