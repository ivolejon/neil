package runner

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ivolejon/neil/internal/store"
)

const (
	maxRosterPeers   = 12
	maxRosterClaims  = 2
	maxRosterItems   = 3
	maxRosterTextLen = 90
)

func clipRosterText(value string, limit int) string {
	value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	if limit <= 1 {
		return string(runes[:limit])
	}
	return string(runes[:limit-1]) + "…"
}

// buildTeamRosterContext gives each author a compact view of active peers and
// what those peers currently own, so targeted coordination can go directly to
// the owning agent instead of always routing through one hub agent.
func buildTeamRosterContext(dir, selfID string) string {
	records, err := store.ReadIdentities(dir)
	if err != nil {
		return ""
	}
	latest := store.LatestIdentityRecords(records)
	items, _ := store.ReadWorkItems(dir)
	itemsByOwner := make(map[string][]store.WorkItem)
	for _, item := range items {
		if item.Status == store.WorkItemDone || item.Owner == "" {
			continue
		}
		itemsByOwner[item.Owner] = append(itemsByOwner[item.Owner], item)
	}
	notes, _ := store.ReadJSONL[store.Note](store.RunPaths(dir).Board)
	claimsByOwner := make(map[string][]store.Note)
	for _, claim := range store.OpenClaims(notes, time.Now()) {
		claimsByOwner[claim.Account] = append(claimsByOwner[claim.Account], claim)
	}
	var peers []string
	for id, identity := range latest {
		if id == selfID || identity.Status != "active" || !store.ValidAgentID(id) || identity.Account != id {
			continue
		}
		peers = append(peers, id)
	}
	sort.Strings(peers)
	if len(peers) == 0 {
		return ""
	}
	if len(peers) > maxRosterPeers {
		peers = peers[:maxRosterPeers]
	}
	var b strings.Builder
	b.WriteString("\n## Team roster (active peers)\n\n")
	for _, id := range peers {
		identity := latest[id]
		var parts []string
		if identity.ReviewOnly {
			role := "dedicated reviewer"
			if identity.ReviewRequestID != "" {
				role += " for " + identity.ReviewRequestID
			}
			if identity.ReviewBranch != "" {
				role += " branch=" + identity.ReviewBranch
			}
			parts = append(parts, role)
		}
		for i, item := range itemsByOwner[id] {
			if i >= maxRosterItems {
				parts = append(parts, "more work items")
				break
			}
			desc := fmt.Sprintf("work %s [%s]: %s", item.ID, item.Status, clipRosterText(item.Title, 60))
			if len(item.Files) > 0 {
				desc += " files=" + clipRosterText(strings.Join(item.Files, ","), 80)
			}
			parts = append(parts, desc)
		}
		if !identity.ReviewOnly {
			for i, claim := range claimsByOwner[id] {
				if i >= maxRosterClaims {
					break
				}
				parts = append(parts, "claim "+clipRosterText(claim.Text, 60))
			}
		}
		if len(parts) == 0 {
			parts = append(parts, "active, no current work item")
		}
		fmt.Fprintf(&b, "- %s: %s\n", id, strings.Join(parts, " | "))
	}
	b.WriteString("\nCoordinate directly with the owning peer using `neil msg send <agent-N> \"...\"` when you need a specific dependency, file overlap, handoff, or blocker resolved. Prefer a direct peer message over a team broadcast for targeted coordination; use team broadcasts only for broad status. Reply/ack direct messages to their sender in the same shell call as your next action.\n")
	return b.String()
}
