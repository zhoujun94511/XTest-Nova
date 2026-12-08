package exploration

// Each ordinary scheduler observation on a parent Activity with a verified
// recovery return contributes once, including observations without a dispatch.
type ReturnCandidateAudit struct {
	Observations int            `json:"observations"`
	Candidates   int            `json:"candidates"`
	Reasons      map[string]int `json:"reasons,omitempty"`
}

type ReturnCandidateExample struct {
	ActionID string `json:"actionId"`
	Reason   string `json:"reason"`
}

// A step receives the review only after execution. Examples identify the
// first candidate for up to four distinct reasons by its existing action ID.
type ReturnCandidateReview struct {
	Candidates     int                      `json:"candidates"`
	Reasons        map[string]int           `json:"reasons,omitempty"`
	Examples       []ReturnCandidateExample `json:"examples,omitempty"`
	SelectedReason string                   `json:"selectedReason,omitempty"`
}

func (r *ReturnCandidateReview) count(id, reason string) {
	if len(r.Examples) < 4 && r.Reasons[reason] == 0 {
		r.Examples = append(r.Examples, ReturnCandidateExample{ActionID: id, Reason: reason})
	}
	r.Candidates++
	r.Reasons[reason]++
}

func (a *ReturnCandidateAudit) observe(r *ReturnCandidateReview) {
	a.Observations++
	a.Candidates += r.Candidates
	if a.Reasons == nil {
		a.Reasons = make(map[string]int)
	}
	for reason, count := range r.Reasons {
		a.Reasons[reason] += count
	}
}

// The result is the first applicable gate in the local return-cooldown pass.
// Its two cooled outcomes are the only ones that add an entry to that pass.
func (m *Manager) returnCandidateReason(config Config, node *graphNode, loop *runLoop, a Action, step int, seenReason func(Action) string, deferLocal func(Action) bool) string {
	if node.tried[a.ID] {
		return "already_tried"
	}
	if reason := seenReason(a); reason != "" {
		return reason
	}
	if !m.eligibleFrontierWork(config, node, a, loop) {
		return "frontier_ineligible"
	}
	_, reason := m.navigationYield.familyReturnStatus(node, a, step)
	switch {
	case reason == "cooled_ordinary" && deferLocal(a):
		return "already_deferred"
	case reason == "cooled_recovery" && !cleanChildRouteAction(a, nil, true):
		if risk, source := actionPolicyRisk(a, nil); !a.checkable && risk == "unknown" && source == "unresolved" {
			return "unresolved_recovery_entry"
		}
		return "unsafe_recovery_entry"
	default:
		return reason
	}
}
