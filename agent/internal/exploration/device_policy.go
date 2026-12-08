package exploration

import (
	"context"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/sessionpolicy"
)

const handoffGrace = 15 * time.Second

func (m *Manager) holdHandoff(config Config, loop *runLoop, activity, foreground string) bool {
	if foreground == config.Package {
		loop.handoffUntil = time.Time{}
		return false
	}
	if !sessionpolicy.Handoff(config.HandoffActivities, activity) {
		return false
	}
	if loop.handoffUntil.IsZero() {
		loop.handoffUntil = time.Now().Add(handoffGrace)
		m.mu.Lock()
		m.state.HandoffCount++
		m.state.LastHandoff = activity
		m.mu.Unlock()
	}
	// Keep one deadline across all external components until the target resumes.
	return time.Now().Before(loop.handoffUntil)
}

type inputPowerGuardKey struct{}

// beforeInput is checked after observation or waits and immediately before a
// mutating device call. An unarmed session never queries the power service.
func (m *Manager) beforeInput(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if stop, ok := ctx.Value(inputPowerGuardKey{}).(func()); ok && m.ScreenOff(ctx) {
		stop()
		return ErrTargetScreenOff
	}
	return ctx.Err()
}

func (m *Manager) runInput(ctx context.Context, name string, args ...string) (string, error) {
	if err := m.beforeInput(ctx); err != nil {
		return "", err
	}
	return m.executor.Run(ctx, name, args...)
}

func (m *Manager) ScreenOff(ctx context.Context) bool {
	query, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	power, err := m.executor.Run(query, "dumpsys", "power")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(power, "\n") {
		switch strings.TrimSpace(line) {
		case "mWakefulness=Asleep", "mWakefulness=Dozing", "mInteractive=false":
			return true
		}
	}
	return false
}
