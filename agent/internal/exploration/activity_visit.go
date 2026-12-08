package exploration

import (
	"strings"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

// Remember an ordinary cross-Activity entry while subsequent in-Activity
// actions have contiguous, settled execution receipts.
type activityVisit struct {
	entryStepID, parent, parentSemantic, child string
	lastNumber, events                         int
	fingerprint                                string
}

func (m *Manager) advanceActivityVisit(loop *runLoop, config Config, step Step, r execution.ActionReceipt, fromActivity, fromSemantic, activity string, observedReturn bool) string {
	v := loop.activityVisit
	loop.activityVisit = nil
	events := 1 + len(m.state.RecoveryActions) + len(m.state.Relaunches)
	if loop.familyObservationGap || loop.familyDispatchEvents != events || step.Number != loop.actionAttemptNumber ||
		!step.directLanding || step.Interruption != nil || step.Action.Recovery || step.Action.SpecialKind != "" ||
		step.ObservationID == "" || !executedFrom(step, r) || r.InterruptedBy != "" ||
		r.ActionFingerprint != actionFingerprint(step.Action) || r.SettledFingerprint != step.Destination ||
		!strings.HasPrefix(activity, config.Package+"/") || !strings.HasPrefix(fromActivity, config.Package+"/") {
		return ""
	}
	if v != nil && fromActivity == v.child && step.Number == v.lastNumber+1 && step.From == v.fingerprint && events == v.events {
		if activity == v.child {
			v.lastNumber, v.fingerprint = step.Number, step.Destination
			loop.activityVisit = v
			return ""
		}
		if activity == v.parent {
			return v.parentSemantic
		}
	}
	if fromActivity != activity && fromSemantic != "" && step.Action.Type == "tap" && navigationControl(step.Action) &&
		step.KnownPathReplay != nil && !*step.KnownPathReplay && !observedReturn && !isVisibleBackControl(step.Action) {
		loop.activityVisit = &activityVisit{entryStepID: step.StepID, parent: fromActivity, parentSemantic: fromSemantic, child: activity,
			lastNumber: step.Number, fingerprint: step.Destination, events: events}
	}
	return ""
}

func (m *Manager) includeActivityVisit(current *graphNode, loop *runLoop, edges []GraphEdge, p *ParentRouteDecision) {
	v := loop.activityVisit
	if v == nil || current.onboarding || p.ParentActivity != "" || loop.familyObservationGap ||
		v.events != 1+len(m.state.RecoveryActions)+len(m.state.Relaunches) || v.lastNumber != loop.actionAttemptNumber ||
		v.child != current.activity || v.fingerprint != current.analysis.Fingerprint {
		return
	}
	p.ParentActivity, p.VisitParentSemantic, p.VisitEntryStepID = v.parent, v.parentSemantic, v.entryStepID
	for _, edge := range edges {
		dest := m.nodes[edge.To]
		if dest == nil || dest.activity != v.parent || dest.semantic != edge.toSemantic {
			continue
		}
		if a, ok := frontierControl(m.nodes[edge.From], current, edge.ActionID); ok {
			p.observeParentLanding(a.ID, dest.semantic, edge.entryParentSemantic == v.parentSemantic)
		}
	}
}
