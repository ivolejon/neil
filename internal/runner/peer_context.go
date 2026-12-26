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
func buildTeamRosterContext(dir, selfID, coordinator string) string {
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
	var workerPeers []string
	for _, id := range peers {
		identity := latest[id]
		if !identity.ReviewOnly && id != coordinator {
			workerPeers = append(workerPeers, id)
		}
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
	b.WriteString("\n### Peer coordination protocol (required when peers are listed above)\n\n- In your first shell call, send one concise direct message with `neil msg send <agent-N> \"...\"` to the most relevant active peer, stating what you own and what files or contract you will touch. Prefer the owner of an overlapping or dependent work item. If none overlap, and you were recruited or assigned by a coordinator/requester, choose another active worker peer from the roster rather than the coordinator/requester when another worker exists, and introduce your unit. Do not route routine coordination through the starter agent or a team broadcast.\n- When a peer sends you a direct message, read your inbox, reply directly if a response is needed, and acknowledge it with `neil msg ack <id>` in the same shell call as your next action. Prefer a direct peer message over a team broadcast for targeted coordination; use team broadcasts only for broad status. Reply/ack direct messages to their sender in the same shell call as your next action.\n- If a direct message send fails because the peer already retired, choose another active peer from the roster; do not block your work on the message. Do not sleep-poll or busy-wait for peer messages or an integration plan: finish your own work item and merge/finish it yourself when its check passes.\n")
	if len(workerPeers) > 0 {
		suggestion := workerPeers[0]
		if coordinator != "" {
			fmt.Fprintf(&b, "- Concrete first check-in for this turn: send it to `%s` (not coordinator `%s`), for example `neil msg send %s \"I own ...; touching ...\"`.\n", suggestion, coordinator, suggestion)
		} else {
			fmt.Fprintf(&b, "- Concrete first check-in for this turn: send it to `%s`, for example `neil msg send %s \"I own ...; touching ...\"`.\n", suggestion, suggestion)
		}
	}
	return b.String()
}
