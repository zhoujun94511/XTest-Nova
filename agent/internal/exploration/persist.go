package exploration

import (
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/zhoujun94511/xtest-nova/agent/internal/artifacts"
	"github.com/zhoujun94511/xtest-nova/agent/internal/evidence"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

func (m *Manager) SetActivitySource(source runner.ActivitySource) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.activitySource = source
}

func (m *Manager) persistArtifacts(config Config, incidents *incidentSession) {
	m.mu.Lock()
	root, identity := m.artifactRoot, m.identity
	state, graph, steps, receipts, health := m.reportSnapshotLocked()
	source := m.activitySource
	observed := make([]string, 0, len(m.firstObservedAt))
	for activity := range m.firstObservedAt {
		observed = append(observed, activity)
	}
	var business *runner.ActivityCoverage
	if len(config.BusinessActivities) > 0 {
		businessObserved := make([]string, 0, len(m.activities))
		for activity := range m.activities {
			businessObserved = append(businessObserved, activity)
		}
		coverage := config.BusinessScope.ObservedCoverage(config.Package, businessObserved, m.firstObservedAt, state.StopReason)
		business = &coverage
	}
	m.mu.Unlock()
	if root == "" {
		return
	}
	var transaction *artifacts.DirectoryTransaction
	var destination, working string
	var err error
	if incidents != nil {
		destination, working = incidents.directory, incidents.directory
	}
	if destination == "" {
		transaction, err = artifacts.NewDeviceSessionTransaction(root, config.Package, "Exploration")
		if err != nil {
			m.setPersistenceError(err)
			return
		}
		defer func() { _ = transaction.Abort() }()
		destination, working = transaction.Final, transaction.Staging
	}
	state.Finalizing = false
	state.ArtifactDir = filepath.ToSlash(destination)
	state.EvidenceIndexPath = filepath.ToSlash(filepath.Join(destination, "evidence.json"))
	var stagingPaths []string
	if source != nil || len(config.ExpectedActivities) > 0 {
		coverage := runner.BuildActivityCoverage(config.Package, observed, config.ExpectedActivities, source)
		state.Coverage = &coverage
		state.ActivityTotal, state.ActivityCovered, state.ActivityCoverage = coverage.Declared, len(coverage.Covered), coverage.CoveragePercent
		m.mu.Lock()
		m.state.Coverage, m.state.ActivityTotal, m.state.ActivityCovered, m.state.ActivityCoverage = &coverage, state.ActivityTotal, state.ActivityCovered, state.ActivityCoverage
		m.mu.Unlock()
		coveragePath := filepath.Join(working, "activity_coverage.json")
		if err := coverage.Write(coveragePath); err != nil {
			m.setPersistenceError(err)
			return
		}
		stagingPaths = append(stagingPaths, coveragePath, filepath.Join(working, "activity_coverage.txt"))
	}
	if business != nil {
		state.BusinessCoverage = business
		m.mu.Lock()
		m.state.BusinessCoverage = business
		m.mu.Unlock()
		coveragePath := filepath.Join(working, "business_coverage.json")
		if err := business.Write(coveragePath); err != nil {
			m.setPersistenceError(err)
			return
		}
		stagingPaths = append(stagingPaths, coveragePath, filepath.Join(working, "business_coverage.txt"))
	}
	if incidents != nil {
		input := runner.ExplorationIncidentCapture{Logs: incidents.logs, StreamAvailable: incidents.stream != nil && incidents.err == nil, Truncated: incidents.truncated, Taps: incidents.taps, Relaunches: incidents.relaunches}
		if state.EndedAt != nil {
			input.EndedAt = *state.EndedAt
		}
		if incidents.stream != nil {
			input.Pictures = incidents.stream.Screenshots()
		}
		summary, paths, archiveErr := runner.FinalizeExplorationIncidents(working, config.Package, incidents.startedAt, input, incidents.collectDevice)
		state.Incidents = &summary
		m.mu.Lock()
		m.state.Incidents = &summary
		for _, event := range summary.NavigationInterruptions {
			m.interruptNavigationLocked(nil, event)
		}
		if len(summary.NavigationInterruptions) != 0 {
			updated, g, s, r, _ := m.reportSnapshotLocked()
			state.DiscoveredEdges, state.EffectiveActions, state.IneffectiveActions = updated.DiscoveredEdges, updated.EffectiveActions, updated.IneffectiveActions
			state.ScrollProgress, state.ScrollStalls, state.LastSpecialLanding = updated.ScrollProgress, updated.ScrollStalls, updated.LastSpecialLanding
			graph, steps, receipts = g, s, r
		}
		m.mu.Unlock()
		if archiveErr != nil {
			state.IncidentCaptureError = strings.TrimSpace(state.IncidentCaptureError + "\narchive incidents: " + archiveErr.Error())
			m.mu.Lock()
			m.state.IncidentCaptureError = state.IncidentCaptureError
			m.mu.Unlock()
		}
		for _, relative := range paths {
			stagingPaths = append(stagingPaths, filepath.Join(working, relative))
		}
	}
	semantics := make(map[string]string, len(graph.States))
	for _, n := range graph.States {
		semantics[n.Fingerprint] = n.Semantic
	}
	IndexActionTimeline(state, receipts).annotateReplayWork(steps, semantics)
	for _, file := range []struct {
		name  string
		value any
	}{{"graph.json", graph}, {"steps.json", steps}, {"receipts.json", receipts}, {"state.json", state}, {"health-samples.json", health}} {
		path := filepath.Join(working, file.name)
		stagingPaths = append(stagingPaths, path)
		content, marshalErr := json.MarshalIndent(file.value, "", "  ")
		if marshalErr != nil {
			err = marshalErr
			break
		}
		if writeErr := artifacts.WriteFileAtomic(path, append(content, '\n'), 0o644); writeErr != nil {
			err = writeErr
			break
		}
	}
	if err == nil {
		stagingIndexPath := filepath.Join(working, "evidence.json")
		index := evidence.BuildForPublication(working, destination, config.Package, "", identity, stagingPaths)
		err = evidence.Write(stagingIndexPath, index)
		if err == nil && transaction != nil {
			err = transaction.Commit()
		}
		if err == nil {
			err = artifacts.PruneSessions(filepath.Dir(destination), artifacts.MaxSessionsPerKind, destination)
		}
		if err == nil {
			m.mu.Lock()
			m.state.ArtifactDir, m.state.EvidenceIndexPath = state.ArtifactDir, state.EvidenceIndexPath
			m.mu.Unlock()
			return
		}
	}
	m.setPersistenceError(err)
}

func (m *Manager) setPersistenceError(err error) {
	if err == nil {
		return
	}
	m.mu.Lock()
	if m.state.Error == "" {
		m.state.Error = "persist exploration: " + err.Error()
	} else {
		m.state.Error += "; persist exploration: " + err.Error()
	}
	m.mu.Unlock()
}
