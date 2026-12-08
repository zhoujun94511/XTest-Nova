package evaluation

import (
	"strings"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

func TestRunnerContinuityIndependentOfSessionAndTarget(t *testing.T) {
	state := runner.State{StopReason: "completed"}
	state.Exploration.Continuity = &runner.Continuity{Status: "failed", Reason: "relaunch_loop_without_ordinary_action"}
	report := FromRunner("trial", "", runner.RunConfig{}, state)
	if !report.Completed || report.Verdict.Status != VerdictNotTested || Compare(report, report, 0).Verdict != "fail" {
		t.Fatal(report)
	}
	state.StopReason = "graph_exhausted"
	if FromRunner("trial", "", runner.RunConfig{}, state).Completed {
		t.Fatal("legacy unverified exhaustion counted as complete")
	}
	state.Exploration.Continuity = &runner.Continuity{Status: "passed", FrontierVerified: true}
	if !FromRunner("trial", "", runner.RunConfig{}, state).Completed {
		t.Fatal("verified frontier stop lost")
	}
}

func TestReplayCountsKeepHistoricalExpectationsUnknown(t *testing.T) {
	known := true
	steps := []exploration.Step{
		{KnownPathReplay: &known},
		{ReplayLanding: &exploration.ReplayLanding{Outcome: "mismatched", SourceSemantic: "a", ActualSemantic: "a"}},
		{ReplayLanding: &exploration.ReplayLanding{Outcome: "interrupted"}},
		{ReplayLanding: &exploration.ReplayLanding{Outcome: "matched"}},
	}
	r := CalculateGoMetrics(exploration.State{}, exploration.Graph{}, steps, nil)
	if r.ReplayLandings == nil || *r.ReplayLandings != (ReplayLandingCounts{Matched: 1, Mismatched: 1, Stayed: 1, Interrupted: 1, Unmeasured: 1}) {
		t.Fatal(r.ReplayLandings)
	}
}

func TestGoStopDetailAndLegacyComparison(t *testing.T) {
	start := time.Unix(100, 0)
	end := start.Add(time.Minute)
	const detail = "no actionable route resumed after leaving the blocked picker source"
	state := exploration.State{StartedAt: &start, EndedAt: &end, StopReason: "frontier_exhausted", Error: detail}
	r := FromNova("trial", "", state, exploration.Graph{}, nil)
	if !r.Completed || r.Error != "" || r.Outcome.Engine != "no_error_observed" || r.Outcome.SessionDetail != detail {
		t.Fatalf("frontier stop: %+v error=%s", r.Outcome, r.Error)
	}
	legacy := r
	legacy.Completed, legacy.Outcome, legacy.Error = false, nil, detail
	if Compare(legacy, r, 0).Verdict != "pass" || Compare(r, legacy, 0).Verdict != "pass" || !NormalizeForGolden(legacy).Completed {
		t.Fatal("legacy stop detail made a complete run incomparable")
	}
	state.StopReason, state.Error = "policy_required", "consent requires an explicit policy"
	policy := FromNova("trial", "", state, exploration.Graph{}, nil)
	if policy.Completed || policy.Outcome.Engine != "no_error_observed" || policy.Outcome.Session != "ended_early" || policy.Outcome.SessionDetail != state.Error {
		t.Fatalf("policy stop: %+v", policy.Outcome)
	}
	if got := Compare(policy, r, 0); got.Verdict != "blocked" || strings.Contains(strings.Join(got.Reasons, " "), "engine failed") {
		t.Fatal(got)
	}
	state.Error += "; persist exploration: write failed"
	persist := FromNova("trial", "", state, exploration.Graph{}, nil)
	if persist.Outcome.Engine != "execution_error" || persist.Error != "persist exploration: write failed" || persist.Outcome.SessionDetail != policy.Outcome.SessionDetail {
		t.Fatalf("could not distinguish finalization error: %+v, %s", persist.Outcome, persist.Error)
	}
	baseCoverage, candidateCoverage := 85.0, 25.0
	persist.Metrics.ActivityCoverage, r.Metrics.ActivityCoverage = &baseCoverage, &candidateCoverage
	if got := Compare(persist, r, 0); got.Verdict != "blocked" {
		t.Fatal(got)
	}
}

func TestCompletedRunWithTargetIncidentIsComparable(t *testing.T) {
	start := time.Unix(100, 0)
	end := start.Add(time.Minute + time.Second)
	incidents := &runner.IncidentSummary{Available: true, CrashCount: 2}
	r := FromNova("trial", "", exploration.State{Package: "app", Seed: 1, ConfigDigest: "digest", DurationSeconds: 60, StartedAt: &start, EndedAt: &end,
		StopReason: "duration_elapsed", Incidents: incidents}, exploration.Graph{}, []exploration.Step{})
	if !r.Completed || !r.Crashed || r.Outcome.Target != "incident_observed" || r.Outcome.Engine != "no_error_observed" || r.Verdict.Status != VerdictFailed {
		t.Fatalf("outcome = %+v, verdict = %+v", r.Outcome, r.Verdict)
	}
	other := r
	r.GoQuality.SemanticStates = intPtr(5)
	millis := int64(60100)
	r.DurationMillis = &millis
	millis2 := int64(60250)
	other.DurationMillis = &millis2
	d := Compare(r, other, 0)
	if d.Verdict != "fail" {
		t.Fatal(d)
	}
	for _, m := range d.Metrics {
		if m.Name == "goSemanticStateCount" && m.Comparable && m.Delta != nil {
			return
		}
	}
	t.Fatalf("complete target-incident run lost its comparable exploration measurements: %+v", d)
}

func TestRunnerOutcomeIndependentOfDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		s                       runner.State
		session, target, engine string
	}{
		{runner.State{ExecutionStopReason: "completed", StopReason: "app_crash", CrashCount: 2}, "completed", "incident_observed", "no_error_observed"},
		{runner.State{StopReason: "app_crash", CrashCount: 2}, "unknown", "incident_observed", "unknown"},
		{runner.State{ExecutionStopReason: "unexpected_exit", ExitCode: 1, CrashCount: 1}, "ended_early", "incident_observed", "execution_error"},
		{runner.State{StopReason: "completed", DiagnosticsAvailable: true}, "completed", "none_observed", "no_error_observed"},
		{runner.State{StopReason: "screen_off"}, "ended_early", "unknown", "no_error_observed"},
		{runner.State{Running: true}, "active", "unknown", "no_error_observed"},
	} {
		r := FromRunner("trial", "", runner.RunConfig{}, tc.s)
		if r.Outcome.Session != tc.session || r.Outcome.Target != tc.target || r.Outcome.Engine != tc.engine || r.Completed != (tc.session == "completed") {
			t.Fatalf("%+v produced %+v", tc.s, r.Outcome)
		}
	}
}

func TestCompletedRunnerReportUsesEvidenceCheckpoint(t *testing.T) {
	start := time.Unix(100, 0)
	end := start.Add(time.Minute)
	report := FromRunner("trial", "", runner.RunConfig{Package: "com.example.app"}, runner.State{
		Package: "com.example.app", StartedAt: &start, EndedAt: &end, StopReason: "completed",
		EvidenceIndexPath: "/sdcard/xtest-nova/evidence.json",
	})
	if report.Verdict.Status != VerdictPassed || len(report.Verdict.Checkpoints) != 1 || report.Verdict.Checkpoints[0].ID != "run_completed" {
		t.Fatalf("report verdict = %+v", report.Verdict)
	}
}

func TestRunnerFinalEvidenceWriteErrors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		failures []string
		crashes  int
		want     VerdictStatus
		refs     int
	}{
		{"legacy manifest", nil, 0, VerdictPassed, 2},
		{"manifest failed", []string{"manifest: disk full"}, 0, VerdictNotTested, 1},
		{"index failed", []string{"evidence index: disk full"}, 0, VerdictNotTested, 2},
		{"both failed", []string{"manifest: disk full", "evidence index: disk full"}, 0, VerdictNotTested, 1},
		{"optional picture failed", []string{"start screenshot: capture failed"}, 0, VerdictPassed, 2},
		{"crash and archive error", []string{"manifest: disk full"}, 1, VerdictFailed, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := runner.State{StopReason: "completed", ManifestPath: "run.json", Screenshots: []string{"start.png"}, ArtifactErrors: tc.failures, CrashCount: tc.crashes}
			got := FromRunner("trial", "", runner.RunConfig{}, s)
			if !got.Completed || got.Verdict.Status != tc.want || len(got.Evidence) != tc.refs {
				t.Fatalf("outcome = %+v, verdict = %+v, evidence = %+v", got.Outcome, got.Verdict, got.Evidence)
			}
		})
	}
}
