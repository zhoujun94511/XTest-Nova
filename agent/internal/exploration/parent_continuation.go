package exploration

import "strings"

// Across different pages the same resource can name every button in a list.
// Require a directly labelled native button outside scrolling and value controls.
func standaloneNamedButton(n *xmlNode) bool {
	if n.ResourceID == "" || strings.TrimSpace(firstNonEmpty(n.Text, n.Description)) == "" ||
		(n.Class != "android.widget.Button" && n.Class != "android.widget.ImageButton") {
		return false
	}
	for p := n; p != nil; p = p.parent {
		if p.ScrollCollection == "true" || p.Scrollable == "true" || p.RangeDomain != "" || ScrollRoleFromClass(p.Class) != ScrollRoleUnknown {
			return false
		}
	}
	return true
}

func uniqueParentButton(actions []Action, expected Action) (Action, bool) {
	var bound Action
	for _, a := range actions {
		if a.Type != "tap" || a.ResourceID != expected.ResourceID {
			continue
		}
		if bound.ID != "" || !a.standaloneButton || a.Class != expected.Class || a.Text != expected.Text || a.Description != expected.Description {
			return Action{}, false
		}
		bound = a
	}
	return bound, bound.ID != ""
}

// The objective survives the parent's return and at most one internal hop.
// Any intervening input, recovery, outside observation or failed hop ends it.
func (m *Manager) parentGoalOrigin(node *graphNode, loop *runLoop) *Step {
	n := len(m.steps)
	if n == 0 || node.onboarding || loop.familyObservationGap {
		return nil
	}
	last := &m.steps[n-1]
	l := last.ReplayLanding
	if l == nil || (last.ParentContinuation == nil && (l.ParentRoute == nil || l.ParentRoute.PredictionBasis != "parent_activity_only")) {
		return nil
	}
	r := loop.settledReceipt
	if last.Number != loop.actionAttemptNumber || !last.directLanding || last.Interruption != nil ||
		l.ActualActivity != node.activity || l.ActualSemantic != node.semantic || last.Destination != node.analysis.Fingerprint ||
		!settledReplayReceipt(*last, r) || m.navigationInterruptedSince(last.At) {
		return nil
	}
	origin := last
	if c := last.ParentContinuation; c != nil {
		if c.Kind != "route_hop" || n < 2 || l.Outcome != "matched" || node.semantic != c.TargetSemantic {
			return nil
		}
		origin = &m.steps[n-2]
		if origin.StepID != c.ReplayStepID || origin.Number+1 != last.Number || origin.Destination != last.From {
			return nil
		}
	}
	goal := origin.ReplayLanding
	if goal == nil || goal.ParentRoute == nil || goal.ParentRoute.PredictionBasis != "parent_activity_only" ||
		goal.Outcome != "activity_matched" || goal.ExpectedActivity != node.activity || goal.ActualActivity != node.activity ||
		goal.TargetActionID == "" || goal.targetFingerprint == "" {
		return nil
	}
	return origin
}

func (m *Manager) parentGoalChoice(config Config, node *graphNode, loop *runLoop, origin *Step) (Action, *ParentContinuation) {
	goal := origin.ReplayLanding
	target := m.nodes[goal.targetFingerprint]
	if target == nil || target.onboarding || target.activity != node.activity || target.semantic != goal.TargetSemantic {
		return Action{}, nil
	}
	evidence := ParentContinuation{ReplayStepID: origin.StepID, TargetSemantic: goal.TargetSemantic, TargetActionID: goal.TargetActionID}
	planned, ok := m.frontierWorkFor(config, target, loop, nil, goal.TargetActionID, true)
	if !ok || actionFingerprint(planned) != goal.targetActionDigest {
		return Action{}, nil
	}
	if target.semantic == node.semantic {
		a, ok := m.frontierWorkFor(config, node, loop, loop.familyEntry, planned.ID, true)
		if !ok || actionFingerprint(a) != actionFingerprint(planned) {
			return Action{}, nil
		}
		evidence.Kind, evidence.ActionID = "exact_goal", a.ID
		return a, &evidence
	}
	if planned.standaloneButton {
		_, unique := uniqueParentButton(target.analysis.Actions, planned)
		a, bound := uniqueParentButton(node.analysis.Actions, planned)
		if unique && bound {
			if a, ok := m.frontierWorkFor(config, node, loop, loop.familyEntry, a.ID, true); ok {
				evidence.Kind, evidence.ActionID = "relocated_goal", a.ID
				return a, &evidence
			}
		}
	}
	// Leave every untried, eligible local action to the ordinary scheduler.
	for _, a := range node.analysis.Actions {
		if !node.tried[a.ID] && !m.alreadyExecuted(node, a) && m.eligibleFrontierWork(config, node, a, loop) {
			return Action{}, nil
		}
	}
	var distribution map[frontierRouteKey]frontierRouteScore
	for i := len(m.edges) - 1; i >= 0; i-- {
		e := m.edges[i]
		if !e.cleanChildHop || !e.DirectNavigation || e.fromSemantic != node.semantic || e.From != node.analysis.Fingerprint ||
			e.toSemantic != target.semantic || e.To != target.analysis.Fingerprint {
			continue
		}
		a, bound := frontierControl(node, node, e.ActionID)
		if !bound || !cleanChildRouteAction(a, nil, true) || !m.safeFrontierAction(config, node, a, loop, false) ||
			m.navigationYield.deferReturn(loop.familyEntry, a, len(m.steps)) || m.navigationYield.deferFamily(node, a, len(m.steps)) {
			continue
		}
		key := semanticActionKey(a)
		if loop.missedReplays[replayEdge{node.semantic, key, target.semantic}] != replayNoMiss {
			continue
		}
		if distribution == nil {
			distribution = m.frontierRouteDistribution()
		}
		score := distribution[frontierRouteKey{node.semantic, key, target.semantic}]
		if score.count == 0 || score.count != score.total {
			continue
		}
		loop.plannedLanding = &ReplayLanding{SourceSemantic: node.semantic, ExpectedSemantic: target.semantic,
			TargetSemantic: target.semantic, TargetActionID: planned.ID, targetFingerprint: target.analysis.Fingerprint,
			targetActionDigest: goal.targetActionDigest, actionID: a.ID, Outcome: "unobserved"}
		evidence.Kind, evidence.ActionID = "route_hop", a.ID
		return a, &evidence
	}
	return Action{}, nil
}
