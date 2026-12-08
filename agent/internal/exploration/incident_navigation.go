package exploration

import (
	"slices"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

// Incident time belongs to the device. Neither the time logcat delivered it
// nor the time the input command returned identifies the UI landing.
func interruptedStep(event runner.NavigationIncident, steps []Step, receipts []execution.ActionReceipt, pending int) (int, int) {
	if event.At.IsZero() || (event.Kind != "java_crash" && event.Kind != "native_crash" && event.Kind != "anr") {
		return -1, -1
	}
	latest := -1
	for i, r := range receipts {
		if r.Status == execution.ReceiptRejected || r.AcceptedAt.IsZero() || r.AcceptedAt.After(event.At) {
			continue
		}
		if latest < 0 || receipts[latest].AcceptedAt.Before(r.AcceptedAt) {
			latest = i
		}
	}
	if latest == -1 || receipts[latest].Status != execution.ReceiptExecuted {
		return -1, -1
	}
	r := receipts[latest]
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		if s.StepID == "" || s.StepID != r.StepID {
			continue
		}
		from := s.DispatchedAt
		if event.StepID == s.StepID && !event.DispatchedAt.IsZero() {
			from = event.DispatchedAt
		}
		// Historical sessions can establish dispatch from the incident's
		// explicit point. A stale last tap alone cannot identify an action.
		if from.IsZero() || event.At.Before(from) || r.SourceFingerprint != s.From || s.Interruption != nil {
			break
		}
		end := r.FinishedAt
		if s.SpecialLanding != nil {
			end = &s.SpecialLanding.At
		}
		if i != pending && (end == nil || event.At.After(*end)) {
			break
		}
		return i, latest
	}
	return -1, -1
}

// applyIncident removes only the interrupted input's landing. Identical
// transitions from other attempts still contribute to routing and coverage.
func applyIncident(state *State, graph *Graph, steps []Step, s *Step, receipt *execution.ActionReceipt, event runner.NavigationIncident) {
	dst := s.Destination
	observed := receipt.FinishedAt
	if s.SpecialLanding != nil {
		observed = &s.SpecialLanding.At
	}
	stop := &StepInterruption{Kind: event.Kind, Package: state.Package, At: event.At}
	if dst != "" {
		stop.RecoveredDestination, stop.RecoveredAt = dst, observed
	}
	s.Interruption, s.Destination, s.WorkEvidence, s.directLanding = stop, "", "", false
	if s.ScrollEvidence != nil {
		s.ScrollEvidence = &ScrollEvidence{Role: s.ScrollEvidence.Role}
	}
	receipt.InterruptedBy, receipt.SettledFingerprint, receipt.SettledObservation = event.Kind, "", ""
	if s.ReplayLanding != nil {
		replay := *s.ReplayLanding
		replay.ActualSemantic, replay.ActualActivity, replay.Outcome = "", "", "interrupted"
		s.ReplayLanding = &replay
	}
	if s.CooldownReplay != nil {
		replay := *s.CooldownReplay
		replay.ResultStepID, replay.Outcome = "", "interrupted"
		s.CooldownReplay = &replay
	}
	if s.SpecialLanding != nil || s.Action.SpecialKind != "" {
		landing := execution.SpecialLanding{StepID: s.StepID, Outcome: "interrupted", At: event.At}
		s.SpecialLanding, receipt.SpecialLanding = &landing, &landing
		if state.LastSpecialLanding == nil || state.LastSpecialLanding.StepID == s.StepID || !state.LastSpecialLanding.At.After(event.At) {
			state.LastSpecialLanding = &landing
		}
	}
	s.VisibleExit = nil
	s.ExhaustedChildReturn = nil
	for i := range steps {
		if v := steps[i].VisibleExit; v != nil && (v.StepID == s.StepID || v.ResultStepID == s.StepID) {
			steps[i].VisibleExit = nil
		}
		if r := steps[i].CooldownReplay; r != nil && r.ResultStepID == s.StepID {
			updated := *r
			updated.ResultStepID, updated.Outcome = "", "interrupted"
			steps[i].CooldownReplay = &updated
		}
	}
	// Older graphs have no step ID but append a row per observation. Count
	// prior matching rows so duplicate edges keep the correct order.
	skip := 0
	for _, prev := range steps {
		if prev.StepID == s.StepID {
			break
		}
		if prev.From == s.From && prev.Action.ID == s.Action.ID && prev.Destination == dst && prev.SpecialLanding == nil {
			skip++
		}
	}
	if dst == "" || s.SpecialLanding != nil {
		return
	}
	for i, edge := range graph.Edges {
		if edge.StepID != s.StepID {
			if edge.StepID != "" || edge.From != s.From || edge.ActionID != s.Action.ID || edge.To != dst {
				continue
			}
			if skip > 0 {
				skip--
				continue
			}
		}
		graph.Edges = slices.Delete(graph.Edges, i, i+1)
		state.DiscoveredEdges = len(graph.Edges)
		var sourceSemantic, destinationSemantic string
		for j := range graph.States {
			node := &graph.States[j]
			if node.Fingerprint == s.From {
				sourceSemantic = node.Semantic
			}
			if node.Fingerprint == dst {
				destinationSemantic = node.Semantic
				if node.Parent == s.From && !slices.ContainsFunc(graph.Edges, func(e GraphEdge) bool { return e.From == s.From && e.To == dst }) {
					node.Parent = ""
				}
			}
		}
		if sourceSemantic != "" && destinationSemantic != "" {
			if sourceSemantic == destinationSemantic && state.IneffectiveActions > 0 {
				state.IneffectiveActions--
			} else if sourceSemantic != destinationSemantic && state.EffectiveActions > 0 {
				state.EffectiveActions--
			}
		}
		if s.Action.Type == "swipe" && !s.Action.Backtrack {
			if dst == s.From && state.ScrollStalls > 0 {
				state.ScrollStalls--
			} else if dst != s.From && state.ScrollProgress > 0 {
				state.ScrollProgress--
			}
		}
		break
	}
}

// ReconcileIncidentNavigation applies confirmed incident evidence to an
// imported session in memory. The original files are never rewritten.
func ReconcileIncidentNavigation(state *State, graph *Graph, steps []Step, receipts []execution.ActionReceipt) {
	if state.Incidents == nil {
		return
	}
	for _, event := range state.Incidents.NavigationInterruptions {
		if i, r := interruptedStep(event, steps, receipts, -1); i >= 0 {
			applyIncident(state, graph, steps, &steps[i], &receipts[r], event)
		}
	}
}

func (m *Manager) interruptNavigationLocked(loop *runLoop, event runner.NavigationIncident) {
	if m.receipts == nil {
		return
	}
	receipts := m.receipts.All()
	pending := -1
	if loop != nil {
		loop.activityVisit = nil
		pending = loop.pending
		if loop.pendingSpecial != nil {
			pending = loop.pendingSpecial.step
		}
	}
	i, r := interruptedStep(event, m.steps, receipts, pending)
	if i < 0 {
		return
	}
	s := &m.steps[i]
	dst := s.Destination
	if s.ExhaustedChildReturn != nil {
		if source, child := m.nodes[s.From], m.nodes[dst]; source != nil && child != nil {
			delete(m.navigationYield.childReturns, [3]string{source.activity, s.Action.familyShape, child.semantic})
		}
	}
	graph := m.graphLocked()
	applyIncident(&m.state, &graph, m.steps, s, &receipts[r], event)
	m.edges = graph.Edges
	if from := m.nodes[s.From]; from != nil {
		m.blockEdgeLocked(from.semantic, semanticActionKey(s.Action))
		if to := m.nodes[dst]; to != nil && m.semanticEdges[[2]string{from.semantic, to.semantic}] {
			stillObserved := slices.ContainsFunc(m.edges, func(e GraphEdge) bool {
				a, b := m.nodes[e.From], m.nodes[e.To]
				return a != nil && b != nil && a.semantic == from.semantic && b.semantic == to.semantic
			})
			if !stillObserved {
				delete(m.semanticEdges, [2]string{from.semantic, to.semantic})
			}
		}
	}
	m.receipts.InterruptLanding(s.StepID, event.Kind)
	if s.SpecialLanding != nil {
		m.receipts.RecordSpecialLanding(*s.SpecialLanding, "", "")
	}
	for _, n := range graph.States {
		if n.Fingerprint == dst && n.Parent == "" {
			delete(m.parents, dst)
			delete(m.returns, dst)
		}
	}
	if loop != nil {
		if i == loop.pending || (loop.pendingSpecial != nil && i == loop.pendingSpecial.step) {
			loop.interruptedStepNumber = i + 1
			loop.pendingNoteBlocked = true
			if loop.pendingSpecial != nil && i == loop.pendingSpecial.step {
				loop.pendingSpecial = nil
			}
		}
		loop.familyEntry, loop.visibleExitEntry, loop.revisitedEntry = nil, nil, nil
	}
}
