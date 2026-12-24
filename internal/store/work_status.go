package store

import (
	"sort"
	"time"
)

// ActiveClaimNotes returns unexpired claims not completed by a later
// PATCH_SUMMARY, ordered by account and board sequence.
func ActiveClaimNotes(dir string, now time.Time) ([]Note, error) {
	entries, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		return nil, err
	}
	claims := OpenClaims(entries, now)
	sort.SliceStable(claims, func(i, j int) bool {
		if claims[i].Account != claims[j].Account {
			return agentIDLess(claims[i].Account, claims[j].Account)
		}
		return claims[i].Seq < claims[j].Seq
	})
	return claims, nil
}

// ActiveWorkInventories returns the latest INVENTORY note per active agent.
// Inventories from retired identities are omitted so stale work lists do not
// look current; identities created with no inventory simply do not appear.
func ActiveWorkInventories(dir string) ([]Note, error) {
	entries, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		return nil, err
	}
	records, err := ReadIdentities(dir)
	if err != nil {
		return nil, err
	}
	active := make(map[string]bool)
	for slot, identity := range LatestIdentityRecords(records) {
		if identity.Slot == slot && identity.Status == "active" && ValidAgentID(identity.Account) && identity.Account == slot {
			active[identity.Account] = true
		}
	}
	latest := make(map[string]Note)
	for _, entry := range entries {
		if entry.Type == "INVENTORY" && active[entry.Account] {
			latest[entry.Account] = entry
		}
	}
	inventories := make([]Note, 0, len(latest))
	for _, entry := range latest {
		inventories = append(inventories, entry)
	}
	sort.Slice(inventories, func(i, j int) bool { return agentIDLess(inventories[i].Account, inventories[j].Account) })
	return inventories, nil
}
