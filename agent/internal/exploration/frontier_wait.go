package exploration

import (
	"context"
	"time"
)

func (m *Manager) finishOrReobserveLocked(config Config, reason string) loopSignal {
	if config.RequireFullDuration && config.DurationSeconds > 0 && m.state.StartedAt != nil {
		if !m.durationElapsedLocked(config) {
			m.state.LastFrontierWaitReason = reason
			return loopWaitFrontier
		}
		m.finishLocked("duration_elapsed", "")
	} else {
		m.finishLocked("frontier_exhausted", reason)
	}
	return loopStop
}

// Return to the normal capture and selection loop with existing safety and
// recovery budgets intact. Dynamic controls and new graph goals remain eligible.
func (m *Manager) waitForFrontier(ctx context.Context, config Config) bool {
	start := time.Now()
	m.mu.Lock()
	end := m.state.StartedAt.Add(time.Duration(config.DurationSeconds) * time.Second)
	reason := m.state.LastFrontierWaitReason
	i := 0
	for i < len(m.state.FrontierWaitReasons) && m.state.FrontierWaitReasons[i].Reason != reason {
		i++
	}
	if i == len(m.state.FrontierWaitReasons) {
		m.state.FrontierWaitReasons = append(m.state.FrontierWaitReasons, FrontierWaitTotals{Reason: reason})
	}
	m.state.FrontierWaitReasons[i].Count++
	m.state.FrontierWaits++
	m.mu.Unlock()
	err := waitAction(ctx, min(5*time.Second, max(time.Duration(0), time.Until(end))))
	m.mu.Lock()
	elapsed := time.Since(start).Milliseconds()
	m.state.FrontierWaitReasons[i].WaitMillis += elapsed
	m.state.FrontierWaitMillis += elapsed
	m.mu.Unlock()
	return err == nil
}

const (
	softEpochWaitThreshold    = 4
	softEpochMinRemaining     = 45 * time.Second
	softEpochResetCooldown    = 60 * time.Second
)

// maybeSoftEpochResetLocked rejuvenates an exhausted exploration graph during
// RequireFullDuration runs once repeated frontier waits confirm no dynamic
// event unlocked new work and substantial budget remains. Safety state
// (blockedEdges, billingEntries, externalEntries, control blacklists) is
// preserved intact; only ordinary tried reservations are reopened for a fresh
// traversal epoch.
func (m *Manager) maybeSoftEpochResetLocked(config Config, loop *runLoop, now time.Time) bool {
	if loop == nil || !config.RequireFullDuration || config.DurationSeconds <= 0 || m.state.StartedAt == nil || len(m.nodes) == 0 {
		return false
	}
	end := m.state.StartedAt.Add(time.Duration(config.DurationSeconds) * time.Second)
	if end.Sub(now) < softEpochMinRemaining {
		return false
	}
	loop.consecutiveFrontierWaits++
	if loop.consecutiveFrontierWaits < softEpochWaitThreshold {
		return false
	}
	if !loop.lastSoftResetAt.IsZero() && now.Sub(loop.lastSoftResetAt) < softEpochResetCooldown {
		return false
	}
	reopened := 0
	for _, node := range m.nodes {
		if node == nil || node.onboarding {
			continue
		}
		if len(node.tried) > 0 || len(node.actionAttempts) > 0 {
			node.tried = make(map[string]bool)
			node.actionAttempts = make(map[string]int)
			reopened++
		}
	}
	if reopened == 0 {
		return false
	}
	m.semanticActionSeen = make(map[string]map[string]bool)
	loop.consecutiveFrontierWaits = 0
	loop.lastSoftResetAt = now
	loop.softEpoch++
	loop.stuckReady = false
	loop.stuckSemantic = ""
	loop.stuckActivity = ""
	loop.stuckBackSent = ""
	loop.stuckVisualTried = ""
	loop.frontierLauncherAttempts = 0
	loop.visualTried = nil
	m.state.SoftEpochResets++
	return true
}
