package exploration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/automation"
	"github.com/zhoujun94511/xtest-nova/agent/internal/companioncontrol"
	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/platform"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
	"github.com/zhoujun94511/xtest-nova/agent/internal/sessionpolicy"
)

var errUnstableCapture = errors.New("foreground changed during hierarchy capture")
var ErrRequestConflict = errors.New("requestId was already used with different exploration configuration")

// CapabilityError is returned before a session starts when a required device
// capability is not wired into the exploration engine. Keeping the capability
// name separate from the human-readable reason lets the HTTP layer and logs
// report a stable failure class without entering the recovery loop.
type CapabilityError struct {
	Capability string `json:"capability"`
	Reason     string `json:"reason"`
}

func (e *CapabilityError) Error() string {
	if e == nil {
		return "exploration capability unavailable"
	}
	return fmt.Sprintf("exploration capability unavailable: %s: %s", e.Capability, e.Reason)
}

type HierarchySource interface {
	Hierarchy(context.Context) (string, error)
}

type ForegroundSource interface {
	ForegroundPackage(context.Context) (string, error)
}

type ActivitySource interface {
	ForegroundActivity(context.Context) (string, error)
}

type FocusSource interface {
	ForegroundFocus(context.Context) (component, windowVersion string, err error)
}

type TextInjector interface {
	InjectText(context.Context, string) error
}

type loopSignal int

const (
	loopNext loopSignal = iota
	loopContinue
	loopRestart
	loopStop
	loopWaitLauncher
	loopWaitFrontier
)

type runLoop struct {
	expandedChoices          map[string]bool
	pickerPhase              string
	pickerExitActivity       string
	pickerExitAttempts       int
	pending                  int
	pendingNoteBlocked       bool
	interruptedStepNumber    int // one-based index in steps, retained through recovery
	frontierAttempts         map[string]bool
	plannedLanding           *ReplayLanding
	parentContinuation       *ParentContinuation
	settledReceipt           execution.ActionReceipt
	familyReturnChoice       *FamilyReturnChoice
	displacedPanelEntry      *PanelEntryChoice
	displacedListRow         *ListRowChoice
	deferredBackActionID     string
	deferredRangeActionID    string
	deferredBackPages        map[[2]string]bool
	currentSpecialScene      bool
	pendingPanelClose        *pendingPanelClose
	returnCandidateReview    *ReturnCandidateReview
	familyObservationGap     bool
	familyDispatchEvents     int // one plus the recovery and relaunch counts at dispatch
	replacedRepeatedActionID string
	verifyReplayGoalID       string
	missedReplays            map[replayEdge]replayRetry
	plannedCooldownReplay    *CooldownReplay
	exhaustionRecoveries     map[string]int
	entryBack                *entryBackRecovery
	frontierLauncherGoal     *ReplayLanding
	lastLauncherGoal         [2]string
	failedLauncherGoals      map[[2]string]bool
	frontierLauncherAttempts int
	frontierColdPending      bool
	launcherProbePending     bool
	frontierLauncherStep     int
	frontierLauncherAfter    time.Time
	postOnboardingEntry      string
	postOnboardingSemantic   string
	leftInitialOnboarding    bool
	revisitedEntry           *navigationEntry
	familyEntry              *familyVisit
	activityVisit            *activityVisit
	visibleExitEntry         *familyVisit
	escalationArmed          string
	escalationCoolState      string
	escalationCooldownUntil  time.Time
	specialAttempts          map[string]int
	pendingSpecial           *pendingSpecialLanding
	specialWaitStarted       map[string]time.Time
	dependency               *dependencyEncounter
	externalAttempts         map[string]int
	externalAlternativeID    string
	externalEntries          map[[2]string]externalEntry
	progressAds              map[progressAdKey]progressAdHistory
	progressAdAlternative    ExternalAlternative
	settleUntil              time.Time
	settleGeneration         pageGeneration
	lastOnTarget             pageGeneration
	settleForeground         string
	emptyCaptures            int
	missingTargetSince       time.Time
	advancedPinchAttempted   bool
	advancedRotateAttempted  bool
	advancedLastStep         int
	missingTargetCaptures    int
	exhaustedSemantic        string
	exhaustedSince           time.Time
	loadingActivity          string
	exhaustedCaptures        int
	actionAttemptNumber      int
	initialSettleUntil       time.Time
	startupGeneration        pageGeneration
	startupReleased          bool
	onboardingActive         bool
	onboardingRule           string
	numericPicker            bool
	onboardingEntryButton    string
	onboardingPrompt         string
	onboardingActivity       string
	onboardingWaitUntil      time.Time
	onboardingExitAttempts   map[[2]string]bool
	lastActionWasBacktrack   bool
	adActive                 bool
	adEncounterSequence      int
	adStartedAt              time.Time
	adTriedControls          map[[4]string]bool
	rejectedAdCandidates     []rejectedAdCandidate
	adBackAt                 time.Time
	adAwaitingWork           time.Time
	// adRecoveryCycle tracks a repeated ad interruption across package and
	// activity changes. The ordinary escape ladder is reset when Android
	// briefly hands focus to an external surface, so without this separate
	// counter an ad can reopen indefinitely and keep restarting the ladder.
	adRecoveryCycleKey      string
	adRecoveryCycleAttempts int
	adHomeAttempted         bool
	nextPowerCheck          time.Time
	handoffUntil            time.Time
	nextBattery             time.Time
	renderActivity          string
	renderAttempts          int
	screenWidth             int
	screenHeight            int
	escapeActivity          string
	escapePage              string
	escapeAttempts          int
	launcherLookupDone      bool
	launcherComponent       string
	backToHomePages         map[[2]string]bool
	lastFocusPackage        string
	lastFocusActivity       string
	purchaseBlocked         bool
	samePageSwipes          map[string]int
	backEscapeState         string
	ladderCooldownUntil     time.Time
	homeResumeAfter         time.Time
	// homeRecoveryPending keeps the recovery state live until the target is
	// observed in the foreground after leaving a system-owned surface.
	homeRecoveryPending      bool
	homeRecoveryUsed         bool
	homeRecoveryTarget       string
	homeRecoverySurface      string
	surfaceHold              map[string]surfaceHold
	allowColdStart           bool
	consecutiveInputFailures int
	consecutiveParseFailures int
	startupLanguageAccepted  map[string]string
	noProgress               int
	stuckSemantic            string
	stuckActivity            string
	stuckOnboardingScene     string
	stuckBackSent            string
	stuckReady               bool
	stuckRelaunch            bool
	recoverySource           recoverySource
	lastVisual               visualSignature
	pendingVisual            visualSignature
	visualTried              map[[3]int]int
	visualTriedActivity      string
	stuckVisualTried         string
	consecutiveFrontierWaits int
	lastSoftResetAt          time.Time
	softEpoch                int
	screenSizeProbed         bool
	opaqueEmptyCaptures      int
}

type Manager struct {
	pickerLocale         pickerLocaleCache
	activeRelaunch       int // one-based index, zero when no request or observation is open
	activitySource       runner.ActivitySource
	startMu              sync.Mutex
	hierarchy            HierarchySource
	foreground           ForegroundSource
	executor             platform.Executor
	textInjector         TextInjector
	mu                   sync.Mutex
	state                State
	health               *sessionHealth
	config               Config
	requestFingerprint   string
	nodes                map[string]*graphNode
	edges                []GraphEdge
	steps                []Step
	parents              map[string]string
	returns              map[string]Action
	returnAttempts       map[string]int
	blockedEdges         map[string]bool
	billingEntries       map[[2]string]bool
	seenSemantic         map[string]bool
	cycles               cycleGuard
	activities           map[string]struct{}
	firstObservedAt      map[string]time.Time
	inputTried           map[string]bool
	inputFields          map[string]bool
	semanticActionSeen   map[string]map[string]bool
	longPressHistory     map[[3]string]longPressSample
	pendingActionSeen    map[string]map[string]bool
	semanticEdges        map[[2]string]bool
	navigationYield      navigationYield
	qTable               *adaptiveQTable
	widgetCooldown       *widgetCooldownTracker
	blackbox             *blackboxGridExplorer
	frameSource          FrameSource
	fastInjector         FastActionInjector
	visualLocator        VisualLocator
	directVisual         DirectVisualSource
	stopRequested        bool
	root                 string
	cancel               context.CancelFunc
	done                 chan struct{}
	coordinator          *execution.Coordinator
	identity             execution.Identity
	receipts             *execution.ReceiptStore
	artifactRoot         string
	incidentCapture      *incidentCapture
	activeIncidentLog    incidentLog
	activityMemory       *activityMemory
	persistArtifactsHook func(Config)
	targetGuide          func(context.Context, string, string, TargetCase) (bool, bool, error)
	targetReplay         func(context.Context, string, string, string) error
	playedTargets        map[string]bool
	targetReplayAfter    map[string]time.Time
}

func defaultVisualLocator() VisualLocator {
	if endpoint := strings.TrimSpace(os.Getenv("XTEST_NOVA_VISION_ENDPOINT")); endpoint != "" {
		return &ChainedVisualLocator{Locators: []VisualLocator{
			&HTTPVisualLocator{Endpoint: endpoint},
			BuiltinCornerIconLocator{},
		}}
	}
	return BuiltinCornerIconLocator{}
}

func New(hierarchy HierarchySource, foreground ForegroundSource, executor platform.Executor, injectors ...TextInjector) *Manager {
	var injector TextInjector
	if len(injectors) > 0 {
		injector = injectors[0]
	}
	return &Manager{
		hierarchy: hierarchy, foreground: foreground, executor: executor, textInjector: injector,
		visualLocator: defaultVisualLocator(),
		nodes:         map[string]*graphNode{}, parents: map[string]string{}, returns: map[string]Action{}, returnAttempts: map[string]int{}, blockedEdges: map[string]bool{}, seenSemantic: map[string]bool{}, activities: map[string]struct{}{}, inputTried: map[string]bool{}, inputFields: map[string]bool{}, receipts: execution.NewReceiptStore(),
	}
}

func canControlCompanionOverlay(executor platform.Executor) bool {
	switch executor.(type) {
	case platform.OSExecutor, *platform.OSExecutor:
		return true
	default:
		return false
	}
}

func (m *Manager) SetExecutionCoordinator(value *execution.Coordinator) {
	m.mu.Lock()
	m.coordinator = value
	m.mu.Unlock()
}

func (m *Manager) SetArtifactRoot(value string) {
	m.mu.Lock()
	m.artifactRoot = value
	m.mu.Unlock()
}

func (m *Manager) SetFrameSource(source FrameSource) {
	m.mu.Lock()
	m.frameSource = source
	m.mu.Unlock()
}

func (m *Manager) SetFastActionInjector(injector FastActionInjector) {
	m.mu.Lock()
	m.fastInjector = injector
	m.mu.Unlock()
}

func (m *Manager) SetVisualLocator(locator VisualLocator) {
	m.mu.Lock()
	m.visualLocator = locator
	m.mu.Unlock()
}

func (m *Manager) SetDirectVisualLocator(source DirectVisualSource) {
	m.mu.Lock()
	m.directVisual = source
	m.mu.Unlock()
}

func (m *Manager) captureVisual(ctx context.Context) visualSignature {
	m.mu.Lock()
	source := m.frameSource
	m.mu.Unlock()
	if source == nil {
		return visualSignature{}
	}
	frameCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	pngBytes, err := source.CapturePNG(frameCtx)
	if err != nil {
		return visualSignature{}
	}
	sig, _ := computeVisualSignature(pngBytes)
	return sig
}

func canOpaqueRenderFallback(config Config, analysis Analysis) bool {
	return config.RenderFallbackMode != "off" &&
		!analysis.unsafeForBlindGestures &&
		len(config.BlockedRegions) == 0 &&
		len(config.ControlBlacklist) == 0
}

func (m *Manager) ensureScreenSize(ctx context.Context, loop *runLoop, analysis *Analysis, probeShell bool) {
	if analysis == nil || loop == nil {
		return
	}
	if analysis.screenWidth > 0 && analysis.screenHeight > 0 {
		loop.screenWidth, loop.screenHeight = analysis.screenWidth, analysis.screenHeight
		return
	}
	if loop.screenWidth > 0 && loop.screenHeight > 0 {
		analysis.screenWidth, analysis.screenHeight = loop.screenWidth, loop.screenHeight
		return
	}
	if !probeShell || loop.screenSizeProbed || m.executor == nil {
		return
	}
	loop.screenSizeProbed = true
	sizeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	output, err := m.executor.Run(sizeCtx, "wm", "size")
	cancel()
	if err == nil {
		if w, h, ok := screenSize(output); ok && w > 0 && h > 0 {
			loop.screenWidth, loop.screenHeight = w, h
			analysis.screenWidth, analysis.screenHeight = w, h
		}
	}
}

func shouldCaptureVisualBefore(config Config, loop *runLoop, _ Analysis, action Action) bool {
	if config.SkipScreenshots {
		return false
	}
	// Sample visual feedback periodically on opaque/blackbox canvases and
	// implicit probes so screencap latency never stalls normal interaction
	// cadence while still recording visual progress.
	if action.Policy == "blackbox_grid_fallback" || action.Policy == "blackbox_hotspot_fallback" {
		return loop == nil || loop.actionAttemptNumber%4 == 0
	}
	return action.Policy == "visible_leaf_probe" && (loop == nil || loop.actionAttemptNumber%3 == 0)
}

func (m *Manager) Receipts() []execution.ActionReceipt {
	m.mu.Lock()
	store := m.receipts
	m.mu.Unlock()
	if store == nil {
		return nil
	}
	return store.All()
}

func (m *Manager) Preview(ctx context.Context, targetPackage string, rules Rules) (Analysis, error) {
	targetPackage = strings.TrimSpace(targetPackage)
	if !sessionpolicy.ValidPackage(targetPackage) {
		return Analysis{}, errors.New("invalid Android package name")
	}
	foreground, activity, _, hierarchy, err := m.capture(ctx)
	if err != nil {
		return Analysis{}, err
	}
	if foreground != targetPackage {
		return Analysis{}, fmt.Errorf("target package is not foreground: %s", foreground)
	}
	analysis, err := Analyze(hierarchy, targetPackage, rules)
	if err != nil {
		return Analysis{}, err
	}
	analysis.Activity = activity
	analysis.Fingerprint = scopedFingerprint(analysis.Fingerprint, activity)
	analysis.ObservationID = observationID("preview", 1, analysis.Fingerprint)
	page := pageExclusions{automatic: true}
	if err := page.update(Config{Package: targetPackage}, activity, hierarchy); err != nil {
		return Analysis{}, err
	}
	page.filter(&analysis)
	analysis.Semantic = semanticStateKey(analysis, activity)
	return analysis, nil
}

func (m *Manager) capture(ctx context.Context) (foreground, activity, windowVersion, hierarchy string, err error) {
	foreground, activity, windowVersion, err = m.currentForeground(ctx)
	if err != nil {
		return "", "", "", "", err
	}
	hierarchy, err = m.sessionHierarchy(ctx)
	if err != nil {
		return "", "", "", "", err
	}
	afterForeground, afterActivity, afterVersion, err := m.currentForeground(ctx)
	if err != nil {
		return "", "", "", "", err
	}
	if foreground != afterForeground || activity != afterActivity || changedWindowToken(windowVersion, afterVersion) {
		return "", "", "", "", fmt.Errorf("%w: %s -> %s", errUnstableCapture, activity, afterActivity)
	}
	if afterVersion != "" {
		windowVersion = afterVersion
	}
	return foreground, activity, windowVersion, hierarchy, nil
}

func (m *Manager) currentForeground(ctx context.Context) (foreground, activity, windowVersion string, err error) {
	if source, ok := m.foreground.(FocusSource); ok {
		activity, windowVersion, err = source.ForegroundFocus(ctx)
		if separator := strings.IndexByte(activity, '/'); separator >= 0 {
			foreground = activity[:separator]
		}
	} else if source, ok := m.foreground.(ActivitySource); ok {
		activity, err = source.ForegroundActivity(ctx)
		if separator := strings.IndexByte(activity, '/'); separator >= 0 {
			foreground = activity[:separator]
		}
	} else {
		foreground, err = m.foreground.ForegroundPackage(ctx)
	}
	if err != nil {
		return "", "", "", err
	}
	return foreground, activity, windowVersion, nil
}

func (m *Manager) Start(config Config) (State, error) {
	return m.StartContext(context.Background(), config)
}

func (m *Manager) StartContext(requestCtx context.Context, config Config) (State, error) {
	return m.StartContextOnAccepted(requestCtx, config, nil)
}

// StartContextOnAccepted binds session-owned resources only for a newly
// accepted run, before its first observation. Retries retain the original bindings.
func (m *Manager) StartContextOnAccepted(requestCtx context.Context, config Config, onAccepted func()) (State, error) {
	if err := config.normalize(); err != nil {
		return m.State(), err
	}
	if !config.Execute {
		return m.State(), errors.New("execute=true is required; use preview for read-only analysis")
	}
	if err := m.capabilityError(); err != nil {
		return m.State(), err
	}
	fingerprint := configFingerprint(config)
	m.startMu.Lock()
	defer m.startMu.Unlock()
	m.mu.Lock()
	if m.state.Running || m.state.Stopping || m.state.Finalizing {
		state := cloneState(m.state)
		m.mu.Unlock()
		if state.RequestID == config.RequestID {
			if fingerprint != m.requestFingerprint {
				return state, ErrRequestConflict
			}
			return state, nil
		}
		return state, errors.New("exploration session already active")
	}
	if m.state.RequestID == config.RequestID && m.state.StartedAt != nil {
		state := cloneState(m.state)
		m.mu.Unlock()
		if fingerprint != m.requestFingerprint {
			return state, ErrRequestConflict
		}
		return state, nil
	}
	m.mu.Unlock()
	// Device providers check that a usable hierarchy can be collected before taking
	// input ownership. Replaying a previously accepted request skips this probe.
	if provider, ok := m.hierarchy.(interface{ CheckHierarchyReady(context.Context) error }); ok {
		if err := provider.CheckHierarchyReady(requestCtx); err != nil {
			return m.State(), fmt.Errorf("exploration hierarchy preflight: %w", err)
		}
	}
	if err := requestCtx.Err(); err != nil {
		return m.State(), err
	}
	m.mu.Lock()
	var identity execution.Identity
	if m.coordinator != nil {
		var acquireErr error
		identity, acquireErr = m.coordinator.Acquire("exploration", config.RequestID)
		if acquireErr != nil {
			m.mu.Unlock()
			return m.State(), acquireErr
		}
	} else {
		identity = execution.NewIdentity("exploration", config.RequestID, uint64(time.Now().UnixNano()))
	}
	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now().UTC()
	m.config = config
	m.requestFingerprint = fingerprint
	m.nodes = map[string]*graphNode{}
	m.edges = nil
	m.steps = nil
	m.parents = map[string]string{}
	m.returns = map[string]Action{}
	m.returnAttempts = map[string]int{}
	m.blockedEdges = map[string]bool{}
	m.billingEntries = nil
	m.seenSemantic = map[string]bool{}
	m.cycles = cycleGuard{}
	m.playedTargets = map[string]bool{}
	m.targetReplayAfter = map[string]time.Time{}
	m.activities = map[string]struct{}{}
	m.firstObservedAt = make(map[string]time.Time)
	m.inputTried = map[string]bool{}
	m.inputFields = map[string]bool{}
	m.semanticActionSeen = map[string]map[string]bool{}
	m.longPressHistory = nil
	m.pendingActionSeen = map[string]map[string]bool{}
	m.semanticEdges = nil
	m.navigationYield = navigationYield{}
	m.qTable = newAdaptiveQTable()
	m.widgetCooldown = &widgetCooldownTracker{}
	m.blackbox = &blackboxGridExplorer{}
	m.stopRequested = false
	m.root = ""
	m.cancel = cancel
	m.done = make(chan struct{})
	m.identity = identity
	m.receipts = execution.NewReceiptStore()
	m.activeRelaunch = 0
	m.state = State{
		ReturnCandidateAudit:  &ReturnCandidateAudit{},
		SafetyDecisions:       &SafetyDecisions{},
		WindowRecoveryMetrics: execution.MeasuredWindowRecovery(),
		ConfigDigest:          config.EvaluationDigest(),
		RequestID:             config.RequestID, Identity: identity, Running: true, Execute: true, Package: config.Package, Seed: config.Seed, StartedAt: &now,
		MaxSteps: config.MaxSteps, DurationSeconds: config.DurationSeconds,
		EnableScroll: config.EnableScroll, EnableBacktrack: config.EnableBacktrack,
		RecoverPopups: config.RecoverPopups, MaxBacktracks: config.MaxBacktracks,
		Config: &config,
	}
	_, measured := m.hierarchy.(measuredHierarchy)
	m.health = &sessionHealth{measured: measured}
	m.health.samples = append(m.health.samples, m.sampleLocked(now))
	ctx = context.WithValue(ctx, healthSessionKey{}, m.health)
	state := cloneState(m.state)
	m.mu.Unlock()
	if onAccepted != nil {
		onAccepted()
	}
	go m.run(ctx, config, m.done)
	return state, nil
}

func (m *Manager) capabilityError() error {
	if m == nil || m.hierarchy == nil {
		return &CapabilityError{Capability: "hierarchy_provider", Reason: "hierarchy provider is not configured"}
	}
	if m.foreground == nil {
		return &CapabilityError{Capability: "foreground_provider", Reason: "foreground provider is not configured"}
	}
	if m.executor == nil {
		return &CapabilityError{Capability: "input_executor", Reason: "input executor is not configured"}
	}
	return nil
}

func (m *Manager) run(ctx context.Context, config Config, done chan struct{}) {
	m.mu.Lock()
	memory := loadActivityMemory(m.artifactRoot, config.Package, config.VersionCode)
	m.activityMemory = memory
	root, capture, startedAt := m.artifactRoot, m.incidentCapture, *m.state.StartedAt
	m.mu.Unlock()
	incidents := capture.startSession(ctx, root, config, startedAt)
	if incidents != nil {
		ctx = context.WithValue(ctx, incidentSessionKey{}, incidents)
		m.mu.Lock()
		m.activeIncidentLog = incidents.stream
		m.state.ArtifactDir = filepath.ToSlash(incidents.directory)
		m.mu.Unlock()
	}
	defer func() {
		m.mu.Lock()
		if m.done == done {
			if m.state.Running {
				m.finishLocked("stopped", "")
			}
			m.cancel = nil
		}
		persistHook := m.persistArtifactsHook
		identity, coordinator := m.identity, m.coordinator
		if memory != nil && m.done == done {
			_ = memory.save()
		}
		m.mu.Unlock()
		if incidents != nil {
			incidents.stop(m)
		}
		m.releaseDirectVisual()
		if persistHook != nil {
			persistHook(config)
		} else {
			m.persistArtifacts(config, incidents)
		}
		if coordinator != nil {
			coordinator.Release(identity)
		}
		m.mu.Lock()
		if m.done == done {
			m.state.Finalizing = false
		}
		m.mu.Unlock()
		close(done)
	}()
	if config.StopOnScreenOff {
		inputContext, stopInputs := context.WithCancel(ctx)
		defer stopInputs()
		ctx = context.WithValue(inputContext, inputPowerGuardKey{}, func() {
			m.finish("screen_off", "")
			stopInputs()
		})
	}
	var overlayErr error
	var restoreOverlay bool
	overlaySupported := canControlCompanionOverlay(m.executor)
	if overlaySupported {
		overlayContext, cancelOverlay := context.WithTimeout(ctx, 3*time.Second)
		restoreOverlay, overlayErr = companioncontrol.SuppressOverlay(overlayContext, m.executor)
		cancelOverlay()
	}
	m.mu.Lock()
	if restoreOverlay && overlayErr == nil {
		m.state.OverlaySuppressed = true
	} else if overlayErr != nil {
		m.state.OverlayControlError = overlayErr.Error()
	}
	m.mu.Unlock()
	if restoreOverlay && overlayErr == nil {
		defer func() {
			restoreContext, cancelRestore := context.WithTimeout(context.Background(), 3*time.Second)
			restoreErr := companioncontrol.RestoreOverlay(restoreContext, m.executor)
			cancelRestore()
			m.mu.Lock()
			m.state.OverlaySuppressed = false
			if restoreErr != nil {
				m.state.OverlayControlError = restoreErr.Error()
			}
			m.mu.Unlock()
		}()
	}
	loop := &runLoop{
		pending: -1, specialAttempts: map[string]int{},
		specialWaitStarted: map[string]time.Time{}, externalAttempts: map[string]int{},
		initialSettleUntil: time.Now().Add(initialAsyncSettleDuration),
	}
	defer func() {
		m.endLoadingWait(loop, "session_ended", time.Now().UTC())
		m.finishUnobservedSpecial(config, loop)
		if loop.adActive && !loop.adStartedAt.IsZero() {
			m.mu.Lock()
			m.state.AdWaitMillis += time.Since(loop.adStartedAt).Milliseconds()
			m.mu.Unlock()
		}
	}()
	exclusions := &pageExclusions{automatic: true}
	ctx = context.WithValue(ctx, regionContextKey{}, exclusions)
	consecutiveUnstableCaptures := 0
	consecutiveCaptureFailures := 0
	var lastDismissedANR string
	var bridgeWaitUntil time.Time
	for {
		m.mu.Lock()
		now := time.Now().UTC()
		if samples := m.health.samples; now.Sub(samples[len(samples)-1].Timestamp) >= healthSampleInterval {
			m.health.samples = append(samples, m.sampleLocked(now))
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		default:
		}
		if m.stopIfDurationElapsed(config) {
			return
		}
		if config.StopOnScreenOff && !time.Now().Before(loop.nextPowerCheck) {
			loop.nextPowerCheck = time.Now().Add(time.Second)
			if m.ScreenOff(ctx) {
				m.finish("screen_off", "")
				return
			}
		}
		captureStarted := time.Now()
		foreground, activity, windowVersion, hierarchy, err := m.capture(ctx)
		if err != nil {
			loop.familyObservationGap = true
			loop.entryBack = nil
		}
		if incidents != nil {
			incidents.observeNavigation(m, loop)
		}
		if incidents != nil && foreground == config.Package && ctx.Err() == nil {
			if observer, ok := incidents.stream.(interface{ NoteSlowObservation(time.Duration) }); ok {
				observer.NoteSlowObservation(time.Since(captureStarted))
			}
		}
		if errors.Is(err, automation.ErrUiAutomationDisconnected) {
			if bridgeWaitUntil.IsZero() {
				bridgeWaitUntil = time.Now().Add(15 * time.Second)
			}
			if time.Until(bridgeWaitUntil) <= 0 {
				m.finish(automation.CodeUiAutomationDisconnected, err.Error())
				return
			}
			if waitAction(ctx, min(time.Second, time.Until(bridgeWaitUntil))) != nil {
				return
			}
			continue
		}
		bridgeWaitUntil = time.Time{}
		if err != nil {
			if errors.Is(err, errUnstableCapture) {
				consecutiveCaptureFailures = 0
				consecutiveUnstableCaptures++
				m.mu.Lock()
				m.state.UnstableCaptures++
				m.mu.Unlock()
				if consecutiveUnstableCaptures >= maximumConsecutiveUnstableCaptures {
					m.finish("unstable_capture_limit", fmt.Sprintf("foreground did not stabilize after %d consecutive captures", consecutiveUnstableCaptures))
					return
				}
				if err := waitAction(ctx, time.Duration(config.IntervalMillis)*time.Millisecond); err != nil {
					return
				}
				continue
			}
			consecutiveUnstableCaptures = 0
			consecutiveCaptureFailures++
			if consecutiveCaptureFailures < maximumConsecutiveCaptureFailures {
				if err := waitAction(ctx, time.Duration(config.IntervalMillis)*time.Millisecond); err != nil {
					return
				}
				continue
			}
			m.finish("safety_stop", err.Error())
			return
		}
		consecutiveUnstableCaptures = 0
		consecutiveCaptureFailures = 0
		m.observeDependencyFocus(config, loop, foreground, activity)
		observedAt := time.Now().UTC()
		m.observeLoadingFocus(loop, config.Package, foreground, activity, observedAt)
		if foreground != "" && activity != "" {
			m.mu.Lock()
			if _, seen := m.firstObservedAt[activity]; !seen {
				m.firstObservedAt[activity] = observedAt
				if foreground == config.Package {
					m.activities[activity] = struct{}{}
					m.refreshCountsLocked()
				}
			}
			m.mu.Unlock()
		}
		m.observeRelaunchForeground(foreground, config.Package, activity, observedAt)
		loop.observeRecoveryFocus(foreground, activity)
		if p := loop.pendingSpecial; p != nil && foreground != "" {
			p.observed = true
			if foreground != config.Package && p.foreground != foreground {
				m.settleSpecial(config, loop, "external", foreground, activity, windowVersion, "external:"+foreground)
			} else {
				// A later external focus after this on-target observation cannot
				// establish that the dismiss tap itself handed off externally.
				p.adScene = adScene{}
			}
		}
		if foreground != config.Package {
			loop.resetMissingTargetWindow()
		}
		if err := exclusions.update(config, activity, hierarchy); err != nil {
			loop.familyObservationGap = true
			loop.consecutiveParseFailures++
			if loop.consecutiveParseFailures >= maximumConsecutiveCaptureFailures || len(config.BlockedRegions)+len(config.ControlBlacklist) > 0 {
				m.finish("safety_stop", "cannot resolve touch exclusions: "+err.Error())
				return
			}
			if waitAction(ctx, time.Duration(config.IntervalMillis)*time.Millisecond) != nil {
				return
			}
			continue
		}
		if config.Execute && config.RecoverPopups {
			handled, dismissErr := m.dismissForeignANR(ctx, config, hierarchy, &lastDismissedANR)
			if handled {
				if dismissErr != nil {
					m.finish("input_failed", dismissErr.Error())
					return
				}
				m.settleSpecial(config, loop, "interrupted", "", "", "", "")
				loop.pendingNoteBlocked = true
				loop.familyObservationGap = true
				if waitAction(ctx, transitionSettleDuration) != nil {
					return
				}
				continue
			}
		}
		if foreground != "" && foreground != config.Package && loop.pending >= 0 {
			m.mu.Lock()
			m.noteExternalLandingLocked(config, loop, foreground, activity, observedAt)
			m.mu.Unlock()
		}
		if m.holdHandoff(config, loop, activity, foreground) {
			if waitAction(ctx, time.Duration(config.IntervalMillis)*time.Millisecond) != nil {
				return
			}
			continue
		}
		if isHandoffSurface(foreground, activity, hierarchy) {
			if loop.surfaceHold == nil {
				loop.surfaceHold = map[string]surfaceHold{}
			}
			hold := loop.surfaceHold[activity]
			action, until := nextSurfaceRecovery(time.Now(), hold.until)
			loop.surfaceHold[activity] = surfaceHold{until: until}
			switch action {
			case "wait":
				if err := waitAction(ctx, time.Duration(config.IntervalMillis)*time.Millisecond); err != nil {
					return
				}
			default:
				m.settleSpecial(config, loop, "interrupted", "", "", "", "")
				m.mu.Lock()
				m.blockPendingTapLocked(loop)
				m.mu.Unlock()
				source := recoverySource{Foreground: foreground, Activity: activity, Reason: "handoff_surface"}
				if err := m.pressBack(ctx, source, "handoff_back"); err != nil {
					m.finish("safety_stop", fmt.Sprintf("leave handoff surface: %v", err))
					return
				}
			}
			continue
		}
		switch m.handleSpecialScene(ctx, config, loop, foreground, activity, windowVersion, hierarchy) {
		case loopStop:
			return
		case loopContinue:
			continue
		case loopRestart:
			if err := m.runRestart(ctx, config, loop, activity, pageGeneration{activity: activity, windowVersion: windowVersion}); err != nil {
				m.finish("safety_stop", fmt.Sprintf("restart target after the special scene: %v", err))
				return
			}
			if err := waitAction(ctx, time.Duration(config.IntervalMillis)*time.Millisecond); err != nil {
				return
			}
			continue
		}
		switch m.recoverOffTarget(ctx, config, loop, foreground, activity, windowVersion) {
		case loopStop:
			return
		case loopContinue:
			continue
		}
		// Special-scene actions and controlled relaunches often land before the
		// next page is ready. Keep inspecting special scenes above, and build
		// the ordinary graph once the activity or focused window token changes.
		// The previous deadline remains the upper bound when neither changes.
		currentGeneration := pageGeneration{activity: activity, windowVersion: windowVersion}
		previousOnTarget := loop.lastOnTarget
		if foreground == config.Package && !settleReady(time.Now(), loop.settleUntil, loop.settleGeneration, previousOnTarget, currentGeneration) {
			loop.lastOnTarget = currentGeneration
			if err := waitAction(ctx, time.Duration(config.IntervalMillis)*time.Millisecond); err != nil {
				return
			}
			continue
		}
		if foreground == config.Package {
			loop.lastOnTarget = currentGeneration
		}
		analysis, err := AnalyzeWithInputStrategy(hierarchy, config.Package, config.Rules, config.Seed, config.InputStrategy)
		syntheticOpaque := false
		if errors.Is(err, errHierarchyNoNodes) && foreground == config.Package &&
			canOpaqueRenderFallback(config, analysis) {
			loop.opaqueEmptyCaptures++
			if loop.opaqueEmptyCaptures >= minimumEmptyCapturesBeforeExhaustion {
				synthetic := Analysis{
					Package:             config.Package,
					Activity:            activity,
					Fingerprint:         "opaque-empty-hierarchy",
					SemanticFingerprint: "opaque-empty-hierarchy",
					hasRenderSurface:    true,
					Actions:             []Action{},
				}
				m.ensureScreenSize(ctx, loop, &synthetic, true)
				if synthetic.screenWidth > 0 && synthetic.screenHeight > 0 {
					analysis, err = synthetic, nil
					syntheticOpaque = true
					loop.emptyCaptures = minimumEmptyCapturesBeforeExhaustion
				}
			}
		} else if err == nil && analysis.TargetNodeCount > 0 {
			loop.opaqueEmptyCaptures = 0
		}
		if err != nil {
			loop.familyObservationGap = true
			loop.consecutiveParseFailures++
			if loop.consecutiveParseFailures < maximumConsecutiveCaptureFailures {
				if err := waitAction(ctx, time.Duration(config.IntervalMillis)*time.Millisecond); err != nil {
					return
				}
				continue
			}
			m.finish("safety_stop", err.Error())
			return
		}
		loop.consecutiveParseFailures = 0
		analysis.Activity = activity
		m.ensureScreenSize(ctx, loop, &analysis, false)
		if foreground == config.Package && analysis.TargetNodeCount == 0 {
			if overlayPackage, overlayActivity, found := analysis.activeSystemOverlay(config.Package); found {
				// The package focus can remain on the target while an Android
				// system window owns the active hierarchy. Route it through the
				// same bounded recovery ladder as an externally reported surface.
				loop.familyObservationGap = true
				m.observeTargetWindow(loop, false, analysis, time.Now())
				switch m.recoverOffTarget(ctx, config, loop, overlayPackage, overlayActivity, windowVersion) {
				case loopStop:
					return
				case loopContinue:
					continue
				}
			}
		}
		loop.confirmHomeRecoveryFocus(foreground, config.Package)
		windowStatus := ""
		if !syntheticOpaque {
			windowStatus = m.observeTargetWindow(loop, foreground == config.Package, analysis, time.Now())
		}
		if windowStatus != "" {
			if windowStatus == "target_window_unavailable" && canOpaqueRenderFallback(config, analysis) {
				m.ensureScreenSize(ctx, loop, &analysis, true)
			}
			if windowStatus == "target_window_unavailable" &&
				canOpaqueRenderFallback(config, analysis) &&
				analysis.screenWidth > 0 && analysis.screenHeight > 0 {
				// Target owns foreground with zero accessible nodes (Unity/Cocos/SDL/
				// opaque Flutter canvas) and no active system overlay. Route into
				// the generic visual + blackbox fallback path instead of terminating.
				analysis.hasRenderSurface = true
				loop.emptyCaptures = minimumEmptyCapturesBeforeExhaustion
				loop.resetMissingTargetWindow()
			} else {
				loop.familyObservationGap = true
				if windowStatus == "target_window_unavailable" {
					m.finish(windowStatus, "target package has no accessible nodes in repeated foreground captures")
					return
				}
				if waitAction(ctx, time.Duration(config.IntervalMillis)*time.Millisecond) != nil {
					return
				}
				continue
			}
		}
		analysis.Fingerprint = scopedFingerprint(analysis.Fingerprint, activity)
		if remaining := m.loadingWaitRemaining(loop, activity, analysis, time.Now().UTC()); remaining > 0 {
			if m.stopForLowBattery(ctx, config, loop) == loopStop || waitAction(ctx, min(remaining, time.Duration(config.IntervalMillis)*time.Millisecond)) != nil {
				return
			}
			continue
		}
		releasedBefore := loop.startupReleased
		holdStartup := observeStartup(time.Now(), loop.initialSettleUntil, activity, &loop.startupGeneration, &loop.startupReleased, currentGeneration)
		if !releasedBefore && loop.startupReleased {
			loop.emptyCaptures = 0
		}
		if len(analysis.Actions) == 0 {
			loop.emptyCaptures++
		}
		if len(analysis.Actions) == 0 && deferEmptyPage(holdStartup, time.Now(), loop.settleUntil, loop.settleGeneration, previousOnTarget, currentGeneration, loop.emptyCaptures) {
			m.mu.Lock()
			elapsed := m.durationElapsedLocked(config)
			if elapsed {
				m.finishLocked("duration_elapsed", "")
			}
			m.mu.Unlock()
			if elapsed {
				return
			}
			if m.stopForLowBattery(ctx, config, loop) == loopStop {
				return
			}
			if err := waitAction(ctx, time.Duration(config.IntervalMillis)*time.Millisecond); err != nil {
				return
			}
			continue
		}
		if len(analysis.Actions) > 0 {
			loop.emptyCaptures = 0
		}
		m.settleSpecial(config, loop, "changed", foreground, activity, windowVersion, analysis.Fingerprint)
		if loop.pendingVisual.valid && !config.SkipScreenshots {
			loop.lastVisual = m.captureVisual(ctx)
		} else {
			loop.lastVisual = visualSignature{}
		}
		switch m.applySessionGuards(ctx, config, loop, activity, hierarchy, &analysis) {
		case loopStop:
			return
		case loopContinue:
			m.mu.Lock()
			m.interruptPendingReplayLocked(loop)
			m.mu.Unlock()
			loop.pendingNoteBlocked = true
			loop.familyObservationGap = true
			if err := waitAction(ctx, time.Duration(config.IntervalMillis)*time.Millisecond); err != nil {
				return
			}
			continue
		}
		m.mu.Lock()
		node := m.recordPageLocked(config, &analysis, activity, loop)
		if m.durationElapsedLocked(config) {
			m.finishLocked("duration_elapsed", "")
			m.mu.Unlock()
			return
		}
		if m.holdEmptyColdEntryLocked(activity, len(analysis.Actions), time.Now()) {
			m.mu.Unlock()
			if waitAction(ctx, time.Duration(config.IntervalMillis)*time.Millisecond) != nil {
				return
			}
			continue
		}
		if gesture := nextAdvancedGesture(config, analysis, loop, len(m.steps)); gesture != "" {
			loop.advancedLastStep = len(m.steps)
			if gesture == "pinch" {
				loop.advancedPinchAttempted = true
			} else {
				loop.advancedRotateAttempted = true
			}
			action := Action{ID: "gesture-" + gesture, Type: gesture, Policy: "advanced"}
			if m.executeChosen(ctx, config, loop, node, analysis, activity, action) == loopStop {
				return
			}
			continue
		}
		choice := m.chooseActionLocked(config, node, analysis, activity, loop)
		if choice.signal != loopNext {
			if choice.signal == loopWaitFrontier && m.maybeSoftEpochResetLocked(config, loop, time.Now()) {
				m.mu.Unlock()
				continue
			}
			m.mu.Unlock()
			if choice.signal == loopStop {
				return
			}
			if choice.signal == loopRestart {
				if err := m.runRestart(ctx, config, loop, activity, currentGeneration); err != nil {
					m.finish("safety_stop", fmt.Sprintf("restart target after the graph round: %v", err))
					return
				}
			}
			wait := time.Duration(config.IntervalMillis) * time.Millisecond
			if choice.signal == loopWaitFrontier {
				if !m.waitForFrontier(ctx, config) {
					return
				}
				continue
			}
			if choice.signal == loopWaitLauncher {
				wait = time.Until(loop.frontierLauncherAfter)
			}
			if err := waitAction(ctx, wait); err != nil {
				return
			}
			continue
		}
		loop.consecutiveFrontierWaits = 0
		triggerVisual := (choice.action.Policy == "blackbox_grid_fallback" || choice.action.Policy == "blackbox_hotspot_fallback") &&
			loop.actionAttemptNumber%2 == 1
		stuckVisualFallback := choice.action.Type == "back" && loop.stuckBackSent != "" &&
			loop.stuckBackSent == node.semantic && loop.stuckVisualTried != node.semantic
		if (triggerVisual || stuckVisualFallback) && !config.SkipScreenshots && len(config.BlockedRegions) == 0 {
			if stuckVisualFallback {
				loop.stuckVisualTried = node.semantic
			}
			m.mu.Unlock()
			visAction, visOK := m.locateVisualAction(ctx, loop, activity, IntentPrimaryCTA, onPage(ctx))
			m.mu.Lock()
			if !m.state.Running || m.stopRequested {
				m.mu.Unlock()
				return
			}
			if visOK {
				choice.action = visAction
				if stuckVisualFallback {
					loop.stuckBackSent = ""
				}
			}
		}
		if m.executeChosen(ctx, config, loop, node, analysis, activity, choice.action) == loopStop {
			return
		}
	}
}

func (m *Manager) ExecutionIdentity() (execution.Identity, bool) {
	if m == nil {
		return execution.Identity{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.identity.SessionID == "" || (!m.state.Running && !m.state.Stopping && !m.state.Finalizing) {
		return execution.Identity{}, false
	}
	return m.identity, true
}

func (m *Manager) Stop(ctx context.Context) (State, error) {
	m.mu.Lock()
	if !m.state.Running && !m.state.Stopping && !m.state.Finalizing {
		state := cloneState(m.state)
		m.mu.Unlock()
		return state, nil
	}
	cancel, done := m.cancel, m.done
	if m.state.Running {
		m.stopRequested = true
		m.state.Stopping = true
	}
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	select {
	case <-done:
		return m.State(), nil
	case <-ctx.Done():
		return m.State(), ctx.Err()
	case <-time.After(120 * time.Second):
		return m.State(), errors.New("exploration stop timed out")
	}
}

func (m *Manager) StopOwned(ctx context.Context, sessionID, ownerToken string) (State, error) {
	m.mu.Lock()
	coordinator, identity := m.coordinator, m.identity
	active := m.state.Running || m.state.Stopping || m.state.Finalizing
	m.mu.Unlock()
	if sessionID != identity.SessionID || ownerToken != identity.OwnerToken {
		return m.State(), execution.ErrOwnerMismatch
	}
	if coordinator != nil && active {
		if err := coordinator.Validate(sessionID, ownerToken); err != nil {
			return m.State(), err
		}
	}
	return m.Stop(ctx)
}

func (m *Manager) finish(reason, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.finishLocked(reason, message)
}

func (m *Manager) finishLocked(reason, message string) {
	if !m.state.Running {
		return
	}
	if m.stopRequested {
		reason, message = "stopped", ""
	}
	now := time.Now().UTC()
	if m.activeIncidentLog != nil {
		now = m.activeIncidentLog.EndSession()
		m.activeIncidentLog = nil
	}
	m.state.Running = false
	m.state.Stopping = false
	m.state.Finalizing = true
	m.state.EndedAt = &now
	m.state.StopReason = reason
	m.state.Error = message
	m.updateRelaunchLocked(now, "session_ended")
	m.refreshCountsLocked()
	if m.health != nil {
		m.health.samples = append(m.health.samples, m.sampleLocked(now))
	}
}
