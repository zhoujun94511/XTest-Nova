package evaluation

import (
	"sort"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

// Counts use recorded execution steps as their common denominator. A page
// can have new work after a previous exhaustion, so reentries and immediate
// returns are independent measurements.
type LocalEntryYield struct {
	RecordedSteps                   int     `json:"recordedSteps"`
	ObservedLocalEntries            int     `json:"observedLocalEntries"`
	PreviouslyExhaustedReentries    int     `json:"previouslyExhaustedReentries"`
	ConfirmedExhaustedReturns       int     `json:"confirmedExhaustedReturns"`
	VisibleExactParentReturns       int     `json:"visibleExactParentReturns"`
	VisibleSourceVariantReturns     int     `json:"visibleSourceVariantReturns"`
	VisibleReturnsWithNewWork       int     `json:"visibleReturnsWithNewWork"`
	VisibleExactParentWithNewWork   int     `json:"visibleExactParentWithNewWork"`
	VisibleSourceVariantWithNewWork int     `json:"visibleSourceVariantWithNewWork"`
	VisibleReturnsWithRepeat        int     `json:"visibleReturnsWithRepeat"`
	VisibleReturnWorkUnmeasured     int     `json:"visibleReturnWorkUnmeasured"`
	UnmeasuredTaps                  int     `json:"unmeasuredTaps"`
	UnobservedReturnLandings        int     `json:"unobservedReturnLandings"`
	ReentriesPer1000Steps           float64 `json:"reentriesPer1000Steps"`
	ReturnsPer1000Steps             float64 `json:"returnsPer1000Steps"`
}

// ObservedPairs are consecutive settled entry taps and replay hops. The
// prediction denominator is the subset that actually returned to the parent.
type ParentReplayCounts struct {
	ObservedPairs            int `json:"observedPairs"`
	ActualParentReturns      int `json:"actualParentReturns"`
	CorrectParentPredictions int `json:"correctParentPredictions"`
}

// RetainedParentRoutes follows each decision through the observed Activity,
// page and next executed action. Interrupted or incomplete pairs stay in
// Decisions and do not enter the measured denominators.
type RetainedParentRoutes struct {
	Decisions              int `json:"decisions"`
	Observed               int `json:"observed"`
	ReturnedToActivity     int `json:"returnedToActivity"`
	ReturnedToEntryPage    int `json:"returnedToEntryPage"`
	SemanticPredictions    int `json:"semanticPredictions"`
	SemanticMatches        int `json:"semanticMatches"`
	ActivityPredictions    int `json:"activityPredictions"`
	ActivityMatches        int `json:"activityMatches"`
	ReachedTargetPage      int `json:"reachedTargetPage"`
	ObservedTargetActions  int `json:"observedTargetActions"`
	ExecutedPlannedActions int `json:"executedPlannedActions"`
}

func (c *RetainedParentRoutes) observe(pkg string, entry, hop exploration.Step, timeline exploration.ActionTimeline,
	semantics, activities map[string]string, work exploration.ReplayTargetWork) {
	landing := hop.ReplayLanding
	parent := landing.ParentRoute
	parentActivity, actualActivity := activities[entry.From], activities[hop.Destination]
	if pkg == "" || !strings.HasPrefix(parentActivity, pkg+"/") || !strings.HasPrefix(activities[hop.From], pkg+"/") ||
		!strings.HasPrefix(actualActivity, pkg+"/") || activities[hop.From] == parentActivity ||
		parent.Entry != "continuous" || parent.EntryStepID != entry.StepID || parent.ParentSemantic == "" || parent.ParentSemantic != semantics[entry.From] ||
		(work.Landing != "reached" && work.Landing != "not_at_target") ||
		!adjacentSettledSteps(entry, hop, timeline.Receipts, timeline.Breaks, timeline.InputStarts) {
		return
	}
	switch landing.Outcome {
	case "matched", "mismatched":
		if landing.ExpectedSemantic == "" {
			return
		}
		c.SemanticPredictions++
		if landing.ExpectedSemantic == landing.ActualSemantic {
			c.SemanticMatches++
		}
	case "activity_matched", "activity_mismatched":
		if landing.ExpectedSemantic != "" || landing.ExpectedActivity != parentActivity || landing.ActualActivity != actualActivity {
			return
		}
		c.ActivityPredictions++
		if actualActivity == parentActivity {
			c.ActivityMatches++
		}
	default:
		return
	}
	c.Observed++
	if actualActivity == parentActivity {
		c.ReturnedToActivity++
		if landing.ActualSemantic == parent.ParentSemantic {
			c.ReturnedToEntryPage++
		}
	}
	if work.Landing == "reached" {
		c.ReachedTargetPage++
		if work.ResultStepID != "" {
			c.ObservedTargetActions++
			if work.NextAction == "planned" {
				c.ExecutedPlannedActions++
			}
		}
	}
}

func settledStep(s exploration.Step, r execution.ActionReceipt) bool {
	return s.StepID != "" && s.From != "" && s.Destination != "" && r.Status == execution.ReceiptExecuted &&
		!r.AcceptedAt.IsZero() && r.FinishedAt != nil && !r.FinishedAt.Before(r.AcceptedAt) &&
		r.SourceFingerprint == s.From && r.SettledFingerprint == s.Destination
}

func adjacentSettledSteps(prev, next exploration.Step, receipts map[string]execution.ActionReceipt, breaks, starts []time.Time) bool {
	p, n := receipts[prev.StepID], receipts[next.StepID]
	if prev.Interruption != nil || next.Interruption != nil || prev.Number+1 != next.Number || prev.Destination != next.From ||
		!settledStep(prev, p) || !settledStep(next, n) || !p.FinishedAt.Before(n.AcceptedAt) ||
		crossedBreak(breaks, p.AcceptedAt.Add(-time.Nanosecond), *n.FinishedAt) {
		return false
	}
	i := sort.Search(len(starts), func(i int) bool { return starts[i].After(p.AcceptedAt) })
	return i < len(starts) && starts[i].Equal(n.AcceptedAt)
}

func (y *LocalEntryYield) countVisibleExit(steps []exploration.Step, i int, receipts map[string]execution.ActionReceipt,
	semantics, activities map[string]string, seen map[string]bool, breaks, starts []time.Time) {
	if i+1 >= len(steps) {
		return
	}
	entry, exit := steps[i], steps[i+1]
	if exit.Action.Type != "tap" || exit.Action.Backtrack || exit.Action.Recovery || exit.Action.SpecialKind != "" ||
		!adjacentSettledSteps(entry, exit, receipts, breaks, starts) {
		return
	}
	parent, landing := semantics[entry.From], semantics[exit.Destination]
	exact := landing == parent
	if !exact && (activities[entry.Destination] == activities[entry.From] || activities[exit.Destination] != activities[entry.From] || !seen[landing]) {
		return
	}
	// The new format certifies that the tap qualified as safe navigation.
	// Legacy graphs can certify an executed replay, but cannot establish the
	// eligibility of an arbitrary labelled or unlabelled local tap.
	e := entry.VisibleExit
	if e == nil {
		if entry.WorkEvidence != "" || exit.KnownPathReplay == nil || !*exit.KnownPathReplay {
			return
		}
	} else if e.StepID != exit.StepID || e.ExactParent != exact {
		return
	}
	if exact {
		y.VisibleExactParentReturns++
	} else {
		y.VisibleSourceVariantReturns++
	}
	y.VisibleReturnWorkUnmeasured++
	if e == nil || e.ResultStepID == "" {
		return
	}
	for j := i + 2; j < len(steps); j++ {
		s := steps[j]
		if !adjacentSettledSteps(steps[j-1], s, receipts, breaks, starts) || s.KnownPathReplay == nil {
			return
		}
		if s.StepID == e.ResultStepID {
			switch {
			case e.Work == "new_page" && semantics[s.Destination] != "" && semantics[s.Destination] != semantics[s.From] && !seen[semantics[s.Destination]],
				!*s.KnownPathReplay && e.Work == exploration.WorkNewFrontier && s.WorkEvidence == e.Work:
				y.VisibleReturnsWithNewWork++
				if exact {
					y.VisibleExactParentWithNewWork++
				} else {
					y.VisibleSourceVariantWithNewWork++
				}
			case !*s.KnownPathReplay && e.Work == exploration.WorkRepeated && s.WorkEvidence == e.Work:
				y.VisibleReturnsWithRepeat++
			default:
				return
			}
			y.VisibleReturnWorkUnmeasured--
			return
		}
		if !*s.KnownPathReplay {
			return
		}
	}
}

func sampleParentReplay(pkg string, entry, hop exploration.Step, entered, replayed execution.ActionReceipt,
	semantics, activities map[string]string, breaks, inputStarts []time.Time) bool {
	landing := hop.ReplayLanding
	if landing == nil || (landing.Outcome != "matched" && landing.Outcome != "mismatched") || entry.Action.Type != "tap" ||
		entry.Action.Backtrack || entry.Action.Recovery || entry.Action.SpecialKind != "" || entry.Interruption != nil || hop.Interruption != nil ||
		entry.Number+1 != hop.Number || entry.Destination != hop.From || !settledStep(entry, entered) || !settledStep(hop, replayed) {
		return false
	}
	parent, child := semantics[entry.From], semantics[hop.From]
	if pkg == "" || parent == "" || child == "" || parent == child || landing.SourceSemantic != child || landing.ExpectedSemantic == "" ||
		landing.ActualSemantic == "" || landing.ActualSemantic != semantics[hop.Destination] ||
		!strings.HasPrefix(activities[entry.From], pkg+"/") || !strings.HasPrefix(activities[hop.From], pkg+"/") ||
		!strings.HasPrefix(activities[hop.Destination], pkg+"/") || !entered.FinishedAt.Before(replayed.AcceptedAt) ||
		crossedBreak(breaks, entered.AcceptedAt.Add(-time.Nanosecond), *replayed.FinishedAt) {
		return false
	}
	input := sort.Search(len(inputStarts), func(j int) bool { return inputStarts[j].After(entered.AcceptedAt) })
	return input < len(inputStarts) && inputStarts[input].Equal(replayed.AcceptedAt)
}

func localEntryYield(state exploration.State, steps []exploration.Step, receipts map[string]execution.ActionReceipt, semantics, activities map[string]string, breaks, inputStarts []time.Time) *LocalEntryYield {
	if state.Package == "" || len(steps) == 0 || len(semantics) == 0 || len(receipts) == 0 ||
		(state.RecoveryActions == nil && state.CompletedRelaunches == nil) ||
		(state.Steps != 0 && state.Steps != len(steps)) {
		return nil
	}
	target := state.Package + "/"
	firstExhaustion := make(map[[2]string]time.Time)
	exits := make(map[time.Time]exploration.RecoveryActionEvent)
	for _, e := range state.RecoveryActions {
		if e.Reason != "frontier_exhausted" || e.Branch != "escape_back" || e.Status != "executed" {
			continue
		}
		if e.Foreground != state.Package || !strings.HasPrefix(e.Activity, target) {
			continue
		}
		if e.RequestedAt.IsZero() || e.FinishedAt.Before(e.RequestedAt) || e.Semantic == "" {
			return nil
		}
		page := [2]string{e.Activity, e.Semantic}
		if first := firstExhaustion[page]; first.IsZero() || e.FinishedAt.Before(first) {
			firstExhaustion[page] = e.FinishedAt
		}
		exits[e.RequestedAt] = e
	}

	result := LocalEntryYield{RecordedSteps: len(steps)}
	hasSelectionEvidence := false
	seen := make(map[string]bool)
	for i, s := range steps {
		if r := receipts[s.StepID]; settledStep(s, r) {
			if from := semantics[s.From]; from != "" {
				seen[from] = true
			}
			if to := semantics[s.Destination]; to != "" {
				seen[to] = true
			}
		}
		hasSelectionEvidence = hasSelectionEvidence || s.KnownPathReplay != nil
		if s.Action.Type != "tap" || s.Action.Recovery || s.Action.Backtrack || s.Action.SpecialKind != "" ||
			s.Interruption != nil || s.ReplayLanding != nil || (s.KnownPathReplay != nil && *s.KnownPathReplay) {
			continue
		}
		r := receipts[s.StepID]
		from, to := semantics[s.From], semantics[s.Destination]
		if s.KnownPathReplay == nil || !settledStep(s, r) || from == "" || to == "" ||
			activities[s.From] == "" || activities[s.Destination] == "" {
			result.UnmeasuredTaps++
			continue
		}
		if from == to || !strings.HasPrefix(activities[s.From], target) || !strings.HasPrefix(activities[s.Destination], target) ||
			crossedBreak(breaks, r.AcceptedAt.Add(-time.Nanosecond), *r.FinishedAt) {
			continue
		}
		result.ObservedLocalEntries++
		result.countVisibleExit(steps, i, receipts, semantics, activities, seen, breaks, inputStarts)
		if first := firstExhaustion[[2]string{activities[s.Destination], to}]; !first.IsZero() && first.Before(r.AcceptedAt) {
			result.PreviouslyExhaustedReentries++
		}
		// The next input must observe the parent after exactly one recovery
		// command. Another accepted input, relaunch or BACK breaks attribution.
		input := sort.Search(len(inputStarts), func(j int) bool { return inputStarts[j].After(r.AcceptedAt) })
		var until time.Time
		if input < len(inputStarts) {
			until = inputStarts[input]
		} else if state.EndedAt != nil {
			until = *state.EndedAt
		}
		j := sort.Search(len(breaks), func(j int) bool { return breaks[j].After(*r.FinishedAt) })
		if j == len(breaks) || !breaks[j].Before(until) || (j+1 < len(breaks) && !breaks[j+1].After(until)) {
			continue
		}
		exit, ok := exits[breaks[j]]
		if !ok || exit.Activity != activities[s.Destination] || exit.Semantic != to || !exit.FinishedAt.Before(until) {
			continue
		}
		if i+1 == len(steps) || steps[i+1].Number != s.Number+1 {
			result.UnobservedReturnLandings++
			continue
		}
		next := steps[i+1]
		nextReceipt := receipts[next.StepID]
		if !until.Equal(nextReceipt.AcceptedAt) || nextReceipt.SourceFingerprint != next.From || nextReceipt.Status != execution.ReceiptExecuted ||
			activities[next.From] == "" || semantics[next.From] == "" {
			result.UnobservedReturnLandings++
			continue
		}
		if activities[next.From] == activities[s.From] && semantics[next.From] == from {
			result.ConfirmedExhaustedReturns++
		}
	}
	if !hasSelectionEvidence {
		return nil
	}
	result.ReentriesPer1000Steps = 1000 * float64(result.PreviouslyExhaustedReentries) / float64(result.RecordedSteps)
	result.ReturnsPer1000Steps = 1000 * float64(result.ConfirmedExhaustedReturns) / float64(result.RecordedSteps)
	return &result
}
