package evaluation

import (
	"sort"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

type qualityMeasure struct {
	value            *float64
	higherIsBetter   bool
	requiresSameTime bool
	partialEvidence  bool
}

// qualityDeltas preserves known observations even when the research conditions differ.
func qualityDeltas(baseline, candidate RunReport) []MetricDelta {
	left, right := qualityMeasures(baseline), qualityMeasures(candidate)
	keys := make([]string, 0, len(left)+len(right))
	for key := range left {
		keys = append(keys, key)
	}
	for key := range right {
		if _, exists := left[key]; !exists {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	sameRunConditions := matchingQualityRuns(baseline, candidate) && semanticStartStatus(baseline, candidate) != "differs"
	validWindows, sameWindow := comparisonWindows(baseline, candidate)
	result := make([]MetricDelta, 0, len(keys))
	for _, key := range keys {
		a, exists := left[key]
		b := right[key]
		measure := b
		if exists {
			measure = a
		}
		d := delta(key, a.value, b.value, measure.higherIsBetter)
		if !sameRunConditions || !validWindows || a.partialEvidence || b.partialEvidence || (measure.requiresSameTime && !sameWindow) {
			d.Comparable, d.Delta = false, nil
		}
		result = append(result, d)
	}
	return result
}

func matchingQualityRuns(baseline, candidate RunReport) bool {
	return baseline.Scenario != "" && baseline.Scenario == candidate.Scenario &&
		baseline.Package != "" && baseline.Package == candidate.Package && baseline.Seed == candidate.Seed &&
		baseline.ConfigDigest != "" && baseline.ConfigDigest == candidate.ConfigDigest &&
		baseline.Engine != "" && baseline.Engine == candidate.Engine &&
		(baseline.GoQuality == nil) == (candidate.GoQuality == nil) &&
		(baseline.RunnerQuality == nil) == (candidate.RunnerQuality == nil) &&
		baseline.Completed && candidate.Completed && !baseline.executionFailed() && !candidate.executionFailed() &&
		baseline.Error == "" && candidate.Error == "" && !differentObservedStarts(baseline, candidate)
}

func comparisonWindows(baseline, candidate RunReport) (bool, bool) {
	validWindows := baseline.DurationMillis != nil && candidate.DurationMillis != nil &&
		*baseline.DurationMillis > 0 && *candidate.DurationMillis > 0
	sameWindow := validWindows && *baseline.DurationMillis == *candidate.DurationMillis
	if validWindows && baseline.BudgetMillis > 0 && baseline.BudgetMillis == candidate.BudgetMillis {
		// The last device observation can finish just after the duration deadline.
		slop := min(baseline.BudgetMillis/100, int64(5000))
		inWindow := func(d int64) bool { return d >= baseline.BudgetMillis && d <= baseline.BudgetMillis+slop }
		sameWindow = sameWindow || (inWindow(*baseline.DurationMillis) && inWindow(*candidate.DurationMillis))
	}
	return validWindows, sameWindow
}

func qualityMeasures(report RunReport) map[string]qualityMeasure {
	values := make(map[string]qualityMeasure)
	add := func(key string, value *float64, higher, sameTime bool) {
		if value != nil {
			values[key] = qualityMeasure{value: value, higherIsBetter: higher, requiresSameTime: sameTime}
		}
	}
	addRelaunch := func(prefix string, y *RelaunchYield) {
		if y == nil || y.FullWindows == 0 {
			return
		}
		n := float64(y.FullWindows)
		states, edges, empty := float64(y.NewStates)/n, float64(y.NewTransitions)/n, float64(y.ZeroYieldWindows)/n
		add(prefix+"NewStatesPerRelaunchWindow", &states, true, false)
		add(prefix+"NewTransitionsPerRelaunchWindow", &edges, true, false)
		add(prefix+"ZeroYieldRelaunchRate", &empty, false, false)
	}
	addNavigation := func(prefix string, q *execution.NavigationQuality) {
		if q == nil {
			return
		}
		add(prefix+"ImmediateReturnRate", q.ImmediateReturnRate, false, false)
		add(prefix+"DistinctChildActions", intFloat(&q.DistinctChildActions), true, true)
		if p := q.SameActivityPages; p != nil {
			add(prefix+"SameActivityPageImmediateReturnRate", p.ImmediateReturnRate, false, false)
			add(prefix+"SameActivityPageObservedNextActions", intFloat(&p.ObservedNextActions), true, true)
			add(prefix+"SameActivityPageImmediateReturns", intFloat(&p.ImmediateReturns), false, true)
			add(prefix+"SameActivityPageReturnsAfterNewChildAction", intFloat(&p.ReturnsAfterNewChildAction), true, true)
		}
	}
	add("targetWindowMisses", intFloat(report.Metrics.TargetWindowMisses), false, true)
	add("targetWindowRecoveries", intFloat(report.Metrics.TargetWindowRecoveries), true, true)
	add("targetWindowRecoveryMillis", int64Float(report.Metrics.TargetWindowRecoveryMillis), false, true)
	add("completedRelaunches", intFloat(report.Metrics.CompletedRelaunches), false, true)
	if g := report.GoQuality; g != nil {
		if w := g.ReplayTargetWork; w != nil {
			for group, metric := range map[string]string{
				"parent_activity": "goParentActivityPlannedNewActionsPer100ReplayHops",
				"semantic":        "goSemanticPlannedNewActionsPer100ReplayHops",
			} {
				sample := w.ByPrediction[group]
				if sample == nil || sample.ReplayHops == 0 {
					continue
				}
				rate := 100 * float64(sample.PlannedNewAction) / float64(sample.ReplayHops)
				partial := sample.LandingUnmeasured > 0 || sample.NextUnmeasured > 0 || sample.PlannedUnknownHistory > 0
				if unknown := w.ByPrediction["unknown"]; unknown != nil && unknown.ReplayHops > 0 {
					partial = true
				}
				values[metric] = qualityMeasure{value: &rate, higherIsBetter: true, partialEvidence: partial}
			}
		}
		if w := g.ReplayTargetWork; w != nil && w.ObservedNextActions > 0 {
			partial := w.LandingUnmeasured > 0 || w.NextUnmeasured > 0
			if w.PlannedActionRate != nil {
				values["goReplayPlannedActionRate"] = qualityMeasure{value: w.PlannedActionRate, higherIsBetter: true, partialEvidence: partial}
			}
			if w.PlannedOrOtherNewActionRate != nil && w.UnknownActionHistory == 0 {
				values["goReplayPlannedOrOtherNewActionRate"] = qualityMeasure{value: w.PlannedOrOtherNewActionRate, higherIsBetter: true, partialEvidence: partial}
			}
			if w.NewActionRate != nil {
				values["goReplayNewActionRate"] = qualityMeasure{value: w.NewActionRate, higherIsBetter: true, partialEvidence: partial}
			}
		}
		if p := g.ParentReplay; p != nil && p.ActualParentReturns > 0 {
			rate := float64(p.CorrectParentPredictions) / float64(p.ActualParentReturns)
			add("goObservedParentReturnPredictionRate", &rate, true, false)
		}
		if y := g.LocalEntryYield; y != nil && y.RecordedSteps > 0 {
			values["goPreviouslyExhaustedReentriesPer1000Steps"] = qualityMeasure{value: &y.ReentriesPer1000Steps, partialEvidence: y.UnmeasuredTaps > 0}
			values["goConfirmedExhaustedReturnsPer1000Steps"] = qualityMeasure{value: &y.ReturnsPer1000Steps, partialEvidence: y.UnmeasuredTaps > 0 || y.UnobservedReturnLandings > 0}
		}
		if endpoints := g.ReplayEndpoints; endpoints != nil && endpoints.Observed > 0 {
			n := float64(endpoints.Observed)
			semanticRate, fingerprintRate := float64(endpoints.SameSemantic)/n, float64(endpoints.SameFingerprint)/n
			partial := endpoints.IncompleteEvidence > 0
			values["goReplaySameSemanticRate"] = qualityMeasure{value: &semanticRate, partialEvidence: partial, requiresSameTime: true}
			values["goReplaySameFingerprintRate"] = qualityMeasure{value: &fingerprintRate, partialEvidence: partial, requiresSameTime: true}
		}
		if l := g.ReplayLandings; l != nil && l.Matched+l.Mismatched > 0 && l.Unmeasured == 0 {
			rate := float64(l.Matched) / float64(l.Matched+l.Mismatched)
			add("goDirectReplayLandingMatchRate", &rate, true, false)
		}
		if l := g.ReplayLandings; l != nil && l.ActivityMatched+l.ActivityMismatched > 0 && l.Unmeasured == 0 {
			rate := float64(l.ActivityMatched) / float64(l.ActivityMatched+l.ActivityMismatched)
			add("goActivityReplayLandingMatchRate", &rate, true, false)
		}
		addRelaunch("go", g.RelaunchYield)
		addNavigation("go", g.Navigation)
		add("goNewTransitionsPer100Actions", g.NewTransitionsPer100Actions, true, false)
		add("goSemanticStateCount", intFloat(g.SemanticStates), true, true)
		add("goSemanticTransitionCount", intFloat(g.UniqueSemanticTransitions), true, true)
		add("goMaxShortestPathDepthEdges", intFloat(g.MaxShortestPathDepth), true, true)
		add("goActionsPerMinute", g.ActionsPerMinute, true, false)
		add("goSemanticStatesPerMinute", g.NewStatesPerMinute, true, false)
		add("goEffectiveActionRatio", g.EffectiveActionRate, true, false)
		add("goLongestNoActionMillis", int64Float(g.LongestNoActionMillis), false, true)
	}
	if r := report.RunnerQuality; r != nil {
		if c := r.Continuity; c != nil {
			add("runnerTerminalActionGapMillis", int64Float(c.TerminalActionGapMillis), false, true)
			add("runnerMaxConsecutiveRelaunches", intFloat(&c.MaxConsecutiveRelaunches), false, true)
			add("runnerInterruptedRelaunchWindows", intFloat(&c.InterruptedWindows), false, true)
			add("runnerNoActionRelaunchIntervals", intFloat(&c.NoActionRelaunchIntervals), false, true)
		}
		addRelaunch("runner", r.RelaunchYield)
		addNavigation("runner", r.Navigation)
		add("runnerNewTransitionsPer100Actions", r.NewTransitionsPer100Actions, true, false)
		add("runnerActionsPerMinute", r.ActionsPerMinute, true, false)
		add("runnerScenesPerMinute", r.StatesPerMinute, true, false)
		add("runnerSceneCount", intFloat(&r.States), true, true)
		add("runnerTransitionCount", intFloat(&r.Edges), true, true)
		add("runnerScrollProgressCount", intFloat(&r.ScrollProgress), true, true)
		add("runnerScrollStallCount", intFloat(&r.ScrollStalls), false, true)
		add("runnerRelaunchRequestCount", intFloat(&r.RelaunchRequests), false, true)
		if c := r.Diagnostics.Observed; c != nil {
			for name, count := range map[string]int{
				"runnerCrashCount": c.Crashes, "runnerNativeCrashCount": c.NativeCrashes,
				"runnerANRCount": c.ANRs, "runnerAbnormalExitCount": c.AbnormalExits,
			} {
				values[name] = qualityMeasure{value: intFloat(&count), requiresSameTime: true, partialEvidence: r.Diagnostics.Observability != "complete"}
			}
		}
	}
	if h := report.Health; h != nil {
		add("hierarchyCaptureSuccessRatio", h.SuccessRate, true, false)
		add("hierarchyFallbacksPerSuccess", h.FallbacksPerSuccess, false, false)
		add("hierarchyHTTP503Count", int64Float(h.Totals.HTTP503), false, true)
		if p := h.LongestStepAndStatePlateau; p != nil {
			add("hierarchyLongestStepAndStatePlateauMillis", int64Float(&p.DurationMillis), false, true)
		}
	}
	return values
}

func int64Float(value *int64) *float64 {
	if value == nil {
		return nil
	}
	f := float64(*value)
	return &f
}
