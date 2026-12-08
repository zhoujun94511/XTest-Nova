package evaluation

import (
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

func TestExplicitFullDurationAcceptance(t *testing.T) {
	start := time.Unix(1700000000, 0).UTC()
	const budget = 30 * time.Minute
	for _, tc := range []struct {
		name   string
		reason string
		run    time.Duration
		want   VerdictStatus
	}{
		{"exhausted early", "frontier_exhausted", 24*time.Minute + 3649*time.Millisecond, VerdictFailed},
		{"exhausted at deadline", "frontier_exhausted", budget, VerdictFailed},
		{"early expiry claim", "duration_elapsed", budget - time.Millisecond, VerdictFailed},
		{"elapsed", "duration_elapsed", budget, VerdictPassed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			end := start.Add(tc.run)
			s := exploration.State{StartedAt: &start, EndedAt: &end, DurationSeconds: 1800,
				StopReason: tc.reason, EvidenceIndexPath: "evidence.json"}
			ordinary := FromNova("timed", "", s, exploration.Graph{}, nil)
			if ordinary.Verdict.Status != VerdictPassed || len(ordinary.Verdict.Checkpoints) != 1 {
				t.Fatalf("ordinary exploration %+v", ordinary.Verdict)
			}
			s.Config = &exploration.Config{RequireFullDuration: true}
			timed := FromNova("timed", "", s, exploration.Graph{}, nil)
			ordinary.ApplyFullDurationRequirement()
			for _, r := range []RunReport{ordinary, timed} {
				if !r.RequireFullDuration || r.Verdict.Status != tc.want || len(r.Verdict.Checkpoints) != 2 ||
					r.Verdict.Checkpoints[1].ID != "full_duration" || r.Verdict.Checkpoints[1].Passed != (tc.want == VerdictPassed) {
					t.Fatalf("timed verdict %+v", r.Verdict)
				}
			}
			if tc.want == VerdictFailed && CompareWithTolerances(timed, ordinary, 0, 0).Verdict != "fail" {
				t.Fatal("comparison ignored the candidate's duration requirement")
			}
		})
	}
	end := start.Add(budget + 5*time.Second)
	pair := runner.EventTiming{RequestID: "run", Package: "example.app", StartedMillis: start.UnixMilli() + 3000,
		EndedMillis: start.UnixMilli() + 3000 + budget.Milliseconds(), StopReason: "completed"}
	s := runner.State{StartedAt: &start, EndedAt: &end, DurationSeconds: 1800, RequireFullDuration: true, RequestID: "run", Package: "example.app",
		Exploration: runner.ExplorationMetrics{EventTiming: &pair},
		StopReason:  "completed", ExecutionStopReason: "completed", ManifestPath: "manifest.json"}
	online := FromRunner("timed", "", runner.RunConfig{}, s)
	s.RequireFullDuration = false
	offline := FromRunner("timed", "", runner.RunConfig{RequireFullDuration: true, DurationSeconds: 1800}, s)
	for _, r := range []RunReport{online, offline} {
		if !r.RequireFullDuration || r.Verdict.Status != VerdictPassed || len(r.Verdict.Checkpoints) != 2 {
			t.Fatalf("Runner verdict %+v", r.Verdict)
		}
	}
	pair.EndedMillis -= 514
	s.RequireFullDuration = true
	if r := FromRunner("timed", "", runner.RunConfig{}, s); r.Verdict.Status != VerdictFailed {
		t.Fatalf("early Java completion %+v", r.Verdict)
	}
	pair.RequestID = "another-run"
	if r := FromRunner("timed", "", runner.RunConfig{}, s); r.Verdict.Status != VerdictNotTested {
		t.Fatalf("foreign start/terminal pair %+v", r.Verdict)
	}
	pair.RequestID = "run"
	s.ManifestPath = ""
	if r := FromRunner("timed", "", runner.RunConfig{}, s); r.Verdict.Status != VerdictNotTested {
		t.Fatalf("absent archive %+v", r.Verdict)
	}
}

func TestJudgeNeverPassesMissingEvidence(t *testing.T) {
	verdict := Judge(true, "", false, []Checkpoint{{ID: "home", Reached: true, Passed: true}})
	if verdict.Status != VerdictNotTested {
		t.Fatalf("verdict = %+v", verdict)
	}
}

func TestJudgeFailsObservedFailureAndPassesSupportedCheckpoint(t *testing.T) {
	failed := Judge(true, "", true, nil)
	if failed.Status != VerdictFailed {
		t.Fatalf("failed = %+v", failed)
	}
	passed := Judge(true, "", false, []Checkpoint{{ID: "home", Reached: true, Passed: true, EvidenceRefs: []string{"finish.png"}}})
	if passed.Status != VerdictPassed {
		t.Fatalf("passed = %+v", passed)
	}
}

func TestRunCheckpointsUsesPersistedEvidenceAndExplicitCoverage(t *testing.T) {
	report := RunReport{
		Completed: true,
		Evidence:  []string{"manifest.json"},
		ActivityCoverage: &runner.ActivityCoverage{
			CoverageBasis: "requested-subset",
			Declared:      1,
			Covered:       []string{".Main"},
		},
	}
	checkpoints := RunCheckpoints(report)
	if len(checkpoints) != 2 || checkpoints[0].ID != "run_completed" || checkpoints[1].ID != "activity_coverage" {
		t.Fatalf("checkpoints = %+v", checkpoints)
	}
	for _, checkpoint := range checkpoints {
		if !checkpoint.Reached || !checkpoint.Passed || len(checkpoint.EvidenceRefs) != 1 {
			t.Fatalf("checkpoint = %+v", checkpoint)
		}
	}
}

func TestRunCheckpointsExcludesAutomaticallyDiscoveredCoverage(t *testing.T) {
	report := RunReport{Completed: true, EvidenceIndex: "evidence.json", ActivityCoverage: &runner.ActivityCoverage{
		CoverageBasis: "android-package-manager", Declared: 2, Covered: []string{".Main"}, Uncovered: []string{".Detail"},
	}}
	checkpoints := RunCheckpoints(report)
	if len(checkpoints) != 1 || checkpoints[0].ID != "run_completed" || !checkpoints[0].Passed {
		t.Fatalf("checkpoints = %+v", checkpoints)
	}
}

func TestExplicitCoverageNeedsCompleteDistinctMeasurements(t *testing.T) {
	for _, tc := range []struct {
		name      string
		declared  int
		covered   []string
		uncovered []string
		want      VerdictStatus
	}{
		{"all observed", 2, []string{"Main", "Detail"}, nil, VerdictPassed},
		{"miss observed", 2, []string{"Main"}, []string{"Detail"}, VerdictFailed},
		{"missing row", 2, []string{"Main"}, nil, VerdictNotTested},
		{"missing denominator", 0, nil, nil, VerdictNotTested},
		{"duplicate", 2, []string{"Main", "Main"}, nil, VerdictNotTested},
		{"overlap", 2, []string{"Main"}, []string{"Main"}, VerdictNotTested},
		{"empty name", 1, []string{" "}, nil, VerdictNotTested},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report := RunReport{Completed: true, EvidenceIndex: "evidence.json", BusinessCoverage: &runner.ActivityCoverage{
				CoverageBasis: "business-activities", Declared: tc.declared, Covered: tc.covered, Uncovered: tc.uncovered,
			}}
			got := Judge(true, "", false, RunCheckpoints(report))
			if got.Status != tc.want || len(got.Checkpoints) != 2 {
				t.Fatalf("verdict = %+v, want %s and both checkpoints", got, tc.want)
			}
		})
	}
}
