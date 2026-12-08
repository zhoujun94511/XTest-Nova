package exploration

import (
	"sort"
	"strings"
	"time"
)

type frontierPass int

const (
	preferredFrontier frontierPass = iota
	includeDeferredRoutes
	includeCoolingEntries
)

const frontierRouteHistoryLimit = 24

// A retry belongs to one predicted transition for the duration of a session.
// Discovering unrelated pages or controls must not refill its budget.
type replayEdge struct{ source, action, expected string }
type replayRetry uint8

const (
	replayNoMiss replayRetry = iota
	replayRetryAvailable
	replayRetrySpent
)

// Steps and their optional evidence are shared with readers of older
// snapshots. Replace the evidence pointer whenever an observation arrives.
func (loop *runLoop) observeReplayLanding(step *Step, from, actual, activity string) {
	key := semanticActionKey(step.Action)
	if actual != "" && navigationControl(step.Action) {
		// Even an ordinary action can directly prove a formerly missed edge.
		delete(loop.missedReplays, replayEdge{from, key, actual})
		if activity != "" {
			delete(loop.missedReplays, replayEdge{from, key, "activity:" + activity})
		}
	}
	if step.ReplayLanding == nil || step.ReplayLanding.Outcome != "unobserved" {
		return
	}
	result := *step.ReplayLanding
	result.ActualSemantic, result.ActualActivity = actual, activity
	switch {
	case actual == "":
		result.Outcome = "interrupted"
	case result.ExpectedActivity != "" && activity == "":
		result.Outcome = "unobserved"
	case result.ExpectedActivity != "" && result.ExpectedActivity == activity:
		result.Outcome = "activity_matched"
	case result.ExpectedActivity == "" && result.ExpectedSemantic == actual:
		result.Outcome = "matched"
	default:
		result.Outcome = "mismatched"
		if result.ExpectedActivity != "" {
			result.Outcome = "activity_mismatched"
		}
		if loop.missedReplays == nil {
			loop.missedReplays = make(map[replayEdge]replayRetry)
		}
		edge := replayEdge{result.SourceSemantic, key, result.retryDestination()}
		if loop.missedReplays[edge] == replayNoMiss {
			loop.missedReplays[edge] = replayRetryAvailable
		}
	}
	step.ReplayLanding = &result
}

func (r ReplayLanding) retryDestination() string {
	if r.ExpectedActivity != "" && r.ExpectedSemantic == "" {
		return "activity:" + r.ExpectedActivity
	}
	return r.ExpectedSemantic
}

func (m *Manager) interruptPendingReplayLocked(loop *runLoop) {
	if loop.pending >= 0 && loop.pending < len(m.steps) {
		loop.observeReplayLanding(&m.steps[loop.pending], "", "", "")
	}
}

// Search observed transitions from equivalent source layouts. Only return
// the first hop, so each subsequent action uses a new observation.
func (m *Manager) frontierHop(config Config, current *graphNode, loop *runLoop) (Action, bool) {
	return m.findFrontierHop(config, current, loop, true)
}

func (m *Manager) findFrontierHop(config Config, current *graphNode, loop *runLoop, allowCooldownReplay bool) (Action, bool) {
	loop.plannedLanding, loop.plannedCooldownReplay = nil, nil
	if len(m.edges) == 0 {
		return Action{}, false
	}
	outgoing := m.observedFrontierEdges(nil)
	var distribution map[frontierRouteKey]frontierRouteScore
	for source, edges := range outgoing {
		if len(edges) < 2 {
			continue
		}
		if distribution == nil {
			distribution = m.frontierRouteDistribution()
		}
		outgoing[source] = m.orderFrontierEdges(source, edges, distribution)
	}
	firstHops, parent := m.parentRouteChoices(current, loop, outgoing[current.semantic])
	m.includeActivityVisit(current, loop, outgoing[current.semantic], &parent)
	lastPass := preferredFrontier
	if len(m.navigationYield.returnControls)+len(m.navigationYield.entryReturns) > 0 {
		lastPass = includeDeferredRoutes
	}
	if allowCooldownReplay {
		for _, entry := range m.navigationYield.entryReturns {
			if entry.deferred(len(m.steps)) && !entry.replaySpent {
				lastPass = includeCoolingEntries
				break
			}
		}
	}
	var conflicting []firstHopGroup
	if parent.OtherLandingReturn {
		last := len(firstHops) - 1
		conflicting, firstHops = firstHops[last:], firstHops[:last]
	}
	var selected frontierPlan
	var selection string
	search := func(groups []firstHopGroup, retry bool) bool {
		for pass := preferredFrontier; pass <= lastPass; pass++ {
			for _, group := range groups {
				plan, ok := m.searchFrontier(config, current, loop, outgoing, group, &parent, pass, retry, nil, nil)
				if !ok {
					continue
				}
				if group.selection == "graph" && len(group.edges) > 1 {
					better := m.strongerFirstHops(current.semantic, group.edges, plan, distribution)
					if len(better) > 0 {
						if other, found := m.searchFrontier(config, current, loop, outgoing, firstHopGroup{"graph", better}, &parent, pass, retry, &plan, nil); found {
							plan = other
						} else if pass == preferredFrontier && !retry && !current.onboarding && parent.ParentActivity == "" {
							plan = m.directAlternativeFrontier(config, current, loop, &parent, plan, better, distribution)
						}
					}
				}
				selected = plan
				selection = group.selection
				loop.plannedLanding = &plan.landing
				loop.plannedCooldownReplay = nil
				if pass == includeCoolingEntries && plan.first.familyShape != "" && m.navigationYield.deferEntry(current, plan.first, len(m.steps)) {
					loop.plannedCooldownReplay = &CooldownReplay{TargetSemantic: plan.landing.TargetSemantic, TargetActionID: plan.landing.TargetActionID, Outcome: "unobserved"}
				}
				return true
			}
		}
		return false
	}
	// Exhaust independent routes before interpreting a learned return as a
	// different destination. If both predictions require the very same input,
	// let a reachable frontier through the parent use its one existing retry.
	for _, retry := range []bool{false, true} {
		if retry && len(loop.missedReplays) == 0 {
			break
		}
		if !search(firstHops, retry) && !search(conflicting, retry) {
			continue
		}
		key := replayEdge{current.semantic, semanticActionKey(selected.first), parent.ParentSemantic}
		if selection == "return_to_other_landing" && !retry && len(firstHops) > 0 && firstHops[0].selection == "parent" && loop.missedReplays[key] == replayRetryAvailable {
			var sameControl []GraphEdge
			for _, edge := range firstHops[0].edges {
				if bound, ok := frontierControl(m.nodes[edge.From], current, edge.ActionID); ok && bound.ID == selected.first.ID {
					sameControl = append(sameControl, edge)
				}
			}
			if len(sameControl) > 0 {
				search([]firstHopGroup{{"parent_retry", sameControl}}, false)
			}
		}
		if parent.predictionBasis(selected.first, selected.firstActivity, selected.landing.ExpectedSemantic) == "parent_activity_only" {
			// The same button can return to different versions of its parent.
			// Prefer an evidenced landing from this entry if it still leads to work.
			var confirmed []GraphEdge
			for _, e := range outgoing[current.semantic] {
				dest := m.nodes[e.To]
				if dest == nil || dest.activity != parent.ParentActivity {
					continue
				}
				a, bound := frontierControl(m.nodes[e.From], current, e.ActionID)
				if bound && a.ID == selected.first.ID && parent.predictionBasis(a, dest.activity, e.toSemantic) != "parent_activity_only" {
					confirmed = append(confirmed, e)
				}
			}
			if len(confirmed) > 0 {
				search([]firstHopGroup{{"entry_context", confirmed}}, retry)
			}
		}
		if m.reviewChildActivity(current, loop, parent, selected) {
			parent.ChildActivitySearch = "parent_retained"
			parent.ChildSearchReason = "no_eligible_internal_hop"
			child, found := m.searchFrontier(config, current, loop, outgoing, firstHopGroup{"child", outgoing[current.semantic]}, &parent, preferredFrontier, false, nil, nil)
			if found {
				parent.ChildActivitySearch, parent.ChildRouteHops = "child_preferred", child.hops
				parent.ChildSearchReason = ""
				parent.ReplacedTargetSemantic = selected.landing.TargetSemantic
				selected, selection = child, "child"
				loop.plannedLanding, loop.plannedCooldownReplay = &child.landing, nil
			}
		}
		parent.Selection = selection
		landing := loop.plannedLanding
		if selection != "child" {
			parent.PredictionBasis = parent.predictionBasis(selected.first, selected.firstActivity, landing.ExpectedSemantic)
			if parent.PredictionBasis == "parent_activity_only" {
				landing.ExpectedSemantic, landing.ExpectedActivity = "", parent.ParentActivity
			}
		}
		parent.parentLandings = nil
		parent.FirstHopRetry = loop.missedReplays[replayEdge{current.semantic, semanticActionKey(selected.first), landing.retryDestination()}] == replayRetryAvailable
		if parent.Entry == "continuous" {
			history := m.navigationYield.returnControls[loop.familyEntry.returnKey(selected.first)]
			parent.ControlReturns, parent.ExactParentReturns = history.count, history.exactParentReturns
		}
		landing.ParentRoute = &parent
		return selected.first, true
	}
	return Action{}, false
}

type firstHopGroup struct {
	selection string
	edges     []GraphEdge
}

type parentLandingHistory struct {
	first, contextual   string
	contextCount        int
	mixed, contextMixed bool
}

func (p *ParentRouteDecision) observeParentLanding(control, destination string, sameParent bool) {
	if p.parentLandings == nil {
		p.parentLandings = make(map[string]parentLandingHistory)
	}
	h := p.parentLandings[control]
	if h.first == "" {
		h.first = destination
	}
	h.mixed = h.mixed || h.first != destination
	if sameParent {
		if h.contextCount == 0 {
			h.contextual = destination
		}
		h.contextMixed = h.contextMixed || h.contextual != destination
		h.contextCount++
	}
	p.parentLandings[control] = h
}

// Ordinary actions can modify their caller's layout as they close the child.
// Competing historical landings require repeated agreement from this parent.
func (p *ParentRouteDecision) predictionBasis(a Action, activity, destination string) string {
	if p.ParentActivity == "" || activity != p.ParentActivity {
		return ""
	}
	h := p.parentLandings[a.ID]
	parent := firstNonEmpty(p.VisitParentSemantic, p.ParentSemantic)
	pureReturn := isVisibleBackControl(a)
	contextAgrees := h.contextCount > 0 && h.contextual == destination && (pureReturn || !h.mixed || h.contextCount >= 2)
	if h.contextMixed || !(contextAgrees || h.contextCount == 0 && pureReturn && destination == parent) {
		return "parent_activity_only"
	}
	if p.VisitEntryStepID != "" {
		return "visit_parent_edge"
	}
	if destination == parent {
		return "entry_parent_edge"
	}
	return "same_entry_transition"
}

// Reconsider an immediate return only after an ordinary, continuously
// observed entry and only when the original route seeks work back in its
// source Activity. An arrival during a replay keeps its existing objective.
func (m *Manager) reviewChildActivity(current *graphNode, loop *runLoop, parent ParentRouteDecision, planned frontierPlan) bool {
	if current.onboarding || parent.Entry != "continuous" {
		return false
	}
	entry := loop.familyEntry
	source := entry.key[0]
	replay := m.steps[entry.entryStep].KnownPathReplay
	return replay != nil && !*replay && source != "" && source != current.activity && planned.firstActivity == source && planned.targetActivity == source
}

// A control observed leaving this Activity cannot supply an independent
// interior route, even if another observation of it stayed in the Activity.
func (m *Manager) childRouteEdges(current *graphNode, edges []GraphEdge) []GraphEdge {
	exits := make(map[string]bool)
	for _, edge := range edges {
		if dest := m.nodes[edge.To]; dest != nil && dest.semantic == edge.toSemantic && dest.activity != current.activity {
			if bound, ok := frontierControl(m.nodes[edge.From], current, edge.ActionID); ok {
				exits[bound.ID] = true
			}
		}
	}
	var internal []GraphEdge
	for _, edge := range edges {
		dest := m.nodes[edge.To]
		if !edge.cleanChildHop || dest == nil || dest.activity != current.activity || dest.onboarding {
			continue
		}
		a, ok := frontierControl(m.nodes[edge.From], current, edge.ActionID)
		if !ok || exits[a.ID] || !cleanChildRouteAction(a, nil, true) {
			continue
		}
		internal = append(internal, edge)
	}
	return internal
}

// Child preference actively displaces another productive route. Require
// affirmative safety evidence for its hops and goal at each observation.
func cleanChildRouteAction(a Action, page *pageExclusions, hop bool) bool {
	if a.checkable || a.Backtrack || a.Recovery || a.SpecialKind != "" || isExternalRisk(a) || isPurchaseControl(a) || isVisibleBackControl(a) {
		return false
	}
	if risk, _ := actionPolicyRisk(a, page); risk != "clean" {
		return false
	}
	switch a.Type {
	case "tap":
		return true
	case "swipe":
		role := a.swipeRole
		if role == "" {
			role = ScrollRoleFromClass(a.Class)
		}
		return role == ScrollRoleContainer
	case "input", "long_press":
		return !hop
	}
	return false
}

// A learned return can have observed edges to several layouts of its source
// Activity. Prefer its edge to the actual parent. A different predicted landing
// from that control remains usable when other controls cannot lead to new work.
func (m *Manager) parentRouteChoices(current *graphNode, loop *runLoop, outgoing []GraphEdge) ([]firstHopGroup, ParentRouteDecision) {
	graph := []firstHopGroup{{"graph", outgoing}}
	review := ParentRouteDecision{Entry: "no_tracked_entry", Evidence: "not_checked", Work: "not_searched"}
	v := loop.familyEntry
	if v == nil || v.entryStep < 0 || v.entryStep >= len(m.steps) {
		return graph, review
	}
	entry := m.steps[v.entryStep]
	review.EntryStepID, review.ParentSemantic = entry.StepID, v.source
	if v.entryStep != len(m.steps)-1 || v.destination != current.semantic || v.source == current.semantic {
		review.Entry = "not_current"
		return graph, review
	}
	if !entry.directLanding || entry.Interruption != nil || entry.Destination != current.analysis.Fingerprint || m.navigationInterruptedSince(entry.At) ||
		(entry.KnownPathReplay != nil && entry.Number != loop.actionAttemptNumber) {
		review.Entry = "discontinuous"
		return graph, review
	}
	review.Entry, review.Evidence = "continuous", "no_observed_parent_edge"
	if !current.onboarding && entry.KnownPathReplay != nil && !*entry.KnownPathReplay && v.key[0] != current.activity {
		review.ParentActivity = v.key[0]
	}
	var parents, ordinary, conflicting []GraphEdge
	for _, edge := range outgoing {
		action, ok := frontierControl(m.nodes[edge.From], current, edge.ActionID)
		if !ok {
			if edge.toSemantic == v.source && review.Evidence == "no_observed_parent_edge" {
				review.Evidence = "parent_control_unavailable"
			}
			continue
		}
		history := m.navigationYield.returnControls[v.returnKey(action)]
		if dest := m.nodes[edge.To]; review.ParentActivity != "" && dest != nil && dest.activity == review.ParentActivity && dest.semantic == edge.toSemantic {
			review.observeParentLanding(action.ID, dest.semantic, edge.entryParentSemantic == v.source)
		}
		reliable := history.exactParentReturns >= 2 && 2*history.exactParentReturns >= history.count
		switch {
		case reliable && edge.toSemantic == v.source:
			parents = append(parents, edge)
		case reliable:
			conflicting = append(conflicting, edge)
		default:
			ordinary = append(ordinary, edge)
			if edge.toSemantic == v.source {
				review.Evidence = "insufficient_return_history"
			}
		}
	}
	if len(parents)+len(conflicting) == 0 {
		return graph, review
	}
	var groups []firstHopGroup
	if len(parents) > 0 {
		review.Evidence = "witnessed_parent_edge"
		groups = append(groups, firstHopGroup{"parent", parents})
	}
	if len(ordinary) > 0 {
		groups = append(groups, firstHopGroup{"graph", ordinary})
	}
	if len(conflicting) > 0 {
		review.OtherLandingReturn = true
		groups = append(groups, firstHopGroup{"return_to_other_landing", conflicting})
	}
	return groups, review
}

func (m *Manager) navigationInterruptedSince(at time.Time) bool {
	if events := m.state.RecoveryActions; len(events) > 0 && !events[len(events)-1].RequestedAt.Before(at) {
		return true
	}
	relaunches := m.state.Relaunches
	return len(relaunches) > 0 && !relaunches[len(relaunches)-1].RequestedAt.Before(at)
}

// orderFrontierEdges keeps the first-seen order of controls while ordering
// multiple observed destinations for the same control by their recent landing
// distribution. A single Android control can legitimately produce more than
// one destination because of timing, list position, or a transient overlay.
// Replaying the oldest destination first repeatedly predicts the wrong page
// and consumes the frontier retry budget without adding coverage. The route
// distribution is derived from the observed graph, so it remains generic and
// requires no application-specific selector or label.
func (m *Manager) orderFrontierEdges(source string, edges []GraphEdge, distribution map[frontierRouteKey]frontierRouteScore) []GraphEdge {
	type rank struct {
		index, group int
		score        frontierRouteScore
	}
	ranks := make([]rank, len(edges))
	groups := make(map[string]int, len(edges))
	for i, edge := range edges {
		key := m.edgeActionSemanticKey(edge)
		group, ok := groups[key]
		if !ok {
			group = i
			groups[key] = group
		}
		ranks[i] = rank{i, group, distribution[frontierRouteKey{source, key, edge.toSemantic}]}
	}
	sort.SliceStable(ranks, func(i, j int) bool {
		left, right := ranks[i], ranks[j]
		if left.group != right.group {
			return left.group < right.group
		}
		if left.score.count != right.score.count {
			return left.score.count > right.score.count
		}
		return left.score.last > right.score.last
	})
	ordered := make([]GraphEdge, len(edges))
	for i, r := range ranks {
		ordered[i] = edges[r.index]
	}
	return ordered
}

type frontierRouteScore struct {
	count, total int
	last         int
}

func (s frontierRouteScore) moreReliableThan(other frontierRouteScore) bool {
	return s.count*max(1, other.total) > other.count*max(1, s.total)
}

// Compare P(observed first landing | source, control) across competing
// inputs. Retain first-seen ordering at equal rates.
func (m *Manager) strongerFirstHops(source string, edges []GraphEdge, plan frontierPlan, distribution map[frontierRouteKey]frontierRouteScore) []GraphEdge {
	best := distribution[frontierRouteKey{source, semanticActionKey(plan.first), plan.landing.ExpectedSemantic}]
	if best.count == best.total && best.total > 0 {
		return nil
	}
	type candidate struct {
		edge  GraphEdge
		score frontierRouteScore
	}
	var candidates []candidate
	for _, edge := range edges {
		score := distribution[frontierRouteKey{source, m.edgeActionSemanticKey(edge), edge.toSemantic}]
		if score.moreReliableThan(best) {
			candidates = append(candidates, candidate{edge, score})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].score.moreReliableThan(candidates[j].score)
	})
	var ordered []GraphEdge
	for _, c := range candidates {
		ordered = append(ordered, c.edge)
	}
	return ordered
}

type frontierRouteKey struct {
	source, action, destination string
}

// Change goals only when the selected landing repeatedly lost to other
// outcomes and a different control can reach fresh work in one observed hop.
func (m *Manager) directAlternativeFrontier(config Config, current *graphNode, loop *runLoop, parent *ParentRouteDecision, plan frontierPlan, better []GraphEdge, distribution map[frontierRouteKey]frontierRouteScore) frontierPlan {
	first := semanticActionKey(plan.first)
	previous := distribution[frontierRouteKey{current.semantic, first, plan.landing.ExpectedSemantic}]
	if previous.total < 3 || 2*previous.count >= previous.total {
		return plan
	}
	var confirmed []GraphEdge
	for _, edge := range better {
		action := m.edgeActionSemanticKey(edge)
		score := distribution[frontierRouteKey{current.semantic, action, edge.toSemantic}]
		if action != first && score.count >= 2 && 2*score.count > score.total {
			confirmed = append(confirmed, edge)
		}
	}
	if len(confirmed) == 0 {
		return plan
	}
	other, ok := m.searchFrontier(config, current, loop, nil, firstHopGroup{"direct_alternative", confirmed}, parent, preferredFrontier, false, nil, nil)
	if !ok {
		return plan
	}
	selected := distribution[frontierRouteKey{current.semantic, semanticActionKey(other.first), other.landing.ExpectedSemantic}]
	other.landing.AlternativeFrontier = &AlternativeFrontierDecision{
		PreviousActionID: plan.first.ID, PreviousExpectedSemantic: plan.landing.ExpectedSemantic,
		PreviousTargetSemantic: plan.landing.TargetSemantic, PreviousTargetActionID: plan.landing.TargetActionID,
		PreviousHits: previous.count, PreviousSamples: previous.total, SelectedHits: selected.count, SelectedSamples: selected.total,
	}
	return other
}

func (m *Manager) edgeActionSemanticKey(edge GraphEdge) string {
	source := m.nodes[edge.From]
	if source == nil {
		return edge.ActionID
	}
	for i := range source.analysis.Actions {
		if action := &source.analysis.Actions[i]; action.ID == edge.ActionID {
			return semanticActionKey(*action)
		}
	}
	return edge.ActionID
}

func (m *Manager) frontierRouteDistribution() map[frontierRouteKey]frontierRouteScore {
	distribution := make(map[frontierRouteKey]frontierRouteScore)
	seen := make(map[[2]string]int)
	for index := len(m.edges) - 1; index >= 0; index-- {
		edge := m.edges[index]
		if edge.toSemantic == "" || (!edge.DirectNavigation && edge.fromSemantic != edge.toSemantic) {
			continue
		}
		action := m.edgeActionSemanticKey(edge)
		scope := [2]string{edge.fromSemantic, action}
		if action == "" {
			continue
		}
		key := frontierRouteKey{source: edge.fromSemantic, action: action, destination: edge.toSemantic}
		if seen[scope] >= frontierRouteHistoryLimit {
			if _, known := distribution[key]; !known {
				// Preserve the denominator for an old landing with zero recent hits.
				distribution[key] = frontierRouteScore{}
			}
			continue
		}
		seen[scope]++
		score := distribution[key]
		if score.count == 0 {
			score.last = index
		}
		score.count++
		distribution[key] = score
	}
	for key, score := range distribution {
		score.total = seen[[2]string{key.source, key.action}]
		distribution[key] = score
	}
	return distribution
}

type frontierPlan struct {
	first                         Action
	landing                       ReplayLanding
	hops                          int
	firstActivity, targetActivity string
}

func (m *Manager) searchFrontier(config Config, current *graphNode, loop *runLoop, outgoing map[string][]GraphEdge, firstGroup firstHopGroup, parent *ParentRouteDecision, pass frontierPass, retryMissed bool, target *frontierPlan, excluded map[[2]string]bool) (frontierPlan, bool) {
	type visit struct {
		node             *graphNode
		first            Action
		firstDestination string
		firstActivity    string
		from             *graphNode
		depth            int
	}
	queue := []visit{{node: current}}
	visited := map[string]bool{current.semantic: true}
	parentSearch := firstGroup.selection == "parent" || firstGroup.selection == "parent_retry"
	childSearch := firstGroup.selection == "child"
	launcherSearch := firstGroup.selection == "launcher" || firstGroup.selection == frontierColdLaunch
	directAlternative := firstGroup.selection == "direct_alternative"
	if parentSearch && parent.Work == "not_searched" {
		parent.Work = "first_hop_filtered"
	}
	for i := 0; i < len(queue); i++ {
		v := queue[i]
		edges := outgoing[v.node.semantic]
		parentHop := i == 0 && parentSearch
		if i == 0 {
			edges = firstGroup.edges
		}
		if childSearch {
			edges = m.childRouteEdges(v.node, edges)
		}
		for _, edge := range edges {
			dest := m.nodes[edge.To]
			if dest == nil || dest.semantic != edge.toSemantic || dest.semantic == current.semantic || dest.semantic == v.node.semantic || !activityAllowed(config, dest.activity) {
				continue
			}
			action, ok := frontierControl(m.nodes[edge.From], v.node, edge.ActionID)
			if !ok || !m.safeFrontierAction(config, v.node, action, loop, pass == includeCoolingEntries) {
				continue
			}
			if (launcherSearch || directAlternative) && (dest.onboarding || !cleanChildRouteAction(action, nil, true)) {
				continue
			}
			retryDestination := dest.semantic
			if i == 0 && parent.predictionBasis(action, dest.activity, dest.semantic) == "parent_activity_only" {
				retryDestination = "activity:" + dest.activity
			}
			retry := loop.missedReplays[replayEdge{v.node.semantic, semanticActionKey(action), retryDestination}]
			allowRetry := retryMissed || (parentHop && firstGroup.selection == "parent_retry")
			if retry == replayRetrySpent || (retry == replayRetryAvailable && !allowRetry) {
				if parentHop {
					parent.RetrySpent = parent.RetrySpent || retry == replayRetrySpent
					parent.RetryDeferred = parent.RetryDeferred || retry == replayRetryAvailable
				}
				continue
			}
			reverse := familyVisit{source: dest.semantic, key: [2]string{dest.activity}, destination: v.node.semantic, destinationActivity: v.node.activity}
			learnedReturn := m.navigationYield.deferReturn(&reverse, action, len(m.steps))
			// Reversing the preceding hop to the same semantic page cannot
			// expose a new frontier. A changed source layout can have real work.
			if v.from != nil && dest.semantic == v.from.semantic {
				continue
			}
			if pass == preferredFrontier && (m.navigationYield.deferEntry(v.node, action, len(m.steps)) || m.navigationYield.deferFamily(v.node, action, len(m.steps)) ||
				(learnedReturn && !parentHop)) {
				continue
			}
			first, firstDestination, firstActivity := v.first, v.firstDestination, v.firstActivity
			if i == 0 {
				first, firstDestination, firstActivity = action, dest.semantic, dest.activity
				if childSearch {
					parent.ChildSearchReason = "no_eligible_goal_within_two_hops"
				}
			}
			if parentSearch {
				parent.Work = "no_work_in_searched_routes"
			}
			arrival := familyVisit{source: v.node.semantic, key: [2]string{v.node.activity}, destination: dest.semantic, destinationActivity: dest.activity}
			depth := v.depth + 1
			if target == nil || dest.semantic == target.landing.TargetSemantic {
				actionID := ""
				if target != nil {
					actionID = target.landing.TargetActionID
				}
				if goal, ok := m.frontierWorkExcept(config, dest, loop, &arrival, actionID, childSearch || launcherSearch || directAlternative, excluded); ok {
					if parentSearch {
						parent.Work = "found"
					}
					landing := ReplayLanding{SourceSemantic: current.semantic, ExpectedSemantic: firstDestination,
						TargetSemantic: dest.semantic, TargetActionID: goal.ID, Outcome: "unobserved", actionID: first.ID,
						targetFingerprint: dest.analysis.Fingerprint, targetActionDigest: actionFingerprint(goal)}
					return frontierPlan{first: first, landing: landing, hops: depth, firstActivity: firstActivity, targetActivity: dest.activity}, true
				}
			}
			if !directAlternative && !visited[dest.semantic] && (target == nil || depth < target.hops) && (!childSearch || depth < 2) {
				visited[dest.semantic] = true
				queue = append(queue, visit{node: dest, first: first, firstDestination: firstDestination, firstActivity: firstActivity, from: v.node, depth: depth})
			}
		}
	}
	return frontierPlan{}, false
}

func (m *Manager) hasFrontier(config Config, node *graphNode, loop *runLoop) bool {
	_, ok := m.frontierWork(config, node, loop, nil)
	return ok
}

func (m *Manager) frontierWork(config Config, node *graphNode, loop *runLoop, arrival *familyVisit) (Action, bool) {
	return m.frontierWorkFor(config, node, loop, arrival, "", false)
}

// Use the last hop's goal only at its observed final landing. A fresh
// observation supplies the control, coordinates, and current eligibility.
func (m *Manager) reachedReplayWork(config Config, node *graphNode, loop *runLoop, choice Action) (Action, bool) {
	if len(m.steps) == 0 || node.onboarding || choice.Recovery || choice.Backtrack || choice.SpecialKind != "" {
		return Action{}, false
	}
	hop := &m.steps[len(m.steps)-1]
	goal := hop.ReplayLanding
	if goal == nil || !hop.directLanding || hop.Interruption != nil || hop.Number != loop.actionAttemptNumber ||
		hop.Destination != node.analysis.Fingerprint || goal.TargetActionID == "" ||
		goal.ActualSemantic == "" || goal.ActualSemantic != node.semantic || goal.TargetSemantic != node.semantic ||
		m.navigationInterruptedSince(hop.At) {
		return Action{}, false
	}
	childGoal := m.childDispatchCheck(node, loop, Action{ID: goal.TargetActionID}, nil, false) == childDispatchGoal
	if childGoal || m.alreadyExecuted(node, choice) {
		return m.frontierWorkFor(config, node, loop, loop.familyEntry, goal.TargetActionID, childGoal)
	}
	// Displacing fresh local work requires the exact target selected before
	// dispatch and an uninterrupted receipt linking this hop to the live page.
	if choice.ID == goal.TargetActionID || goal.ExpectedSemantic == "" || goal.ExpectedActivity != "" ||
		loop.familyObservationGap || goal.ActualActivity != node.activity || !settledReplayReceipt(*hop, loop.settledReceipt) {
		return Action{}, false
	}
	planned := m.nodes[goal.targetFingerprint]
	if planned == nil || planned.activity != node.activity || planned.semantic != node.semantic ||
		!uniqueActionID(planned.analysis.Actions, goal.TargetActionID) || !uniqueActionID(node.analysis.Actions, goal.TargetActionID) {
		return Action{}, false
	}
	a, ok := m.frontierWorkFor(config, node, loop, loop.familyEntry, goal.TargetActionID, true)
	if !ok || actionFingerprint(a) != goal.targetActionDigest {
		return Action{}, false
	}
	return a, true
}

func uniqueActionID(actions []Action, id string) bool {
	found := false
	for i := range actions {
		if actions[i].ID == id {
			if found {
				return false
			}
			found = true
		}
	}
	return found
}

// A scroll can close a panel and return to its opener. Trust that history
// only on the exact layout and after a verified replay to its final goal.
func (m *Manager) replayScrollReturnsToSource(node *graphNode, loop *runLoop, action Action) bool {
	if action.Type != "swipe" || node.actionAttempts[action.ID] == 0 || len(m.steps) == 0 || loop.familyObservationGap {
		return false
	}
	hop := &m.steps[len(m.steps)-1]
	goal := hop.ReplayLanding
	if goal == nil || goal.Outcome != "matched" || goal.TargetSemantic != node.semantic || goal.ActualSemantic != node.semantic ||
		goal.SourceSemantic == "" || goal.SourceSemantic == node.semantic || hop.Number != loop.actionAttemptNumber ||
		hop.Destination != node.analysis.Fingerprint || !hop.directLanding || hop.Interruption != nil ||
		m.navigationInterruptedSince(hop.At) || !settledReplayReceipt(*hop, loop.settledReceipt) {
		return false
	}
	returns := 0
	for i := len(m.edges) - 1; i >= 0; i-- {
		e := &m.edges[i]
		if e.From != node.analysis.Fingerprint || e.ActionID != action.ID {
			continue
		}
		if !e.DirectNavigation || e.fromSemantic != node.semantic || e.toSemantic != goal.SourceSemantic {
			return false
		}
		returns++
		if returns == 2 {
			return true
		}
	}
	return false
}

func (m *Manager) frontierWorkFor(config Config, node *graphNode, loop *runLoop, arrival *familyVisit, actionID string, childGoal bool) (Action, bool) {
	return m.frontierWorkExcept(config, node, loop, arrival, actionID, childGoal, nil)
}

func (m *Manager) frontierWorkExcept(config Config, node *graphNode, loop *runLoop, arrival *familyVisit, actionID string, childGoal bool, excluded map[[2]string]bool) (Action, bool) {
	var fallback Action
	for _, a := range node.analysis.Actions {
		if excluded[[2]string{node.semantic, a.ID}] || (actionID != "" && a.ID != actionID) {
			continue
		}
		if childGoal && !cleanChildRouteAction(a, nil, false) {
			continue
		}
		if node.tried[a.ID] || m.alreadyExecuted(node, a) || m.seenSemanticAction(node.activity, node.semantic, semanticActionKey(a)) || !m.eligibleFrontierWork(config, node, a, loop) {
			continue
		}
		if !m.navigationYield.deferReturn(arrival, a, len(m.steps)) && !m.navigationYield.deferEntry(node, a, len(m.steps)) && !m.navigationYield.deferFamily(node, a, len(m.steps)) {
			if m.navigationYield.cooledPanel(node.activity, a, len(m.steps)) != "" || loop.cooledProgressAd(node.activity, a, len(m.steps)) != "" {
				if fallback.ID == "" {
					fallback = a
				}
				continue
			}
			if fallback.ID != "" && (!cleanChildRouteAction(a, nil, false) || panelDismiss(a)) {
				continue
			}
			return a, true
		}
	}
	return fallback, fallback.ID != ""
}

func (m *Manager) eligibleFrontierWork(config Config, node *graphNode, a Action, loop *runLoop) bool {
	switch a.Type {
	case "input":
		// Input text is the generated test value. Navigation labels do not
		// describe this action. Reuse the existing field and input-case guards.
		return !a.Recovery && !a.Backtrack && a.SpecialKind == "" &&
			!controlBlocked(a, config.ControlBlacklist) && !m.selectionBlocked(node, node.activity, a, loop)
	case "long_press", "tap", "swipe":
		return m.frontierControlAllowed(config, node, a, loop)
	}
	return false
}

func (m *Manager) frontierControlAllowed(config Config, node *graphNode, a Action, loop *runLoop) bool {
	return !(node.onboarding && isOnboardingBack(a)) && !a.Recovery && !a.Backtrack && a.SpecialKind == "" && !removalControl(a.Text, a.Description, a.ResourceID) && !isExternalRisk(a) && !isPurchaseControl(a) &&
		(a.Type != "swipe" || config.EnableScroll) && !controlBlocked(a, config.ControlBlacklist) &&
		!m.selectionBlocked(node, node.activity, a, loop) &&
		!loop.frontierAttempts[explorationEdgeKey(node.semantic, semanticActionKey(a))]
}

func (m *Manager) safeFrontierAction(config Config, node *graphNode, a Action, loop *runLoop, allowCooldownReplay bool) bool {
	if (a.Type != "tap" && a.Type != "swipe") || !m.frontierControlAllowed(config, node, a, loop) {
		return false
	}
	if a.familyShape != "" && m.navigationYield.deferEntry(node, a, len(m.steps)) {
		return allowCooldownReplay && !m.navigationYield.entryHistory(node, a).replaySpent
	}
	return true
}

func navigationControl(a Action) bool {
	return (a.Type == "tap" || a.Type == "swipe") && !a.Recovery && !a.Backtrack &&
		a.SpecialKind == "" && !isExternalRisk(a) && !isPurchaseControl(a)
}

// Attribute the next ordinary action to a continuous chain of observed hops.
// The result contains the executed step so the planned target and the actual
// control can be compared even if the ordinary scheduler chose another one.
func (m *Manager) recordCooldownOutcome(loop *runLoop, node *graphNode, step Step, newWork bool) {
	next := step
	continuous := true
	for i := len(m.steps) - 1; i >= 0; i-- {
		hop := &m.steps[i]
		if hop.KnownPathReplay == nil || !*hop.KnownPathReplay {
			break
		}
		continuous = continuous && hop.directLanding && hop.Interruption == nil &&
			hop.Number+1 == next.Number && hop.Destination == next.From
		continuous = continuous && !m.navigationInterruptedSince(hop.At)
		if hop.CooldownReplay != nil {
			result := *hop.CooldownReplay
			result.ResultStepID = step.StepID
			switch {
			case !continuous:
				result.Outcome = "interrupted"
			case node.semantic != result.TargetSemantic:
				result.Outcome = "other_page"
			case newWork:
				result.Outcome = "new_action_executed"
				if source := m.nodes[hop.From]; source != nil {
					delete(loop.frontierAttempts, explorationEdgeKey(source.semantic, semanticActionKey(hop.Action)))
					if history := m.navigationYield.entryHistory(source, hop.Action); history != nil {
						history.replaySpent = false
					}
				}
			default:
				result.Outcome = "no_new_action"
			}
			hop.CooldownReplay = &result
		}
		next = *hop
	}
}

// An exact action ID includes its bounds. Across layout variants, accept a
// semantic match only when both snapshots identify the control unambiguously.
func frontierControl(source, current *graphNode, id string) (Action, bool) {
	var recorded Action
	for i := range source.analysis.Actions {
		if source.analysis.Actions[i].ID == id {
			recorded = source.analysis.Actions[i]
			break
		}
	}
	if recorded.ID == "" || removalControl(recorded.Text, recorded.Description, recorded.ResourceID) || isExternalRisk(recorded) || isPurchaseControl(recorded) {
		return Action{}, false
	}
	key := semanticActionKey(recorded)
	var match Action
	count := 0
	for _, a := range current.analysis.Actions {
		if a.ID == id && semanticActionKey(a) == key {
			return a, true
		}
		if semanticActionKey(a) == key && a.Direction == recorded.Direction {
			match = a
			count++
		}
	}
	if count != 1 {
		return Action{}, false
	}
	for _, a := range source.analysis.Actions {
		if a.ID != id && semanticActionKey(a) == key {
			return Action{}, false
		}
	}
	return match, true
}

// Budget recovery between discoveries. An escape ladder already underway on
// this page may finish once before an exhausted root stops.
func (m *Manager) allowExhaustionRecovery(config Config, node *graphNode, loop *runLoop) loopSignal {
	semantic := node.semantic
	if entry := loop.revisitedEntry; entry != nil && entry.destination == semantic {
		m.navigationYield.noteExhaustedEntry(*entry)
		loop.revisitedEntry = nil
	}
	if loop.exhaustionRecoveries == nil {
		loop.exhaustionRecoveries = map[string]int{}
	}
	b := loop.entryBack
	alreadyLeftEntry := b != nil && b.resumed && b.externalActivity == "" && b.semantic == semantic && b.activity == node.activity &&
		b.attempt == loop.actionAttemptNumber && b.events == len(m.state.RecoveryActions)+len(m.state.Relaunches) &&
		loop.exhaustionRecoveries[semantic] > 0
	if alreadyLeftEntry || loop.exhaustionRecoveries[semantic] >= 2 {
		if loop.escapeAttempts > 0 && loop.escapePage == semantic && loop.dependency == nil {
			return loopNext
		}
		if d := loop.dependency; d != nil {
			m.publishDependencyLocked(m.config, d, "dependency_blocked", "no actionable route resumed after the observed load error", time.Now().UTC())
			m.finishLocked("dependency_blocked", "")
			return loopStop
		}
		goal, reason := m.frontierLauncherWork(config, node, loop)
		if goal != nil {
			if time.Now().Before(loop.frontierLauncherAfter) {
				return loopWaitLauncher
			}
			loop.frontierLauncherGoal = goal
			loop.lastLauncherGoal = [2]string{goal.TargetSemantic, goal.TargetActionID}
			loop.frontierColdPending = reason == frontierColdLaunch
			if loop.frontierColdPending {
				// Refill warm attempts only if this cold launch yields new work.
				// Its target stays spent for this exhausted page.
				loop.frontierLauncherAttempts = 0
				clear(loop.failedLauncherGoals)
			} else {
				loop.frontierLauncherAttempts++
			}
			loop.frontierLauncherStep = len(m.steps)
			loop.frontierLauncherAfter = time.Now().Add(frontierLauncherObservationWindow(loop.frontierColdPending))
			loop.stuckRelaunch = false
			return loopRestart
		}
		if reason == "no_eligible_launcher_route" && config.RequireFullDuration && !node.onboarding &&
			loop.recoverySource.Foreground == config.Package && loop.recoverySource.Semantic == node.semantic &&
			activityAllowed(config, node.activity) && strings.HasPrefix(node.activity, config.Package+"/") &&
			loop.frontierLauncherAttempts == 0 && !loop.launcherProbePending && len(m.state.Relaunches) == 0 {
			usable, _ := m.candidateCountsLocked(node, node.activity)
			budget := m.remainingBudgetLocked(config, time.Now())
			if usable == 0 && budget != nil && *budget >= (2*relaunchCommandTimeout+relaunchObservationWindow).Milliseconds() {
				loop.launcherProbePending = true
				loop.stuckRelaunch = false
				return loopRestart
			}
		}
		return m.finishOrReobserveLocked(config, reason)
	}
	loop.exhaustionRecoveries[semantic]++
	return loopNext
}

const maxWarmFrontierLaunches = 3
const frontierColdLaunch = "frontier_launcher_cold"
const frontierLauncherProbe = "frontier_launcher_probe"

func (s *Step) isDirectFrontierWork() bool {
	return s.directLanding && s.Interruption == nil && s.WorkEvidence == WorkNewFrontier &&
		!s.Action.Recovery && !s.Action.Backtrack && s.Action.SpecialKind == ""
}

// Only the most recent frontier cold launch can justify another sequence.
// A new target is required when returning to the same exhausted page.
func (m *Manager) nextFrontierRecovery(semantic string) (repeat, allowed bool, spent map[[2]string]bool) {
	var latest *RelaunchEvent
	for i := range m.state.Relaunches {
		e := &m.state.Relaunches[i]
		if e.Branch != frontierColdLaunch {
			continue
		}
		latest = e
		if e.Semantic == semantic {
			if e.TargetSemantic == "" || e.TargetActionID == "" {
				return true, false, nil
			}
			if spent == nil {
				spent = make(map[[2]string]bool)
			}
			spent[[2]string{e.TargetSemantic, e.TargetActionID}] = true
		}
	}
	if latest == nil {
		return false, true, nil
	}
	if semantic == "" || latest.Semantic == "" || latest.Status != "observed" ||
		latest.ConfirmedAt == nil || latest.ObservedUntil == nil || latest.NewSemanticStates == 0 || latest.NewSemanticEdges == 0 {
		return true, false, nil
	}
	for i := len(m.steps) - 1; i >= 0; i-- {
		step := &m.steps[i]
		if step.At.Before(*latest.ConfirmedAt) {
			break
		}
		if step.At.Before(*latest.ObservedUntil) && step.isDirectFrontierWork() {
			return true, true, spent
		}
	}
	return true, false, nil
}

// Verify that the latest warm commands returned to this exhausted page
// without intervening work or a cold launch.
func (m *Manager) warmLaunchesReturnedTo(node *graphNode, required int) bool {
	events := m.state.RecoveryActions
	if node.semantic == "" || len(events) < required {
		return false
	}
	recent := events[len(events)-required:]
	for i := range recent {
		e := &recent[i]
		if e.Branch != "frontier_launcher" || e.Status != "executed" || e.Semantic != node.semantic || e.Activity != node.activity ||
			e.TargetSemantic == "" || e.TargetActionID == "" {
			return false
		}
	}
	if required == 2 && recent[0].TargetSemantic == recent[1].TargetSemantic && recent[0].TargetActionID == recent[1].TargetActionID {
		return false
	}
	start := recent[0].RequestedAt
	if n := len(m.steps); n > 0 && !m.steps[n-1].At.Before(start) {
		return false
	}
	n := len(m.state.Relaunches)
	return n == 0 || m.state.Relaunches[n-1].RequestedAt.Before(start)
}

// A locally exhausted page does not exhaust the session. Reopening the
// normal launcher can expose an observed entry layout with safe untried work.
// The evidence justifies opening the app only. All subsequent actions are
// selected again from the actual foreground and its current hierarchy.
func (m *Manager) frontierLauncherWork(config Config, node *graphNode, loop *runLoop) (*ReplayLanding, string) {
	root := m.nodes[m.root]
	if root != nil && root.onboarding {
		root = m.nodes[loop.postOnboardingEntry]
		if root == nil || root.semantic != loop.postOnboardingSemantic {
			return nil, "post_onboarding_entry_unknown"
		}
	}
	if root != nil && root.semantic == node.semantic {
		// A session can start in a resumed task. When that layout's sibling
		// is exhausted, a previously productive cold launch is stronger
		// evidence of the actual entry than the first observation.
		usable, _ := m.candidateCountsLocked(node, node.activity)
		if !config.RequireFullDuration || root.analysis.Fingerprint == node.analysis.Fingerprint || usable > 0 {
			return nil, "launcher_entry_ineligible"
		}
		root = m.observedLauncherEntry()
	}
	if node.onboarding || !eligibleLauncherEntry(&config, root, node.semantic) {
		return nil, "launcher_entry_ineligible"
	}
	requiredTime := relaunchCommandTimeout + initialAsyncSettleDuration
	repeat, allowed, excluded := m.nextFrontierRecovery(node.semantic)
	if loop.frontierColdPending || !allowed || (repeat && !config.RequireFullDuration) {
		return nil, "launcher_attempt_limit"
	}
	selection := "launcher"
	requiredWarmAttempts := 2
	if len(excluded) > 0 {
		// This page already needed a cold launch. One verified failed warm
		// attempt at a different goal suffices when only one fresh goal remains.
		requiredWarmAttempts = 1
	}
	if config.RequireFullDuration && loop.frontierLauncherAttempts >= requiredWarmAttempts && m.warmLaunchesReturnedTo(node, requiredWarmAttempts) {
		selection = frontierColdLaunch
	} else if loop.frontierLauncherAttempts >= maxWarmFrontierLaunches {
		return nil, "launcher_attempt_limit"
	}
	if repeat || selection == frontierColdLaunch {
		requiredTime = 2*relaunchCommandTimeout + relaunchObservationWindow
	}
	earliest := time.Now()
	if loop.frontierLauncherAfter.After(earliest) {
		earliest = loop.frontierLauncherAfter
	}
	budget := m.remainingBudgetLocked(config, earliest)
	if budget == nil || *budget < requiredTime.Milliseconds() {
		return nil, "insufficient_remaining_time"
	}
	if selection == "launcher" && loop.frontierLauncherAttempts > 0 {
		productive := false
		for i := loop.frontierLauncherStep; i < len(m.steps); i++ {
			step := &m.steps[i]
			if step.WorkEvidence == WorkNewFrontier && step.directLanding && step.Interruption == nil {
				productive = true
				break
			}
		}
		if !productive {
			if loop.lastLauncherGoal == ([2]string{}) {
				return nil, "last_launcher_no_new_work"
			}
			if loop.failedLauncherGoals == nil {
				loop.failedLauncherGoals = make(map[[2]string]bool)
			}
			loop.failedLauncherGoals[loop.lastLauncherGoal] = true
		} else {
			clear(loop.failedLauncherGoals)
		}
	}
	// A warm command that never reached the target did not execute its
	// control. A cold launch can use that goal if it passes every live guard.
	if selection == "launcher" {
		if excluded == nil {
			excluded = loop.failedLauncherGoals
		} else {
			for goal := range loop.failedLauncherGoals {
				excluded[goal] = true
			}
		}
	}
	var outgoing map[string][]GraphEdge
	for entry := root; ; {
		if goal, ok := m.frontierWorkExcept(config, entry, loop, nil, "", true, excluded); ok {
			return &ReplayLanding{TargetSemantic: entry.semantic, TargetActionID: goal.ID}, selection
		}
		if outgoing == nil {
			outgoing = m.observedFrontierEdges(node)
		}
		group := firstHopGroup{selection, outgoing[entry.semantic]}
		for pass := preferredFrontier; pass <= includeDeferredRoutes; pass++ {
			if plan, ok := m.searchFrontier(config, entry, loop, outgoing, group, &ParentRouteDecision{}, pass, false, nil, excluded); ok {
				return &plan.landing, selection
			}
		}
		// A session may have started in an already open task. Only after all
		// routes from that entry fail, consider the verified launcher landing.
		if !config.RequireFullDuration || entry != root {
			break
		}
		entry = m.observedLauncherEntry()
		if !eligibleLauncherEntry(&config, entry, node.semantic) || entry.semantic == root.semantic {
			break
		}
		if usable, _ := m.candidateCountsLocked(node, node.activity); usable > 0 {
			break
		}
	}
	return nil, "no_eligible_launcher_route"
}

// An entrance search must not pass through onboarding or return to the
// exhausted page. Ordinary exploration uses every observed direct transition.
func (m *Manager) observedFrontierEdges(exhausted *graphNode) map[string][]GraphEdge {
	outgoing := make(map[string][]GraphEdge)
	for _, edge := range m.edges {
		from := m.nodes[edge.From]
		if !edge.DirectNavigation || from == nil || from.semantic != edge.fromSemantic {
			continue
		}
		if exhausted != nil && (from.onboarding || edge.toSemantic == exhausted.semantic) {
			continue
		}
		outgoing[from.semantic] = append(outgoing[from.semantic], edge)
	}
	return outgoing
}

func eligibleLauncherEntry(config *Config, entry *graphNode, exhausted string) bool {
	return entry != nil && entry.semantic != exhausted && !entry.onboarding &&
		strings.HasPrefix(entry.activity, config.Package+"/") && activityAllowed(*config, entry.activity)
}

func (m *Manager) observedLauncherEntry() *graphNode {
	for i := len(m.state.Relaunches) - 1; i >= 0; i-- {
		e := &m.state.Relaunches[i]
		if e.firstActionStep == 0 {
			continue
		}
		s := &m.steps[e.firstActionStep-1]
		entry := m.nodes[s.From]
		if entry != nil && entry.activity == e.ConfirmedActivity && s.isDirectFrontierWork() {
			return entry
		}
	}
	return nil
}
