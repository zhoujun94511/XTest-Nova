package evaluation

import (
	"sort"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

func ordinaryRouteReceipt(step exploration.Step, receipt execution.ActionReceipt) bool {
	return step.Interruption == nil && !step.Action.Recovery && step.Action.SpecialKind == "" && step.Action.Type != "" &&
		step.ObservationID != "" && step.ObservationID == receipt.ObservationID && receipt.InterruptedBy == "" &&
		settledStep(step, receipt)
}

// The sorted timelines include ties at either boundary: a simultaneous
// second input or recovery command makes attribution ambiguous.
func routeTimeWindow(times []time.Time, start, end time.Time) []time.Time {
	first := sort.Search(len(times), func(i int) bool { return !times[i].Before(start) })
	last := sort.Search(len(times), func(i int) bool { return times[i].After(end) })
	return times[first:last]
}

func attributeRouteEntries(nav *execution.NavigationQuality, state exploration.State, steps []exploration.Step,
	timeline exploration.ActionTimeline, activities, semantics map[string]string) {
	if nav == nil || state.Package == "" || len(timeline.Receipts) == 0 ||
		(state.RecoveryActions == nil && state.CompletedRelaunches == nil) || (state.Steps != 0 && state.Steps != len(steps)) {
		return
	}
	if len(timeline.Breaks) > 0 && timeline.Breaks[0].IsZero() {
		return
	}
	for _, r := range timeline.Receipts {
		if r.Status != execution.ReceiptRejected && r.AcceptedAt.IsZero() {
			return
		}
	}
	backs := make(map[time.Time]exploration.RecoveryActionEvent)
	boundaries := append([]time.Time(nil), timeline.Breaks...)
	for _, e := range state.RecoveryActions {
		if !e.FinishedAt.IsZero() {
			boundaries = append(boundaries, e.FinishedAt)
		}
		if e.StepID == "" && e.Branch == "escape_back" && e.Status == "executed" && e.Foreground == state.Package &&
			e.Semantic != "" && !e.RequestedAt.IsZero() && !e.FinishedAt.Before(e.RequestedAt) {
			backs[e.RequestedAt] = e
		}
	}
	for _, e := range state.Relaunches {
		if e.ExecutedAt != nil && e.Status != "skipped_budget" {
			boundaries = append(boundaries, *e.ExecutedAt)
		}
	}
	if state.Incidents != nil {
		if state.Incidents.CrashCount+state.Incidents.NativeCrashCount+state.Incidents.ANRCount > len(state.Incidents.NavigationInterruptions) {
			// A legacy archive can count multiple occurrences and timestamp
			// only the first. The other interruptions cannot be placed.
			return
		}
		for _, event := range state.Incidents.NavigationInterruptions {
			if event.At.IsZero() {
				return
			}
			boundaries = append(boundaries, event.At)
		}
	}
	sort.Slice(boundaries, func(i, j int) bool { return boundaries[i].Before(boundaries[j]) })
	target := state.Package + "/"
	routes := make(map[[2]string]*execution.RouteEntryOutcomes)
	for i := range nav.Routes {
		r := &nav.Routes[i]
		if strings.HasPrefix(r.From, target) && strings.HasPrefix(r.To, target) {
			r.AllEntryOutcomes = &execution.RouteEntryOutcomes{Unmeasured: r.Entries}
			routes[[2]string{r.From, r.To}] = r.AllEntryOutcomes
		}
	}
	for i := 1; i < len(steps); i++ {
		entry, next := steps[i-1], steps[i]
		parent, child := activities[entry.From], activities[entry.Destination]
		outcomes := routes[[2]string{parent, child}]
		if outcomes == nil || next.Number != entry.Number+1 || !strings.HasPrefix(activities[next.Destination], target) {
			continue
		}
		p, n := timeline.Receipts[entry.StepID], timeline.Receipts[next.StepID]
		if !ordinaryRouteReceipt(entry, p) || !ordinaryRouteReceipt(next, n) || !p.FinishedAt.Before(n.AcceptedAt) {
			continue
		}
		inputs := routeTimeWindow(timeline.InputStarts, p.AcceptedAt, *n.FinishedAt)
		if len(inputs) != 2 || !inputs[0].Equal(p.AcceptedAt) || !inputs[1].Equal(n.AcceptedAt) {
			continue
		}
		breaks := routeTimeWindow(boundaries, p.AcceptedAt, *n.FinishedAt)
		switch len(breaks) {
		case 0:
			// A child action proves its own destination only when it starts
			// from the same observed UI as the entry's settled landing.
			if entry.Destination != next.From {
				continue
			}
			if activities[next.Destination] == parent {
				outcomes.OrdinaryReturns++
			} else {
				outcomes.Continued++
			}
		case 2:
			back, ok := backs[breaks[0]]
			if !ok || !back.FinishedAt.Equal(breaks[1]) || back.Activity != child || back.Semantic != semantics[entry.Destination] ||
				!p.FinishedAt.Before(back.RequestedAt) || !back.FinishedAt.Before(n.AcceptedAt) || activities[next.From] != parent {
				continue
			}
			// A successful BACK alone has no endpoint. The next accepted
			// input must independently observe the parent Activity.
			outcomes.RecoveryReturns++
		default:
			continue
		}
		outcomes.Unmeasured--
	}
	for _, o := range routes {
		returns := o.OrdinaryReturns + o.RecoveryReturns
		if measured := returns + o.Continued; measured > 0 {
			rate := float64(returns) / float64(measured)
			o.MeasuredReturnRate = &rate
		}
	}
}
