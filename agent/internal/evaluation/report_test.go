package evaluation

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

func TestArchivedRecoveryEvidenceInEvaluation(t *testing.T) {
	const fixture = `{"relaunches":[{"reason":"off_target","activity":"other/.Home","status":"observed","newSemanticEdges":2,"maxNoActionMillis":13000}],"recoveryActions":[{"reason":"off_target","branch":"home_resume","status":"executed","activity":"other/.Home"}]}`
	var state exploration.State
	if err := json.Unmarshal([]byte(fixture), &state); err != nil {
		t.Fatal(err)
	}
	report := FromNova("scenario", "test", state, exploration.Graph{}, nil)
	if len(report.Relaunches) != 1 || report.Relaunches[0].NewSemanticEdges != 2 || report.Relaunches[0].MaxNoActionMillis != 13000 ||
		len(report.RecoveryActions) != 1 || report.RecoveryActions[0].Reason != "off_target" || report.RecoveryActions[0].Activity != "other/.Home" {
		t.Fatalf("%+v", report)
	}
	old := FromNova("scenario", "old", exploration.State{}, exploration.Graph{}, nil)
	if old.Relaunches != nil || old.RecoveryActions != nil {
		t.Fatal("fabricated legacy evidence")
	}
}

func TestParseNexusLogKeepsCoverageAndDiscoverySemanticsSeparate(t *testing.T) {
	report := ParseNexusLog("random hit motion 1\nscroll activity=A\nactivity coverage exact=29.411764% covered=5/17\nscene states discovered=59 (discovery count, not a denominator-based percentage)\n// Monkey finished", NexusOptions{Scenario: "historical", Package: "com.example"})
	if !report.Completed || report.Metrics.ActivityCovered == nil || *report.Metrics.ActivityCovered != 5 || report.Metrics.ActivityTotal == nil || *report.Metrics.ActivityTotal != 17 || report.Metrics.StatesDiscovered == nil || *report.Metrics.StatesDiscovered != 59 {
		t.Fatalf("report = %#v", report)
	}
}

func TestGoExplorationCompletionRequiresNaturalEnd(t *testing.T) {
	start := time.Unix(100, 0)
	end := start.Add(time.Minute)
	base := RunReport{Engine: "nova", Completed: true, StopReason: "duration_elapsed"}
	for _, reason := range []string{"duration_elapsed", "frontier_exhausted", "dependency_blocked", "stopped", "screen_off", "low_battery", ""} {
		state := exploration.State{StartedAt: &start, EndedAt: &end, StopReason: reason}
		report := FromNova("", "", state, exploration.Graph{}, nil)
		wantComplete := reason == "duration_elapsed" || reason == "frontier_exhausted"
		if report.Completed != wantComplete {
			t.Fatalf("reason %q completed=%t", reason, report.Completed)
		}
		report.Completed = true // an archived report generated before the completion fix
		if NormalizeForGolden(report).Completed != wantComplete {
			t.Fatalf("archived reason %q normalized incorrectly", reason)
		}
		if got := Compare(base, report, 0); (got.Verdict == "pass") != wantComplete {
			t.Fatalf("reason %q comparison=%s", reason, got.Verdict)
		}
		if !wantComplete && Compare(report, base, 0).Verdict != "blocked" {
			t.Fatalf("interrupted baseline %q allowed comparison", reason)
		}
	}
}

func TestRunnerCompletionSurvivesComparisonAndGolden(t *testing.T) {
	for _, quality := range []*RunnerMetrics{nil, {}} {
		r := RunReport{Engine: "nova", RunnerQuality: quality, Completed: true, StopReason: "completed"}
		if !NormalizeForGolden(r).Completed || Compare(r, r, 0).Verdict != "pass" {
			t.Fatalf("successful Runner report rejected: %+v", r)
		}
		r.StopReason = "stopped"
		if NormalizeForGolden(r).Completed || Compare(r, r, 0).Verdict != "blocked" {
			t.Fatal("stopped Runner report passed")
		}
		r.Crashed, r.StopReason = true, "completed"
		if NormalizeForGolden(r).Completed || Compare(r, r, 0).Verdict != "fail" {
			t.Fatal("crashed Runner report passed")
		}
	}
}

func TestDependencyReportIncludesUnusedBudgetAndPartialOutcome(t *testing.T) {
	start := time.Unix(100, 0)
	end := start.Add(20 * time.Second)
	state := exploration.State{StartedAt: &start, EndedAt: &end, StopReason: "dependency_blocked",
		LastDependency: &exploration.DependencyEvent{Outcome: "dependency_blocked", RemainingMillis: 40000, RetryCount: 2, EscapeStep: 3}}
	report := FromNova("blocked-dependency", "", state, exploration.Graph{}, nil)
	if report.Completed || report.Crashed || report.Error != "" || report.LastDependency == nil || report.LastDependency.RemainingMillis != 40000 {
		t.Fatalf("dependency report = %+v", report)
	}
}

func TestParseNexusLogDetectsStartupSecurityException(t *testing.T) {
	report := ParseNexusLog("java.lang.SecurityException: calling package mismatch\n\tat android.os.Parcel.readException", NexusOptions{Package: "com.example"})
	if !report.Crashed || report.Completed || report.StopReason != "engine_crash" || report.Error == "" {
		t.Fatalf("report=%#v", report)
	}
}

func TestNormalizeForGoldenExcludesRuntimeOnlyFields(t *testing.T) {
	firstTime := time.Unix(1, 0).UTC()
	secondTime := time.Unix(2, 0).UTC()
	first := RunReport{SchemaVersion: SchemaVersion, Engine: "nova", Scenario: "same", Package: "com.example", Seed: 7, StartedAt: &firstTime, Evidence: []string{"C:/temp/a"}, Completed: true}
	second := first
	second.StartedAt = &secondTime
	second.Evidence = []string{"D:/other/b"}
	if !reflect.DeepEqual(NormalizeForGolden(first), NormalizeForGolden(second)) {
		t.Fatal("runtime timestamps or evidence paths changed the golden report")
	}
}

func TestCompareRejectsMismatchedRunIdentity(t *testing.T) {
	result := Compare(
		RunReport{Scenario: "one", Package: "com.example", Seed: 1},
		RunReport{Scenario: "two", Package: "com.example", Seed: 1, Completed: true}, 0,
	)
	if result.Verdict != "fail" {
		t.Fatalf("comparison = %#v", result)
	}
}

func TestCompareMarksCoverageRegressionForReview(t *testing.T) {
	baseCoverage, candidateCoverage := 30.0, 25.0
	duration := int64(60000)
	result := Compare(RunReport{DurationMillis: &duration, Metrics: Metrics{ActivityCoverage: &baseCoverage, ActivityTotal: intPtr(20)}}, RunReport{DurationMillis: &duration, Completed: true, Metrics: Metrics{ActivityCoverage: &candidateCoverage, ActivityTotal: intPtr(20)}}, 1)
	if result.Verdict != "needs-review" {
		t.Fatalf("comparison = %#v", result)
	}
}

func TestCompareBlocksWhenBaselineEngineCrashes(t *testing.T) {
	result := Compare(
		RunReport{Scenario: "same", Package: "com.example", Seed: 7, Crashed: true, Error: "startup failed"},
		RunReport{Scenario: "same", Package: "com.example", Seed: 7, Completed: true}, 0,
	)
	if result.Verdict != "blocked" {
		t.Fatalf("comparison = %#v", result)
	}
	for _, metric := range result.Metrics {
		if metric.Comparable || metric.Delta != nil {
			t.Fatalf("failed baseline metric must not be comparable: %#v", metric)
		}
	}
}

func TestNovaSequenceDigestIgnoresTimestamps(t *testing.T) {
	steps := []exploration.Step{{From: "a", Destination: "b", Action: exploration.Action{ID: "tap-one", Type: "tap"}}}
	first := FromNova("stable", "1", exploration.State{}, exploration.Graph{}, steps)
	second := FromNova("stable", "1", exploration.State{}, exploration.Graph{}, steps)
	result := CheckDeterminism([]RunReport{first, second})
	if !result.Deterministic {
		t.Fatalf("determinism = %#v", result)
	}
}
