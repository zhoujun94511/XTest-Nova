package evaluation

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func TestCompareBreadthAtEqualRecordedSteps(t *testing.T) {
	start := time.Unix(100, 0)
	run := func(initial string, arrivals ...string) RunReport {
		progress := execution.ProgressTracker{Start: start}
		for i, to := range arrivals {
			progress.BeginStep("recorded_steps")
			progress.Observe(start.Add(time.Duration(i+1)*time.Second), initial, to, "Main")
		}
		ms := int64(60000)
		return RunReport{Engine: "nova", Scenario: "explore", Package: "example.app", Seed: 9, ConfigDigest: "abc",
			Completed: true, StopReason: "duration_elapsed", DurationMillis: &ms, GoQuality: &GoMetrics{Progress: progress.Series(start.Add(time.Minute))}}
	}
	base := run("A", "B", "C", "D", "E", "F")
	candidate := run("X", "Y", "Y", "Z")
	c := Compare(base, candidate, 0)
	w := c.CommonStepWindow
	if c.Verdict != "needs-review" || c.InitialSemanticMatch != "differs" || w.Status != "initial_semantic_differs" || w.Steps != 3 || w.StepBasis != "recorded_steps" ||
		w.Metrics[0].Comparable || w.Metrics[0].Delta != nil || *w.Metrics[0].Baseline != 3 || *w.Metrics[0].Candidate != 2 ||
		!slices.ContainsFunc(c.Reasons, func(reason string) bool { return strings.Contains(reason, "equal steps") }) {
		t.Fatalf("unqualified breadth comparison: %+v", c)
	}
	// Exactly a 60% decrease in the equal-time window is within this tolerance.
	if got := CompareWithTolerances(base, candidate, 0, 60); got.Verdict != "pass" {
		t.Fatal(got.Reasons)
	}
	candidate.GoQuality.Progress.InitialSemantic = "A"
	if w := Compare(base, candidate, 0).CommonStepWindow; w.Status != "matched" || *w.Metrics[0].Delta != -1 {
		t.Fatal(w)
	}
	candidate.GoQuality.Progress.InitialSemantic = ""
	candidate.GoQuality.Progress.StepPrefix = nil
	if got := Compare(base, candidate, 0); got.InitialSemanticMatch != "unknown" || got.CommonStepWindow.Status != "unmeasured" ||
		got.CommonWindow.Status != "initial_semantic_unknown" || got.Verdict != "needs-review" {
		t.Fatal(got)
	}
}

func TestCompareCommonProgressAndSafetyEvidence(t *testing.T) {
	start := time.Unix(100, 0)
	report := func(duration time.Duration, activity string) RunReport {
		p := execution.ProgressTracker{Start: start}
		p.Observe(start.Add(time.Second), "A", "B", activity)
		p.Observe(start.Add(59*time.Second), "B", "A", activity)
		p.Observe(start.Add(time.Minute), "A", "C", activity)
		millis := duration.Milliseconds()
		return RunReport{Engine: "nova", Scenario: "explore", Package: "example.app", Seed: 42, ConfigDigest: "abc", Completed: true,
			StopReason: "duration_elapsed", DurationMillis: &millis, GoQuality: &GoMetrics{Progress: p.Series(start.Add(duration))}}
	}
	baseline, candidate := report(85*time.Second, "Main"), report(2*time.Minute, "Main")
	high, low := 80.0, 50.0
	baseline.Metrics.ActivityCoverage, candidate.Metrics.ActivityCoverage = &high, &low
	candidate.Metrics.SafetyStops = intPtr(0)
	got := Compare(baseline, candidate, 0)
	if got.Verdict != "pass" || got.Metrics[0].Comparable || got.Metrics[0].Delta != nil || got.CommonWindow.Status != "matched" || got.CommonWindow.ElapsedMillis != 60000 {
		t.Fatalf("different whole-run budgets or common interval handled incorrectly: %+v", got)
	}
	if d := got.CommonWindow.Metrics[2]; !d.Comparable || *d.Baseline != 2 || *d.Candidate != 2 || *got.CommonWindow.Metrics[3].Candidate != 100 {
		t.Fatalf("boundary leaked into prefix: %+v", got.CommonWindow)
	}
	if got.Candidate.Safety.DangerousActions.Status != "unmeasured" || got.Candidate.Safety.PolicyBlocks.Status != "unmeasured" || got.Candidate.Safety.SafetyStops.Status != "measured" {
		t.Fatal(got.Candidate.Safety)
	}
	candidate.GoQuality.Progress.InitialActivity = "Other"
	if w := Compare(baseline, candidate, 0).CommonWindow; w.Status != "initial_activity_differs" || w.Metrics[0].Delta != nil {
		t.Fatal(w)
	}
	candidate.Metrics.DangerousActions = intPtr(1)
	candidate.GoQuality.Progress = nil
	got = Compare(baseline, candidate, 0)
	if got.Verdict != "fail" || got.Candidate.Safety.DangerousActions.Status != "measured" || got.CommonWindow.Status != "unmeasured" {
		t.Fatal(got)
	}
}
