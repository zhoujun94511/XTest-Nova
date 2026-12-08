package evaluation

import (
	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

// RunnerMetrics summarizes observations from a Java Runner session.
type RunnerMetrics struct {
	EventTiming                 *runner.EventTiming          `json:"eventTiming,omitempty"`
	Continuity                  *runner.Continuity           `json:"continuity,omitempty"`
	Progress                    *execution.ProgressSeries    `json:"progress,omitempty"`
	RelaunchYield               *RelaunchYield               `json:"relaunchYield,omitempty"`
	Navigation                  *execution.NavigationQuality `json:"navigation,omitempty"`
	NewTransitionsPer100Actions *float64                     `json:"newTransitionsPer100Actions,omitempty"`
	Package                     string                       `json:"package,omitempty"`
	Actions                     int64                        `json:"actions"`
	States                      int                          `json:"states"`
	Edges                       int                          `json:"edges"`
	ActionsPerMinute            *float64                     `json:"actionsPerMinute,omitempty"`
	StatesPerMinute             *float64                     `json:"statesPerMinute,omitempty"`
	ActionTypes                 map[string]int               `json:"actionTypes"`
	ScrollAttempts              int                          `json:"scrollAttempts"`
	ScrollProgress              int                          `json:"scrollProgress"`
	ScrollStalls                int                          `json:"scrollStalls"`
	Backtracks                  int                          `json:"backtracks"`
	RelaunchRequests            int                          `json:"relaunchRequests"`
	FallbackAttempts            int                          `json:"fallbackAttempts"`
	Diagnostics                 RunnerDiagnostics            `json:"diagnostics"`
	ActivityCoverage            *RunnerActivityCoverage      `json:"activityCoverage,omitempty"`
}

// RunnerActivityCoverage uses the persisted activity_coverage.json fields.
type RunnerActivityCoverage = runner.ActivityCoverage

// Partial diagnostics report only observed occurrences. Missing diagnostics omit the counts.
type RunnerDiagnostics struct {
	Observability string                `json:"observability"`
	Observed      *RunnerIncidentCounts `json:"observed,omitempty"`
}

type RunnerIncidentCounts struct {
	DistinctJavaCrashes *int `json:"distinctJavaCrashes,omitempty"`
	Crashes             int  `json:"crashes"`
	ANRs                int  `json:"anrs"`
	NativeCrashes       int  `json:"nativeCrashes"`
	AbnormalExits       int  `json:"abnormalExits"`
}

func CalculateRunnerMetrics(config runner.RunConfig, state runner.State) RunnerMetrics {
	m := state.Exploration
	metrics := RunnerMetrics{
		Continuity:    m.Continuity,
		Progress:      m.Progress,
		RelaunchYield: m.RelaunchYield,
		Navigation:    m.Navigation,
		Package:       config.Package, Actions: state.Events, States: m.States, Edges: m.Edges,
		// fallback_action is emitted before deciding whether to dispatch an input.
		ActivityCoverage: state.Coverage, ActionTypes: map[string]int{
			"tap": m.Taps, "longClick": m.LongClicks, "scroll": m.Scrolls,
			"input": m.Inputs, "backtrack": m.Backtracks, "coordinate": m.CoordinateActions,
		},
		ScrollAttempts: m.ScrollAttempts, ScrollProgress: m.ScrollProgress, ScrollStalls: m.ScrollStalls,
		Backtracks: m.Backtracks, RelaunchRequests: m.RelaunchRequests, FallbackAttempts: m.FallbackActions,
		Diagnostics: RunnerDiagnostics{Observability: "unavailable"},
	}
	if metrics.Package == "" {
		metrics.Package = state.Package
	}
	if pair := m.EventTiming; pair != nil && state.RequestID != "" && pair.RequestID == state.RequestID &&
		(config.RequestID == "" || config.RequestID == pair.RequestID) && pair.Package == metrics.Package && pair.Package == state.Package {
		metrics.EventTiming = pair
	}
	if m.ObservedSemanticTransitions != nil && state.Events > 0 {
		rate := 100 * float64(*m.ObservedSemanticTransitions) / float64(state.Events)
		metrics.NewTransitionsPer100Actions = &rate
	}
	end := state.EndedAt
	if end == nil && state.Running {
		end = state.LastEventAt
	}
	if start := state.StartedAt; start != nil && end != nil && end.After(*start) {
		minutes := end.Sub(*start).Minutes()
		actionsRate := float64(state.Events) / minutes
		statesRate := float64(m.States) / minutes
		metrics.ActionsPerMinute, metrics.StatesPerMinute = &actionsRate, &statesRate
	}
	// Older manifests can contain positive incident counts without collection flags.
	if state.DiagnosticsAvailable || state.CrashCount > 0 || state.ANRCount > 0 || state.NativeCrashCount > 0 || state.AbnormalExitCount > 0 {
		metrics.Diagnostics.Observability = "partial"
		if state.DiagnosticsAvailable && state.DiagnosticsComplete && !state.IncidentLogTruncated {
			metrics.Diagnostics.Observability = "complete"
		}
		metrics.Diagnostics.Observed = &RunnerIncidentCounts{
			DistinctJavaCrashes: state.DistinctJavaCrashes,
			Crashes:             state.CrashCount, ANRs: state.ANRCount,
			NativeCrashes: state.NativeCrashCount, AbnormalExits: state.AbnormalExitCount,
		}
	}
	return metrics
}
