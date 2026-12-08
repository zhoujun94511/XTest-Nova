package exploration

import (
	"context"
	"time"
)

// Each window spans the first ad observation through the next ordinary action.
// More ads may appear before any ordinary work resumes.
type AdRecoveryWindow struct {
	StartedAt          time.Time `json:"startedAt"`
	SourceStepID       string    `json:"sourceStepId,omitempty"`
	SourceSemantic     string    `json:"sourceSemantic,omitempty"`
	SourceActivity     string    `json:"sourceActivity,omitempty"`
	FirstNonAdAt       time.Time `json:"firstNonAdAt,omitzero"`
	FirstNonAdActivity string    `json:"firstNonAdActivity,omitempty"`
	RelaunchAt         time.Time `json:"relaunchAt,omitzero"`
	RelaunchBranch     string    `json:"relaunchBranch,omitempty"`
	RelaunchReason     string    `json:"relaunchReason,omitempty"`
	WarmLauncherStatus string    `json:"warmLauncherStatus,omitempty"`
	WorkAt             time.Time `json:"workAt,omitzero"`
	WorkStepID         string    `json:"workStepId,omitempty"`
	WorkActivity       string    `json:"workActivity,omitempty"`
	WorkSemantic       string    `json:"workSemantic,omitempty"`
	Outcome            string    `json:"outcome"`
}

func (m *Manager) startAdWindowLocked(loop *runLoop, config Config, activity string) {
	w := AdRecoveryWindow{StartedAt: loop.adAwaitingWork.UTC(), Outcome: "awaiting_work"}
	if loop.pending >= 0 && loop.pending < len(m.steps) && !loop.pendingNoteBlocked {
		step := m.steps[loop.pending]
		if source := m.nodes[step.From]; source != nil && step.Interruption == nil && !m.navigationInterruptedSince(step.At) {
			w.SourceActivity, w.SourceSemantic, w.SourceStepID = source.activity, source.semantic, step.StepID
			if !source.onboarding {
				m.noteProgressAd(loop, source.activity, step, len(m.steps))
				m.noteExternalEntryLocked(loop, source, step.Action, config.Package, activity, len(m.steps))
			}
		}
	}
	m.state.AdRecoveryWindows = append(m.state.AdRecoveryWindows, w)
}

// Leave time for the normal launcher and a fresh business observation if the
// ad's regular grace period would use up the rest of a timed session.
func (m *Manager) hasTimedAdBudget(config *Config, loop *runLoop, now time.Time) bool {
	started := m.state.StartedAt
	if !config.RequireFullDuration || config.DurationSeconds <= 0 || started == nil {
		return false
	}
	end := started.Add(time.Duration(config.DurationSeconds) * time.Second)
	waitEnd := loop.adStartedAt.Add(time.Duration(config.SpecialHandling.AdMaxWaitSeconds) * time.Second)
	const reserve = relaunchCommandTimeout + initialAsyncSettleDuration
	return end.Before(waitEnd.Add(reserve)) && end.Sub(now) >= reserve
}

// The warm command must belong to this interruption and the same target ad
// Activity. A new encounter after it proves that a non-ad capture intervened.
// Otherwise allow a full settle window for the original ad to disappear.
func (m *Manager) observedWarmAdReturn(start time.Time, activity string, loop *runLoop, now time.Time) bool {
	if n := len(m.state.Relaunches); n > 0 && !m.state.Relaunches[n-1].RequestedAt.Before(start) {
		return false
	}
	for i := len(m.state.RecoveryActions) - 1; i >= 0; i-- {
		e := &m.state.RecoveryActions[i]
		if e.RequestedAt.Before(start) {
			break
		}
		if e.Branch == "ad_warm_launcher" {
			return e.Activity == activity && e.Status == "executed" && (loop.adStartedAt.After(e.FinishedAt) || now.Sub(e.FinishedAt) >= initialAsyncSettleDuration)
		}
	}
	return false
}

func (m *Manager) resumeTimedAd(ctx context.Context, config *Config, loop *runLoop, activity string, special *SpecialEvent) {
	source := recoverySource{Activity: activity, Foreground: special.Foreground, SceneFingerprint: special.Fingerprint, Reason: "ad_dismiss_deadline"}
	err := m.launchRecoveryEntry(ctx, *config, source, special.Outcome)
	m.mu.Lock()
	defer m.mu.Unlock()
	w := &m.state.AdRecoveryWindows[len(m.state.AdRecoveryWindows)-1]
	status := &w.WarmLauncherStatus
	if err != nil {
		*status = "command_failed"
		return
	}
	*status = "executed"
	m.state.Recoveries++
	armStartupHold(loop, time.Now())
}
