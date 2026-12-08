package exploration

import (
	"context"
	"fmt"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/artifacts"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

type incidentLog interface {
	EndSession() time.Time
	Stop() (string, bool, error)
	Screenshots() []runner.IncidentScreenshot
}

type incidentCapture struct {
	collectDevice bool
	source        runner.ScreenshotSource
	startLog      func(context.Context, string, time.Time, string, runner.ScreenshotSource) (incidentLog, error)
}
type incidentSessionKey struct{}
type incidentStepKey struct{}

type incidentSession struct {
	collectDevice     bool
	truncated         bool
	relaunches        []runner.RelaunchWindow
	directory         string
	startedAt         time.Time
	stream            incidentLog
	err               error
	logs              string
	observedIncidents int
	taps              []runner.IncidentTap
}

// Logcat delivery is asynchronous. Its original device time identifies the
// action window even if several later observations have already been recorded.
func (s *incidentSession) observeNavigation(m *Manager, loop *runLoop) {
	if s.stream == nil {
		return
	}
	pictures := s.stream.Screenshots()
	if len(pictures) <= s.observedIncidents {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, event := range pictures[s.observedIncidents:] {
		m.interruptNavigationLocked(loop, runner.NavigationIncident{Kind: event.Kind, At: event.IncidentAt})
	}
	s.observedIncidents = len(pictures)
}

// EnableIncidentCapture is called by the on-device Agent; injected test and
// preview managers do not spawn a host logcat process.
func (m *Manager) EnableIncidentCapture(source runner.ScreenshotSource) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.incidentCapture = &incidentCapture{
		collectDevice: true, source: source,
		startLog: func(ctx context.Context, pkg string, start time.Time, dir string, pictures runner.ScreenshotSource) (incidentLog, error) {
			return runner.StartIncidentLog(ctx, pkg, start, dir, pictures)
		},
	}
}

func (c *incidentCapture) startSession(ctx context.Context, root string, config Config, started time.Time) *incidentSession {
	if c == nil {
		return nil
	}
	s := &incidentSession{startedAt: started, collectDevice: c.collectDevice}
	if root == "" {
		s.err = fmt.Errorf("incident capture requires an artifact directory")
		return s
	}
	s.directory, s.err = artifacts.NewDeviceSession(root, config.Package, "Exploration")
	if s.err == nil {
		source := c.source
		if config.SkipScreenshots {
			source = nil
		}
		s.stream, s.err = c.startLog(ctx, config.Package, started, s.directory, source)
	}
	if s.err != nil {
		s.err = fmt.Errorf("start incident capture: %w", s.err)
		s.stream = nil
	}
	return s
}

// RecordHostedReplayInput invalidates any graph tap before a hosted replay
// takes over the input stream. Call only after checking entry readiness.
func RecordHostedReplayInput(ctx context.Context, activity string) {
	recordIncidentInput(ctx, activity, "unobserved_replay", 0, 0)
}

// Called for inputs that invalidate any single-point annotation.
func recordIncidentInput(ctx context.Context, activity, kind string, x, y int) {
	s, _ := ctx.Value(incidentSessionKey{}).(*incidentSession)
	if s != nil {
		s.taps = append(s.taps, runner.IncidentTap{Time: time.Now().UTC(), Activity: activity, Type: kind, X: x, Y: y})
	}
}

// The explorer dispatches input serially and archives the trail after it stops.
// The power and exclusion guards must pass before a point can enter this trail.
func (m *Manager) executePoint(ctx context.Context, activity string, action Action, kind string, args ...string) error {
	if err := m.beforeInput(ctx); err != nil {
		return err
	}
	s, _ := ctx.Value(incidentSessionKey{}).(*incidentSession)
	if s == nil {
		_, err := m.executor.Run(ctx, "input", args...)
		return err
	}
	stepID, _ := ctx.Value(incidentStepKey{}).(string)
	index := len(s.taps)
	s.taps = append(s.taps, runner.IncidentTap{Time: time.Now().UTC(), StepID: stepID, Activity: activity, Type: kind, X: action.X, Y: action.Y, Result: "pending"})
	_, err := m.executor.Run(ctx, "input", args...)
	s.taps[index].FinishedAt = time.Now().UTC()
	s.taps[index].Result = "succeeded"
	if err != nil {
		s.taps[index].Result = "failed"
	}
	return err
}

func (s *incidentSession) stop(m *Manager) {
	var truncated bool
	if s.stream != nil {
		s.logs, truncated, s.err = s.stream.Stop()
		if s.err != nil {
			s.err = fmt.Errorf("stop incident capture: %w", s.err)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if source, ok := s.stream.(interface{ AppLogSignals() *runner.AppLogSignals }); ok && s.err == nil {
		m.state.AppLogSignals = source.AppLogSignals()
	}
	s.truncated = truncated
	m.state.IncidentLogTruncated = truncated
	if s.err != nil {
		m.state.IncidentCaptureError = s.err.Error()
	}
}
