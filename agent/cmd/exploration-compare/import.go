package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/evaluation"
	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

func loadArtifact(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), value); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func importGoRun(dir, statePath, scenario, version string) (evaluation.RunReport, error) {
	var report evaluation.RunReport
	var state *exploration.State
	var graph *exploration.Graph
	var steps []exploration.Step
	var receipts []execution.ActionReceipt
	if statePath == "" {
		statePath = filepath.Join(dir, "state.json")
	}
	if err := loadArtifact(statePath, &state); err != nil {
		return report, err
	}
	if err := loadArtifact(filepath.Join(dir, "graph.json"), &graph); err != nil {
		return report, err
	}
	if state == nil || graph == nil || graph.States == nil {
		return report, fmt.Errorf("expected native state and graph with a states array in %s", dir)
	}
	if err := loadArtifact(filepath.Join(dir, "steps.json"), &steps); err != nil {
		return report, err
	}
	if err := loadArtifact(filepath.Join(dir, "receipts.json"), &receipts); err != nil && !errors.Is(err, os.ErrNotExist) {
		return report, err
	}
	// The native writer encodes its empty step and edge slices as JSON null.
	if steps == nil {
		steps = []exploration.Step{}
	}
	if graph.Edges == nil {
		graph.Edges = []exploration.GraphEdge{}
	}
	if state.Incidents == nil || (state.Incidents.CrashCount > 0 && state.Incidents.DistinctJavaCrashes == nil) ||
		(state.Incidents.HasIncidents() && state.Incidents.NavigationInterruptions == nil) {
		incidents, err := runner.ReadArchivedIncidentSummary(dir)
		if err != nil {
			return report, err
		}
		if state.Incidents == nil {
			state.Incidents = incidents
		} else if incidents != nil {
			if state.Incidents.DistinctJavaCrashes == nil && incidents.CrashCount == state.Incidents.CrashCount {
				state.Incidents.DistinctJavaCrashes = incidents.DistinctJavaCrashes
			}
			if state.Incidents.NavigationInterruptions == nil {
				state.Incidents.NavigationInterruptions = incidents.NavigationInterruptions
			}
		}
	}
	exploration.ReconcileIncidentNavigation(state, graph, steps, receipts)
	return evaluation.FromNovaEvidence(scenario, version, *state, *graph, steps, receipts), nil
}

func importRunner(manifestPath, scenario, version string) (evaluation.RunReport, error) {
	var manifest struct {
		Config runner.RunConfig `json:"config"`
		State  *runner.State    `json:"state"`
	}
	if err := loadArtifact(manifestPath, &manifest); err != nil {
		return evaluation.RunReport{}, err
	}
	if manifest.State == nil {
		return evaluation.RunReport{}, fmt.Errorf("%s: missing runner state", manifestPath)
	}
	m := &manifest.State.Exploration
	needReason := manifest.State.ExecutionStopReason == "" && (manifest.State.StopReason == "app_crash" || manifest.State.StopReason == "abnormal_exit" || manifest.State.StopReason == "app_anr")
	needExhaustion := m.Continuity != nil && m.Continuity.LastExhaustion == nil && m.Continuity.Reason == "exploration_stalled"
	needProgress := m.Progress == nil || m.Progress.StepPrefix == nil
	if m.EventTiming == nil || m.Continuity == nil || needExhaustion || needProgress || m.WindowRecoveryMetrics == (execution.WindowRecoveryMetrics{}) || m.Navigation == nil || m.Navigation.SameActivityPages == nil || m.RelaunchYield == nil || m.ObservedSemanticTransitions == nil || needReason {
		measured, reason, err := runner.ReadArchivedExplorationMetricsSince(filepath.Dir(manifestPath), manifest.Config.Package, manifest.State.RequestID, manifest.State.StartedAt)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return evaluation.RunReport{}, err
		}
		if m.WindowRecoveryMetrics == (execution.WindowRecoveryMetrics{}) {
			m.WindowRecoveryMetrics = measured.WindowRecoveryMetrics
		}
		if m.EventTiming == nil {
			m.EventTiming = measured.EventTiming
		}
		if m.Navigation == nil {
			m.Navigation = measured.Navigation
		} else if m.Navigation.SameActivityPages == nil && measured.Navigation != nil {
			m.Navigation.SameActivityPages = measured.Navigation.SameActivityPages
		}
		if needProgress && measured.Progress != nil {
			m.Progress = measured.Progress
		}
		if m.Continuity == nil {
			m.Continuity = measured.Continuity
		} else if needExhaustion && measured.Continuity != nil {
			m.Continuity.LastExhaustion = measured.Continuity.LastExhaustion
		}
		if m.RelaunchYield == nil {
			m.RelaunchYield = measured.RelaunchYield
		}
		if m.ObservedSemanticTransitions == nil {
			m.ObservedSemanticTransitions = measured.ObservedSemanticTransitions
		}
		if needReason && reason != "" {
			manifest.State.ExecutionStopReason = reason
		}
	}
	if manifest.State.CrashCount > 0 && manifest.State.DistinctJavaCrashes == nil {
		summary, err := runner.ReadArchivedIncidentSummary(filepath.Dir(manifestPath))
		if err != nil {
			return evaluation.RunReport{}, err
		}
		if summary != nil && summary.CrashCount == manifest.State.CrashCount {
			manifest.State.DistinctJavaCrashes = summary.DistinctJavaCrashes
		}
	}
	for _, sidecar := range []struct {
		name string
		dest **runner.ActivityCoverage
	}{
		{"activity_coverage.json", &manifest.State.Coverage},
		{"business_coverage.json", &manifest.State.BusinessCoverage},
	} {
		var coverage *runner.ActivityCoverage
		err := loadArtifact(filepath.Join(filepath.Dir(manifestPath), sidecar.name), &coverage)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return evaluation.RunReport{}, err
		}
		if coverage != nil {
			if coverage.Package != "" && manifest.Config.Package != "" && coverage.Package != manifest.Config.Package {
				return evaluation.RunReport{}, fmt.Errorf("%s belongs to a different package from the runner manifest", sidecar.name)
			}
			*sidecar.dest = coverage
		}
	}
	return evaluation.FromRunner(scenario, version, manifest.Config, *manifest.State), nil
}

type sampledCounters struct {
	Timestamp time.Time `json:"timestamp"`
	UTC       time.Time `json:"utc"`
	evaluation.HealthTotals
}

func (s sampledCounters) sample() (evaluation.HealthSample, error) {
	t := s.Timestamp
	if t.IsZero() {
		t = s.UTC
	} else if !s.UTC.IsZero() && !s.UTC.Equal(t) {
		return evaluation.HealthSample{}, errors.New("conflicting timestamp and utc")
	}
	if t.IsZero() {
		return evaluation.HealthSample{}, errors.New("health sample requires timestamp or utc")
	}
	return evaluation.HealthSample{Timestamp: t.UTC(), HealthTotals: s.HealthTotals}, nil
}

func readHealthSamples(path string) ([]evaluation.HealthSample, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	var rows []sampledCounters
	if len(data) > 0 && data[0] == '[' {
		if err := json.Unmarshal(data, &rows); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	} else {
		decoder := json.NewDecoder(bytes.NewReader(data))
		for {
			var row sampledCounters
			if err := decoder.Decode(&row); err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			rows = append(rows, row)
		}
	}
	samples := make([]evaluation.HealthSample, 0, len(rows))
	for i, row := range rows {
		sample, err := row.sample()
		if err != nil {
			return nil, fmt.Errorf("%s sample %d: %w", path, i+1, err)
		}
		samples = append(samples, sample)
	}
	return samples, nil
}

func importHealth(samplesPath, totalsPath, goDir string, start, end *time.Time, gap time.Duration) (*evaluation.HealthMetrics, error) {
	if gap <= 0 {
		return nil, errors.New("-max-sample-gap must be positive")
	}
	explicitSamples := samplesPath != ""
	if !explicitSamples && goDir != "" {
		samplesPath = filepath.Join(goDir, "health-samples.json")
	}
	var samples []evaluation.HealthSample
	if samplesPath != "" {
		all, err := readHealthSamples(samplesPath)
		if err != nil && (explicitSamples || !errors.Is(err, os.ErrNotExist)) {
			return nil, err
		}
		for _, s := range all {
			if (start == nil || !s.Timestamp.Before(*start)) && (end == nil || !s.Timestamp.After(*end)) {
				samples = append(samples, s)
			}
		}
	}
	var final evaluation.HealthTotals
	if totalsPath != "" {
		var row sampledCounters
		if err := loadArtifact(totalsPath, &row); err != nil {
			return nil, err
		}
		sample, err := row.sample()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", totalsPath, err)
		}
		if end != nil && sample.Timestamp.Equal(*end) {
			final = sample.HealthTotals
		}
	} else if len(samples) > 0 && end != nil && samples[len(samples)-1].Timestamp.Equal(*end) {
		final = samples[len(samples)-1].HealthTotals
	}
	if len(samples) == 0 && final == (evaluation.HealthTotals{}) {
		return nil, nil
	}
	result := evaluation.EvaluateHealth(samples, final, gap)
	return &result, nil
}
