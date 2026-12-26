package store

import (
	"fmt"
	"regexp"
	"sort"
	"time"
)

// DuplicateConflict identifies the active claim or earlier recruitment request
// that already owns a similar work area.
type DuplicateConflict struct {
	Kind  string  `json:"kind"`
	ID    string  `json:"id"`
	Owner string  `json:"owner,omitempty"`
	Text  string  `json:"text,omitempty"`
	Score float64 `json:"score,omitempty"`
}

// Describe renders a bounded, human-readable explanation for a rejected or
// flagged duplicate. It names the owning artifact so an agent can coordinate
// or choose distinct work.
func (c DuplicateConflict) Describe() string {
	kind := "active claim"
	if c.Kind == "recruit" {
		kind = "queued recruit request"
	} else if c.Kind == "work-item" {
		kind = "work item"
	}
	owner := ""
	if c.Owner != "" {
		owner = " by " + c.Owner
	}
	text := c.Text
	if runes := []rune(text); len(runes) > 80 {
		text = string(runes[:77]) + "..."
	}
	return fmt.Sprintf("duplicate of %s %s%s (%q, similarity %.2f)", kind, c.ID, owner, text, c.Score)
}

// Reason is the explanation recorded on rejected duplicate recruitment.
func (c DuplicateConflict) Reason() string {
	return c.Describe()
}

// Target returns a compact label for the conflicting owner.
func (c DuplicateConflict) Target() string {
	kind := "active claim"
	if c.Kind == "recruit" {
		kind = "queued recruit request"
	} else if c.Kind == "work-item" {
		kind = "work item"
	}
	if c.Owner == "" {
		return kind + " " + c.ID
	}
	return kind + " " + c.ID + " by " + c.Owner
}

func sortedClaims(entries []Note, now time.Time) []Note {
	claims := OpenClaims(entries, now)
	sort.Slice(claims, func(i, j int) bool { return claims[i].Seq < claims[j].Seq })
	return claims
}

func bestConflict(task string, claims []Note, requests []RecruitRequest) *DuplicateConflict {
	var best *DuplicateConflict
	consider := func(candidate DuplicateConflict) {
		if best != nil && candidate.Score <= best.Score {
			return
		}
		copied := candidate
		best = &copied
	}
	for _, claim := range claims {
		if !IsDuplicateTask(task, claim.Text) {
			continue
		}
		consider(DuplicateConflict{
			Kind: "claim", ID: claim.Label, Owner: claim.Account, Text: claim.Text,
			Score: TaskSimilarity(task, claim.Text),
		})
	}
	for _, request := range requests {
		if request.Requester == SystemActor().ID {
			continue
		}
		if !IsDuplicateTask(task, request.Task) {
			continue
		}
		consider(DuplicateConflict{
			Kind: "recruit", ID: request.ID, Owner: request.Requester, Text: request.Task,
			Score: TaskSimilarity(task, request.Task),
		})
	}
	return best
}

func pendingRecruitRequests(dir string) ([]RecruitRequest, map[string]RecruitDecision, error) {
	requests, err := ReadRecruitRequests(dir)
	if err != nil {
		return nil, nil, err
	}
	decisions, err := ReadRecruitDecisions(dir)
	if err != nil {
		return nil, nil, err
	}
	decided := make(map[string]RecruitDecision, len(decisions))
	for _, decision := range decisions {
		decided[decision.RequestID] = decision
	}
	pending := make([]RecruitRequest, 0, len(requests))
	for _, request := range requests {
		if _, ok := decided[request.ID]; !ok {
			pending = append(pending, request)
		}
	}
	return pending, decided, nil
}

func findClaimConflict(dir string, entries []Note, account, text string, now time.Time) (*DuplicateConflict, error) {
	claims := make([]Note, 0)
	for _, claim := range sortedClaims(entries, now) {
		if claim.Account == account {
			continue
		}
		claims = append(claims, claim)
	}
	pending, _, err := pendingRecruitRequests(dir)
	if err != nil {
		return nil, err
	}
	return bestConflict(text, claims, pending), nil
}

// FindClaimConflict checks a proposed claim against other owners' active claims
// and pending recruitment requests. Expired claims and claims completed by a
// later PATCH_SUMMARY are ignored.
func FindClaimConflict(dir, account, text string) (*DuplicateConflict, error) {
	entries, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		return nil, err
	}
	return findClaimConflict(dir, entries, account, text, time.Now())
}

var recruitWorkItemID = regexp.MustCompile(`\bW[1-9][0-9]*\b`)

func workItemRecruitConflict(dir, task string) (*DuplicateConflict, error) {
	ids := recruitWorkItemID.FindAllString(task, -1)
	if len(ids) == 0 {
		return nil, nil
	}
	items, err := ReadWorkItems(dir)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]WorkItem, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	for _, id := range ids {
		item, ok := byID[id]
		if !ok {
			continue
		}
		switch item.Status {
		case WorkItemClaimed, WorkItemDone:
			owner := item.Owner
			if owner == "" && item.Status == WorkItemDone {
				owner = "completed"
			}
			return &DuplicateConflict{Kind: "work-item", ID: item.ID, Owner: owner, Text: item.Title, Score: 1}, nil
		}
	}
	return nil, nil
}

// FindRecruitConflict checks a recruitment request against active claims,
// assigned/done work items and earlier recruitment requests that are still
// pending or were accepted. The request itself and already-rejected requests
// do not block it.
func FindRecruitConflict(dir string, request RecruitRequest) (*DuplicateConflict, error) {
	if conflict, err := workItemRecruitConflict(dir, request.Task); err != nil || conflict != nil {
		return conflict, err
	}
	entries, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		return nil, err
	}
	claims := sortedClaims(entries, time.Now())
	requests, err := ReadRecruitRequests(dir)
	if err != nil {
		return nil, err
	}
	decisions, err := ReadRecruitDecisions(dir)
	if err != nil {
		return nil, err
	}
	decided := make(map[string]RecruitDecision, len(decisions))
	for _, decision := range decisions {
		decided[decision.RequestID] = decision
	}
	identities, err := ReadIdentities(dir)
	if err != nil {
		return nil, err
	}
	latestIdentity := LatestIdentityRecords(identities)
	earlier := make([]RecruitRequest, 0)
	for _, other := range requests {
		if other.ID == request.ID || other.Seq >= request.Seq {
			continue
		}
		if other.Requester == SystemActor().ID {
			continue
		}
		if decision, ok := decided[other.ID]; ok {
			switch decision.Status {
			case "rejected":
				continue
			case "accepted":
				// Accepted work blocks while its assigned agent is active; a
				// retired agent no longer owns the area indefinitely.
				if identity, found := latestIdentity[decision.Agent]; found && identity.Status != "active" {
					continue
				}
			}
		}
		earlier = append(earlier, other)
	}
	return bestConflict(request.Task, claims, earlier), nil
}

// ClaimDuplicate reports an active claim that overlaps an earlier active claim
// owned by a different agent.
type ClaimDuplicate struct {
	Claim    Note
	Conflict DuplicateConflict
}

// RequestDuplicate reports a recruitment request that overlaps active work or
// an earlier recruitment request.
type RequestDuplicate struct {
	Request  RecruitRequest
	Conflict DuplicateConflict
}

// DuplicateReport is the status-view inventory of duplicate claims and
// recruitment requests.
type DuplicateReport struct {
	Claims   []ClaimDuplicate
	Requests []RequestDuplicate
}

// Total returns the number of flagged duplicate subjects.
func (r DuplicateReport) Total() int {
	return len(r.Claims) + len(r.Requests)
}

// AnalyzeDuplicates reports duplicate active claims (cross-agent, later claim
// versus earliest owner) and recruitment requests overlapping active claims
// or earlier recruitment requests. System-issued dedicated reviewer tasks are
// excluded.
func AnalyzeDuplicates(dir string, now time.Time) (DuplicateReport, error) {
	entries, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		return DuplicateReport{}, err
	}
	claims := sortedClaims(entries, now)
	var report DuplicateReport
	for i, claim := range claims {
		earlier := make([]Note, 0, i)
		for j := 0; j < i; j++ {
			if claims[j].Account != claim.Account {
				earlier = append(earlier, claims[j])
			}
		}
		if conflict := bestConflict(claim.Text, earlier, nil); conflict != nil {
			report.Claims = append(report.Claims, ClaimDuplicate{Claim: claim, Conflict: *conflict})
		}
	}

	requests, err := ReadRecruitRequests(dir)
	if err != nil {
		return DuplicateReport{}, err
	}
	decisions, err := ReadRecruitDecisions(dir)
	if err != nil {
		return DuplicateReport{}, err
	}
	decided := make(map[string]RecruitDecision, len(decisions))
	for _, decision := range decisions {
		decided[decision.RequestID] = decision
	}
	identities, err := ReadIdentities(dir)
	if err != nil {
		return DuplicateReport{}, err
	}
	latestIdentity := LatestIdentityRecords(identities)
	var earlier []RecruitRequest
	for _, request := range requests {
		if request.Requester == SystemActor().ID {
			continue
		}
		if decision, ok := decided[request.ID]; ok {
			switch decision.Status {
			case "rejected":
				continue
			case "accepted":
				if identity, found := latestIdentity[decision.Agent]; found && identity.Status != "active" {
					continue
				}
			}
		}
		if conflict := bestConflict(request.Task, claims, earlier); conflict != nil {
			report.Requests = append(report.Requests, RequestDuplicate{Request: request, Conflict: *conflict})
		}
		earlier = append(earlier, request)
	}
	return report, nil
}

// RetireRecommendation is an advisory suggestion for an active agent that has
// no unique work. It never disables or retires the agent automatically.
type RetireRecommendation struct {
	Agent  string
	Reason string
}

func agentIDLess(a, b string) bool {
	if ValidAgentID(a) && ValidAgentID(b) {
		var na, nb int
		if _, err := fmt.Sscanf(a, "agent-%d", &na); err == nil {
			if _, err := fmt.Sscanf(b, "agent-%d", &nb); err == nil {
				return na < nb
			}
		}
	}
	return a < b
}

// RetireRecommendations suggests retiring active agents whose active claims
// are all duplicates of another owner's earlier claim, or that have no active
// claim and no pending recruit request of their own. Dedicated reviewers are
// excluded so an assigned review is never mistaken for idle capacity.
func RetireRecommendations(dir string, now time.Time) ([]RetireRecommendation, error) {
	report, err := AnalyzeDuplicates(dir, now)
	if err != nil {
		return nil, err
	}
	records, err := ReadIdentities(dir)
	if err != nil {
		return nil, err
	}
	entries, err := ReadJSONL[Note](RunPaths(dir).Board)
	if err != nil {
		return nil, err
	}
	pending, decisions, err := pendingRecruitRequests(dir)
	if err != nil {
		return nil, err
	}
	pendingRequesters := make(map[string]bool)
	for _, request := range pending {
		if request.Requester != SystemActor().ID {
			pendingRequesters[request.Requester] = true
		}
	}
	assignedRecruits := make(map[string]bool)
	for _, decision := range decisions {
		if decision.Status == "accepted" && ValidAgentID(decision.Agent) {
			assignedRecruits[decision.Agent] = true
		}
	}
	allClaims := sortedClaims(entries, now)
	duplicateClaims := make(map[string]DuplicateConflict, len(report.Claims))
	for _, duplicate := range report.Claims {
		duplicateClaims[duplicate.Claim.Label] = duplicate.Conflict
	}
	claimsByAccount := make(map[string][]Note)
	for _, claim := range allClaims {
		claimsByAccount[claim.Account] = append(claimsByAccount[claim.Account], claim)
	}
	latest := LatestIdentityRecords(records)
	ids := make([]string, 0, len(latest))
	for slot, identity := range latest {
		if identity.Account == slot && ValidAgentID(identity.Account) && identity.Status == "active" {
			ids = append(ids, identity.Account)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return agentIDLess(ids[i], ids[j]) })
	var recommendations []RetireRecommendation
	for _, id := range ids {
		identity := latest[id]
		if identity.ReviewOnly || identity.SkillName != "" {
			continue
		}
		claims := claimsByAccount[id]
		hasUnique := false
		for _, claim := range claims {
			if _, duplicate := duplicateClaims[claim.Label]; !duplicate {
				hasUnique = true
				break
			}
		}
		if hasUnique {
			continue
		}
		if len(claims) == 0 {
			if len(allClaims) == 0 || pendingRequesters[id] || assignedRecruits[id] {
				continue
			}
			recommendations = append(recommendations, RetireRecommendation{
				Agent: id, Reason: "no active claim or unique work",
			})
			continue
		}
		conflict := duplicateClaims[claims[0].Label]
		recommendations = append(recommendations, RetireRecommendation{
			Agent: id, Reason: fmt.Sprintf("no unique work: claim %s %s", claims[0].Label, conflict.Describe()),
		})
	}
	return recommendations, nil
}
