package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/evaluation"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

func (a *API) registerExplorationRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /v1/exploration/controls", func(w http.ResponseWriter, r *http.Request) {
		if !a.requireExplorer(w) {
			return
		}
		choices, err := a.explorer.ControlChoices(r.Context(), r.URL.Query().Get("package"))
		if err != nil {
			fail(w, http.StatusConflict, err)
			return
		}
		writeJSON(w, http.StatusOK, choices)
	})
	m.HandleFunc("POST /v1/exploration/preview", a.explorationPreview)
	m.HandleFunc("POST /v1/exploration/sessions", a.startExploration)
	m.HandleFunc("GET /v1/exploration/sessions/current", a.explorationState)
	m.HandleFunc("DELETE /v1/exploration/sessions/current", a.stopExploration)
	m.HandleFunc("GET /v1/exploration/graph", a.explorationGraph)
	m.HandleFunc("GET /v1/exploration/steps", a.explorationSteps)
	m.HandleFunc("GET /v1/exploration/receipts", a.explorationReceipts)
	m.HandleFunc("GET /v1/exploration/report", a.explorationReport)
	m.HandleFunc("GET /v1/monkey/report", a.monkeyReport)
}

func (a *API) monkeyReport(w http.ResponseWriter, r *http.Request) {
	scenario := r.URL.Query().Get("scenario")
	if scenario == "" {
		scenario = "unspecified"
	}
	if a.explorer != nil && useExplorationForMonkey(a.explorer.State(), a.runner.State()) {
		writeJSON(w, http.StatusOK, a.goExplorationReport(scenario))
		return
	}
	state := a.runner.State()
	report := evaluation.FromRunner(scenario, Version, runner.RunConfig{RequestID: state.RequestID, Package: state.Package, Seed: state.Seed}, state)
	writeJSON(w, http.StatusOK, report)
}

func (a *API) prepareExplorationTargets(config *exploration.Config) (*monkeyTargetPlan, error) {
	run := runner.RunConfig{RequestID: config.RequestID, Package: config.Package, ControlBlacklist: config.ControlBlacklist, BlockedRegions: config.BlockedRegions, StopOnScreenOff: config.StopOnScreenOff}
	for _, target := range config.TargetCases {
		run.TargetCases = append(run.TargetCases, runner.TargetCase{Activity: target.Activity, Task: target.Task, Case: target.Case})
	}
	plan, err := a.prepareMonkeyTargetPlan(&run)
	config.RequestID = run.RequestID
	return plan, err
}

func (a *API) startPlannedExploration(r *http.Request, config exploration.Config, plan *monkeyTargetPlan) (exploration.State, error) {
	return a.explorer.StartContextOnAccepted(r.Context(), config, func() {
		a.setMonkeyTargetPlan(plan)
		if plan == nil {
			a.explorer.SetTargetReplay(nil)
		} else {
			a.explorer.SetTargetGuide(a.playGuidedTarget)
		}
	})
}

func useExplorationForMonkey(explored exploration.State, runnerState runner.State) bool {
	explorationActive := explored.Running || explored.Stopping || explored.Finalizing
	runnerActive := runnerState.Running || runnerState.Finalizing
	if explorationActive != runnerActive {
		return explorationActive
	}
	if explored.StartedAt == nil {
		return false
	}
	if runnerState.StartedAt == nil {
		return true
	}
	return !explored.StartedAt.Before(*runnerState.StartedAt)
}

func (a *API) explorationReport(w http.ResponseWriter, r *http.Request) {
	if !a.requireExplorer(w) {
		return
	}
	scenario := r.URL.Query().Get("scenario")
	if scenario == "" {
		scenario = "unspecified"
	}
	writeJSON(w, http.StatusOK, a.goExplorationReport(scenario))
}

func (a *API) goExplorationReport(scenario string) evaluation.RunReport {
	state, graph, steps, receipts, samples := a.explorer.ReportSnapshot()
	report := evaluation.FromNovaEvidence(scenario, Version, state, graph, steps, receipts)
	if len(samples) > 0 {
		observations := make([]evaluation.HealthSample, 0, len(samples))
		for _, s := range samples {
			observations = append(observations, evaluation.HealthSample{Timestamp: s.Timestamp, HealthTotals: evaluation.HealthTotals{
				Attempts: s.Attempts, Successes: s.Successes, Fallbacks: s.Fallbacks, EmptyTrees: s.EmptyTrees,
				HTTP503: s.HTTP503, Steps: s.Steps, States: s.States, Recoveries: s.Recoveries,
			}})
		}
		health := evaluation.EvaluateHealth(observations, observations[len(observations)-1].HealthTotals, 90*time.Second)
		report.Health = &health
	}
	return report
}

func (a *API) requireExplorer(w http.ResponseWriter) bool {
	if a.explorer == nil {
		fail(w, http.StatusServiceUnavailable, errors.New("exploration engine unavailable"))
		return false
	}
	return true
}

func decodeExplorationJSON(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		fail(w, http.StatusBadRequest, err)
		return false
	}
	return true
}

func (a *API) explorationPreview(w http.ResponseWriter, r *http.Request) {
	if !a.requireExplorer(w) {
		return
	}
	var request struct {
		Package string            `json:"package"`
		Rules   exploration.Rules `json:"rules,omitempty"`
	}
	if !decodeExplorationJSON(w, r, &request) {
		return
	}
	analysis, err := a.explorer.Preview(r.Context(), request.Package, request.Rules)
	if err != nil {
		failHierarchy(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "analysis": analysis})
}

func (a *API) startExploration(w http.ResponseWriter, r *http.Request) {
	if !a.requireExplorer(w) {
		return
	}
	config := exploration.DefaultConfig()
	if !decodeExplorationJSON(w, r, &config) {
		return
	}
	if config.VersionCode <= 0 && a.apps != nil {
		if info, err := a.apps.Info(r.Context(), config.Package); err == nil && info.VersionCode > 0 {
			config.VersionCode = info.VersionCode
		}
	}
	a.executionMu.Lock()
	defer a.executionMu.Unlock()
	if a.shuttingDown {
		fail(w, http.StatusServiceUnavailable, errors.New("agent is shutting down"))
		return
	}
	runnerState := a.runner.State()
	if runnerState.Running || runnerState.Finalizing {
		fail(w, http.StatusConflict, errors.New("random runner session already active"))
		return
	}
	if a.recordReplay != nil {
		recording, replay := a.recordReplay.RecordingState(), a.recordReplay.ReplayState()
		if recording.Running || recording.Stopping || recording.Finalizing || replay.Running || replay.Stopping || replay.Finalizing {
			fail(w, http.StatusConflict, errors.New("record or replay session already active"))
			return
		}
	}
	plan, err := a.prepareExplorationTargets(&config)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	state, err := a.startPlannedExploration(r, config, plan)
	if err != nil {
		failHierarchy(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusAccepted, state)
}

func (a *API) explorationState(w http.ResponseWriter, _ *http.Request) {
	if a.requireExplorer(w) {
		writeJSON(w, http.StatusOK, a.explorer.State())
	}
}

func (a *API) stopExploration(w http.ResponseWriter, r *http.Request) {
	if !a.requireExplorer(w) {
		return
	}
	sessionID, ownerToken := executionCredentials(r)
	state, err := a.explorer.StopOwned(r.Context(), sessionID, ownerToken)
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (a *API) explorationGraph(w http.ResponseWriter, _ *http.Request) {
	if a.requireExplorer(w) {
		writeJSON(w, http.StatusOK, a.explorer.Graph())
	}
}

func (a *API) explorationSteps(w http.ResponseWriter, _ *http.Request) {
	if a.requireExplorer(w) {
		writeJSON(w, http.StatusOK, a.explorer.Steps())
	}
}

func (a *API) explorationReceipts(w http.ResponseWriter, _ *http.Request) {
	if a.requireExplorer(w) {
		writeJSON(w, http.StatusOK, map[string]any{"receipts": a.explorer.Receipts()})
	}
}
