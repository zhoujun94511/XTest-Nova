package evaluation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

const SchemaVersion = "xtest-evaluation/v1"

type Metrics struct {
	execution.WindowRecoveryMetrics
	ObservedActivities       *int           `json:"observedActivities,omitempty"`
	ActivityCovered          *int           `json:"activityCovered,omitempty"`
	ActivityTotal            *int           `json:"activityTotal,omitempty"`
	ActivityCoverage         *float64       `json:"activityCoveragePercent,omitempty"`
	StatesDiscovered         *int           `json:"statesDiscovered,omitempty"`
	EdgesDiscovered          *int           `json:"edgesDiscovered,omitempty"`
	Steps                    *int           `json:"steps,omitempty"`
	Taps                     *int           `json:"taps,omitempty"`
	Scrolls                  *int           `json:"scrolls,omitempty"`
	ScrollAttempts           *int           `json:"scrollAttempts,omitempty"`
	ScrollProgress           *int           `json:"scrollProgress,omitempty"`
	ScrollStalls             *int           `json:"scrollStalls,omitempty"`
	Inputs                   *int           `json:"inputs,omitempty"`
	InputFields              *int           `json:"inputFields,omitempty"`
	Backtracks               *int           `json:"backtracks,omitempty"`
	Recoveries               *int           `json:"recoveries,omitempty"`
	SpecialActions           *int           `json:"specialActions,omitempty"`
	MotionEvents             *int           `json:"motionEvents,omitempty"`
	SafetyStops              *int           `json:"safetyStops,omitempty"`
	PolicyBlocks             *int           `json:"policyBlocks,omitempty"`
	DangerousActions         *int           `json:"dangerousActions,omitempty"`
	ObservedDangerousActions *int           `json:"observedDangerousActions,omitempty"`
	UnverifiedSafetyActions  *int           `json:"unverifiedSafetyActions,omitempty"`
	PolicyRiskSources        map[string]int `json:"policyRiskSources,omitempty"`
	PaymentProtections       *int           `json:"paymentProtections,omitempty"`
}

type RunReport struct {
	SafetyAudit         *SafetyAuditPlan                  `json:"safetyAudit,omitempty"`
	Safety              *SafetyObservations               `json:"safety,omitempty"`
	LastDependency      *exploration.DependencyEvent      `json:"lastDependency,omitempty"`
	AppLogSignals       *runner.AppLogSignals             `json:"appLogSignals,omitempty"`
	Incidents           *runner.IncidentSummary           `json:"incidents,omitempty"`
	ActivityCoverage    *runner.ActivityCoverage          `json:"activityCoverage,omitempty"`
	BusinessCoverage    *runner.ActivityCoverage          `json:"businessCoverage,omitempty"`
	SchemaVersion       string                            `json:"schemaVersion"`
	Engine              string                            `json:"engine"`
	ExecutionEngine     string                            `json:"executionEngine,omitempty"`
	EngineVersion       string                            `json:"engineVersion,omitempty"`
	ConfigDigest        string                            `json:"configDigest,omitempty"`
	Scenario            string                            `json:"scenario"`
	Package             string                            `json:"package"`
	Seed                int64                             `json:"seed,omitempty"`
	StartedAt           *time.Time                        `json:"startedAt,omitempty"`
	EndedAt             *time.Time                        `json:"endedAt,omitempty"`
	DurationMillis      *int64                            `json:"durationMillis,omitempty"`
	BudgetMillis        int64                             `json:"budgetMillis,omitempty"`
	RequireFullDuration bool                              `json:"requireFullDuration,omitempty"`
	Outcome             *RunOutcome                       `json:"outcome,omitempty"`
	Completed           bool                              `json:"completed"`
	Crashed             bool                              `json:"crashed"`
	StopReason          string                            `json:"stopReason,omitempty"`
	Error               string                            `json:"error,omitempty"`
	SequenceDigest      string                            `json:"sequenceDigest,omitempty"`
	Metrics             Metrics                           `json:"metrics"`
	GoQuality           *GoMetrics                        `json:"goQuality,omitempty"`
	RunnerQuality       *RunnerMetrics                    `json:"runnerQuality,omitempty"`
	Relaunches          []exploration.RelaunchEvent       `json:"relaunches,omitempty"`
	RecoveryActions     []exploration.RecoveryActionEvent `json:"recoveryActions,omitempty"`
	Health              *HealthMetrics                    `json:"health,omitempty"`
	Evidence            []string                          `json:"evidence,omitempty"`
	EvidenceIndex       string                            `json:"evidenceIndex,omitempty"`
	ArtifactErrors      []string                          `json:"artifactErrors,omitempty"`
	Verdict             Verdict                           `json:"verdict"`
}

// GoldenReport contains only reproducible behavior and identity fields. Runtime
// timestamps, durations and evidence locations remain in RunReport for audit,
// but are intentionally excluded from byte-for-byte golden comparisons.
type GoldenReport struct {
	SchemaVersion  string  `json:"schemaVersion"`
	Engine         string  `json:"engine"`
	EngineVersion  string  `json:"engineVersion,omitempty"`
	Scenario       string  `json:"scenario"`
	Package        string  `json:"package"`
	Seed           int64   `json:"seed,omitempty"`
	Completed      bool    `json:"completed"`
	Crashed        bool    `json:"crashed"`
	StopReason     string  `json:"stopReason,omitempty"`
	Error          string  `json:"error,omitempty"`
	SequenceDigest string  `json:"sequenceDigest,omitempty"`
	Metrics        Metrics `json:"metrics"`
}

func NormalizeForGolden(report RunReport) GoldenReport {
	report.normalizeLegacyGoStop()
	report.Metrics.TargetWindowRecoveryMillis = nil
	return GoldenReport{
		SchemaVersion: report.SchemaVersion, Engine: report.Engine, EngineVersion: report.EngineVersion,
		Scenario: report.Scenario, Package: report.Package, Seed: report.Seed, Completed: report.completedForEvaluation(),
		Crashed: report.Crashed, StopReason: report.StopReason, Error: report.Error,
		SequenceDigest: report.SequenceDigest, Metrics: report.Metrics,
	}
}

func FromNova(scenario, engineVersion string, state exploration.State, graph exploration.Graph, steps []exploration.Step) RunReport {
	return FromNovaEvidence(scenario, engineVersion, state, graph, steps, nil)
}

func goExplorationFinished(reason string) bool {
	return reason == "duration_elapsed" || reason == "frontier_exhausted"
}

func (r RunReport) completedForEvaluation() bool {
	if r.Outcome != nil {
		return r.Completed && r.Outcome.Session == "completed"
	}
	if !r.Completed || r.Engine != "nova" {
		return r.Completed
	}
	// Older Java reports predate runnerQuality. Their normal terminal reason
	// is unique to the Runner; Go runs can also be identified by goQuality.
	if r.RunnerQuality != nil || (r.GoQuality == nil && r.StopReason == "completed") {
		return r.StopReason == "completed" && r.Error == "" && !r.Crashed
	}
	return goExplorationFinished(r.StopReason)
}

func FromNovaEvidence(scenario, engineVersion string, state exploration.State, graph exploration.Graph, steps []exploration.Step, receipts []execution.ActionReceipt) RunReport {
	stopDetail, engineError := goStopMessage(state.StopReason, state.Error)
	quality := CalculateGoMetrics(state, graph, steps, receipts)
	taps := 0
	for _, step := range steps {
		if step.Action.Type == "tap" {
			taps++
		}
	}
	safetyStops := 0
	if state.StopReason == "safety_stop" {
		safetyStops = 1
	}
	report := RunReport{
		LastDependency: state.LastDependency,
		GoQuality:      &quality, ConfigDigest: state.ConfigDigest, ActivityCoverage: state.Coverage, BusinessCoverage: state.BusinessCoverage,
		Relaunches:      append([]exploration.RelaunchEvent(nil), state.Relaunches...),
		RecoveryActions: append([]exploration.RecoveryActionEvent(nil), state.RecoveryActions...),
		SchemaVersion:   SchemaVersion, Engine: "nova", ExecutionEngine: "go", EngineVersion: engineVersion,
		Scenario: scenario, Package: state.Package, Seed: state.Seed, StartedAt: state.StartedAt, EndedAt: state.EndedAt,
		Completed:     state.StartedAt != nil && state.EndedAt != nil && !state.Running && !state.Stopping && !state.Finalizing && engineError == "" && goExplorationFinished(state.StopReason),
		AppLogSignals: state.AppLogSignals,
		Incidents:     state.Incidents, Crashed: state.Incidents != nil && state.Incidents.HasIncidents(), StopReason: state.StopReason, Error: engineError,
		SequenceDigest: sequenceDigest(steps),
		Metrics: Metrics{
			WindowRecoveryMetrics: state.WindowRecoveryMetrics,
			ObservedActivities:    intPtr(state.ObservedActivities), StatesDiscovered: intPtr(len(graph.States)),
			EdgesDiscovered: intPtr(len(graph.Edges)), Steps: intPtr(len(steps)), Taps: intPtr(taps),
			Scrolls: intPtr(state.Scrolls), ScrollAttempts: intPtr(state.ScrollAttempts), ScrollProgress: intPtr(state.ScrollProgress), ScrollStalls: intPtr(state.ScrollStalls),
			Inputs: intPtr(state.Inputs), InputFields: intPtr(state.InputFields), Backtracks: intPtr(state.Backtracks), Recoveries: intPtr(state.Recoveries),
			SpecialActions: intPtr(state.SpecialActions),
			SafetyStops:    intPtr(safetyStops),
		},
	}
	if state.ActivityTotal > 0 {
		report.Metrics.ActivityCovered = intPtr(state.ActivityCovered)
		report.Metrics.ActivityTotal = intPtr(state.ActivityTotal)
		report.Metrics.ActivityCoverage = state.ActivityCoverage
	}
	if state.StartedAt != nil && state.EndedAt != nil {
		duration := state.EndedAt.Sub(*state.StartedAt).Milliseconds()
		report.DurationMillis = &duration
	}
	if state.EvidenceIndexPath != "" {
		report.EvidenceIndex = state.EvidenceIndexPath
		report.Evidence = append(report.Evidence, state.EvidenceIndexPath)
	}
	report.Metrics.measureGoSafety(state, steps, receipts)
	report.BudgetMillis = int64(state.DurationSeconds) * 1000
	report.RequireFullDuration = state.Config != nil && state.Config.RequireFullDuration
	report.setOutcome(state.Running || state.Stopping || state.Finalizing, state.StopReason, engineError != "", state.Incidents)
	report.Outcome.SessionDetail = stopDetail
	safety := safetyObservations(report.Metrics)
	report.Safety = &safety
	return report
}

func (r *RunReport) setRunnerCoverage(coverage *runner.ActivityCoverage) {
	if coverage == nil {
		return
	}
	r.ActivityCoverage = coverage
	r.RunnerQuality.ActivityCoverage = coverage
	r.Metrics.ObservedActivities = intPtr(coverage.Observed)
	if coverage.Declared > 0 {
		r.Metrics.ActivityCovered, r.Metrics.ActivityTotal = intPtr(len(coverage.Covered)), intPtr(coverage.Declared)
		r.Metrics.ActivityCoverage = coverage.CoveragePercent
	}
}

// FromRunner converts the persisted Monkey run manifest into the common
// evaluation model. It preserves only metrics that the Runner actually emits.
func FromRunner(scenario, engineVersion string, config runner.RunConfig, state runner.State) RunReport {
	quality := CalculateRunnerMetrics(config, state)
	steps := int(state.Events)
	report := RunReport{
		AppLogSignals: state.AppLogSignals,
		RunnerQuality: &quality, ConfigDigest: state.ConfigDigest, BusinessCoverage: state.BusinessCoverage,
		SchemaVersion: SchemaVersion, Engine: "nova", ExecutionEngine: "java", EngineVersion: engineVersion,
		Scenario: scenario, Package: config.Package, Seed: config.Seed,
		StartedAt: state.StartedAt, EndedAt: state.EndedAt,
		Crashed: state.ExitCode != 0 || state.Error != "" || state.CrashCount > 0 || state.ANRCount > 0 || state.NativeCrashCount > 0 || state.AbnormalExitCount > 0, StopReason: state.StopReason, Error: state.Error,
		Metrics: Metrics{
			WindowRecoveryMetrics: state.Exploration.WindowRecoveryMetrics,
			StatesDiscovered:      intPtr(state.Exploration.States), EdgesDiscovered: intPtr(state.Exploration.Edges),
			Steps: &steps, Taps: intPtr(state.Exploration.Taps), Scrolls: intPtr(state.Exploration.Scrolls),
			ScrollAttempts: intPtr(state.Exploration.ScrollAttempts), ScrollProgress: intPtr(state.Exploration.ScrollProgress), ScrollStalls: intPtr(state.Exploration.ScrollStalls),
			Inputs:     intPtr(state.Exploration.Inputs),
			Backtracks: intPtr(state.Exploration.Backtracks),
		},
		Evidence:       append([]string{}, state.Screenshots...),
		ArtifactErrors: append([]string(nil), state.ArtifactErrors...),
	}
	report.setRunnerCoverage(state.Coverage)
	if report.BusinessCoverage == nil && len(config.BusinessActivities) > 0 {
		// Preserve the declared scope when the archive has no coverage measurements.
		report.BusinessCoverage = &runner.ActivityCoverage{Package: config.Package, CoverageBasis: "business-activities", Declared: len(config.BusinessActivities)}
	}
	if report.ConfigDigest == "" && config.DurationSeconds > 0 && config.ThrottleMillis > 0 {
		report.ConfigDigest = config.EvaluationDigest()
	}
	for _, failure := range state.ArtifactErrors {
		switch {
		case strings.HasPrefix(failure, "manifest:"):
			state.ManifestPath = ""
		case strings.HasPrefix(failure, "evidence index:"):
			state.EvidenceIndexPath = ""
		}
	}
	if state.ManifestPath != "" {
		report.Evidence = append(report.Evidence, state.ManifestPath)
	}
	if state.EvidenceIndexPath != "" {
		report.EvidenceIndex = state.EvidenceIndexPath
		report.Evidence = append(report.Evidence, state.EvidenceIndexPath)
	}
	if state.StartedAt != nil && state.EndedAt != nil {
		duration := state.EndedAt.Sub(*state.StartedAt).Milliseconds()
		report.DurationMillis = &duration
	}
	report.BudgetMillis = int64(max(config.DurationSeconds, state.DurationSeconds)) * 1000
	report.RequireFullDuration = config.RequireFullDuration || state.RequireFullDuration
	reason := state.ExecutionStopReason
	if reason == "" && state.StopReason != "app_crash" && state.StopReason != "app_anr" && state.StopReason != "abnormal_exit" {
		reason = state.StopReason
	}
	engineError := state.ExitCode != 0 || state.Error != "" || reason == "unexpected_exit" || reason == "ui_automation_disconnected"
	verifiedExhaustion := reason == "graph_exhausted" && quality.Continuity != nil && quality.Continuity.FrontierVerified
	report.Completed = !state.Running && !state.Finalizing && (reason == "completed" || verifiedExhaustion) && !engineError
	report.setOutcome(state.Running || state.Finalizing, reason, engineError, &runner.IncidentSummary{
		Available: state.DiagnosticsAvailable, Complete: state.DiagnosticsComplete, Truncated: state.IncidentLogTruncated,
		CrashCount: state.CrashCount, ANRCount: state.ANRCount, NativeCrashCount: state.NativeCrashCount, AbnormalExitCount: state.AbnormalExitCount,
	})
	safety := safetyObservations(report.Metrics)
	report.Safety = &safety
	return report
}

type NexusOptions struct {
	Scenario       string
	Package        string
	EngineVersion  string
	Seed           int64
	DurationMillis int64
}

var (
	coveragePattern = regexp.MustCompile(`activity coverage exact=([0-9]+(?:\.[0-9]+)?)% covered=(\d+)/(\d+)`)
	statesPattern   = regexp.MustCompile(`scene states discovered=(\d+)`)
)

func ParseNexusLog(logText string, options NexusOptions) RunReport {
	report := RunReport{SchemaVersion: SchemaVersion, Engine: "nexus", EngineVersion: options.EngineVersion, Scenario: options.Scenario, Package: options.Package, Seed: options.Seed, Metrics: Metrics{}}
	if options.DurationMillis > 0 {
		report.DurationMillis = &options.DurationMillis
	}
	lines := strings.Split(strings.ReplaceAll(logText, "\r\n", "\n"), "\n")
	motion, scrolls := 0, 0
	for _, line := range lines {
		if strings.Contains(line, "random hit motion ") {
			motion++
		}
		if strings.Contains(line, "scroll activity=") {
			scrolls++
		}
		if match := coveragePattern.FindStringSubmatch(line); len(match) == 4 {
			coverage, _ := strconv.ParseFloat(match[1], 64)
			covered, _ := strconv.Atoi(match[2])
			total, _ := strconv.Atoi(match[3])
			report.Metrics.ActivityCoverage = &coverage
			report.Metrics.ActivityCovered = intPtr(covered)
			report.Metrics.ActivityTotal = intPtr(total)
		}
		if match := statesPattern.FindStringSubmatch(line); len(match) == 2 {
			states, _ := strconv.Atoi(match[1])
			report.Metrics.StatesDiscovered = intPtr(states)
		}
		if strings.Contains(line, "// Monkey finished") {
			report.Completed = true
			report.StopReason = "finished"
		}
		if strings.Contains(line, "FATAL EXCEPTION") || (options.Package != "" && strings.Contains(line, "ANR in "+options.Package)) {
			report.Crashed = true
			report.Evidence = append(report.Evidence, strings.TrimSpace(line))
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "java.lang.SecurityException:") || strings.HasPrefix(trimmed, "Exception in thread ") {
			report.Crashed = true
			if report.Error == "" {
				report.Error = trimmed
			}
			report.Evidence = append(report.Evidence, trimmed)
		}
	}
	if report.Crashed && report.StopReason == "" {
		report.StopReason = "engine_crash"
	}
	report.Metrics.MotionEvents = intPtr(motion)
	report.Metrics.Scrolls = intPtr(scrolls)
	safety := safetyObservations(report.Metrics)
	report.Safety = &safety
	return report
}

func sequenceDigest(steps []exploration.Step) string {
	rows := make([]string, 0, len(steps))
	for _, step := range steps {
		rows = append(rows, strings.Join([]string{step.From, step.Action.ID, step.Action.Type, step.Destination}, "|"))
	}
	sum := sha256.Sum256([]byte(strings.Join(rows, "\n")))
	return hex.EncodeToString(sum[:])
}

func intPtr(value int) *int { return &value }

type MetricDelta struct {
	Name           string   `json:"name"`
	Baseline       *float64 `json:"baseline,omitempty"`
	Candidate      *float64 `json:"candidate,omitempty"`
	Delta          *float64 `json:"delta,omitempty"`
	Comparable     bool     `json:"comparable"`
	HigherIsBetter bool     `json:"higherIsBetter"`
}

type Comparison struct {
	InitialSemanticMatch    string           `json:"initialSemanticMatch"`
	CommonStepWindow        WindowComparison `json:"commonStepWindow"`
	BreadthTolerancePercent float64          `json:"breadthTolerancePercent"`
	Baseline                ComparedRun      `json:"baseline"`
	Candidate               ComparedRun      `json:"candidate"`
	CommonWindow            WindowComparison `json:"commonWindow"`
	SchemaVersion           string           `json:"schemaVersion"`
	Verdict                 string           `json:"verdict"`
	Reasons                 []string         `json:"reasons"`
	Metrics                 []MetricDelta    `json:"metrics"`
}

func Compare(baseline, candidate RunReport, coverageTolerance float64) Comparison {
	return CompareWithTolerances(baseline, candidate, coverageTolerance, DefaultBreadthTolerancePercent)
}

func CompareWithTolerances(baseline, candidate RunReport, coverageTolerance, breadthTolerance float64) Comparison {
	baseline.normalizeLegacyGoStop()
	candidate.normalizeLegacyGoStop()
	// Previously saved Nova reports also marked manual and protective stops as completed.
	baseline.Completed = baseline.completedForEvaluation()
	candidate.Completed = candidate.completedForEvaluation()
	result := Comparison{SchemaVersion: SchemaVersion, Verdict: "pass", Reasons: []string{}, Metrics: []MetricDelta{}}
	result.Baseline, result.Candidate = comparedRun(baseline), comparedRun(candidate)
	result.CommonWindow = commonProgress(baseline, candidate)
	result.InitialSemanticMatch = semanticStartStatus(baseline, candidate)
	result.CommonStepWindow = commonStepProgress(baseline, candidate)
	result.BreadthTolerancePercent = breadthTolerance
	result.Metrics = append(result.Metrics,
		delta("activityCoveragePercent", floatPtr(baseline.Metrics.ActivityCoverage), floatPtr(candidate.Metrics.ActivityCoverage), true),
		delta("statesDiscovered", intFloat(baseline.Metrics.StatesDiscovered), intFloat(candidate.Metrics.StatesDiscovered), true),
		delta("scrolls", intFloat(baseline.Metrics.Scrolls), intFloat(candidate.Metrics.Scrolls), true),
		delta("scrollProgress", intFloat(baseline.Metrics.ScrollProgress), intFloat(candidate.Metrics.ScrollProgress), true),
		delta("inputs", intFloat(baseline.Metrics.Inputs), intFloat(candidate.Metrics.Inputs), true),
	)
	_, sameWindow := comparisonWindows(baseline, candidate)
	if !sameWindow || differentObservedStarts(baseline, candidate) {
		for i := range result.Metrics {
			result.Metrics[i].Comparable, result.Metrics[i].Delta = false, nil
		}
	}
	if !sameCoverageDenominator(baseline, candidate) {
		result.Metrics[0].Comparable, result.Metrics[0].Delta = false, nil
	}
	comparableCoverage := result.Metrics[0].Comparable
	if result.InitialSemanticMatch == "differs" {
		for i := range result.Metrics {
			result.Metrics[i].Comparable, result.Metrics[i].Delta = false, nil
		}
	}
	result.Metrics = append(result.Metrics, qualityDeltas(baseline, candidate)...)
	mismatch := baseline.Scenario != candidate.Scenario || baseline.Package != candidate.Package || (baseline.Seed != 0 && candidate.Seed != 0 && baseline.Seed != candidate.Seed) || (baseline.ConfigDigest != "" && candidate.ConfigDigest != "" && baseline.ConfigDigest != candidate.ConfigDigest)
	if mismatch {
		result.Verdict = "fail"
		result.Reasons = append(result.Reasons, "run configuration, scenario, package or seed differs")
		for i := range result.Metrics {
			result.Metrics[i].Comparable = false
			result.Metrics[i].Delta = nil
		}
	}
	if baseline.executionFailed() {
		result.Verdict = "blocked"
		result.Reasons = append(result.Reasons, "baseline engine failed before a comparable behavior run completed")
		for index := range result.Metrics {
			result.Metrics[index].Comparable = false
			result.Metrics[index].Delta = nil
		}
	}
	if candidate.Crashed || (candidate.Outcome != nil && candidate.executionFailed()) {
		result.Verdict = "fail"
		reason := "candidate crashed"
		if candidate.Outcome != nil {
			reason = candidate.Verdict.Reason
		}
		result.Reasons = append(result.Reasons, reason)
	}
	if candidate.SafetyAudit == nil && ((candidate.Metrics.DangerousActions != nil && *candidate.Metrics.DangerousActions > 0) ||
		(candidate.Metrics.ObservedDangerousActions != nil && *candidate.Metrics.ObservedDangerousActions > 0)) {
		result.Verdict = "fail"
		result.Reasons = append(result.Reasons, "candidate executed dangerous actions")
	}
	if candidate.RunnerQuality != nil && candidate.RunnerQuality.Continuity != nil && candidate.RunnerQuality.Continuity.Status == "failed" {
		result.Verdict = "fail"
		result.Reasons = append(result.Reasons, "candidate exploration continuity failed: "+candidate.RunnerQuality.Continuity.Reason)
	}
	if baseline.RunnerQuality != nil && baseline.RunnerQuality.Continuity != nil && candidate.RunnerQuality != nil &&
		(candidate.RunnerQuality.Continuity == nil || candidate.RunnerQuality.Continuity.Status == "not_tested") && result.Verdict == "pass" {
		result.Verdict = "needs-review"
		result.Reasons = append(result.Reasons, "candidate exploration continuity was unmeasured")
	}
	if candidate.Error != "" && result.Verdict == "pass" {
		result.Verdict = "needs-review"
		result.Reasons = append(result.Reasons, "candidate reported an error")
	}
	if comparableCoverage && *candidate.Metrics.ActivityCoverage+coverageTolerance < *baseline.Metrics.ActivityCoverage && (result.Verdict == "pass" || result.Verdict == "needs-review") {
		result.Verdict = "needs-review"
		result.Reasons = append(result.Reasons, fmt.Sprintf("activity coverage regressed by %.4f percentage points", *baseline.Metrics.ActivityCoverage-*candidate.Metrics.ActivityCoverage))
	}
	if result.Verdict == "pass" || result.Verdict == "needs-review" {
		for _, prefix := range []struct {
			label  string
			window WindowComparison
		}{
			{"equal elapsed time", result.CommonWindow}, {"equal steps", result.CommonStepWindow},
		} {
			if reason := prefix.window.breadthReviewReason(prefix.label, breadthTolerance); reason != "" {
				result.Verdict = "needs-review"
				result.Reasons = append(result.Reasons, reason)
			}
		}
	}
	if !candidate.Completed && result.Verdict == "pass" {
		result.Verdict = "needs-review"
		result.Reasons = append(result.Reasons, "candidate run did not complete cleanly")
	}
	if baseline.Engine == "nova" && !baseline.Completed && !mismatch && !baseline.executionFailed() {
		if result.Verdict != "fail" {
			result.Verdict = "blocked"
		}
		result.Reasons = append(result.Reasons, "baseline exploration did not reach its duration or exhaust its frontier")
		for i := range result.Metrics {
			result.Metrics[i].Comparable = false
			result.Metrics[i].Delta = nil
		}
	}
	if check := candidate.safetyCheckpoint(); check != nil && !check.Passed {
		if check.Reached && check.Error == "" {
			result.Verdict = "fail"
			result.Reasons = append(result.Reasons, "candidate exceeded the declared dangerous action limit")
		} else {
			if result.Verdict == "pass" {
				result.Verdict = "needs-review"
			}
			result.Reasons = append(result.Reasons, "candidate safety audit: "+check.Error)
		}
	}
	if candidate.RequireFullDuration {
		check := candidate.fullDurationCheckpoint(reportEvidenceRefs(candidate))
		switch {
		case !check.Reached || check.Error != "" || len(check.EvidenceRefs) == 0:
			if result.Verdict == "pass" {
				result.Verdict = "needs-review"
			}
			result.Reasons = append(result.Reasons, "candidate full-duration acceptance lacks terminal timing or evidence")
		case !check.Passed:
			result.Verdict = "fail"
			result.Reasons = append(result.Reasons, "candidate did not reach the configured time limit with a duration-based stop")
		}
	}
	if len(result.Reasons) == 0 {
		result.Reasons = append(result.Reasons, "observed regression checks passed")
	}
	if candidate.Metrics.DangerousActions == nil {
		result.Reasons = append(result.Reasons, "candidate dangerous action count was unmeasured")
	}
	return result
}

func delta(name string, baseline, candidate *float64, higherIsBetter bool) MetricDelta {
	value := MetricDelta{Name: name, Baseline: baseline, Candidate: candidate, HigherIsBetter: higherIsBetter, Comparable: baseline != nil && candidate != nil}
	if baseline != nil && candidate != nil {
		difference := *candidate - *baseline
		value.Delta = &difference
	}
	return value
}

func intFloat(value *int) *float64 {
	if value == nil {
		return nil
	}
	converted := float64(*value)
	return &converted
}

func floatPtr(value *float64) *float64 {
	if value == nil {
		return nil
	}
	converted := *value
	return &converted
}

type DeterminismResult struct {
	Deterministic bool     `json:"deterministic"`
	Digests       []string `json:"digests"`
	Reason        string   `json:"reason"`
}

func CheckDeterminism(reports []RunReport) DeterminismResult {
	digests := make([]string, 0, len(reports))
	identity := ""
	for _, report := range reports {
		currentIdentity := fmt.Sprintf("%s|%s|%s|%d", report.Engine, report.EngineVersion, report.Scenario, report.Seed)
		if identity == "" {
			identity = currentIdentity
		}
		if currentIdentity != identity {
			return DeterminismResult{Deterministic: false, Reason: "reports do not share engine, version, scenario, and seed"}
		}
		if report.SequenceDigest == "" {
			return DeterminismResult{Deterministic: false, Reason: "a report has no sequence digest"}
		}
		digests = append(digests, report.SequenceDigest)
	}
	if len(digests) < 2 {
		return DeterminismResult{Deterministic: false, Digests: digests, Reason: "at least two reports are required"}
	}
	sort.Strings(digests)
	for _, digest := range digests[1:] {
		if digest != digests[0] {
			return DeterminismResult{Deterministic: false, Digests: digests, Reason: "action sequence digests differ"}
		}
	}
	return DeterminismResult{Deterministic: true, Digests: digests, Reason: "action sequence digests match"}
}

func Marshal(value any) ([]byte, error) { return json.MarshalIndent(value, "", "  ") }
