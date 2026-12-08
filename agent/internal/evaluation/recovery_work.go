package evaluation

import (
	"sort"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

// Each window starts after one recovery command finishes. The next command,
// a confirmed incident, or an unattributable input ends its observation.
type RecoveryWork struct {
	LoadingWaits   []exploration.LoadingWaitEvent `json:"loadingWaits,omitempty"`
	Attempts       int                            `json:"attempts"`
	Executed       int                            `json:"executed"`
	ObservedTarget int                            `json:"observedTarget"`
	WithNewAction  int                            `json:"withNewAction"`
	WithNewEdge    int                            `json:"withNewEdge"`
	Windows        []RecoveryWorkWindow           `json:"windows,omitempty"`
}

type RecoveryWorkWindow struct {
	RecoveryNumber   int    `json:"recoveryNumber"`
	Reason           string `json:"reason"`
	Branch           string `json:"branch"`
	End              string `json:"end"`
	BlockedMillis    *int64 `json:"blockedMillis,omitempty"`
	ObservedMillis   int64  `json:"observedMillis"`
	FirstStepID      string `json:"firstStepId,omitempty"`
	FirstActivity    string `json:"firstActivity,omitempty"`
	FirstSemantic    string `json:"firstSemantic,omitempty"`
	FirstNewActionID string `json:"firstNewActionStepId,omitempty"`
	NewActions       int    `json:"newActions"`
	NewSemanticEdges int    `json:"newSemanticEdges"`
}

type recoveryInput struct {
	step                exploration.Step
	receipt             execution.ActionReceipt
	verified, firstEdge bool
}

func measureRecoveryWork(state exploration.State, steps []exploration.Step, receipts []execution.ActionReceipt, activities, semantics map[string]string) *RecoveryWork {
	if state.RecoveryActions == nil && state.CompletedRelaunches == nil && state.LoadingWaits == nil {
		return nil
	}
	m := &RecoveryWork{Attempts: len(state.RecoveryActions), LoadingWaits: state.LoadingWaits}
	if m.Attempts == 0 {
		return m
	}
	byStep := make(map[string]exploration.Step, len(steps))
	for _, s := range steps {
		byStep[s.StepID] = s
	}
	complete := receipts != nil && steps != nil && state.Steps == len(steps)
	inputs := make([]recoveryInput, 0, len(receipts))
	target := state.Package + "/"
	for _, r := range receipts {
		if r.Status == execution.ReceiptRejected {
			continue
		}
		if r.AcceptedAt.IsZero() {
			complete = false
			continue
		}
		s := byStep[r.StepID]
		delete(byStep, r.StepID)
		verified := ordinaryRouteReceipt(s, r) && s.KnownPathReplay != nil && s.WorkEvidence != "" &&
			strings.HasPrefix(activities[s.From], target) && strings.HasPrefix(activities[s.Destination], target) &&
			semantics[s.From] != "" && semantics[s.Destination] != ""
		inputs = append(inputs, recoveryInput{step: s, receipt: r, verified: verified})
	}
	complete = complete && len(byStep) == 0
	sort.SliceStable(inputs, func(i, j int) bool { return inputs[i].receipt.AcceptedAt.Before(inputs[j].receipt.AcceptedAt) })
	breaks := make([]time.Time, 0, m.Attempts)
	for _, e := range state.RecoveryActions {
		breaks = append(breaks, e.RequestedAt)
	}
	for _, e := range state.Relaunches {
		if e.Status != "skipped_budget" {
			breaks = append(breaks, e.RequestedAt)
		}
	}
	if inc := state.Incidents; inc != nil {
		complete = complete && inc.CrashCount+inc.NativeCrashCount+inc.ANRCount <= len(inc.NavigationInterruptions)
		for _, e := range inc.NavigationInterruptions {
			breaks = append(breaks, e.At)
		}
	}
	sort.Slice(breaks, func(i, j int) bool { return breaks[i].Before(breaks[j]) })
	complete = complete && !breaks[0].IsZero()
	seenEdges := make(map[[2]string]bool)
	var lastEnd time.Time
	for i := range inputs {
		input := &inputs[i]
		r := input.receipt
		if !lastEnd.Before(r.AcceptedAt) || i+1 < len(inputs) && r.FinishedAt != nil && !r.FinishedAt.Before(inputs[i+1].receipt.AcceptedAt) {
			input.verified = false
		}
		if r.FinishedAt != nil && r.FinishedAt.After(lastEnd) {
			lastEnd = *r.FinishedAt
		}
		if input.verified && len(routeTimeWindow(breaks, r.AcceptedAt, *r.FinishedAt)) != 0 {
			input.verified = false
		}
		s := input.step
		edge := [2]string{semantics[s.From], semantics[s.Destination]}
		if edge[0] != "" && edge[1] != "" && s.Interruption == nil && r.InterruptedBy == "" &&
			s.ObservationID != "" && s.ObservationID == r.ObservationID && settledStep(s, r) &&
			strings.HasPrefix(activities[s.From], target) && strings.HasPrefix(activities[s.Destination], target) {
			input.firstEdge = input.verified && edge[0] != edge[1] && !seenEdges[edge]
			seenEdges[edge] = true
		}
	}
	through, endReason := lastEnd, "ongoing"
	if b := breaks[len(breaks)-1]; b.After(through) {
		through = b
	}
	if state.EndedAt != nil {
		through, endReason = *state.EndedAt, "session_ended"
	} else if !through.IsZero() {
		// A live snapshot includes the last observed receipt. The fixed
		// 30-second horizon and an intervening recovery remain exclusive.
		through = through.Add(time.Nanosecond)
	}
	for n, e := range state.RecoveryActions {
		w := RecoveryWorkWindow{RecoveryNumber: n + 1, Reason: e.Reason, Branch: e.Branch, End: "command_failed"}
		if !e.BlockedSince.IsZero() && !e.RequestedAt.Before(e.BlockedSince) {
			millis := e.RequestedAt.Sub(e.BlockedSince).Milliseconds()
			w.BlockedMillis = &millis
		}
		if e.Status == "executed" {
			m.Executed++
			w.End = "incomplete"
			if complete && !e.FinishedAt.Before(e.RequestedAt) && !e.RequestedAt.IsZero() {
				w.observe(e, through, endReason, inputs, breaks, activities, semantics)
			}
		}
		if w.FirstStepID != "" {
			m.ObservedTarget++
		}
		if w.NewActions > 0 {
			m.WithNewAction++
		}
		if w.NewSemanticEdges > 0 {
			m.WithNewEdge++
		}
		m.Windows = append(m.Windows, w)
	}
	return m
}

func (w *RecoveryWorkWindow) observe(e exploration.RecoveryActionEvent, through time.Time, endReason string, inputs []recoveryInput, breaks []time.Time, activities, semantics map[string]string) {
	if len(routeTimeWindow(breaks, e.RequestedAt, e.FinishedAt)) != 1 {
		return
	}
	start := e.FinishedAt
	end := start.Add(30 * time.Second)
	w.End = "full_window"
	if through.Before(start) {
		w.End = endReason
		return
	}
	if through.Before(end) {
		end, w.End = through, endReason
	}
	i := sort.Search(len(breaks), func(i int) bool { return breaks[i].After(start) })
	if i < len(breaks) && breaks[i].Before(end) {
		end, w.End = breaks[i], "next_recovery_or_incident"
	}
	i = sort.Search(len(inputs), func(i int) bool { return !inputs[i].receipt.AcceptedAt.Before(e.RequestedAt) })
	if i > 0 {
		prev := inputs[i-1].receipt
		if prev.StepID != e.StepID && (prev.FinishedAt == nil || !prev.FinishedAt.Before(e.RequestedAt)) {
			w.End = "incomplete"
			return
		}
	}
	for ; i < len(inputs); i++ {
		sample := inputs[i]
		s, r := sample.step, sample.receipt
		if !r.AcceptedAt.Before(end) {
			break
		}
		if e.StepID != "" && e.StepID == r.StepID {
			continue
		}
		if !r.AcceptedAt.After(start) {
			end, w.End = start, "unverified_input"
			break
		}
		if !sample.verified {
			end, w.End = r.AcceptedAt, "unverified_input"
			break
		}
		if !r.FinishedAt.Before(end) {
			break
		}
		if w.FirstStepID == "" {
			w.FirstStepID, w.FirstActivity, w.FirstSemantic = s.StepID, activities[s.From], semantics[s.From]
		}
		if !*s.KnownPathReplay && s.WorkEvidence == exploration.WorkNewFrontier {
			if w.NewActions == 0 {
				w.FirstNewActionID = s.StepID
			}
			w.NewActions++
		}
		if sample.firstEdge {
			w.NewSemanticEdges++
		}
	}
	w.ObservedMillis = end.Sub(start).Milliseconds()
}
