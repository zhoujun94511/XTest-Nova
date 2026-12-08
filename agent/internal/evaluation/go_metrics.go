package evaluation

import (
	"sort"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

// GoMetrics describes the recorded exploration graph and its action timeline.
// Missing artifacts and undefined ratios are represented by JSON null.
type GoMetrics struct {
	RecoveryWork                *RecoveryWork                `json:"recoveryWork,omitempty"`
	ReturnCandidateAudit        *ReturnCandidateMetrics      `json:"returnCandidateAudit,omitempty"`
	ScrollYield                 *ScrollYield                 `json:"scrollYield,omitempty"`
	LongPresses                 *LongPressCounts             `json:"longPresses,omitempty"`
	LocalEntryYield             *LocalEntryYield             `json:"localEntryYield,omitempty"`
	ParentReplay                *ParentReplayCounts          `json:"parentReplay,omitempty"`
	RetainedParentRoutes        *RetainedParentRoutes        `json:"retainedParentRoutes,omitempty"`
	ReplayEndpoints             *ReplayEndpointCounts        `json:"replayEndpoints,omitempty"`
	ReplayLandings              *ReplayLandingCounts         `json:"replayLandings,omitempty"`
	ReplayTargetWork            *ReplayTargetWorkCounts      `json:"replayTargetWork,omitempty"`
	Progress                    *execution.ProgressSeries    `json:"progress,omitempty"`
	Navigation                  *execution.NavigationQuality `json:"navigation,omitempty"`
	NewTransitionsPer100Actions *float64                     `json:"newTransitionsPer100Actions,omitempty"`
	RelaunchYield               *RelaunchYield               `json:"relaunchYield,omitempty"`
	SamePageFingerprintChanges  *int                         `json:"samePageFingerprintChanges"`
	SamePageActionsNearHTTP2xx  *int                         `json:"samePageActionsNearHttp2xx"`
	SemanticStates              *int                         `json:"semanticStates"`
	UniqueSemanticTransitions   *int                         `json:"uniqueSemanticTransitions"`
	ReachableStates             *int                         `json:"reachableStates"`
	MaxShortestPathDepth        *int                         `json:"maxShortestPathDepth"`
	ObservedActions             *int                         `json:"observedActions"`
	InterruptedActions          *int                         `json:"interruptedActions"`
	EffectiveActions            *int                         `json:"effectiveActions"`
	EffectiveActionRate         *float64                     `json:"effectiveActionRate"`
	ExecutedActions             *int                         `json:"executedActions"`
	Inputs                      *int                         `json:"inputs"`
	Scrolls                     *int                         `json:"scrolls"`
	Backtracks                  *int                         `json:"backtracks"`
	ActionsPerMinute            *float64                     `json:"actionsPerMinute"`
	NewStatesPerMinute          *float64                     `json:"newStatesPerMinute"`
	LongestNoActionMillis       *int64                       `json:"longestNoActionMillis"`
}

// This measure can be recomputed for archives that recorded a known-path
// action and its endpoints before the planner recorded the intended hop.
type ReplayEndpointCounts struct {
	Observed           int `json:"observed"`
	SameSemantic       int `json:"sameSemantic"`
	SameFingerprint    int `json:"sameFingerprint"`
	Interrupted        int `json:"interrupted"`
	Unobserved         int `json:"unobserved"`
	IncompleteEvidence int `json:"incompleteEvidence"`
}

func (c *ReplayEndpointCounts) observe(s exploration.Step, r execution.ActionReceipt, semantic map[string]string, breaks []time.Time) {
	if s.Interruption != nil || (s.ReplayLanding != nil && s.ReplayLanding.Outcome == "interrupted") {
		c.Interrupted++
		return
	}
	if s.StepID == "" || r.Status != execution.ReceiptExecuted || r.AcceptedAt.IsZero() || r.FinishedAt == nil || r.FinishedAt.Before(r.AcceptedAt) ||
		s.From == "" || r.SourceFingerprint != s.From {
		c.IncompleteEvidence++
		return
	}
	// The input and recovery may share a timestamp in coarsely timed archives.
	if crossedBreak(breaks, r.AcceptedAt.Add(-time.Nanosecond), *r.FinishedAt) {
		c.Interrupted++
		return
	}
	if s.Destination == "" && r.SettledFingerprint == "" {
		c.Unobserved++
		return
	}
	from, to := semantic[s.From], semantic[s.Destination]
	if from == "" || to == "" || s.Destination != r.SettledFingerprint ||
		(s.ReplayLanding != nil && s.ReplayLanding.Outcome != "matched" && s.ReplayLanding.Outcome != "mismatched" &&
			s.ReplayLanding.Outcome != "activity_matched" && s.ReplayLanding.Outcome != "activity_mismatched") {
		c.IncompleteEvidence++
		return
	}
	c.Observed++
	if from == to {
		c.SameSemantic++
	}
	if s.From == s.Destination {
		c.SameFingerprint++
	}
}

type ReplayLandingCounts struct {
	ActivityMatched    int `json:"activityMatched,omitempty"`
	ActivityMismatched int `json:"activityMismatched,omitempty"`
	Matched            int `json:"matched"`
	Mismatched         int `json:"mismatched"`
	Stayed             int `json:"stayedAtSourceOnMismatch"`
	Interrupted        int `json:"interrupted"`
	Unobserved         int `json:"unobserved"`
	Unmeasured         int `json:"unmeasured"`
}

func (c *ReplayLandingCounts) observe(s exploration.Step) {
	landing := s.ReplayLanding
	if landing == nil {
		if s.KnownPathReplay != nil && *s.KnownPathReplay {
			c.Unmeasured++
		}
		return
	}
	switch landing.Outcome {
	case "activity_matched":
		c.ActivityMatched++
	case "activity_mismatched":
		c.ActivityMismatched++
	case "matched":
		c.Matched++
	case "mismatched":
		c.Mismatched++
		if landing.ActualSemantic != "" && landing.ActualSemantic == landing.SourceSemantic {
			c.Stayed++
		}
	case "interrupted":
		c.Interrupted++
	case "unobserved":
		c.Unobserved++
	default:
		c.Unmeasured++
	}
}

// CalculateGoMetrics uses the whole recorded run window for average rates.
// Graph states include the initial observation. A step's destination may be
// absent until settling completes, so its receipt can supply the observation.
func CalculateGoMetrics(state exploration.State, graph exploration.Graph, steps []exploration.Step, receipts []execution.ActionReceipt) GoMetrics {
	var result GoMetrics
	result.RelaunchYield = completedRelaunchYield(state.Relaunches)
	if result.RelaunchYield == nil && state.CompletedRelaunches != nil && *state.CompletedRelaunches == 0 {
		result.RelaunchYield = &RelaunchYield{}
	}
	semantic := make(map[string]string, len(graph.States))
	activities := make(map[string]string, len(graph.States))
	unique := map[string]bool{}
	completeStates := graph.States != nil
	for _, n := range graph.States {
		if n.Fingerprint == "" || n.Semantic == "" {
			completeStates = false
			continue
		}
		semantic[n.Fingerprint] = n.Semantic
		activities[n.Fingerprint] = n.Activity
		unique[n.Semantic] = true
	}
	if completeStates {
		result.SemanticStates = intPtr(len(unique))
	}
	timeline := exploration.IndexActionTimeline(state, receipts)
	result.RecoveryWork = measureRecoveryWork(state, steps, receipts, activities, semantic)
	result.ReturnCandidateAudit = measureReturnChoices(state, steps, timeline)
	byID, inputStarts, breaks := timeline.Receipts, timeline.InputStarts, timeline.Breaks
	timeline.VisitReplayTargetWork(steps, semantic, func(i int, outcome exploration.ReplayTargetWork) {
		if result.ReplayTargetWork == nil {
			result.ReplayTargetWork = &ReplayTargetWorkCounts{}
		}
		result.ReplayTargetWork.observe(outcome)
		hop := steps[i]
		result.ReplayTargetWork.observePrediction(steps, i, timeline, activities, semantic, outcome)
		if hop.ReplayLanding != nil && hop.ReplayLanding.ParentRoute != nil && hop.ReplayLanding.ParentRoute.ChildActivitySearch == "parent_retained" {
			if result.RetainedParentRoutes == nil {
				result.RetainedParentRoutes = &RetainedParentRoutes{}
			}
			result.RetainedParentRoutes.Decisions++
			if i > 0 {
				result.RetainedParentRoutes.observe(state.Package, steps[i-1], hop, timeline, semantic, activities, outcome)
			}
		}
	})
	if result.ReplayTargetWork != nil {
		result.ReplayTargetWork.rates()
		for _, group := range result.ReplayTargetWork.ByPrediction {
			group.rates()
		}
	}
	httpEvidenceComplete := state.AppLogSignals != nil && !state.AppLogSignals.HTTP2xxTruncated && receipts != nil
	var source string
	var sourceTime time.Time
	var actionTimes []time.Time
	observed, effective, inputs, scrolls, backs := 0, 0, 0, 0, 0
	interrupted := 0
	fingerprintChanges, httpMatches := 0, 0
	var navigation execution.NavigationTracker
	var progress execution.ProgressTracker
	if state.StartedAt != nil {
		progress.Start = *state.StartedAt
	}
	if len(steps) > 0 && steps[0].Action.SpecialKind != "" {
		// A dedicated scene fingerprint has no ordinary graph identity.
		// Only the recovery for this same input can identify the starting Activity.
		first := steps[0]
		activity := ""
		for _, recovery := range state.RecoveryActions {
			if first.StepID != "" && recovery.StepID == first.StepID && recovery.SceneFingerprint == first.From &&
				recovery.Reason == "special_"+first.Action.SpecialKind && recovery.Status == "executed" {
				activity = recovery.Activity
				break
			}
		}
		progress.SetInitialPage(activity, "")
	}
	result.LocalEntryYield = localEntryYield(state, steps, byID, semantic, activities, breaks, inputStarts)
	var lastStep exploration.Step
	for _, s := range steps {
		receipt := byID[s.StepID]
		if s.Action.Type == "swipe" && !s.Action.Backtrack && !s.Action.Recovery && s.Action.SpecialKind == "" {
			if result.ScrollYield == nil {
				result.ScrollYield = &ScrollYield{}
			}
			result.ScrollYield.observe(s, receipt, semantic, breaks)
		}
		if s.Action.Type == "long_press" {
			if result.LongPresses == nil {
				result.LongPresses = &LongPressCounts{}
			}
			result.LongPresses.observe(s, receipt, semantic, breaks)
		}
		if sampleParentReplay(state.Package, lastStep, s, byID[lastStep.StepID], receipt, semantic, activities, breaks, inputStarts) {
			if result.ParentReplay == nil {
				result.ParentReplay = &ParentReplayCounts{}
			}
			result.ParentReplay.ObservedPairs++
			parent := semantic[lastStep.From]
			if s.ReplayLanding.ActualSemantic == parent {
				result.ParentReplay.ActualParentReturns++
				if s.ReplayLanding.ExpectedSemantic == parent {
					result.ParentReplay.CorrectParentPredictions++
				}
			}
		}
		if s.KnownPathReplay != nil || s.ReplayLanding != nil {
			if result.ReplayLandings == nil {
				result.ReplayLandings = &ReplayLandingCounts{}
				result.ReplayEndpoints = &ReplayEndpointCounts{}
			}
			result.ReplayLandings.observe(s)
			if (s.KnownPathReplay != nil && *s.KnownPathReplay) || s.ReplayLanding != nil {
				result.ReplayEndpoints.observe(s, receipt, semantic, breaks)
			}
		}
		if receipt.Status != execution.ReceiptExecuted || receipt.AcceptedAt.IsZero() {
			httpEvidenceComplete = false
		}
		from, to := s.From, s.Destination
		if receipt.Status == execution.ReceiptExecuted {
			if from == "" {
				from = receipt.SourceFingerprint
			}
			if to == "" {
				to = receipt.SettledFingerprint
			}
		}
		if s.Number != lastStep.Number+1 || (!s.At.IsZero() && !lastStep.At.IsZero() && crossedBreak(breaks, lastStep.At, s.At)) {
			navigation.Break()
		}
		if s.Interruption != nil || s.Action.Recovery || s.Action.SpecialKind != "" || (receipt.Status != "" && receipt.Status != execution.ReceiptExecuted) {
			navigation.Break()
		} else {
			navigation.Observe(execution.NavigationSample{From: from, To: to, FromActivity: activities[from], ToActivity: activities[to],
				FromSemantic: semantic[from], ToSemantic: semantic[to], ActionID: s.Action.ID,
				Back: s.Action.Type == "back" || s.Action.Backtrack, KnownPathReplay: s.KnownPathReplay})
		}
		lastStep = s
		recordGoProgress(&progress, s, receipt, from, to, activities, semantic)
		if start := semantic[from]; start != "" {
			if source == "" || (!s.At.IsZero() && (sourceTime.IsZero() || s.At.Before(sourceTime))) {
				source, sourceTime = start, s.At
			}
			if end := semantic[to]; s.Interruption == nil && end != "" {
				observed++
				if start != end {
					effective++
				} else {
					if from != to {
						fingerprintChanges++
					}
					if httpEvidenceComplete && samePageResponse(s, receipt.AcceptedAt, inputStarts, state.AppLogSignals.HTTP2xxMillis) {
						httpMatches++
					}
				}
			}
		}
		if s.Interruption != nil {
			interrupted++
		}
		actionTimes = append(actionTimes, s.At)
		switch s.Action.Type {
		case "input":
			inputs++
		case "swipe":
			scrolls++
		}
		if s.Action.Backtrack {
			backs++
		}
	}
	if steps != nil {
		result.InterruptedActions = &interrupted
		result.ExecutedActions = intPtr(len(steps))
		result.Inputs, result.Scrolls, result.Backtracks = &inputs, &scrolls, &backs
		if completeStates {
			result.SamePageFingerprintChanges = &fingerprintChanges
			if httpEvidenceComplete {
				result.SamePageActionsNearHTTP2xx = &httpMatches
			}
			result.ObservedActions, result.EffectiveActions = &observed, &effective
			if observed > 0 {
				rate := float64(effective) / float64(observed)
				result.EffectiveActionRate = &rate
			}
		}
	}
	if completeStates {
		if source == "" && len(unique) == 1 {
			for key := range unique {
				source = key
			}
		}
		result.graphDepth(semantic, graph.Edges, source)
		if steps != nil && len(activities) > 0 {
			haveActivities := true
			for _, name := range activities {
				if name == "" {
					haveActivities = false
					break
				}
			}
			if haveActivities {
				result.Navigation = navigation.Summary()
				attributeRouteEntries(result.Navigation, state, steps, timeline, activities, semantic)
			}
		}
		if result.UniqueSemanticTransitions != nil && len(steps) > 0 {
			rate := 100 * float64(*result.UniqueSemanticTransitions) / float64(len(steps))
			result.NewTransitionsPer100Actions = &rate
		}
	}
	if state.EndedAt != nil {
		result.Progress = progress.Series(*state.EndedAt)
	}
	result.timeRates(state.StartedAt, state.EndedAt, actionTimes)
	return result
}

func recordGoProgress(p *execution.ProgressTracker, s exploration.Step, r execution.ActionReceipt, from, to string, activities, semantic map[string]string) {
	p.SetInitialPage(activities[from], semantic[from])
	if r.Status != execution.ReceiptExecuted || r.FinishedAt == nil || r.FinishedAt.IsZero() {
		p.Truncate("missing_settled_receipt")
		return
	}
	if s.StepID == "" || from == "" || r.SourceFingerprint != from || s.ObservationID != r.ObservationID ||
		(r.SettledFingerprint != to && s.Interruption == nil && r.InterruptedBy == "") {
		p.Truncate("receipt_endpoint_mismatch")
		return
	}
	if s.Interruption != nil || r.InterruptedBy != "" || s.Action.SpecialKind != "" {
		at := *r.FinishedAt
		// New archives carry the observation after a special input separately
		// from command completion. Old archives still prove the executed step.
		if l := r.SpecialLanding; l != nil && l.StepID == s.StepID && l.At.After(at) {
			at = l.At
		}
		p.RecordNonGraphStep(at)
		return
	}
	if to == "" {
		p.Truncate("missing_observed_landing")
		return
	}
	if semantic[from] == "" || semantic[to] == "" {
		p.Truncate("missing_semantic_endpoint")
		return
	}
	p.BeginStep("recorded_steps")
	p.Observe(*r.FinishedAt, semantic[from], semantic[to], activities[from])
}

// Limit correlations to the current user interaction. A response in this
// window is independent evidence; it does not prove the action caused it.
func samePageResponse(step exploration.Step, start time.Time, inputStarts []time.Time, times []int64) bool {
	if step.Action.Recovery || step.Action.Backtrack || (step.Action.Type != "tap" && step.Action.Type != "input") {
		return false
	}
	end := start.Add(2 * time.Second)
	next := sort.Search(len(inputStarts), func(j int) bool { return inputStarts[j].After(start) })
	if next < len(inputStarts) && inputStarts[next].Before(end) {
		end = inputStarts[next]
	}
	// Log timestamps have millisecond resolution; rounding a receipt down
	// would include a response logged before the input was accepted.
	j := sort.Search(len(times), func(j int) bool { return !time.UnixMilli(times[j]).Before(start) })
	return j < len(times) && time.UnixMilli(times[j]).Before(end)
}

func (m *GoMetrics) graphDepth(semantic map[string]string, edges []exploration.GraphEdge, root string) {
	if edges == nil {
		return
	}
	next := map[string]map[string]bool{}
	count := 0
	for _, e := range edges {
		from, to := semantic[e.From], semantic[e.To]
		if from == "" || to == "" || from == to || next[from][to] {
			continue
		}
		if next[from] == nil {
			next[from] = map[string]bool{}
		}
		next[from][to] = true
		count++
	}
	m.UniqueSemanticTransitions = &count
	if root == "" {
		return
	}
	depths := map[string]int{root: 0}
	queue := []string{root}
	deepest := 0
	for i := 0; i < len(queue); i++ {
		from := queue[i]
		for to := range next[from] {
			if _, seen := depths[to]; !seen {
				deepest = depths[from] + 1
				depths[to] = deepest
				queue = append(queue, to)
			}
		}
	}
	m.ReachableStates, m.MaxShortestPathDepth = intPtr(len(depths)), &deepest
}

func (m *GoMetrics) timeRates(start, end *time.Time, actions []time.Time) {
	if start == nil || end == nil || start.IsZero() || end.IsZero() || !end.After(*start) {
		return
	}
	minutes := end.Sub(*start).Minutes()
	if m.SemanticStates != nil {
		rate := float64(*m.SemanticStates) / minutes
		m.NewStatesPerMinute = &rate
	}
	if m.ExecutedActions == nil {
		return
	}
	rate := float64(*m.ExecutedActions) / minutes
	m.ActionsPerMinute = &rate
	for _, at := range actions {
		if at.IsZero() || at.Before(*start) || at.After(*end) {
			return
		}
	}
	sort.Slice(actions, func(i, j int) bool { return actions[i].Before(actions[j]) })
	last := *start
	var longest time.Duration
	for _, at := range actions {
		longest = max(longest, at.Sub(last))
		last = at
	}
	gap := max(longest, end.Sub(last)).Milliseconds()
	m.LongestNoActionMillis = &gap
}
