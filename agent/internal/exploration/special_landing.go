package exploration

import (
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

// A special action can land on another special scene before the next ordinary
// graph observation. Keep its attribution separate from a pending graph edge.
type pendingSpecialLanding struct {
	step       int
	foreground string
	generation pageGeneration
	control    string
	adScene    adScene
	observed   bool
}

func (m *Manager) settleSpecial(config Config, loop *runLoop, outcome, foreground, activity, window, fingerprint string) {
	if loop.pendingSpecial == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settleSpecialLocked(config, loop, outcome, foreground, activity, window, fingerprint)
}

func (m *Manager) settleSpecialLocked(config Config, loop *runLoop, outcome, foreground, activity, window, fingerprint string) {
	p := loop.pendingSpecial
	step := &m.steps[p.step]
	landing := execution.SpecialLanding{StepID: step.StepID, Outcome: outcome, At: time.Now().UTC(), Foreground: foreground,
		Activity: activity, WindowChanged: changedWindowToken(p.generation.windowVersion, window)}
	observation := ""
	if fingerprint != "" {
		observation = observationID(config.RequestID, loop.actionAttemptNumber+1, fingerprint)
	}
	step.SpecialLanding, step.Destination = &landing, fingerprint
	if outcome == "external" && p.foreground == config.Package && foreground != "" && foreground != config.Package &&
		step.Action.SpecialKind == "ad" && step.Action.Type == "tap" && p.adScene.Type != "" {
		loop.rejectAdCandidate(p.generation.activity, p.adScene, step.Action, landing.At)
	}
	m.receipts.RecordSpecialLanding(landing, observation, fingerprint)
	m.state.LastSpecialLanding = &landing
	loop.pendingSpecial = nil
}

// capture verifies stable focus across each hierarchy read. A different scene,
// window or candidate is actionable immediately. Identical observations must
// outlast the transition interval before the existing attempt policy can retry.
func (m *Manager) observeSpecial(config Config, loop *runLoop, event SpecialEvent, foreground, activity, window, control string) bool {
	p := loop.pendingSpecial
	if p == nil {
		return false
	}
	p.observed = true
	previous := m.steps[p.step]
	outcome := "changed"
	if foreground != config.Package && p.foreground != foreground {
		outcome = "external"
	} else if p.foreground == foreground && p.generation.activity == activity && !changedWindowToken(p.generation.windowVersion, window) &&
		previous.From == event.Fingerprint && p.control == control {
		if event.Kind == "load_failure" && loop.dependency != nil {
			// The dependency handler owns its retry/escape deadline and publishes
			// diagnostic events during the wait. Let it process this observation.
			if time.Now().Before(loop.dependency.nextAction) {
				return false
			}
		} else if time.Now().Before(loop.settleUntil) {
			return true
		}
		outcome = "unchanged"
	}
	m.settleSpecial(config, loop, outcome, foreground, activity, window, event.Fingerprint)
	return false
}

func (m *Manager) finishUnobservedSpecial(config Config, loop *runLoop) {
	if loop.pendingSpecial == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	outcome := "no_observation"
	if m.stopRequested || m.state.StopReason == "screen_off" {
		outcome = "interrupted"
	} else if loop.pendingSpecial.observed {
		outcome = "unsettled"
	}
	m.settleSpecialLocked(config, loop, outcome, "", "", "", "")
}
