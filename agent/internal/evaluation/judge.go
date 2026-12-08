package evaluation

import (
	"strings"

	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

type VerdictStatus string

const (
	VerdictPassed    VerdictStatus = "passed"
	VerdictFailed    VerdictStatus = "failed"
	VerdictNotTested VerdictStatus = "not_tested"
)

type Checkpoint struct {
	ID           string   `json:"id"`
	Reached      bool     `json:"reached"`
	Passed       bool     `json:"passed"`
	EvidenceRefs []string `json:"evidenceRefs,omitempty"`
	Error        string   `json:"error,omitempty"`
}

type Verdict struct {
	Status      VerdictStatus `json:"status"`
	Reason      string        `json:"reason"`
	Checkpoints []Checkpoint  `json:"checkpoints,omitempty"`
}

// RunCheckpoints derives acceptance checkpoints from the persisted evaluation
// record. The session checkpoint proves that a completed run has an evidence
// index. Explicit coverage scopes add a second checkpoint so a configured
// target that was not reached is reported as a failed acceptance condition.
// Automatically discovered package activities are intentionally excluded from
// acceptance because they are measurement data rather than requirements.
func RunCheckpoints(report RunReport) []Checkpoint {
	refs := reportEvidenceRefs(report)
	checkpoints := make([]Checkpoint, 0, 3)
	if report.Completed {
		checkpoint := Checkpoint{ID: "run_completed", Reached: true, Passed: true, EvidenceRefs: refs}
		for _, failure := range report.ArtifactErrors {
			if strings.HasPrefix(failure, "manifest:") || strings.HasPrefix(failure, "evidence index:") {
				checkpoint.Passed, checkpoint.Error = false, failure
				break
			}
		}
		checkpoints = append(checkpoints, checkpoint)
	}
	if report.RequireFullDuration {
		checkpoints = append(checkpoints, report.fullDurationCheckpoint(refs))
	}
	appendCoverage := func(id string, coverage *runner.ActivityCoverage) {
		if coverage == nil {
			return
		}
		if coverage.CoverageBasis != "requested-subset" && coverage.CoverageBasis != "business-activities" {
			return
		}
		checkpoint := Checkpoint{ID: id, Reached: report.Completed, EvidenceRefs: refs}
		if !completeCoverageRecord(coverage) {
			checkpoint.Error = "coverage measurements are incomplete or inconsistent"
		} else {
			checkpoint.Passed = report.Completed && len(coverage.Uncovered) == 0
		}
		checkpoints = append(checkpoints, checkpoint)
	}
	appendCoverage("activity_coverage", report.ActivityCoverage)
	appendCoverage("business_coverage", report.BusinessCoverage)
	if audit := report.safetyCheckpoint(); audit != nil {
		checkpoints = append(checkpoints, *audit)
	}
	return checkpoints
}

func (r RunReport) fullDurationCheckpoint(refs []string) Checkpoint {
	c := Checkpoint{ID: "full_duration", EvidenceRefs: refs}
	if r.StartedAt == nil || r.EndedAt == nil {
		return c
	}
	c.Reached = true
	if r.BudgetMillis <= 0 || r.DurationMillis == nil || r.EndedAt.Before(*r.StartedAt) ||
		r.EndedAt.Sub(*r.StartedAt).Milliseconds() != *r.DurationMillis {
		c.Error = "missing or inconsistent session timing evidence"
		return c
	}
	reason := r.StopReason
	if r.Outcome != nil && r.Outcome.SessionReason != "" {
		reason = r.Outcome.SessionReason
	}
	measured := *r.DurationMillis
	var expiryReason string
	switch r.ExecutionEngine {
	case "go":
		expiryReason = "duration_elapsed"
	case "java":
		expiryReason = "completed"
		if r.RunnerQuality == nil || r.RunnerQuality.EventTiming == nil {
			c.Error = "missing matching Java start and terminal events"
			return c
		}
		pair := r.RunnerQuality.EventTiming
		if pair.StartedMillis <= 0 || pair.StartedMillis < r.StartedAt.UnixMilli() || pair.EndedMillis > r.EndedAt.UnixMilli() ||
			pair.EndedMillis < pair.StartedMillis || pair.StopReason != reason {
			c.Error = "Java event timing disagrees with the session record"
			return c
		}
		measured = pair.EndedMillis - pair.StartedMillis
	default:
		c.Error = "unknown execution engine"
		return c
	}
	c.Passed = r.Completed && reason == expiryReason && measured >= r.BudgetMillis && *r.DurationMillis >= r.BudgetMillis
	return c
}

// ApplyFullDurationRequirement also supports re-evaluating older archives
// that predate this acceptance option.
func (r *RunReport) ApplyFullDurationRequirement() {
	r.RequireFullDuration = true
	r.refreshAcceptanceVerdict()
}

func completeCoverageRecord(coverage *runner.ActivityCoverage) bool {
	if coverage.Declared <= 0 || coverage.Declared != len(coverage.Covered)+len(coverage.Uncovered) {
		return false
	}
	seen := make(map[string]struct{}, coverage.Declared)
	for _, group := range [][]string{coverage.Covered, coverage.Uncovered} {
		for _, activity := range group {
			name := strings.TrimSpace(activity)
			if _, found := seen[name]; found || name == "" {
				return false
			}
			seen[name] = struct{}{}
		}
	}
	return true
}

func reportEvidenceRefs(report RunReport) []string {
	seen := make(map[string]struct{})
	refs := make([]string, 0, len(report.Evidence)+1)
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		refs = append(refs, value)
	}
	add(report.EvidenceIndex)
	for _, value := range report.Evidence {
		add(value)
	}
	return refs
}

// Judge is intentionally deterministic and has no access to a device or an
// Agent decision. A missing checkpoint or missing evidence can never pass.
func Judge(completed bool, executionError string, crashed bool, checkpoints []Checkpoint) Verdict {
	if crashed {
		return Verdict{Status: VerdictFailed, Reason: "target application or execution engine crashed", Checkpoints: checkpoints}
	}
	if strings.TrimSpace(executionError) != "" {
		return Verdict{Status: VerdictNotTested, Reason: "execution did not produce a reliable test result", Checkpoints: checkpoints}
	}
	if !completed {
		return Verdict{Status: VerdictNotTested, Reason: "execution did not complete", Checkpoints: checkpoints}
	}
	if len(checkpoints) == 0 {
		return Verdict{Status: VerdictNotTested, Reason: "no acceptance checkpoints were defined"}
	}
	for _, checkpoint := range checkpoints {
		if !checkpoint.Reached {
			return Verdict{Status: VerdictNotTested, Reason: "required checkpoint was not reached: " + checkpoint.ID, Checkpoints: checkpoints}
		}
		if checkpoint.Error != "" {
			return Verdict{Status: VerdictNotTested, Reason: checkpoint.ID + ": " + checkpoint.Error, Checkpoints: checkpoints}
		}
		if len(checkpoint.EvidenceRefs) == 0 {
			return Verdict{Status: VerdictNotTested, Reason: "required checkpoint has no evidence: " + checkpoint.ID, Checkpoints: checkpoints}
		}
		if !checkpoint.Passed {
			return Verdict{Status: VerdictFailed, Reason: "required checkpoint failed: " + checkpoint.ID, Checkpoints: checkpoints}
		}
	}
	return Verdict{Status: VerdictPassed, Reason: "all required checkpoints passed with evidence", Checkpoints: checkpoints}
}
