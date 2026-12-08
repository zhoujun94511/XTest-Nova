package exploration

import (
	"fmt"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

// Learn only from consecutive ordinary inputs. A familiar button or a Back
// transition by itself does not establish that a destination is a dead end.
type dismissedEntry struct {
	destination string
	sources     [3]string
	retryAt     int
}

type pendingPanelClose struct {
	firstStep                             int
	activity, source, panel, intermediate string
}

func anonymousPanelPress(a Action) bool {
	return a.Type == "tap" && a.Text == "" && a.Description == "" && a.ID != "" && a.Class != "" &&
		a.Bounds.Valid() && !a.checkable && !a.Backtrack && !a.Recovery && a.SpecialKind == "" && a.Policy == ""
}

// Each skipped attempt must have finished stale validation before dispatch.
// Some other rejected outcomes, such as screen_off, occur inside execution.
func (m *Manager) adjacentPanelInputs(before, after *Step, activity, semantic string) bool {
	if after.Number == before.Number+1 {
		return true
	}
	request := m.config.RequestID
	id := func(n int) string { return fmt.Sprintf("%s:step-%06d", request, n) }
	if after.Number <= before.Number || request == "" || before.StepID != id(before.Number) || after.StepID != id(after.Number) ||
		before.At.IsZero() || after.DispatchedAt.Before(before.At) || m.navigationInterruptedSince(before.At) {
		return false
	}
	samePage := func(fingerprint string) bool {
		node := m.nodes[fingerprint]
		return node != nil && activity != "" && semantic != "" && node.activity == activity && node.semantic == semantic
	}
	if !samePage(before.Destination) || !samePage(after.From) {
		return false
	}
	end := before.At
	for n := before.Number + 1; n < after.Number; n++ {
		r, ok := m.receipts.Lookup(id(n))
		if !ok || r.Status != execution.ReceiptRejected || r.ErrorCode != "stale_observation" || r.InterruptedBy != "" ||
			r.ObservationID != observationID(request, n, r.SourceFingerprint) || r.ActionFingerprint == "" ||
			!samePage(r.SourceFingerprint) || !samePage(r.SettledFingerprint) || r.FinishedAt == nil ||
			r.AcceptedAt.Before(end) || r.FinishedAt.Before(r.AcceptedAt) || r.FinishedAt.After(after.DispatchedAt) {
			return false
		}
		end = *r.FinishedAt
	}
	return true
}

func panelEntry(a Action) bool {
	return a.Type == "tap" && navigationControl(a) && !a.checkable && a.Policy == "" &&
		!panelDismiss(a) && !isVisibleBackControl(a) && firstNonEmpty(a.Text, a.Description, a.ResourceID) != ""
}

func panelDismiss(a Action) bool {
	return a.Type == "tap" && !a.Backtrack && a.SpecialKind == "" &&
		(a.exposedBackdrop || isAdDismissControl(firstNonEmpty(a.Text, a.Description), a.ResourceID))
}

func (y *navigationYield) noteDismissedEntry(activity, source, dest string, a Action, step int) {
	key := [2]string{activity, exactEntryKey(a)}
	h := y.dismissedEntries[key]
	if h.destination != dest {
		h = dismissedEntry{destination: dest}
	}
	for i, seen := range h.sources {
		if seen == source {
			break
		}
		if seen == "" {
			h.sources[i] = source
			break
		}
	}
	if h.sources[len(h.sources)-1] != "" && step >= h.retryAt {
		h.retryAt = step + childReturnCooldownSteps
	}
	if y.dismissedEntries == nil {
		y.dismissedEntries = make(map[[2]string]dismissedEntry)
	}
	y.dismissedEntries[key] = h
}

func (y *navigationYield) cooledPanel(activity string, a Action, step int) string {
	if len(y.dismissedEntries) != 0 {
		if h := y.dismissedEntries[[2]string{activity, exactEntryKey(a)}]; step < h.retryAt && panelEntry(a) {
			return h.destination
		}
	}
	return ""
}

func (m *Manager) observePanelEntry(loop *runLoop, fromActivity, fromSemantic, activity, destination string, newPage bool) {
	current := &m.steps[loop.pending]
	y := &m.navigationYield
	key := [2]string{fromActivity, exactEntryKey(current.Action)}
	if h, ok := y.dismissedEntries[key]; ok && (h.destination != destination || !current.directLanding || current.Interruption != nil) {
		delete(y.dismissedEntries, key)
	}
	if p := loop.pendingPanelClose; p != nil {
		loop.pendingPanelClose = nil
		first := &m.steps[p.firstStep]
		entry := &m.steps[p.firstStep-1]
		// The intermediate layout may refresh. Require the same observed
		// semantic page and a second, geometrically verified backdrop press.
		if p.firstStep+1 == loop.pending && p.intermediate == fromSemantic &&
			p.activity == activity && p.activity == fromActivity && destination != fromSemantic && destination != p.panel &&
			!newPage && !loop.onboardingActive && !loop.familyObservationGap && current.directLanding &&
			current.Interruption == nil && !m.navigationInterruptedSince(entry.At) && current.WorkEvidence == WorkRepeated &&
			anonymousPanelPress(current.Action) && current.Action.exposedBackdrop &&
			current.Action.ID == first.Action.ID && current.Action.Class == first.Action.Class && current.Action.Bounds == first.Action.Bounds &&
			m.adjacentPanelInputs(first, current, fromActivity, fromSemantic) {
			y.noteDismissedEntry(p.activity, p.source, p.panel, entry.Action, len(m.steps))
		} else {
			delete(y.dismissedEntries, [2]string{p.activity, exactEntryKey(entry.Action)})
		}
	}
	if loop.pending == 0 || !current.directLanding || current.Interruption != nil || loop.familyObservationGap || loop.onboardingActive {
		return
	}
	entry := &m.steps[loop.pending-1]
	if (entry.Number+1 == current.Number && entry.Destination != current.From) || entry.Interruption != nil ||
		!entry.directLanding || !panelEntry(entry.Action) || entry.PageProgress == nil ||
		entry.KnownPathReplay == nil || *entry.KnownPathReplay || m.navigationInterruptedSince(entry.At) ||
		!m.adjacentPanelInputs(entry, current, fromActivity, fromSemantic) {
		return
	}
	source := m.nodes[entry.From]
	if source == nil || source.onboarding || source.activity != fromActivity || source.semantic == fromSemantic {
		return
	}
	if anonymousPanelPress(current.Action) && !panelDismiss(current.Action) && current.WorkEvidence == WorkRepeated &&
		!newPage && !entry.PageProgress.NewState && fromActivity == activity && fromSemantic != destination && source.semantic != destination {
		x, y := current.Action.Bounds.Center()
		if current.Action.X == x && current.Action.Y == y {
			loop.pendingPanelClose = &pendingPanelClose{firstStep: loop.pending, activity: activity,
				source: source.semantic, panel: fromSemantic, intermediate: destination}
			return
		}
	}
	if !panelDismiss(current.Action) || destination == fromSemantic || newPage || fromActivity != activity {
		delete(y.dismissedEntries, [2]string{source.activity, exactEntryKey(entry.Action)})
		return
	}
	if current.WorkEvidence == WorkRepeated && !entry.PageProgress.NewState {
		y.noteDismissedEntry(source.activity, source.semantic, fromSemantic, entry.Action, len(m.steps))
	}
}
