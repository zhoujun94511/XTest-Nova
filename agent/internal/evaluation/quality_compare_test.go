package evaluation

import "testing"

func TestGroupedPlannedWorkUsesAllReplayHops(t *testing.T) {
	const metric = "goParentActivityPlannedNewActionsPer100ReplayHops"
	parent := &ReplayPredictionWork{ReplayWorkOutcomes: ReplayWorkOutcomes{
		ReplayHops: 8, ReachedTarget: 2, NotAtTarget: 6, ObservedNextActions: 2, PlannedNewAction: 1, OtherNewAction: 1,
	}}
	work := &ReplayTargetWorkCounts{ByPrediction: map[string]*ReplayPredictionWork{"parent_activity": parent}}
	report := RunReport{GoQuality: &GoMetrics{ReplayTargetWork: work}}
	measures := qualityMeasures(report)
	if got := measures[metric]; got.value == nil || *got.value != 12.5 || got.partialEvidence {
		t.Fatalf("parent goal yield = %+v", got)
	}
	if _, ok := measures["goSemanticPlannedNewActionsPer100ReplayHops"]; ok {
		t.Fatal("missing semantic group produced a measured rate")
	}
	parent.PlannedUnknownHistory = 1
	if !qualityMeasures(report)[metric].partialEvidence {
		t.Fatal("missing novelty evidence produced a comparable rate")
	}
}

func TestQualityDeltasRespectMetricDefinitionsAndWindows(t *testing.T) {
	minute, twoMinutes := int64(60000), int64(120000)
	rate, faster := 5.0, 7.0
	base := RunReport{Scenario: "food", Package: "com.example", Engine: "nova", ConfigDigest: "config-a", Seed: 10, Completed: true, DurationMillis: &minute,
		GoQuality: &GoMetrics{ActionsPerMinute: &rate, SemanticStates: intPtr(5), MaxShortestPathDepth: intPtr(2)}}
	next := base
	next.GoQuality = &GoMetrics{ActionsPerMinute: &faster, SemanticStates: intPtr(7), MaxShortestPathDepth: intPtr(3)}
	check := func(r RunReport, key string, comparable bool, wantDelta float64) {
		t.Helper()
		for _, d := range qualityDeltas(base, r) {
			if d.Name == key {
				if d.Comparable != comparable || (d.Delta != nil) != comparable || (comparable && *d.Delta != wantDelta) {
					t.Fatalf("%s: %+v", key, d)
				}
				return
			}
		}
		t.Fatalf("%s missing", key)
	}
	check(next, "goMaxShortestPathDepthEdges", true, 1)
	next.DurationMillis = &twoMinutes
	check(next, "goSemanticStateCount", false, 0)
	check(next, "goActionsPerMinute", true, 2)
	next.ConfigDigest = "config-b"
	check(next, "goActionsPerMinute", false, 0)
	next.ConfigDigest = ""
	check(next, "goActionsPerMinute", false, 0)
	next.ConfigDigest, next.Scenario = base.ConfigDigest, "other"
	check(next, "goActionsPerMinute", false, 0)
	next = base
	next.GoQuality, next.RunnerQuality = nil, &RunnerMetrics{ActionsPerMinute: &faster}
	check(next, "goMaxShortestPathDepthEdges", false, 0)
	check(next, "runnerActionsPerMinute", false, 0)
}

func TestQualityDeltasKeepMissingHealthAndIncompleteDiagnosticsUnknown(t *testing.T) {
	minute, zero := int64(60000), int64(0)
	base := RunReport{Scenario: "example", Package: "com.example", Engine: "runner", ConfigDigest: "config", DurationMillis: &minute, Completed: true,
		RunnerQuality: &RunnerMetrics{Diagnostics: RunnerDiagnostics{Observability: "partial", Observed: &RunnerIncidentCounts{Crashes: 3}}}}
	next := base
	next.Health = &HealthMetrics{Totals: HealthTotals{HTTP503: &zero}}
	next.RunnerQuality = &RunnerMetrics{Diagnostics: RunnerDiagnostics{Observability: "complete", Observed: &RunnerIncidentCounts{}}}
	seen := map[string]bool{}
	for _, d := range qualityDeltas(base, next) {
		switch d.Name {
		case "runnerCrashCount":
			seen[d.Name] = true
			if d.Comparable || d.Delta != nil || *d.Baseline != 3 || *d.Candidate != 0 {
				t.Fatalf("incomplete diagnostic sources yielded a crash differential: %+v", d)
			}
		case "hierarchyHTTP503Count":
			seen[d.Name] = true
			if d.Comparable || d.Delta != nil || d.Baseline != nil || *d.Candidate != 0 {
				t.Fatalf("unobserved baseline was treated as a measurement: %+v", d)
			}
		}
	}
	if len(seen) != 2 {
		t.Fatalf("missing observed metrics: %v", seen)
	}
}

func TestReplayStayRateComparableAcrossArchiveVersions(t *testing.T) {
	duration := int64(60000)
	base := RunReport{Scenario: "test", Package: "example", Engine: "nova", ConfigDigest: "same", DurationMillis: &duration, Completed: true,
		GoQuality: &GoMetrics{ReplayLandings: &ReplayLandingCounts{Unmeasured: 6},
			ReplayEndpoints: &ReplayEndpointCounts{Observed: 4, SameSemantic: 2, SameFingerprint: 1, Interrupted: 1, Unobserved: 1}}}
	next := base
	next.GoQuality = &GoMetrics{ReplayLandings: &ReplayLandingCounts{Matched: 3, Mismatched: 1}, ReplayEndpoints: &ReplayEndpointCounts{Observed: 4, SameSemantic: 1}}
	values := map[string]MetricDelta{}
	for _, d := range qualityDeltas(base, next) {
		values[d.Name] = d
	}
	for _, key := range []string{"goReplaySameSemanticRate", "goReplaySameFingerprintRate"} {
		if d := values[key]; !d.Comparable || d.Delta == nil || *d.Delta != -0.25 {
			t.Fatalf("%s: %+v", key, d)
		}
	}
	if d := values["goDirectReplayLandingMatchRate"]; d.Comparable || d.Baseline != nil || d.Delta != nil {
		t.Fatalf("unmeasured legacy plans produced a match rate: %+v", d)
	}
	next.GoQuality.ReplayEndpoints.IncompleteEvidence = 1
	for _, d := range qualityDeltas(base, next) {
		if d.Name == "goReplaySameSemanticRate" && (d.Comparable || d.Candidate == nil || *d.Candidate != 0.25) {
			t.Fatalf("damaged evidence produced a differential: %+v", d)
		}
	}
}
