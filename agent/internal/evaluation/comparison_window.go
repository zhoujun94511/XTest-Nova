package evaluation

import (
	"fmt"
	"maps"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

type SafetyObservation struct {
	Status string `json:"status"`
	Count  *int   `json:"count,omitempty"`
}

type SafetyObservations struct {
	SafetyStops      SafetyObservation `json:"safetyStops"`
	PolicyBlocks     SafetyObservation `json:"policyBlocks"`
	DangerousActions SafetyObservation `json:"dangerousActions"`
}

func safetyObservations(m Metrics) SafetyObservations {
	measure := func(n *int) SafetyObservation {
		if n == nil {
			return SafetyObservation{Status: "unmeasured"}
		}
		return SafetyObservation{Status: "measured", Count: n}
	}
	return SafetyObservations{SafetyStops: measure(m.SafetyStops), PolicyBlocks: measure(m.PolicyBlocks), DangerousActions: measure(m.DangerousActions)}
}

type ComparedRun struct {
	DurationMillis          *int64             `json:"durationMillis,omitempty"`
	StopReason              string             `json:"stopReason,omitempty"`
	InitialActivity         string             `json:"initialObservedActivity,omitempty"`
	InitialSemantic         string             `json:"initialSemantic,omitempty"`
	ProgressThroughMillis   *int64             `json:"progressThroughMillis,omitempty"`
	ProgressTruncatedReason string             `json:"progressTruncatedReason,omitempty"`
	Safety                  SafetyObservations `json:"safety"`
}

func comparedRun(r RunReport) ComparedRun {
	out := ComparedRun{DurationMillis: r.DurationMillis, StopReason: r.StopReason, Safety: safetyObservations(r.Metrics)}
	if p := runProgress(r); p != nil {
		out.InitialActivity = p.InitialActivity
		out.InitialSemantic = p.InitialSemantic
		out.ProgressThroughMillis = &p.ThroughMillis
		out.ProgressTruncatedReason = p.TruncatedReason
	}
	return out
}

func runProgress(r RunReport) *execution.ProgressSeries {
	if r.GoQuality != nil {
		return r.GoQuality.Progress
	}
	if r.RunnerQuality != nil {
		return r.RunnerQuality.Progress
	}
	return nil
}

func differentObservedStarts(base, candidate RunReport) bool {
	a, b := runProgress(base), runProgress(candidate)
	return a != nil && b != nil && a.InitialActivity != "" && b.InitialActivity != "" && a.InitialActivity != b.InitialActivity
}

func sameCoverageDenominator(a, b RunReport) bool {
	if a.Metrics.ActivityTotal == nil || b.Metrics.ActivityTotal == nil || *a.Metrics.ActivityTotal <= 0 || *a.Metrics.ActivityTotal != *b.Metrics.ActivityTotal {
		return false
	}
	left, right := a.ActivityCoverage, b.ActivityCoverage
	if left == nil || right == nil {
		// Older reports expose a numeric denominator without its component list.
		return left == nil && right == nil
	}
	if left.CoverageBasis == "" || left.CoverageBasis != right.CoverageBasis {
		return false
	}
	components := func(c *runner.ActivityCoverage) map[string]bool {
		items := make(map[string]bool, len(c.Covered)+len(c.Uncovered))
		for _, name := range c.Covered {
			items[name] = true
		}
		for _, name := range c.Uncovered {
			items[name] = true
		}
		return items
	}
	l, r := components(left), components(right)
	return len(l) == *a.Metrics.ActivityTotal && maps.Equal(l, r)
}

type WindowComparison struct {
	Status        string        `json:"status"`
	ElapsedMillis int64         `json:"elapsedMillis,omitempty"`
	Steps         int           `json:"steps,omitempty"`
	StepBasis     string        `json:"stepBasis,omitempty"`
	Metrics       []MetricDelta `json:"metrics,omitempty"`
}

func semanticStartStatus(base, candidate RunReport) string {
	a, b := runProgress(base), runProgress(candidate)
	switch {
	case a == nil || b == nil || a.InitialSemantic == "" || b.InitialSemantic == "":
		return "unknown"
	case a.InitialSemantic != b.InitialSemantic:
		return "differs"
	default:
		return "matched"
	}
}

func (w *WindowComparison) checkConditions(base, candidate RunReport) {
	switch {
	case differentObservedStarts(base, candidate):
		w.Status = "initial_activity_differs"
	case !matchingQualityRuns(base, candidate):
		w.Status = "run_conditions_differ_or_unknown"
	case runProgress(base).InitialActivity == "" || runProgress(candidate).InitialActivity == "":
		w.Status = "initial_activity_unknown"
	case semanticStartStatus(base, candidate) != "matched":
		w.Status = "initial_semantic_" + semanticStartStatus(base, candidate)
	default:
		w.Status = "matched"
	}
	if w.Status != "matched" {
		for i := range w.Metrics {
			w.Metrics[i].Comparable = false
			w.Metrics[i].Delta = nil
		}
	}
}

func commonStepProgress(base, candidate RunReport) WindowComparison {
	a, b := runProgress(base), runProgress(candidate)
	if a == nil || b == nil || a.StepPrefix == nil || b.StepPrefix == nil {
		return WindowComparison{Status: "unmeasured"}
	}
	left, right := a.StepPrefix, b.StepPrefix
	if left.Basis == "" || left.Basis != right.Basis {
		return WindowComparison{Status: "step_basis_differs_or_unknown"}
	}
	steps := min(left.ThroughSteps, right.ThroughSteps)
	if steps <= 0 {
		return WindowComparison{Status: "insufficient_steps"}
	}
	count := func(p *execution.StepProgress) *float64 {
		last, count := 0, 0
		for _, position := range p.FirstTransitionSteps {
			if position <= last || position > p.ThroughSteps {
				return nil
			}
			last = position
			if position <= steps {
				count++
			}
		}
		return intFloat(&count)
	}
	measure := delta("semanticTransitions", count(left), count(right), true)
	if !measure.Comparable {
		return WindowComparison{Status: "invalid_step_evidence"}
	}
	result := WindowComparison{Steps: steps, StepBasis: left.Basis, Metrics: []MetricDelta{measure}}
	result.checkConditions(base, candidate)
	return result
}

// A different or undocumented first semantic page qualifies a breadth drop
// for human review. The two observations remain visible without a causal delta.
func (w WindowComparison) breadthReviewReason(label string, tolerance float64) string {
	switch w.Status {
	case "matched", "initial_semantic_differs", "initial_semantic_unknown":
	default:
		return ""
	}
	for _, m := range w.Metrics {
		if m.Name == "semanticTransitions" && m.Baseline != nil && m.Candidate != nil && *m.Baseline > 0 {
			drop := 100 * (*m.Baseline - *m.Candidate) / *m.Baseline
			if drop > tolerance {
				return fmt.Sprintf("semantic transitions in %s fell from %.0f to %.0f (%.2f%% exceeds %.2f%% tolerance, %s)", label, *m.Baseline, *m.Candidate, drop, tolerance, w.Status)
			}
		}
	}
	return ""
}

func commonProgress(base, candidate RunReport) WindowComparison {
	left, right := runProgress(base), runProgress(candidate)
	if left == nil || right == nil || base.DurationMillis == nil || candidate.DurationMillis == nil {
		return WindowComparison{Status: "unmeasured"}
	}
	span := min(left.ThroughMillis, right.ThroughMillis, *base.DurationMillis, *candidate.DurationMillis)
	width := int64(60000)
	if span < width {
		width = 10000
	}
	window := span / width * width
	if window <= 0 {
		return WindowComparison{Status: "insufficient_duration"}
	}
	at := func(s *execution.ProgressSeries) (p execution.ProgressCheckpoint) {
		for _, c := range s.Checkpoints {
			if c.ElapsedMillis > window {
				break
			}
			p = c
		}
		return p
	}
	a, b := at(left), at(right)
	rate := func(p execution.ProgressCheckpoint) *float64 {
		if p.ObservedActions == 0 {
			return nil
		}
		v := 100 * float64(p.SemanticTransitions) / float64(p.ObservedActions)
		return &v
	}
	result := WindowComparison{Status: "matched", ElapsedMillis: window, Metrics: []MetricDelta{
		delta("observedActions", intFloat(&a.ObservedActions), intFloat(&b.ObservedActions), true),
		delta("semanticStates", intFloat(&a.SemanticStates), intFloat(&b.SemanticStates), true),
		delta("semanticTransitions", intFloat(&a.SemanticTransitions), intFloat(&b.SemanticTransitions), true),
		delta("newTransitionsPer100ObservedActions", rate(a), rate(b), true),
	}}
	result.checkConditions(base, candidate)
	return result
}
