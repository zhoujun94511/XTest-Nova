package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
	"github.com/zhoujun94511/xtest-nova/agent/internal/recordreplay"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
	"github.com/zhoujun94511/xtest-nova/agent/internal/sessionpolicy"
)

type monkeyTargetPlan struct {
	policy      exploration.Config
	token       string
	requestID   string
	fingerprint string
	cases       map[string]recordreplay.Case
	progress    map[string]int
	used        map[string]bool
}

const targetReplayTimeout = 5 * time.Minute

func targetCaseKey(activity, task, caseName string) string {
	if pkg, class, ok := strings.Cut(activity, "/"); ok {
		if strings.HasPrefix(class, ".") {
			class = pkg + class
		}
		activity = class
	}
	return activity + "\x00" + task + "\x00" + caseName
}

func monkeyTargetFingerprint(config runner.RunConfig) string {
	encoded, _ := json.Marshal(struct {
		Package         string                        `json:"package"`
		Cases           []runner.TargetCase           `json:"cases"`
		Flags           []string                      `json:"controlBlacklist,omitempty"`
		Regions         []sessionpolicy.ControlRegion `json:"blockedRegions,omitempty"`
		StopOnScreenOff bool                          `json:"stopOnScreenOff,omitempty"`
	}{Package: config.Package, Cases: config.TargetCases, Flags: config.ControlBlacklist, Regions: config.BlockedRegions, StopOnScreenOff: config.StopOnScreenOff})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func (a *API) prepareMonkeyTargetPlan(config *runner.RunConfig) (*monkeyTargetPlan, error) {
	if len(config.TargetCases) == 0 {
		return nil, nil
	}
	if a.recordReplay == nil {
		return nil, errors.New("record/replay engine unavailable")
	}
	for _, target := range config.TargetCases {
		found := false
		for _, activity := range config.TargetActivities {
			found = found || activity == target.Activity
		}
		if !found {
			config.TargetActivities = append(config.TargetActivities, target.Activity)
		}
	}
	fingerprint := monkeyTargetFingerprint(*config)
	a.monkeyTargetMu.Lock()
	existing := a.monkeyTarget
	if existing != nil && config.RequestID != "" && existing.requestID == config.RequestID && existing.fingerprint == fingerprint {
		config.TargetToken = existing.token
		a.monkeyTargetMu.Unlock()
		return existing, nil
	}
	a.monkeyTargetMu.Unlock()
	summaries, err := a.recordReplay.Cases(config.Package)
	if err != nil {
		return nil, err
	}
	buffer := make([]byte, 16)
	if _, err = rand.Read(buffer); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(buffer)
	if config.RequestID == "" {
		config.RequestID = "monkey-target-" + token
	}
	config.TargetToken = token
	plan := &monkeyTargetPlan{policy: exploration.Config{Package: config.Package, ControlBlacklist: config.ControlBlacklist, BlockedRegions: config.BlockedRegions, StopOnScreenOff: config.StopOnScreenOff}, token: token, requestID: config.RequestID, fingerprint: fingerprint, cases: map[string]recordreplay.Case{}, used: map[string]bool{}}
	for _, target := range config.TargetCases {
		var selected string
		for _, summary := range summaries {
			if summary.Task == target.Task && summary.Name == target.Case {
				selected = summary.ID
				break // Cases is newest-first; use the latest matching signed case.
			}
		}
		if selected == "" {
			return nil, fmt.Errorf("target-page case not found: %s/%s", target.Task, target.Case)
		}
		value, loadErr := a.recordReplay.LoadCase(selected)
		if loadErr != nil || value.Package != config.Package {
			if loadErr != nil {
				return nil, loadErr
			}
			return nil, errors.New("target-page case package mismatch")
		}
		key := targetCaseKey(target.Activity, target.Task, target.Case)
		if _, duplicate := plan.cases[key]; duplicate {
			return nil, errors.New("duplicate target-page case mapping")
		}
		plan.cases[key] = value
	}
	return plan, nil
}

func (a *API) setMonkeyTargetPlan(plan *monkeyTargetPlan) {
	a.monkeyTargetMu.Lock()
	a.monkeyTarget = plan
	a.monkeyTargetMu.Unlock()
}

func (a *API) clearMonkeyTargetPlan() {
	a.monkeyTargetMu.Lock()
	a.monkeyTarget = nil
	a.monkeyTargetMu.Unlock()
}

func (a *API) runMonkeyTargetCase(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	var request struct {
		Observed string `json:"observedActivity,omitempty"`
		Token    string `json:"token"`
		Activity string `json:"activity"`
		Task     string `json:"task,omitempty"`
		Case     string `json:"case"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	key := targetCaseKey(strings.TrimSpace(request.Activity), strings.TrimSpace(request.Task), strings.TrimSpace(request.Case))
	a.executionMu.Lock()
	a.monkeyTargetMu.Lock()
	plan := a.monkeyTarget
	if plan == nil || request.Token == "" || request.Token != plan.token || plan.used[key] {
		a.monkeyTargetMu.Unlock()
		a.executionMu.Unlock()
		fail(w, http.StatusForbidden, errors.New("invalid or already-used target-page case token"))
		return
	}
	value, ok := plan.cases[key]
	runnerState := a.runner.State()
	active := runnerState.Running && runnerState.RequestID == plan.requestID
	if !active && a.explorer != nil {
		explored := a.explorer.State()
		active = (explored.Running || explored.Stopping || explored.Finalizing) && explored.RequestID == plan.requestID
	}
	if !ok || !active {
		a.monkeyTargetMu.Unlock()
		a.executionMu.Unlock()
		fail(w, http.StatusConflict, errors.New("target-page case is not active for this Monkey run"))
		return
	}
	observed := request.Observed
	if observed == "" {
		observed = request.Activity
	}
	start := plan.progress[key]
	plan.used[key] = true
	a.monkeyTargetMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), targetReplayTimeout)
	defer cancel()
	state, ready, err := a.startGuide(ctx, value, start, request.Activity, observed, "", execution.Identity{}, plan.policy)
	a.executionMu.Unlock()
	advanced, completed, err := a.finishGuide(ctx, plan, key, value, state, ready, err)
	if errors.Is(err, exploration.ErrTargetScreenOff) {
		writeJSON(w, http.StatusOK, map[string]any{"screenOff": true})
		return
	}
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	a.monkeyTargetMu.Lock()
	completedActions := plan.progress[key]
	a.monkeyTargetMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "completed": completed, "advanced": advanced, "completedActions": completedActions})
}

func (a *API) startGuide(ctx context.Context, value recordreplay.Case, start int, configured, observed, doc string, owner execution.Identity, policy exploration.Config) (recordreplay.ReplayState, bool, error) {
	end, ready := a.recordReplay.GuidedRange(ctx, value, start, configured, observed, doc)
	if !ready {
		return recordreplay.ReplayState{}, false, nil
	}
	if owner.SessionID != "" {
		exploration.RecordHostedReplayInput(ctx, observed)
	}
	config := recordreplay.ReplayConfig{Execute: true, Speed: 1, Case: value, ResumeFrom: start, EndBefore: end, StrictTarget: true, HostOwner: owner}
	// Every hosted replay must pass through the same automatic safety policy as
	// ordinary exploration. Explicit user guards add restrictions, but they do
	// not opt a signed target case out of account-removal and irreversible-page
	// protection.
	if a.explorer == nil {
		if policy.StopOnScreenOff || len(policy.ControlBlacklist)+len(policy.BlockedRegions) > 0 {
			return recordreplay.ReplayState{}, true, errors.New("host input policy unavailable")
		}
	} else {
		if policy.StopOnScreenOff {
			config.ScreenOff = a.explorer.ScreenOff
		}
		policy.Package = value.Package
		config.CheckInput = func(ctx context.Context, paths [][4]int, focus bool) error {
			return a.explorer.CheckHostedInput(ctx, policy, paths, focus)
		}
	}
	state, err := a.recordReplay.StartReplay(ctx, config)
	return state, true, err
}

func (a *API) finishGuide(ctx context.Context, plan *monkeyTargetPlan, key string, value recordreplay.Case, state recordreplay.ReplayState, ready bool, startErr error) (bool, bool, error) {
	if !ready || startErr != nil {
		a.releaseTargetCase(plan, key)
		return false, false, startErr
	}
	state, err := a.waitTargetReplay(ctx, state)
	a.monkeyTargetMu.Lock()
	defer a.monkeyTargetMu.Unlock()
	if a.monkeyTarget != plan {
		return false, false, execution.ErrOwnerMismatch
	}
	if err != nil && (state.Running || state.Stopping || errors.Is(err, execution.ErrOwnerMismatch)) {
		return false, false, err
	}
	if plan.progress == nil {
		plan.progress = map[string]int{}
	}
	advanced := state.Completed > plan.progress[key]
	plan.progress[key] = state.Completed
	completed := state.StopReason == "completed" && state.Completed == len(value.Actions)
	// A partially injected gesture or failed assertion cannot be repeated safely.
	plan.used[key] = completed || state.StopReason == "input_failed" || state.StopReason == "assertion_failed"
	if err != nil {
		return advanced, false, err
	}
	if state.StopReason == "screen_off" {
		return advanced, false, exploration.ErrTargetScreenOff
	}
	if state.StopReason != "completed" && state.StopReason != "target_not_ready" {
		return advanced, false, fmt.Errorf("target case stopped: %s: %s", state.StopReason, state.Error)
	}
	return advanced, completed, nil
}

func (a *API) playGuidedTarget(ctx context.Context, observed, document string, target exploration.TargetCase) (bool, bool, error) {
	key := targetCaseKey(target.Activity, target.Task, target.Case)
	a.monkeyTargetMu.Lock()
	plan := a.monkeyTarget
	if plan == nil || plan.used[key] {
		a.monkeyTargetMu.Unlock()
		return false, false, nil
	}
	value, ok := plan.cases[key]
	if !ok {
		a.monkeyTargetMu.Unlock()
		return false, false, nil
	}
	start := plan.progress[key]
	plan.used[key] = true
	a.monkeyTargetMu.Unlock()
	owner, _ := a.explorer.ExecutionIdentity()
	bounded, cancel := context.WithTimeout(ctx, targetReplayTimeout)
	defer cancel()
	state, ready, err := a.startGuide(bounded, value, start, target.Activity, observed, document, owner, plan.policy)
	return a.finishGuide(bounded, plan, key, value, state, ready, err)
}

func (a *API) waitTargetReplay(ctx context.Context, state recordreplay.ReplayState) (recordreplay.ReplayState, error) {
	identity := state.Identity
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for state.Running || state.Stopping || state.Finalizing {
		select {
		case <-ctx.Done():
			stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			stopped, err := a.recordReplay.StopReplayOwned(stopCtx, identity.SessionID, identity.OwnerToken)
			cancel()
			if stopped.Identity.SessionID != identity.SessionID {
				return state, execution.ErrOwnerMismatch
			}
			if stopped.Running || stopped.Stopping {
				return stopped, errors.Join(ctx.Err(), exploration.ErrTargetReplayStillActive, err)
			}
			return stopped, errors.Join(ctx.Err(), err)
		case <-ticker.C:
			current := a.recordReplay.ReplayState()
			if current.Identity.SessionID != identity.SessionID {
				return state, execution.ErrOwnerMismatch
			}
			state = current
		}
	}
	return state, nil
}

func targetCaseCompleted(state recordreplay.ReplayState) bool {
	return !state.Running && !state.Stopping && state.StopReason == "completed"
}

func (a *API) releaseTargetCase(plan *monkeyTargetPlan, key string) {
	a.monkeyTargetMu.Lock()
	if a.monkeyTarget == plan {
		plan.used[key] = false
	}
	a.monkeyTargetMu.Unlock()
}
