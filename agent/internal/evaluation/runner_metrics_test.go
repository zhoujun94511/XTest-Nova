package evaluation

import (
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

func TestCalculateRunnerMetrics(t *testing.T) {
	start := time.Unix(100, 0)
	end := start.Add(2 * time.Minute)
	state := runner.State{
		StartedAt: &start, EndedAt: &end, Events: 30,
		Exploration: runner.ExplorationMetrics{
			RelaunchYield: &RelaunchYield{FullWindows: 1, NewTransitions: 2},
			States: 12, Edges: 14, Taps: 8, LongClicks: 2, Scrolls: 5, Inputs: 3, Backtracks: 2,
			ScrollAttempts: 5, ScrollProgress: 3, ScrollStalls: 1, RelaunchRequests: 2, FallbackActions: 5, CoordinateActions: 3,
		},
	}
	got := CalculateRunnerMetrics(runner.RunConfig{Package: "com.example", DurationSeconds: 600}, state)
	if got.RelaunchYield == nil || got.RelaunchYield.NewTransitions != 2 || got.RelaunchYield.FullWindows != 1 {
		t.Fatalf("missing relaunch observations: %+v", got.RelaunchYield)
	}
	if got.Package != "com.example" || got.Actions != 30 || got.States != 12 || got.Edges != 14 || got.ActionsPerMinute == nil || *got.ActionsPerMinute != 15 || got.StatesPerMinute == nil || *got.StatesPerMinute != 6 {
		t.Fatalf("incorrect run rates: %+v", got)
	}
	if got.ActionTypes["longClick"] != 2 || got.ActionTypes["coordinate"] != 3 || got.FallbackAttempts != 5 || got.ScrollAttempts != 5 || got.ScrollProgress != 3 || got.ScrollStalls != 1 || got.Backtracks != 2 || got.RelaunchRequests != 2 {
		t.Fatalf("incorrect action counters: %+v", got)
	}
	state.EndedAt = nil
	if m := CalculateRunnerMetrics(runner.RunConfig{DurationSeconds: 600}, state); m.ActionsPerMinute != nil || m.StatesPerMinute != nil {
		t.Fatalf("rates reported without an observed interval: %+v", m)
	}
	state.Running, state.LastEventAt = true, &end
	if m := CalculateRunnerMetrics(runner.RunConfig{}, state); m.ActionsPerMinute == nil || *m.ActionsPerMinute != 15 {
		t.Fatalf("active observation interval missing: %+v", m)
	}
}

func TestRunnerIncidentObservability(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		state        runner.State
		want         *RunnerIncidentCounts
	}{
		{"unobserved", "unavailable", runner.State{}, nil},
		{"partial zero", "partial", runner.State{DiagnosticsAvailable: true}, &RunnerIncidentCounts{}},
		{"older positive evidence", "partial", runner.State{ANRCount: 1}, &RunnerIncidentCounts{ANRs: 1}},
		{"truncated incidents", "partial", runner.State{DiagnosticsAvailable: true, DiagnosticsComplete: true, IncidentLogTruncated: true, CrashCount: 3}, &RunnerIncidentCounts{Crashes: 3}},
		{"complete incident sources", "complete", runner.State{DiagnosticsAvailable: true, DiagnosticsComplete: true, GeneralLogTruncated: true, NativeCrashCount: 2, AbnormalExitCount: 4}, &RunnerIncidentCounts{NativeCrashes: 2, AbnormalExits: 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := CalculateRunnerMetrics(runner.RunConfig{}, tc.state).Diagnostics
			if got.Observability != tc.status || (got.Observed == nil) != (tc.want == nil) || (got.Observed != nil && *got.Observed != *tc.want) {
				t.Fatalf("observability=%s, counts=%+v", got.Observability, got.Observed)
			}
		})
	}
}
