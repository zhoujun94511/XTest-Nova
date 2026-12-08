package exploration

import (
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

type Step struct {
	PageProgress             *PageProgressEvidence     `json:"pageProgress,omitempty"`
	DispatchedAt             time.Time                 `json:"dispatchedAt,omitzero"`
	Number                   int                       `json:"number"`
	StepID                   string                    `json:"stepId"`
	ObservationID            string                    `json:"observationId"`
	At                       time.Time                 `json:"at"`
	From                     string                    `json:"from"`
	Action                   Action                    `json:"action"`
	Destination              string                    `json:"destination,omitempty"`
	SpecialLanding           *execution.SpecialLanding `json:"specialLanding,omitempty"`
	KnownPathReplay          *bool                     `json:"knownPathReplay,omitempty"`
	ReplayLanding            *ReplayLanding            `json:"replayLanding,omitempty"`
	ParentContinuation       *ParentContinuation       `json:"parentContinuation,omitempty"`
	CooldownReplay           *CooldownReplay           `json:"cooldownReplay,omitempty"`
	WorkEvidence             string                    `json:"workEvidence,omitempty"`
	OnboardingRule           string                    `json:"onboardingRule,omitempty"`
	OnboardingEvidenceStepID string                    `json:"onboardingEvidenceStepId,omitempty"`
	ReplacedRepeatedActionID string                    `json:"replacedRepeatedActionId,omitempty"`
	LongPressAttempt         string                    `json:"longPressAttempt,omitempty"`
	ReplayTargetWork         *ReplayTargetWork         `json:"replayTargetWork,omitempty"`
	VisibleExit              *VisibleExit              `json:"visibleExit,omitempty"`
	ExhaustedChildReturn     *ExhaustedChildReturn     `json:"exhaustedChildReturn,omitempty"`
	FamilyReturnChoice       *FamilyReturnChoice       `json:"familyReturnChoice,omitempty"`
	DisplacedPanelEntry      *PanelEntryChoice         `json:"displacedPanelEntry,omitempty"`
	DisplacedListRow         *ListRowChoice            `json:"displacedListRow,omitempty"`
	DeferredBackActionID     string                    `json:"deferredBackActionId,omitempty"`
	DeferredRangeActionID    string                    `json:"deferredRangeActionId,omitempty"`
	ReturnCandidateReview    *ReturnCandidateReview    `json:"returnCandidateReview,omitempty"`
	ScrollEvidence           *ScrollEvidence           `json:"scrollEvidence,omitempty"`
	directLanding            bool
	Interruption             *StepInterruption `json:"interruption,omitempty"`
}

type PanelEntryChoice struct {
	ActionID    string `json:"actionId"`
	Destination string `json:"destinationSemantic"`
}

type ListRowChoice struct {
	ActionID    string `json:"actionId"`
	Destination string `json:"destinationFingerprint"`
}

// FamilyReturnChoice is recorded only when an executed choice had eligible
// local entries cooled by repeated immediate returns from their child.
type FamilyReturnChoice struct {
	CooledCandidates   int    `json:"cooledCandidates"`
	RecoveryCandidates int    `json:"recoveryCandidates,omitempty"`
	Selection          string `json:"selection"`
	DisplacedActionID  string `json:"displacedActionId,omitempty"`
}

// RecoveryNumber is the one-based index into this session's recoveryActions.
type ExhaustedChildReturn struct {
	RecoveryNumber int    `json:"recoveryNumber"`
	ParentSemantic string `json:"parentSemantic"`
	ActualSemantic string `json:"actualSemantic"`
}

// VisibleExit links a local entry to its consecutive return tap and to the
// later execution that established whether that path made progress.
type VisibleExit struct {
	StepID       string `json:"stepId"`
	ExactParent  bool   `json:"exactParent"`
	Work         string `json:"work,omitempty"`
	ResultStepID string `json:"resultStepId,omitempty"`
}

// ExpectedSemantic is the next hop. TargetSemantic is the potentially more
// distant page where the planner found an eligible unexecuted control.
type ReplayLanding struct {
	SourceSemantic      string                       `json:"sourceSemantic"`
	ExpectedSemantic    string                       `json:"expectedSemantic,omitempty"`
	ExpectedActivity    string                       `json:"expectedActivity,omitempty"`
	ActualSemantic      string                       `json:"actualSemantic,omitempty"`
	ActualActivity      string                       `json:"actualActivity,omitempty"`
	TargetSemantic      string                       `json:"targetSemantic"`
	TargetActionID      string                       `json:"targetActionId"`
	Outcome             string                       `json:"outcome"`
	ParentRoute         *ParentRouteDecision         `json:"parentRoute,omitempty"`
	AlternativeFrontier *AlternativeFrontierDecision `json:"alternativeFrontier,omitempty"`
	actionID            string
	targetFingerprint   string
	targetActionDigest  string
}

// ParentContinuation identifies the original return and the control actually
// dispatched after observing its parent Activity. A route hop is navigation.
type ParentContinuation struct {
	ReplayStepID   string `json:"replayStepId"`
	Kind           string `json:"kind"`
	TargetSemantic string `json:"targetSemantic"`
	TargetActionID string `json:"targetActionId"`
	ActionID       string `json:"actionId"`
}

// AlternativeFrontierDecision records the two landing rates available before
// a different control was selected to reach other untried work directly.
type AlternativeFrontierDecision struct {
	PreviousActionID         string `json:"previousActionId"`
	PreviousExpectedSemantic string `json:"previousExpectedSemantic"`
	PreviousTargetSemantic   string `json:"previousTargetSemantic"`
	PreviousTargetActionID   string `json:"previousTargetActionId"`
	PreviousHits             int    `json:"previousHits"`
	PreviousSamples          int    `json:"previousSamples"`
	SelectedHits             int    `json:"selectedHits"`
	SelectedSamples          int    `json:"selectedSamples"`
}

// ParentRouteDecision records what the planner knew before the hop was sent.
// ActualSemantic and Outcome on ReplayLanding are supplied by a later observation.
type ParentRouteDecision struct {
	Entry                  string `json:"entry"`
	EntryStepID            string `json:"entryStepId,omitempty"`
	ParentSemantic         string `json:"parentSemantic,omitempty"`
	Evidence               string `json:"evidence"`
	Work                   string `json:"work"`
	RetryDeferred          bool   `json:"parentRetryDeferred,omitempty"`
	RetrySpent             bool   `json:"parentRetrySpent,omitempty"`
	Selection              string `json:"selection"`
	FirstHopRetry          bool   `json:"firstHopRetry"`
	OtherLandingReturn     bool   `json:"otherLandingReturn,omitempty"`
	ControlReturns         int    `json:"controlReturns,omitempty"`
	ExactParentReturns     int    `json:"exactParentReturns,omitempty"`
	ChildActivitySearch    string `json:"childActivitySearch,omitempty"`
	ChildSearchReason      string `json:"childSearchReason,omitempty"`
	ParentActivity         string `json:"parentActivity,omitempty"`
	PredictionBasis        string `json:"predictionBasis,omitempty"`
	ReplacedTargetSemantic string `json:"replacedTargetSemantic,omitempty"`
	VisitEntryStepID       string `json:"visitEntryStepId,omitempty"`
	VisitParentSemantic    string `json:"visitParentSemantic,omitempty"`
	ChildRouteHops         int    `json:"childRouteHops,omitempty"`
	parentLandings         map[string]parentLandingHistory
}

type CooldownReplay struct {
	TargetSemantic string `json:"targetSemantic"`
	TargetActionID string `json:"targetActionId"`
	Outcome        string `json:"outcome"`
	ResultStepID   string `json:"resultStepId,omitempty"`
}

// A foreground outside the target ends direct attribution. A later target
// observation records where exploration resumed, even after a launcher recovery.
type StepInterruption struct {
	Kind                  string     `json:"kind,omitempty"`
	Package               string     `json:"package"`
	Activity              string     `json:"activity,omitempty"`
	CheckoutControlBasis  string     `json:"checkoutControlBasis,omitempty"`
	CheckoutControlSHA256 string     `json:"checkoutControlSha256,omitempty"`
	At                    time.Time  `json:"at"`
	RecoveredDestination  string     `json:"recoveredDestination,omitempty"`
	RecoveredAt           *time.Time `json:"recoveredAt,omitempty"`
}

type FrontierWaitTotals struct {
	Reason     string `json:"reason"`
	Count      int    `json:"count"`
	WaitMillis int64  `json:"waitMillis"`
}

type State struct {
	FrontierWaitReasons    []FrontierWaitTotals `json:"frontierWaitReasons,omitempty"`
	LastFrontierWaitReason string               `json:"lastFrontierWaitReason,omitempty"`
	FrontierWaits          int                  `json:"frontierWaits,omitempty"`
	FrontierWaitMillis     int64                `json:"frontierWaitMillis,omitempty"`
	SoftEpochResets        int                  `json:"softEpochResets,omitempty"`

	ExternalAlternatives   []ExternalAlternative     `json:"externalAlternatives,omitempty"`
	ReturnCandidateAudit   *ReturnCandidateAudit     `json:"returnCandidateAudit,omitempty"`
	SafetyDecisions        *SafetyDecisions          `json:"safetyDecisions,omitempty"`
	HandoffCount           int                       `json:"handoffCount,omitempty"`
	LastHandoff            string                    `json:"lastHandoff,omitempty"`
	AppLogSignals          *runner.AppLogSignals     `json:"appLogSignals,omitempty"`
	Incidents              *runner.IncidentSummary   `json:"incidents,omitempty"`
	Coverage               *runner.ActivityCoverage  `json:"activityCoverage,omitempty"`
	BusinessCoverage       *runner.ActivityCoverage  `json:"businessCoverage,omitempty"`
	Config                 *Config                   `json:"config,omitempty"`
	ConfigDigest           string                    `json:"configDigest,omitempty"`
	RequestID              string                    `json:"requestId,omitempty"`
	Identity               execution.Identity        `json:"identity"`
	Running                bool                      `json:"running"`
	Stopping               bool                      `json:"stopping,omitempty"`
	Finalizing             bool                      `json:"finalizing,omitempty"`
	Execute                bool                      `json:"execute"`
	EnableScroll           bool                      `json:"enableScroll"`
	EnableBacktrack        bool                      `json:"enableBacktrack"`
	RecoverPopups          bool                      `json:"recoverPopups"`
	MaxBacktracks          int                       `json:"maxBacktracks,omitempty"`
	Package                string                    `json:"package,omitempty"`
	MaxSteps               int                       `json:"maxSteps,omitempty"`
	DurationSeconds        int                       `json:"durationSeconds,omitempty"`
	Seed                   int64                     `json:"seed,omitempty"`
	StartedAt              *time.Time                `json:"startedAt,omitempty"`
	EndedAt                *time.Time                `json:"endedAt,omitempty"`
	Steps                  int                       `json:"steps"`
	DiscoveredStates       int                       `json:"discoveredStates"`
	DiscoveredEdges        int                       `json:"discoveredEdges"`
	Backtracks             int                       `json:"backtracks"`
	CycleDetections        int                       `json:"cycleDetections"`
	BlockedEdges           int                       `json:"blockedEdges"`
	UnstableCaptures       int                       `json:"unstableCaptures"`
	StaleActions           int                       `json:"staleActions"`
	EffectiveActions       int                       `json:"effectiveActions"`
	IneffectiveActions     int                       `json:"ineffectiveActions"`
	VisualEffectiveActions int                       `json:"visualEffectiveActions,omitempty"`
	BlackboxFallbacks      int                       `json:"blackboxFallbacks,omitempty"`
	ExternalActions        int                       `json:"externalActions"`
	LastCycle              *CycleEvent               `json:"lastCycle,omitempty"`
	Scrolls                int                       `json:"scrolls"`
	ScrollAttempts         int                       `json:"scrollAttempts"`
	ScrollProgress         int                       `json:"scrollProgress"`
	ScrollStalls           int                       `json:"scrollStalls"`
	Inputs                 int                       `json:"inputs"`
	InputFields            int                       `json:"inputFields"`
	Recoveries             int                       `json:"recoveries"`
	SpecialActions         int                       `json:"specialActions"`
	AdRecoveryWindows      []AdRecoveryWindow        `json:"adRecoveryWindows,omitempty"`
	AdEncounters           int                       `json:"adEncounters"`
	AdCloseActions         int                       `json:"adCloseActions"`
	AdBackFallbacks        int                       `json:"adBackFallbacks"`
	AdExternalRecoveries   int                       `json:"adExternalRecoveries"`
	AdRecoveries           int                       `json:"adRecoveries"`
	AdDirectRecoveries     int                       `json:"adDirectRecoveries"`
	AdWarmRecoveries       int                       `json:"adWarmRecoveries,omitempty"`
	AdColdRecoveries       int                       `json:"adColdRecoveries"`
	ExternalEntryDeferrals int                       `json:"externalEntryDeferrals"`
	AdRecoveryAttempts     int                       `json:"adRecoveryAttempts"`
	AdWaitMillis           int64                     `json:"adWaitMillis"`
	LastAdType             string                    `json:"lastAdType,omitempty"`
	LastAdPhase            string                    `json:"lastAdPhase,omitempty"`
	OverlaySuppressed      bool                      `json:"overlaySuppressed"`
	OverlayControlError    string                    `json:"overlayControlError,omitempty"`
	IncidentCaptureError   string                    `json:"incidentCaptureError,omitempty"`
	IncidentLogTruncated   bool                      `json:"incidentLogTruncated,omitempty"`
	LastSpecial            *SpecialEvent             `json:"lastSpecial,omitempty"`
	LastSpecialLanding     *execution.SpecialLanding `json:"lastSpecialLanding,omitempty"`
	LastDependency         *DependencyEvent          `json:"lastDependency,omitempty"`
	ObservedActivities     int                       `json:"observedActivities"`
	ActivityCovered        int                       `json:"activityCovered"`
	ActivityTotal          int                       `json:"activityTotal,omitempty"`
	ActivityCoverage       *float64                  `json:"activityCoveragePercent,omitempty"`
	CurrentFingerprint     string                    `json:"currentFingerprint,omitempty"`
	CurrentObservationID   string                    `json:"currentObservationId,omitempty"`
	CurrentNodeCount       int                       `json:"currentNodeCount"`
	CurrentTargetNodes     int                       `json:"currentTargetNodes"`
	CurrentForeignNodes    int                       `json:"currentForeignNodes"`
	execution.WindowRecoveryMetrics
	LastMissingTargetWindows []WindowObservation   `json:"lastMissingTargetWindows,omitempty"`
	CurrentCandidateCount    int                   `json:"currentCandidateCount"`
	CurrentFilteredCount     int                   `json:"currentFilteredCount"`
	CurrentFilteredReasons   map[string]int        `json:"currentFilteredReasons,omitempty"`
	CurrentUsableCount       int                   `json:"currentUsableCount"`
	CurrentHistoryBlocked    int                   `json:"currentHistoryBlocked"`
	LastAction               *Action               `json:"lastAction,omitempty"`
	StopReason               string                `json:"stopReason,omitempty"`
	Error                    string                `json:"error,omitempty"`
	ArtifactDir              string                `json:"artifactDir,omitempty"`
	EvidenceIndexPath        string                `json:"evidenceIndexPath,omitempty"`
	Relaunches               []RelaunchEvent       `json:"relaunches,omitempty"`
	RecoveryActions          []RecoveryActionEvent `json:"recoveryActions,omitempty"`
	LoadingWaits             []LoadingWaitEvent    `json:"loadingWaits,omitempty"`
}

// RelaunchEvent records the trigger and observed outcome of one target
// process relaunch. The field is optional so old state archives remain valid.
type RelaunchEvent struct {
	BlockedSince                  time.Time  `json:"blockedSince,omitzero"`
	RequestedAt                   time.Time  `json:"requestedAt"`
	ExecutedAt                    *time.Time `json:"executedAt,omitempty"`
	ConfirmedAt                   *time.Time `json:"confirmedAt,omitempty"`
	ConfirmedActivity             string     `json:"confirmedActivity,omitempty"`
	ObservedUntil                 *time.Time `json:"observedUntil,omitempty"`
	Reason                        string     `json:"reason"`
	Branch                        string     `json:"branch"`
	Status                        string     `json:"status"`
	Foreground                    string     `json:"foreground,omitempty"`
	Activity                      string     `json:"activity,omitempty"`
	Semantic                      string     `json:"semantic,omitempty"`
	TargetSemantic                string     `json:"targetSemantic,omitempty"`
	TargetActionID                string     `json:"targetActionId,omitempty"`
	SceneFingerprint              string     `json:"sceneFingerprint,omitempty"`
	BudgetMillis                  *int64     `json:"budgetMillis,omitempty"`
	Error                         string     `json:"error,omitempty"`
	ObservationMillis             int64      `json:"observationMillis"`
	Actions                       int        `json:"actions"`
	NewSemanticStates             int        `json:"newSemanticStates"`
	NewSemanticEdges              int        `json:"newSemanticEdges"`
	MaxNoActionMillis             int64      `json:"maxNoActionMillis"`
	EmptyEntryDeferrals           int        `json:"emptyEntryDeferrals,omitempty"`
	Repeated                      bool       `json:"repeated,omitempty"`
	awaitingEntryContent          bool
	baselineStates, baselineEdges int
	firstActionStep               int // One-based step index after an uninterrupted launcher landing.
	lastAction                    time.Time
}

// ColdLaunch identifies events that use force-stop before launching the target.
func (e *RelaunchEvent) ColdLaunch() bool { return e.Branch != frontierLauncherProbe }

type CycleEvent struct {
	At          time.Time `json:"at"`
	Period      int       `json:"period,omitempty"`
	Repetitions int       `json:"repetitions"`
	From        string    `json:"from"`
	Action      string    `json:"action"`
	To          string    `json:"to"`
	Reason      string    `json:"reason"`
}

type Graph struct {
	States []GraphState `json:"states"`
	Edges  []GraphEdge  `json:"edges"`
}

type GraphState struct {
	Fingerprint       string         `json:"fingerprint"`
	Semantic          string         `json:"semantic,omitempty"`
	Activity          string         `json:"activity,omitempty"`
	Parent            string         `json:"parent,omitempty"`
	NodeCount         int            `json:"nodeCount"`
	ActionCount       int            `json:"actionCount"`
	FilteredCount     int            `json:"filteredCount"`
	FilteredReasons   map[string]int `json:"filteredReasons,omitempty"`
	UsableActionCount int            `json:"usableActionCount"`
	HistoryBlocked    int            `json:"historyBlocked"`
}

type GraphEdge struct {
	StepID                   string `json:"stepId,omitempty"`
	From                     string `json:"from"`
	ActionID                 string `json:"actionId"`
	To                       string `json:"to"`
	DirectNavigation         bool   `json:"directNavigation,omitempty"`
	fromSemantic, toSemantic string
	cleanChildHop            bool
	entryParentSemantic      string
}

type graphNode struct {
	analysis            Analysis
	activity            string
	semantic            string
	structural          string
	onboarding          bool
	tried               map[string]bool
	actionAttempts      map[string]int
	executedSwipes      map[string]bool
	nonScrollSelections int
}

func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneState(m.state)
}

func (m *Manager) Graph() Graph {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.graphLocked()
}

func (m *Manager) graphLocked() Graph {
	graph := Graph{States: make([]GraphState, 0, len(m.nodes)), Edges: append([]GraphEdge(nil), m.edges...)}
	for fingerprint, node := range m.nodes {
		usable, historyBlocked := m.candidateCountsLocked(node, node.activity)
		graph.States = append(graph.States, GraphState{
			Fingerprint: fingerprint, Semantic: node.semantic, Activity: node.activity, Parent: m.parents[fingerprint],
			NodeCount: node.analysis.NodeCount, ActionCount: len(node.analysis.Actions), FilteredCount: node.analysis.Filtered,
			FilteredReasons:   maps.Clone(node.analysis.FilteredReasons),
			UsableActionCount: usable, HistoryBlocked: historyBlocked,
		})
	}
	sort.Slice(graph.States, func(i, j int) bool { return graph.States[i].Fingerprint < graph.States[j].Fingerprint })
	return graph
}

func (m *Manager) candidateCountsLocked(node *graphNode, activity string) (usable, historyBlocked int) {
	if node == nil {
		return 0, 0
	}
	for _, action := range node.analysis.Actions {
		if (action.Type == "tap" && m.seenSemanticAction(activity, node.semantic, semanticActionKey(action))) || m.longPressCooling(node, action) {
			historyBlocked++
			continue
		}
		if node.tried[action.ID] || m.opensKnownCheckout(node, activity, action) || m.blockedEdges[explorationEdgeKey(node.semantic, semanticActionKey(action))] {
			continue
		}
		if action.Type == "input" && m.inputTried[inputExecutionKey(activity, action)] {
			continue
		}
		usable++
	}
	return usable, historyBlocked
}

func (m *Manager) Steps() []Step {
	m.mu.Lock()
	steps := m.copyStepsLocked(nil)
	semantic := make(map[string]string, len(m.nodes))
	for fingerprint, node := range m.nodes {
		semantic[fingerprint] = node.semantic
	}
	var receipts []execution.ActionReceipt
	if m.receipts != nil {
		receipts = m.receipts.All()
	}
	state := State{RecoveryActions: append([]RecoveryActionEvent(nil), m.state.RecoveryActions...), Relaunches: append([]RelaunchEvent(nil), m.state.Relaunches...)}
	m.mu.Unlock()
	IndexActionTimeline(state, receipts).annotateReplayWork(steps, semantic)
	return steps
}

func (m *Manager) copyStepsLocked(dst []Step) []Step {
	steps := append(dst, m.steps...)
	for i := range steps {
		if r := steps[i].ReturnCandidateReview; r != nil {
			review := *r
			review.Reasons = maps.Clone(r.Reasons)
			review.Examples = slices.Clone(r.Examples)
			steps[i].ReturnCandidateReview = &review
		}
	}
	return steps
}

func (m *Manager) refreshCountsLocked() {
	m.state.DiscoveredStates = len(m.nodes)
	m.state.DiscoveredEdges = len(m.edges)
	m.state.ObservedActivities = len(m.activities)
	m.state.ActivityCovered = len(m.activities)
	m.state.InputFields = len(m.inputFields)
	m.state.ActivityTotal = len(m.config.ExpectedActivities)
	m.state.ActivityCoverage = nil
	if m.state.ActivityTotal > 0 {
		covered := 0
		for _, activity := range m.config.ExpectedActivities {
			if _, exists := m.activities[activity]; exists {
				covered++
			}
		}
		m.state.ActivityCovered = covered
		percent := float64(covered) * 100 / float64(m.state.ActivityTotal)
		m.state.ActivityCoverage = &percent
	}
}

// blockPendingTapLocked stops the tap that opened the current failure dialog
// from being selected again on the page underneath.
func (m *Manager) blockPendingTapLocked(loop *runLoop) {
	if loop == nil || loop.pending < 0 || loop.pending >= len(m.steps) {
		return
	}
	step := m.steps[loop.pending]
	if step.ReplayLanding != nil {
		m.interruptPendingReplayLocked(loop)
		loop.pendingNoteBlocked = true
	}
	if step.Action.Type != "tap" || isVisibleBackControl(step.Action) {
		return
	}
	fromSemantic := step.From
	if fromNode := m.nodes[step.From]; fromNode != nil {
		fromSemantic = fromNode.semantic
	}
	m.blockEdgeLocked(fromSemantic, semanticActionKey(step.Action))
	loop.pendingNoteBlocked = true
}

func (m *Manager) blockEdgeLocked(state, action string) {
	key := explorationEdgeKey(state, action)
	if !m.blockedEdges[key] {
		m.blockedEdges[key] = true
		m.state.BlockedEdges++
	}
}

func cloneState(state State) State {
	state.FrontierWaitReasons = slices.Clone(state.FrontierWaitReasons)
	state.LoadingWaits = slices.Clone(state.LoadingWaits)
	state.AdRecoveryWindows = slices.Clone(state.AdRecoveryWindows)
	state.ExternalAlternatives = slices.Clone(state.ExternalAlternatives)
	if state.ReturnCandidateAudit != nil {
		audit := *state.ReturnCandidateAudit
		audit.Reasons = maps.Clone(audit.Reasons)
		state.ReturnCandidateAudit = &audit
	}
	state.CurrentFilteredReasons = maps.Clone(state.CurrentFilteredReasons)
	if state.LastSpecialLanding != nil {
		last := *state.LastSpecialLanding
		state.LastSpecialLanding = &last
	}
	state.RecoveryActions = append([]RecoveryActionEvent(nil), state.RecoveryActions...)
	if state.LastDependency != nil {
		last := *state.LastDependency
		if last.TargetLog != nil {
			signal := *last.TargetLog
			last.TargetLog = &signal
		}
		state.LastDependency = &last
	}
	if state.Relaunches != nil {
		state.Relaunches = append([]RelaunchEvent(nil), state.Relaunches...)
	}
	if state.LastCycle != nil {
		last := *state.LastCycle
		state.LastCycle = &last
	}
	if state.LastAction != nil {
		last := *state.LastAction
		state.LastAction = &last
	}
	if state.LastSpecial != nil {
		special := *state.LastSpecial
		if special.Action != nil {
			action := *special.Action
			special.Action = &action
		}
		state.LastSpecial = &special
	}
	if state.ActivityCoverage != nil {
		coverage := *state.ActivityCoverage
		state.ActivityCoverage = &coverage
	}
	if state.BusinessCoverage != nil {
		coverage := *state.BusinessCoverage
		state.BusinessCoverage = &coverage
	}
	if state.LastSpecial != nil {
		last := *state.LastSpecial
		if last.Action != nil {
			action := *last.Action
			last.Action = &action
		}
		state.LastSpecial = &last
	}
	return state
}
