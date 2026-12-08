package exploration

import (
	"errors"
	"time"
)

const timedAdCold = "ad_warm_return_cold"
const timedAdColdReserve = 2*relaunchCommandTimeout + initialAsyncSettleDuration

var errAdColdBudget = errors.New("remaining ad recovery budget was spent while resolving the launcher")

const relaunchObservationWindow = 30 * time.Second
const relaunchCommandTimeout = 5 * time.Second

// A warm launcher reuses the target process and its task. The normal startup
// settle hold is sufficient for that command. The longer window remains for a
// cold launch, where Android must recreate the process and initial task.
const frontierWarmObservationWindow = initialAsyncSettleDuration

func frontierLauncherObservationWindow(cold bool) time.Duration {
	if cold {
		return relaunchObservationWindow
	}
	return frontierWarmObservationWindow
}

type recoverySource struct {
	BlockedSince     time.Time `json:"blockedSince,omitzero"`
	Foreground       string    `json:"foreground,omitempty"`
	Activity         string    `json:"activity,omitempty"`
	Semantic         string    `json:"semantic,omitempty"`
	SceneFingerprint string    `json:"sceneFingerprint,omitempty"`
	TargetSemantic   string    `json:"targetSemantic,omitempty"`
	TargetActionID   string    `json:"targetActionId,omitempty"`
	Reason           string    `json:"reason"`
}

// RecoveryActionEvent records the outcome of a recovery command that does
// not force-stop the process. A successful command does not prove UI progress.
type RecoveryActionEvent struct {
	recoverySource
	Branch       string    `json:"branch"`
	StepID       string    `json:"stepId,omitempty"`
	RequestedAt  time.Time `json:"requestedAt"`
	FinishedAt   time.Time `json:"finishedAt"`
	BudgetMillis *int64    `json:"budgetMillis,omitempty"`
	Status       string    `json:"status"`
	Error        string    `json:"error,omitempty"`
}

func (m *Manager) remainingBudgetLocked(config Config, at time.Time) *int64 {
	if config.DurationSeconds <= 0 || m.state.StartedAt == nil {
		return nil
	}
	millis := max(m.state.StartedAt.Add(time.Duration(config.DurationSeconds)*time.Second).Sub(at).Milliseconds(), 0)
	return &millis
}

func (m *Manager) noteRecovery(source recoverySource, branch, stepID string, started time.Time, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	event := RecoveryActionEvent{recoverySource: source, Branch: branch, StepID: stepID, RequestedAt: started,
		FinishedAt: time.Now().UTC(), BudgetMillis: m.remainingBudgetLocked(m.config, started), Status: "executed"}
	if err != nil {
		event.Status, event.Error = "command_failed", err.Error()
	}
	m.state.RecoveryActions = append(m.state.RecoveryActions, event)
}

func (m *Manager) beginRelaunchLocked(config Config, source recoverySource, branch string, now time.Time) (int, bool) {
	event := RelaunchEvent{Reason: source.Reason, Branch: branch, Activity: source.Activity, Foreground: source.Foreground,
		Semantic: source.Semantic, SceneFingerprint: source.SceneFingerprint, TargetSemantic: source.TargetSemantic, TargetActionID: source.TargetActionID,
		RequestedAt: now, BlockedSince: source.BlockedSince, Status: "requested"}
	event.BudgetMillis = m.remainingBudgetLocked(config, now)
	// Reserve time for both shell commands as well as the observation window.
	reserve := 2*relaunchCommandTimeout + relaunchObservationWindow
	if branch == timedAdCold {
		reserve = timedAdColdReserve
	}
	if event.BudgetMillis != nil && *event.BudgetMillis < reserve.Milliseconds() {
		// An identical decision during the remaining session has no new outcome.
		if n := len(m.state.Relaunches); n > 0 {
			last := m.state.Relaunches[n-1]
			if last.Status == "skipped_budget" && last.Activity == event.Activity && last.Semantic == event.Semantic &&
				last.Reason == event.Reason && last.Branch == event.Branch && last.SceneFingerprint == event.SceneFingerprint {
				return n - 1, false
			}
		}
		event.Status = "skipped_budget"
		m.state.Relaunches = append(m.state.Relaunches, event)
		return len(m.state.Relaunches) - 1, false
	}
	m.updateRelaunchLocked(now, "")
	event.Repeated = m.activeRelaunch != 0
	m.updateRelaunchLocked(now, "restarted")
	m.state.Relaunches = append(m.state.Relaunches, event)
	m.activeRelaunch = len(m.state.Relaunches)
	return m.activeRelaunch - 1, true
}

func (m *Manager) observeRelaunchForeground(foreground, target, activity string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	event := m.updateRelaunchLocked(now, "")
	if event == nil {
		return
	}
	if event.ConfirmedAt != nil {
		if foreground != target || activity != event.ConfirmedActivity {
			event.awaitingEntryContent = false
		}
		return
	}
	if event.ExecutedAt == nil || foreground != target {
		return
	}
	if event.ColdLaunch() {
		m.state.RecordCompletedRelaunch()
		event.awaitingEntryContent = activity != ""
	}
	event.ConfirmedAt, event.ConfirmedActivity = &now, activity
	event.Status = "observing"
	event.baselineStates, event.baselineEdges = len(m.seenSemantic), len(m.semanticEdges)
	event.lastAction = now
}

// An empty first window can still be routing to the business screen. Continue
// sampling it within the cold-launch observation window before sending BACK.
func (m *Manager) holdEmptyColdEntryLocked(activity string, candidateCount int, now time.Time) bool {
	if m.activeRelaunch == 0 {
		return false
	}
	e := &m.state.Relaunches[m.activeRelaunch-1]
	if !e.awaitingEntryContent {
		return false
	}
	if candidateCount != 0 || activity != e.ConfirmedActivity || e.Actions != 0 ||
		!now.Before(e.ConfirmedAt.Add(relaunchObservationWindow)) || m.navigationInterruptedSince(*e.ConfirmedAt) {
		e.awaitingEntryContent = false
		return false
	}
	e.EmptyEntryDeferrals++
	return true
}

// Window [confirmation, confirmation+30s) ends early when a new forced launch
// starts or the session finishes. Refresh before mutating the coverage sets so
// a capture after the deadline cannot enter the old window.
func (m *Manager) updateRelaunchLocked(now time.Time, end string) *RelaunchEvent {
	if m.activeRelaunch == 0 {
		return nil
	}
	event := &m.state.Relaunches[m.activeRelaunch-1]
	if event.ConfirmedAt != nil {
		deadline := event.ConfirmedAt.Add(relaunchObservationWindow)
		if !now.Before(deadline) {
			now, end = deadline, "observed"
		}
		event.ObservationMillis = max(now.Sub(*event.ConfirmedAt).Milliseconds(), 0)
		event.MaxNoActionMillis = max(event.MaxNoActionMillis, now.Sub(event.lastAction).Milliseconds())
		event.NewSemanticStates = len(m.seenSemantic) - event.baselineStates
		event.NewSemanticEdges = len(m.semanticEdges) - event.baselineEdges
	}
	if end != "" {
		event.Status, event.ObservedUntil = end, &now
		m.activeRelaunch = 0
		return nil
	}
	return event
}

func (m *Manager) recordStepLocked(step Step) {
	m.steps = append(m.steps, step)
	event := m.updateRelaunchLocked(step.At, "")
	if event != nil && event.ConfirmedAt != nil {
		if event.Actions == 0 && !m.navigationInterruptedSince(*event.ConfirmedAt) {
			event.firstActionStep = len(m.steps)
		}
		event.Actions++
		event.lastAction = step.At
	}
}

func (loop *runLoop) resetMissingTargetWindow() {
	loop.missingTargetSince, loop.missingTargetCaptures = time.Time{}, 0
}

// A miss requires the target in the foreground and no accessible target-owned nodes.
func (m *Manager) observeTargetWindow(loop *runLoop, onTarget bool, analysis Analysis, now time.Time) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.state.CurrentTargetNodes = analysis.TargetNodeCount
	m.state.CurrentForeignNodes = analysis.ForeignNodeCount
	if !onTarget {
		loop.resetMissingTargetWindow()
		return ""
	}
	if analysis.TargetNodeCount > 0 {
		if loop.missingTargetCaptures > 0 {
			m.state.RecordWindowRecovery(now.Sub(loop.missingTargetSince).Milliseconds())
			loop.resetMissingTargetWindow()
		}
		return ""
	}
	if loop.missingTargetCaptures == 0 {
		loop.missingTargetSince = now
	}
	loop.missingTargetCaptures++
	m.state.RecordMissingWindow()
	m.state.LastMissingTargetWindows = analysis.Windows
	m.state.CurrentNodeCount = analysis.NodeCount
	m.state.CurrentCandidateCount, m.state.CurrentUsableCount, m.state.CurrentHistoryBlocked = 0, 0, 0
	m.state.CurrentFilteredCount = analysis.Filtered
	m.state.CurrentFilteredReasons = analysis.FilteredReasons
	if loop.missingTargetCaptures >= 4 && now.Sub(loop.missingTargetSince) >= 8*time.Second {
		// The first cold-start window can own focus before Android exposes
		// its accessibility tree. Keep the original miss interval so the
		// terminal decision becomes effective as soon as the entry hold ends.
		if !m.holdEmptyColdEntryLocked(analysis.Activity, 0, now) {
			return "target_window_unavailable"
		}
	}
	return "target_window_missing"
}
