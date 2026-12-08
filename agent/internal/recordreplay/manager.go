package recordreplay

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/perflog"
	"github.com/zhoujun94511/xtest-nova/agent/internal/platform"
	"github.com/zhoujun94511/xtest-nova/agent/internal/scrcpy"
	"github.com/zhoujun94511/xtest-nova/agent/internal/sessionpolicy"
	"github.com/zhoujun94511/xtest-nova/agent/internal/touchreader"
)

type CaptureSource interface {
	Capture(context.Context, func(time.Time, touchreader.Event)) error
}

type ForegroundSource interface {
	ForegroundPackage(context.Context) (string, error)
}

type ControlInjector interface {
	InjectText(context.Context, string) error
	InjectEvents(context.Context, []scrcpy.Event) error
}

type ScreenshotSource interface {
	Screenshot(context.Context) ([]byte, error)
}

type HierarchySource interface {
	Hierarchy(context.Context) (string, error)
}

type screenshotAssertionError struct {
	data       []byte
	expected   string
	actual     string
	difference int
	maximum    int
}

func (e *screenshotAssertionError) Error() string {
	return fmt.Sprintf("screenshot assertion failed: distance %d exceeds %d", e.difference, e.maximum)
}

type RecordingConfig struct {
	RequestID      string  `json:"requestId,omitempty"`
	Package        string  `json:"package"`
	Task           string  `json:"task,omitempty"`
	Name           string  `json:"name"`
	ExcludedBounds *Bounds `json:"excludedBounds,omitempty"`
}

type RecordingState struct {
	RequestID         string             `json:"requestId,omitempty"`
	Identity          execution.Identity `json:"identity"`
	Running           bool               `json:"running"`
	Stopping          bool               `json:"stopping,omitempty"`
	Finalizing        bool               `json:"finalizing,omitempty"`
	Package           string             `json:"package,omitempty"`
	Task              string             `json:"task,omitempty"`
	Name              string             `json:"name,omitempty"`
	StartedAt         *time.Time         `json:"startedAt,omitempty"`
	EndedAt           *time.Time         `json:"endedAt,omitempty"`
	Actions           int                `json:"actions"`
	Path              string             `json:"path,omitempty"`
	Error             string             `json:"error,omitempty"`
	CaseFingerprint   string             `json:"caseFingerprint,omitempty"`
	EvidenceIndexPath string             `json:"evidenceIndexPath,omitempty"`
	DraftPath         string             `json:"draftPath,omitempty"`
}

type RecordingManifestFile struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"sizeBytes"`
}

type RecordingManifest struct {
	SchemaVersion   string                  `json:"schemaVersion"`
	Package         string                  `json:"package"`
	Name            string                  `json:"name"`
	Task            string                  `json:"task,omitempty"`
	RecordedAt      time.Time               `json:"recordedAt"`
	RecordedWidth   int                     `json:"recordedWidth,omitempty"`
	RecordedHeight  int                     `json:"recordedHeight,omitempty"`
	Actions         int                     `json:"actions"`
	CaseFingerprint string                  `json:"caseFingerprint"`
	Files           []RecordingManifestFile `json:"files"`
}

type ReplayConfig struct {
	ScreenOff          func(context.Context) bool                  `json:"-"`
	CheckInput         func(context.Context, [][4]int, bool) error `json:"-"`
	RequestID          string                                      `json:"requestId,omitempty"`
	Execute            bool                                        `json:"execute"`
	Speed              float64                                     `json:"speed,omitempty"`
	Case               Case                                        `json:"case"`
	ResumeFrom         int                                         `json:"resumeFrom,omitempty"`
	EndBefore          int                                         `json:"endBefore,omitempty"`
	CollectPerformance bool                                        `json:"collectPerformance,omitempty"`
	StrictTarget       bool                                        `json:"-"`
	CaseFingerprint    string                                      `json:"caseFingerprint,omitempty"`
	Loops              int                                         `json:"loops,omitempty"`
	HostOwner          execution.Identity                          `json:"-"`
}

type ReplayState struct {
	IncidentResult     *IncidentCheckResult `json:"incidentResult,omitempty"`
	EndBefore          int                  `json:"endBefore,omitempty"`
	PerformancePath    string               `json:"performancePath,omitempty"`
	PerformanceSummary *perflog.Summary     `json:"performanceSummary,omitempty"`
	PerformanceError   string               `json:"performanceError,omitempty"`
	RequestID          string               `json:"requestId,omitempty"`
	Identity           execution.Identity   `json:"identity"`
	CaseFingerprint    string               `json:"caseFingerprint,omitempty"`
	Running            bool                 `json:"running"`
	Stopping           bool                 `json:"stopping,omitempty"`
	Finalizing         bool                 `json:"finalizing,omitempty"`
	Package            string               `json:"package,omitempty"`
	StartedAt          *time.Time           `json:"startedAt,omitempty"`
	EndedAt            *time.Time           `json:"endedAt,omitempty"`
	Actions            int                  `json:"actions"`
	Completed          int                  `json:"completedActions"`
	ResumeFrom         int                  `json:"resumeFrom,omitempty"`
	Cycle              int                  `json:"cycle,omitempty"`
	Loops              int                  `json:"loops,omitempty"`
	StopReason         string               `json:"stopReason,omitempty"`
	Error              string               `json:"error,omitempty"`
	ArtifactDir        string               `json:"artifactDir,omitempty"`
	EvidenceIndexPath  string               `json:"evidenceIndexPath,omitempty"`
	Verdict            string               `json:"verdict,omitempty"`
	VerdictReason      string               `json:"verdictReason,omitempty"`
}

type CaseSummary struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	Package         string    `json:"package"`
	RecordedAt      time.Time `json:"recordedAt"`
	Actions         int       `json:"actions"`
	Task            string    `json:"task,omitempty"`
	CaseFingerprint string    `json:"caseFingerprint"`
}

type DraftSummary struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Package    string    `json:"package"`
	RecordedAt time.Time `json:"recordedAt"`
	Actions    int       `json:"actions"`
	Task       string    `json:"task,omitempty"`
}

type Manager struct {
	perfCollector         perflog.Collector
	replayPerf            *perflog.Manager
	replayPerfTemp        string
	root                  string
	capture               CaptureSource
	foreground            ForegroundSource
	executor              platform.Executor
	controller            ControlInjector
	screenshot            ScreenshotSource
	hierarchy             HierarchySource
	mu                    sync.Mutex
	recording             RecordingState
	replay                ReplayState
	current               Case
	normalizer            *Normalizer
	recordCancel          context.CancelFunc
	recordDone            chan struct{}
	recordFinalizeDone    chan struct{}
	recordFinalizeErr     error
	recordPersisting      bool
	recordGeneration      uint64
	recordRotation        int
	excluded              *Bounds
	replayCancel          context.CancelFunc
	replayDone            chan struct{}
	coordinator           *execution.Coordinator
	recordIdentity        execution.Identity
	replayIdentity        execution.Identity
	replayReceipts        *execution.ReceiptStore
	replayPassedAssertion bool
	startMu               sync.Mutex
	draftPath             string
	recordingAssets       map[string][]byte
	pendingTargets        map[int]*ActionTarget
	persistRecordingHook  func(recordingSnapshot) (recordingResult, error)
	persistReplayHook     func(execution.Identity) error
}

type recordingSnapshot struct {
	value     Case
	assets    map[string][]byte
	root      string
	draftPath string
	identity  execution.Identity
}

type recordingResult struct {
	value        Case
	path         string
	evidencePath string
}

func New(root string, capture CaptureSource, foreground ForegroundSource, executor platform.Executor, controller ControlInjector, screenshot ScreenshotSource) *Manager {
	manager := &Manager{root: root, capture: capture, foreground: foreground, executor: executor, controller: controller, screenshot: screenshot}
	if hierarchy, ok := screenshot.(HierarchySource); ok {
		manager.hierarchy = hierarchy
	}
	return manager
}

func (m *Manager) SetPerformanceCollector(c perflog.Collector) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.perfCollector = c
}

func (m *Manager) SetExecutionCoordinator(value *execution.Coordinator) {
	m.mu.Lock()
	m.coordinator = value
	m.mu.Unlock()
}

func (m *Manager) StartRecording(ctx context.Context, config RecordingConfig) (RecordingState, error) {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	config.Package, config.Task, config.Name = strings.TrimSpace(config.Package), strings.TrimSpace(config.Task), strings.TrimSpace(config.Name)
	if !sessionpolicy.ValidPackage(config.Package) || !validLabel(config.Name) || (config.Task != "" && !validLabel(config.Task)) {
		return m.RecordingState(), errors.New("invalid recording package or name")
	}
	if config.RequestID != "" && !requestPattern.MatchString(config.RequestID) {
		return m.RecordingState(), errors.New("invalid requestId")
	}
	if config.ExcludedBounds != nil && !config.ExcludedBounds.valid() {
		return m.RecordingState(), errors.New("invalid excludedBounds")
	}
	if m.capture == nil {
		return m.RecordingState(), errors.New("touch capture unavailable")
	}
	foreground, err := m.foreground.ForegroundPackage(ctx)
	if err != nil || foreground != config.Package {
		if err != nil {
			return m.RecordingState(), err
		}
		return m.RecordingState(), fmt.Errorf("target package is not foreground: %s", foreground)
	}
	width, height, rotation, err := m.displayGeometry(ctx)
	if err != nil {
		return m.RecordingState(), err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.recording.Running && m.recordingPendingLocked() {
		return m.recording, errors.New("unsaved recording must be finalized before starting another session")
	}
	if m.recording.Running || m.recording.Stopping || m.recording.Finalizing ||
		m.replay.Running || m.replay.Stopping || m.replay.Finalizing {
		return m.recording, errors.New("record or replay session already active")
	}
	if config.RequestID == "" {
		config.RequestID = fmt.Sprintf("record-%d", time.Now().UnixNano())
	}
	identity := execution.NewIdentity("recording", config.RequestID, m.recordGeneration+1)
	if m.coordinator != nil {
		identity, err = m.coordinator.Acquire("recording", config.RequestID)
		if err != nil {
			return m.recording, err
		}
	}
	now := time.Now().UTC()
	m.recordRotation = rotation
	m.current = Case{SchemaVersion: SchemaVersion, Task: config.Task, Name: config.Name, Package: config.Package, RecordedAt: now, RecordedWidth: width, RecordedHeight: height, Actions: []Action{}}
	m.current.Display = &RecordedDisplay{CoordinateSpace: displayCoordinates, Rotation: rotation}
	draftDirectory := filepath.Join(m.root, config.Package, "Replay", ".drafts", config.RequestID)
	if err = os.MkdirAll(draftDirectory, 0o755); err != nil {
		if m.coordinator != nil {
			m.coordinator.Release(identity)
		}
		return m.recording, err
	}
	m.draftPath = filepath.Join(draftDirectory, "draft.json")
	m.recordingAssets = map[string][]byte{}
	m.pendingTargets = map[int]*ActionTarget{}
	if err = m.writeDraftLocked(); err != nil {
		_ = os.RemoveAll(draftDirectory)
		if m.coordinator != nil {
			m.coordinator.Release(identity)
		}
		m.draftPath = ""
		return m.recording, err
	}
	captureContext, cancel := context.WithCancel(context.Background())
	m.normalizer = NewNormalizer(now)
	m.excluded = config.ExcludedBounds
	m.recording = RecordingState{RequestID: config.RequestID, Identity: identity, Running: true, Package: config.Package, Task: config.Task, Name: config.Name, StartedAt: &now, DraftPath: filepath.ToSlash(m.draftPath)}
	m.recordIdentity = identity
	m.recordCancel, m.recordDone = cancel, make(chan struct{})
	m.recordFinalizeDone, m.recordFinalizeErr, m.recordPersisting = nil, nil, false
	m.recordGeneration++
	generation := m.recordGeneration
	done := m.recordDone
	go func() {
		var displayErr error
		err := m.capture.Capture(captureContext, func(at time.Time, event touchreader.Event) {
			if captureContext.Err() != nil {
				return
			}
			if event.Operation == "d" || event.Operation == "u" {
				value, readErr := m.displayRotation(captureContext)
				if readErr != nil || value != rotation {
					if captureContext.Err() == nil {
						displayErr = readErr
						if displayErr == nil {
							displayErr = fmt.Errorf("display orientation changed during recording: %d to %d", rotation, value)
						}
						cancel()
					}
					return
				}
			}
			m.captureEvent(generation, at, event)
		})
		m.mu.Lock()
		if m.recordGeneration != generation {
			m.mu.Unlock()
			close(done)
			return
		}
		if displayErr != nil {
			m.recording.Error = displayErr.Error()
		} else if err != nil && !errors.Is(err, context.Canceled) && captureContext.Err() == nil {
			m.recording.Error = err.Error()
		}
		m.recording.Running = false
		m.recording.Stopping = false
		m.recording.Finalizing = true
		now := time.Now().UTC()
		m.recording.EndedAt = &now
		m.recordCancel = nil
		m.mu.Unlock()
		close(done)
	}()
	return m.recording, nil
}

func (m *Manager) StopRecording(ctx context.Context) (RecordingState, error) {
	m.mu.Lock()
	cancel, done := m.recordCancel, m.recordDone
	if m.recording.Running {
		m.recording.Stopping = true
	}
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return m.RecordingState(), ctx.Err()
		case <-time.After(3 * time.Second):
			return m.RecordingState(), fmt.Errorf("recording stop timed out: %w", context.DeadlineExceeded)
		}
	}
	m.mu.Lock()
	if m.current.SchemaVersion == "" || m.recording.Path != "" {
		state := m.recording
		m.mu.Unlock()
		return state, nil
	}
	if m.recordPersisting {
		finalizeDone := m.recordFinalizeDone
		m.mu.Unlock()
		return m.waitRecordingFinalization(ctx, finalizeDone)
	}
	m.recording.Running = false
	m.recording.Stopping = false
	m.recording.Finalizing = true
	snapshot := recordingSnapshot{
		value: cloneCase(m.current), assets: cloneRecordingAssets(m.recordingAssets),
		root: m.root, draftPath: m.draftPath, identity: m.recordIdentity,
	}
	hook, coordinator := m.persistRecordingHook, m.coordinator
	finalizeDone := make(chan struct{})
	m.recordFinalizeDone, m.recordFinalizeErr, m.recordPersisting = finalizeDone, nil, true
	m.mu.Unlock()
	go m.finalizeRecording(snapshot, hook, coordinator, finalizeDone)
	return m.waitRecordingFinalization(ctx, finalizeDone)
}

func (m *Manager) waitRecordingFinalization(ctx context.Context, done <-chan struct{}) (RecordingState, error) {
	select {
	case <-done:
		m.mu.Lock()
		state, err := m.recording, m.recordFinalizeErr
		m.mu.Unlock()
		return state, err
	case <-ctx.Done():
		return m.RecordingState(), ctx.Err()
	case <-time.After(3 * time.Second):
		return m.RecordingState(), fmt.Errorf("recording stop timed out: %w", context.DeadlineExceeded)
	}
}

func (m *Manager) StopRecordingOwned(ctx context.Context, sessionID, ownerToken string) (RecordingState, error) {
	if err := m.ValidateRecordingOwner(sessionID, ownerToken); err != nil {
		return m.RecordingState(), err
	}
	return m.StopRecording(ctx)
}

func (m *Manager) ValidateRecordingOwner(sessionID, ownerToken string) error {
	m.mu.Lock()
	identity, coordinator := m.recordIdentity, m.coordinator
	active := m.recording.Running || m.recording.Stopping || m.recording.Finalizing
	m.mu.Unlock()
	return validateExecutionOwner(identity, coordinator, active, sessionID, ownerToken)
}

func (m *Manager) RecordingState() RecordingState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.recording
}

func (m *Manager) CurrentCase() Case        { m.mu.Lock(); defer m.mu.Unlock(); return cloneCase(m.current) }
func (m *Manager) ReplayState() ReplayState { m.mu.Lock(); defer m.mu.Unlock(); return m.replay }

func (m *Manager) StartReplay(ctx context.Context, config ReplayConfig) (ReplayState, error) {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	if !config.Execute {
		return m.ReplayState(), errors.New("execute=true is required")
	}
	if config.RequestID != "" && !requestPattern.MatchString(config.RequestID) {
		return m.ReplayState(), errors.New("invalid requestId")
	}
	if config.Speed == 0 {
		config.Speed = 1
	}
	if config.Speed < 0.1 || config.Speed > 4 {
		return m.ReplayState(), errors.New("speed must be between 0.1 and 4")
	}
	if config.Loops == 0 {
		config.Loops = 1
	}
	if config.Loops < -1 || config.Loops > 50 {
		return m.ReplayState(), errors.New("loops must be -1 or 1 through 50")
	}
	config.Case = cloneCase(config.Case)
	if config.Case.Incident != nil {
		if config.Speed != 1 || config.Loops != 1 || config.ResumeFrom != 0 || config.EndBefore != 0 {
			return m.ReplayState(), errors.New("incident verification requires one complete replay at recorded speed")
		}
		if _, ok := m.foreground.(activitySource); !ok || m.hierarchy == nil {
			return m.ReplayState(), errors.New("incident verification requires Activity and hierarchy observations")
		}
		config.StrictTarget = true
	}
	caseFingerprint, fingerprintErr := config.Case.Fingerprint()
	if fingerprintErr != nil {
		return m.ReplayState(), fingerprintErr
	}
	if config.CaseFingerprint != "" && config.CaseFingerprint != caseFingerprint {
		return m.ReplayState(), errors.New("caseFingerprint does not match the verified case snapshot")
	}
	config.CaseFingerprint = caseFingerprint
	if err := config.Case.Verify(); err != nil {
		return m.ReplayState(), err
	}
	if config.ResumeFrom < 0 || config.ResumeFrom > len(config.Case.Actions) {
		return m.ReplayState(), errors.New("resumeFrom is outside the action range")
	}
	end := len(config.Case.Actions)
	if config.EndBefore != 0 {
		if config.EndBefore <= config.ResumeFrom || config.EndBefore > end {
			return m.ReplayState(), errors.New("invalid replay range")
		}
		end = config.EndBefore
	}
	first := config.ResumeFrom
	if config.Loops != 1 && config.EndBefore == 0 {
		first = 0
	}
	needsCoordinates := false
	for _, action := range config.Case.Actions[first:end] {
		needsCoordinates = needsCoordinates || action.usesCoordinates()
		if (action.Type == "text" || action.Type == "multi_touch") && m.controller == nil {
			return m.ReplayState(), errors.New("scrcpy control unavailable")
		}
		if action.Type == "assert_screenshot" && m.screenshot == nil {
			return m.ReplayState(), errors.New("screenshot source unavailable")
		}
	}
	if needsCoordinates {
		if _, _, err := m.replayDisplay(ctx, config.Case); err != nil {
			return m.ReplayState(), err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.recording.Running && m.recordingPendingLocked() {
		return m.replay, errors.New("unsaved recording must be finalized before starting replay")
	}
	if m.recording.Running || m.recording.Stopping || m.recording.Finalizing ||
		m.replay.Running || m.replay.Stopping || m.replay.Finalizing {
		return m.replay, errors.New("record or replay session already active")
	}
	if config.RequestID == "" {
		config.RequestID = fmt.Sprintf("replay-%d", time.Now().UnixNano())
	}
	identity := execution.NewIdentity("replay", config.RequestID, uint64(time.Now().UnixNano()))
	if config.HostOwner.SessionID != "" {
		if m.coordinator != nil {
			var err error
			identity, err = m.coordinator.AcquireHosted(config.HostOwner, "replay", config.RequestID)
			if err != nil {
				return m.replay, err
			}
		}
	} else if m.coordinator != nil {
		var err error
		identity, err = m.coordinator.Acquire("replay", config.RequestID)
		if err != nil {
			return m.replay, err
		}
	}
	// Permission prompts may inject a tap. Reserve input before this preflight,
	// but let observers query the previous state during the bounded wait.
	coordinator := m.coordinator
	m.mu.Unlock()
	foregroundErr := m.ensureReplayForeground(ctx, config.Case.Package)
	m.mu.Lock()
	if foregroundErr != nil {
		if coordinator != nil {
			coordinator.Release(identity)
		}
		return m.replay, foregroundErr
	}
	m.replayPerf = nil
	m.replayPerfTemp = ""
	now := time.Now().UTC()
	replayContext, cancel := context.WithCancel(context.Background())
	m.replay = ReplayState{RequestID: config.RequestID, Identity: identity, CaseFingerprint: caseFingerprint, Running: true, Package: config.Case.Package, StartedAt: &now, Actions: len(config.Case.Actions), Completed: config.ResumeFrom, ResumeFrom: config.ResumeFrom, EndBefore: config.EndBefore, Cycle: 1, Loops: config.Loops}
	m.replayIdentity = identity
	m.replayReceipts = execution.NewReceiptStore()
	m.replayPassedAssertion = false
	m.replayCancel, m.replayDone = cancel, make(chan struct{})
	done := m.replayDone
	go m.runReplay(replayContext, config, done)
	return m.replay, nil
}

func (m *Manager) StopReplay(ctx context.Context) (ReplayState, error) {
	m.mu.Lock()
	return m.stopReplayLocked(ctx, execution.Identity{})
}

func (m *Manager) stopReplayLocked(ctx context.Context, expected execution.Identity) (ReplayState, error) {
	cancel, done := m.replayCancel, m.replayDone
	state := m.replay
	if m.replay.Running {
		m.replay.Stopping = true
	}
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	var stopErr error
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			stopErr = ctx.Err()
		case <-time.After(3 * time.Second):
			stopErr = fmt.Errorf("replay stop timed out: %w", context.DeadlineExceeded)
		}
	}
	current := m.ReplayState()
	if expected.SessionID != "" && current.Identity.SessionID != expected.SessionID {
		return state, execution.ErrOwnerMismatch
	}
	return current, stopErr
}

func (m *Manager) StopReplayOwned(ctx context.Context, sessionID, ownerToken string) (ReplayState, error) {
	m.mu.Lock()
	identity, coordinator := m.replayIdentity, m.coordinator
	active := m.replay.Running || m.replay.Stopping || m.replay.Finalizing
	if err := validateExecutionOwner(identity, coordinator, active, sessionID, ownerToken); err != nil {
		state := m.replay
		m.mu.Unlock()
		return state, err
	}
	return m.stopReplayLocked(ctx, identity)
}

func validateExecutionOwner(identity execution.Identity, coordinator *execution.Coordinator, running bool, sessionID, ownerToken string) error {
	if identity.SessionID != sessionID || identity.OwnerToken != ownerToken {
		return execution.ErrOwnerMismatch
	}
	if coordinator != nil && running {
		return coordinator.Validate(sessionID, ownerToken)
	}
	return nil
}

func (m *Manager) finishReplay(reason string, err error) {
	m.mu.Lock()
	if !m.replay.Running {
		m.mu.Unlock()
		return
	}
	now := time.Now().UTC()
	m.replay.Running = false
	m.replay.Stopping = false
	m.replay.Finalizing = true
	m.replay.EndedAt, m.replay.StopReason = &now, reason
	if err != nil {
		m.replay.Error = err.Error()
	}
	m.replayCancel = nil
	identity, coordinator, persistHook := m.replayIdentity, m.coordinator, m.persistReplayHook
	m.mu.Unlock()
	m.stopReplayPerf()
	var persistErr error
	if persistHook != nil {
		persistErr = persistHook(identity)
	} else {
		persistErr = m.persistReplay(identity)
	}
	m.mu.Lock()
	if persistErr != nil {
		m.replay.Error = persistErr.Error()
		m.replay.Verdict = "not_tested"
		m.replay.VerdictReason = "replay artifacts could not be persisted"
	}
	m.mu.Unlock()
	if m.replayPerfTemp != "" {
		_ = os.RemoveAll(m.replayPerfTemp)
	}
	if coordinator != nil {
		coordinator.Release(identity)
	}
	m.mu.Lock()
	if m.replayIdentity.SessionID == identity.SessionID {
		m.replay.Finalizing = false
	}
	m.mu.Unlock()
}
