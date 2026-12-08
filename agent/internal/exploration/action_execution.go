package exploration

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func (m *Manager) executeChosen(ctx context.Context, config Config, loop *runLoop, node *graphNode, analysis Analysis, activity string, action Action) loopSignal {
	landing := loop.plannedLanding
	replay := landing != nil && landing.SourceSemantic == node.semantic && landing.actionID == action.ID
	childCheck := m.childDispatchCheck(node, loop, action, landing, replay)
	if loop.verifyReplayGoalID != "" && loop.verifyReplayGoalID == action.ID && childCheck == childDispatchNone {
		childCheck = ordinaryReplayGoal
	}
	loop.verifyReplayGoalID = ""
	parent := loop.parentContinuation
	loop.parentContinuation = nil
	if parent != nil && parent.ActionID == action.ID {
		childCheck = childDispatchGoal
		switch parent.Kind {
		case "route_hop":
			childCheck = childDispatchHop
		case "relocated_goal":
			childCheck = parentDispatchRelocated
		}
	} else {
		parent = nil
	}
	cooldown := loop.plannedCooldownReplay
	replaced := loop.replacedRepeatedActionID
	familyReturnChoice := loop.familyReturnChoice
	displacedPanelEntry := loop.displacedPanelEntry
	loop.displacedPanelEntry = nil
	displacedListRow := loop.displacedListRow
	loop.displacedListRow = nil
	deferredBack := loop.deferredBackActionID
	loop.deferredBackActionID = ""
	deferredRange := loop.deferredRangeActionID
	loop.deferredRangeActionID = ""
	if deferredBack != "" || deferredRange != "" {
		childCheck = forwardBeforeBackGoal
	}
	if displacedListRow != nil {
		childCheck = listPeerGoal
	}
	returnReview := loop.returnCandidateReview
	loop.returnCandidateReview = nil
	if familyReturnChoice != nil && familyReturnChoice.RecoveryCandidates > 0 && familyReturnChoice.Selection == "alternative" && childCheck == childDispatchNone {
		childCheck = childDispatchGoal
		if replay {
			childCheck = childDispatchHop
		}
	}
	loop.familyReturnChoice = nil
	loop.replacedRepeatedActionID = ""
	loop.plannedLanding, loop.plannedCooldownReplay = nil, nil
	loop.exhaustedSemantic = ""
	loop.exhaustedCaptures = 0
	loop.actionAttemptNumber++
	stepNumber := loop.actionAttemptNumber
	stepID := fmt.Sprintf("%s:step-%06d", config.RequestID, stepNumber)
	alternative := -1
	if loop.externalAlternativeID != "" && action.ID == loop.externalAlternativeID {
		m.state.ExternalEntryDeferrals++
		alternative = len(m.state.ExternalAlternatives)
		evidence := loop.progressAdAlternative
		evidence.StepID, evidence.ActionID = stepID, action.ID
		m.state.ExternalAlternatives = append(m.state.ExternalAlternatives, evidence)
	}
	loop.progressAdAlternative = ExternalAlternative{}
	loop.externalAlternativeID = ""
	observation := observationID(config.RequestID, stepNumber, analysis.Fingerprint)
	priorTapAttempts := 0
	if action.Type == "tap" && !action.exposedBackdrop && action.Bounds.Valid() {
		priorTapAttempts = node.actionAttempts[action.ID]
	}
	m.mu.Unlock()

	original := action
	freshFingerprint, freshErr := m.validateDispatchSemantic(ctx, config, activity, loop.lastOnTarget.windowVersion, analysis.Fingerprint, node.semantic, &action, childCheck)
	if priorTapAttempts > 0 && action.Type == "tap" && !action.exposedBackdrop && action.Bounds.Valid() {
		action.X, action.Y = offsetTapPoint(action.Bounds, priorTapAttempts)
	}
	actionDigest := actionFingerprint(action)
	risk, source := actionPolicyRisk(action, onPage(ctx))
	receipt, duplicate, receiptErr := m.receipts.Accept(execution.ActionReceipt{StepID: stepID, ObservationID: observation, SourceFingerprint: analysis.Fingerprint, ActionFingerprint: actionDigest, PolicyRisk: risk, PolicyRiskSource: source, PolicyEvidence: policyEvidence(action, risk, source)})
	if receiptErr != nil {
		m.finish("safety_stop", receiptErr.Error())
		return loopStop
	}
	if duplicate { // A retried step is observable but never executes twice.
		if receipt.Status == execution.ReceiptFailed || receipt.Status == execution.ReceiptRejected {
			m.finish("input_failed", receipt.Error)
			return loopStop
		}
		return loopContinue
	}
	if freshErr != nil || freshFingerprint != analysis.Fingerprint {
		message := "page changed before action execution"
		if freshErr != nil {
			message = freshErr.Error()
		}
		m.receipts.Finish(stepID, execution.ReceiptRejected, "stale_observation", message, "", freshFingerprint)
		m.mu.Lock()
		m.releaseSemanticAction(activity, node.semantic, original)
		m.state.StaleActions++
		m.mu.Unlock()
		return loopContinue
	}
	if shouldCaptureVisualBefore(config, loop, analysis, action) {
		loop.pendingVisual = m.captureVisual(ctx)
	} else {
		loop.pendingVisual = visualSignature{}
	}
	commandCtx, cancel := context.WithTimeout(ctx, actionTimeout(action))
	started := time.Now().UTC()
	var err error
	if priorTapAttempts > 0 && priorTapAttempts%2 == 1 && action.Type == "tap" && !action.exposedBackdrop {
		m.mu.Lock()
		fast := m.fastInjector
		m.mu.Unlock()
		if fast != nil && !onPage(ctx).blocks(action) {
			if clickErr := fast.InjectClickNode(commandCtx, action.X, action.Y); clickErr == nil {
				err = nil
				goto actionDone
			}
		}
	}
	err = m.executeAction(context.WithValue(commandCtx, incidentStepKey{}, stepID), activity, action)
actionDone:
	cancel()
	if action.Recovery || (loop.stuckBackSent == node.semantic && (action.Type == "back" || isVisibleBackControl(action))) {
		source := recoverySource{Foreground: config.Package, Activity: activity, Semantic: node.semantic, Reason: "selected_recovery"}
		m.noteRecovery(source, action.Type, stepID, started, err)
	}
	if errors.Is(err, ErrTargetScreenOff) {
		m.receipts.Finish(stepID, execution.ReceiptRejected, "screen_off", err.Error(), "", "")
		return loopStop
	}
	if err != nil {
		m.mu.Lock()
		m.releaseSemanticAction(activity, node.semantic, action)
		// A command failure is different from a stale observation. The page was
		// current, so retain the edge block to prevent a tight retry loop. Stale
		// observations release their reservation above and remain retryable.
		m.blockEdgeLocked(node.semantic, semanticActionKey(action))
		m.mu.Unlock()
		m.receipts.Finish(stepID, execution.ReceiptFailed, "input_failed", err.Error(), "", "")
		return m.failInput(loop, err)
	}
	loop.consecutiveInputFailures = 0
	if !action.Recovery && !action.Backtrack && action.SpecialKind == "" && !isVisibleBackControl(action) {
		loop.resetAdRecoveryCycle()
	}
	if option, confirm, strong := startupPicker(&analysis, activity); strong && option.ID != "" {
		if action.ID == option.ID || action.ID == confirm.ID {
			if loop.startupLanguageAccepted == nil {
				loop.startupLanguageAccepted = map[string]string{}
			}
			if action.ID == option.ID {
				loop.startupLanguageAccepted[activity] = semanticActionKey(option)
			} else {
				loop.startupLanguageAccepted[activity] = "confirmed"
			}
		}
	} else if len(loop.startupLanguageAccepted) != 0 {
		clear(loop.startupLanguageAccepted)
	}

	m.receipts.Finish(stepID, execution.ReceiptExecuted, "", "", "", "")
	m.mu.Lock()
	if alternative >= 0 {
		m.state.ExternalAlternatives[alternative].Executed = true
	}
	if !loop.adAwaitingWork.IsZero() && !node.onboarding && !isKnownAdActivity(activity) &&
		!action.Recovery && !action.Backtrack && action.SpecialKind == "" && action.Type != "back" && !isVisibleBackControl(action) {
		w := &m.state.AdRecoveryWindows[len(m.state.AdRecoveryWindows)-1]
		w.WorkAt = time.Now().UTC()
		w.WorkStepID = stepID
		w.WorkActivity = activity
		w.WorkSemantic = node.semantic
		w.Outcome = "source_unknown"
		if w.SourceSemantic != "" {
			w.Outcome = "other_page"
			if activity == w.SourceActivity && node.semantic == w.SourceSemantic {
				w.Outcome = "source_page"
			}
		}
		if !w.RelaunchAt.IsZero() {
			m.state.AdColdRecoveries++
		} else if w.WarmLauncherStatus == "executed" {
			m.state.AdWarmRecoveries++
		} else {
			m.state.AdDirectRecoveries++
		}
		m.state.AdRecoveries++
		loop.adAwaitingWork = time.Time{}
	}
	repeated := m.alreadyExecuted(node, action)
	if action.Type == "swipe" && !action.Recovery && !action.Backtrack && action.SpecialKind == "" {
		// A productive scroll refunds its retry budget on landing. Keep the
		// evidence of its successful dispatch for the lifetime of this layout.
		if node.executedSwipes == nil {
			node.executedSwipes = make(map[string]bool)
		}
		repeated = node.executedSwipes[action.ID]
		node.executedSwipes[action.ID] = true
	}
	newWork := !node.tried[action.ID] && !repeated && m.eligibleFrontierWork(config, node, action, loop)
	if replay {
		if loop.frontierAttempts == nil {
			loop.frontierAttempts = map[string]bool{}
		}
		loop.frontierAttempts[explorationEdgeKey(node.semantic, semanticActionKey(action))] = true
	} else if (action.Type == "tap" && !m.semanticActionSeen[semanticActionScope(activity, node.semantic)][semanticActionKey(action)]) ||
		(newWork && (action.Type == "input" || action.Type == "long_press")) {
		clear(loop.frontierAttempts)
		clear(loop.exhaustionRecoveries)
		if !action.Recovery && !action.Backtrack && action.SpecialKind == "" && !isVisibleBackControl(action) {
			loop.resetEscape()
		}
	}
	if action.familyShape != "" && action.Type == "tap" {
		if history := m.navigationYield.entryHistory(node, action); history != nil {
			if replay && cooldown != nil {
				history.replaySpent = true
			} else if !history.deferred(len(m.steps)) {
				history.replaySpent = false
			}
		}
	}
	m.markSemanticAction(activity, node.semantic, action)
	if !action.Backtrack {
		node.actionAttempts[action.ID]++
		if action.Type != "swipe" || node.actionAttempts[action.ID] >= maxStableScrollAttempts {
			node.tried[action.ID] = true
		}
		if action.Type == "swipe" {
			node.nonScrollSelections = 0
		} else {
			node.nonScrollSelections++
		}
		if action.Type == "input" {
			m.inputTried[inputExecutionKey(activity, action)] = true
		}
	}
	if deferredBack != "" {
		if loop.deferredBackPages == nil {
			loop.deferredBackPages = make(map[[2]string]bool)
		}
		loop.deferredBackPages[[2]string{activity, node.semantic}] = true
	}
	step := Step{Number: stepNumber, StepID: stepID, ObservationID: observation, DispatchedAt: started, At: time.Now().UTC(), From: analysis.Fingerprint, Action: action,
		DeferredBackActionID:     deferredBack,
		DeferredRangeActionID:    deferredRange,
		ReplacedRepeatedActionID: replaced,
		FamilyReturnChoice:       familyReturnChoice,
		DisplacedPanelEntry:      displacedPanelEntry,
		DisplacedListRow:         displacedListRow,
		ReturnCandidateReview:    returnReview,
		ParentContinuation:       parent,
		KnownPathReplay:          &replay, WorkEvidence: executedWorkEvidence(action, repeated, newWork && !replay)}
	if node.onboarding {
		step.OnboardingRule = loop.onboardingRule
		switch {
		case action.Policy == "onboarding_timeout_exit":
			if loop.onboardingExitAttempts == nil {
				loop.onboardingExitAttempts = map[[2]string]bool{}
			}
			loop.onboardingExitAttempts[[2]string{activity, node.semantic}] = true
			step.OnboardingEvidenceStepID = m.state.LastSpecial.EvidenceStepID
			loop.resetOnboarding()
		case isOrdinaryWizardEntry(action) && action.ID != loop.onboardingEntryButton && loop.onboardingRule != "wizard_list_choice":
			step.OnboardingRule = "ordinary_control_released_context"
			loop.leftInitialOnboarding = true
			loop.resetOnboarding()
		}
	} else {
		loop.leftInitialOnboarding = true
	}
	if action.Type == "long_press" {
		step.LongPressAttempt = m.recordLongPress(node, action, repeated)
	}
	if action.Type == "swipe" && action.swipeRole != "" {
		step.ScrollEvidence = &ScrollEvidence{Role: action.swipeRole}
	}
	if replay {
		step.ReplayLanding = landing
		key := replayEdge{landing.SourceSemantic, semanticActionKey(action), landing.retryDestination()}
		if loop.missedReplays[key] == replayRetryAvailable {
			loop.missedReplays[key] = replayRetrySpent
		}
		step.CooldownReplay = cooldown
	} else {
		m.recordCooldownOutcome(loop, node, step, newWork)
	}
	loop.lastActionWasBacktrack = action.Backtrack
	m.recordStepLocked(step)
	loop.pending = len(m.steps) - 1
	loop.pendingNoteBlocked = false
	if loop.familyObservationGap {
		loop.visibleExitEntry = nil
		loop.activityVisit = nil
	}
	loop.familyObservationGap = false
	loop.familyDispatchEvents = 1 + len(m.state.RecoveryActions) + len(m.state.Relaunches)
	m.state.Steps = len(m.steps)
	if action.Backtrack {
		m.state.Backtracks++
	}
	switch action.Type {
	case "swipe":
		m.state.Scrolls++
		m.state.ScrollAttempts++
	case "input":
		m.state.Inputs++
	case "tap":
		if action.Recovery {
			m.state.Recoveries++
		}
	}
	if action.Policy == "blackbox_grid_fallback" || action.Policy == "blackbox_hotspot_fallback" {
		m.state.BlackboxFallbacks++
	}
	last := action
	m.state.LastAction = &last
	m.refreshCountsLocked()
	m.mu.Unlock()
	return waitInterval(ctx, config.IntervalMillis)
}

// Each optional gesture can consume at most one attempt per session, separated by regular exploration.
func nextAdvancedGesture(config Config, a Analysis, loop *runLoop, steps int) string {
	if !config.AdvancedGestures || !a.visibleTarget || a.unsafeForBlindGestures || len(config.BlockedRegions)+len(config.ControlBlacklist) != 0 ||
		!strings.HasPrefix(a.Activity, config.Package+"/") || steps-loop.advancedLastStep < 3 {
		return ""
	}
	if a.pinchCanvas && !loop.advancedPinchAttempted {
		return "pinch"
	}
	if !loop.advancedRotateAttempted {
		return "rotate"
	}
	return ""
}

func actionTimeout(action Action) time.Duration {
	if action.Type == "rotate" || action.Type == "pinch" {
		return 15 * time.Second
	}
	if action.Type == "input" {
		return 12 * time.Second
	}
	return 5 * time.Second
}

// FastActionInjector provides an optional in-memory UiAutomation event channel
// (tap/swipe/back + accessibility ACTION_CLICK) that avoids shelling out to
// `input` on every step and falls back transparently when unavailable.
type FastActionInjector interface {
	InjectTap(ctx context.Context, x, y int) error
	InjectSwipe(ctx context.Context, x1, y1, x2, y2, durationMs int) error
	InjectBack(ctx context.Context) error
	InjectClickNode(ctx context.Context, x, y int) error
}

// FastTextInjector extends FastActionInjector with direct accessibility
// ACTION_SET_TEXT and generic key event injection (such as KEYCODE_ENTER).
type FastTextInjector interface {
	InjectSetText(ctx context.Context, x, y int, text string) error
	InjectKey(ctx context.Context, keyCode int) error
}

func (m *Manager) executeAction(ctx context.Context, activity string, action Action) error {
	if onPage(ctx).blocks(action) {
		return errors.New("input intersects a blocked control")
	}
	m.mu.Lock()
	fast := m.fastInjector
	m.mu.Unlock()
	var err error
	switch action.Type {
	case "tap":
		if fast != nil {
			if err = fast.InjectTap(ctx, action.X, action.Y); err == nil {
				return nil
			}
		}
		return m.executeTap(ctx, activity, action)
	case "pinch", "rotate":
		pkg, _, _ := strings.Cut(activity, "/")
		return m.RunAdvancedGesture(ctx, pkg, activity, action.Type)
	case "long_press":
		x, y := strconv.Itoa(action.X), strconv.Itoa(action.Y)
		return m.executePoint(ctx, activity, action, "long_press", "swipe", x, y, x, y, "800")
	case "swipe":
		if fast != nil {
			if err = fast.InjectSwipe(ctx, action.X, action.Y, action.EndX, action.EndY, 350); err == nil {
				return nil
			}
		}
		_, err = m.runInput(ctx, "input", "swipe", strconv.Itoa(action.X), strconv.Itoa(action.Y), strconv.Itoa(action.EndX), strconv.Itoa(action.EndY), "350")
	case "back":
		if fast != nil {
			if err = fast.InjectBack(ctx); err == nil {
				return nil
			}
		}
		_, err = m.runInput(ctx, "input", "keyevent", "BACK")
	case "input":
		if fastText, ok := fast.(FastTextInjector); ok {
			if action.Text != "" {
				if err := m.beforeInput(ctx); err != nil {
					return err
				}
			}
			if setErr := fastText.InjectSetText(ctx, action.X, action.Y, action.Text); setErr == nil {
				if action.inputPurpose == "search" && action.Text != "" {
					_ = fastText.InjectKey(ctx, 66)
				}
				return nil
			}
		}
		if m.textInjector == nil {
			return errors.New("exploration text injector unavailable")
		}
		if err = m.executeTap(ctx, activity, action); err != nil {
			return err
		}
		if err = waitAction(ctx, 100*time.Millisecond); err != nil {
			return err
		}
		clearedWithFallback := false
		if out, combErr := m.runInput(ctx, "input", "keycombination", "113", "29"); combErr != nil {
			if !isUnsupportedKeycombinationError(out, combErr) {
				return combErr
			}
			// Android 9/10 `input` lacks `keycombination`; degrade cleanly to
			// MOVE_END + DEL sequence instead of aborting text input.
			clearedWithFallback = true
			_, _ = m.runInput(ctx, "input", "keyevent", "123")
			_, _ = m.runInput(ctx, "input", "keyevent", "67", "67", "67", "67", "67", "67")
		}
		if err = waitAction(ctx, 100*time.Millisecond); err != nil {
			return err
		}
		if !clearedWithFallback {
			if _, err = m.runInput(ctx, "input", "keyevent", "67"); err != nil {
				return err
			}
		}
		if action.Text == "" {
			return nil
		}
		if err := m.beforeInput(ctx); err != nil {
			return err
		}
		if err = m.textInjector.InjectText(ctx, action.Text); err != nil {
			return err
		}
		if action.inputPurpose == "search" {
			if fastText, ok := fast.(FastTextInjector); ok {
				if fastText.InjectKey(ctx, 66) == nil {
					return nil
				}
			}
			_, _ = m.runInput(ctx, "input", "keyevent", "66")
		}
		return nil
	default:
		return fmt.Errorf("unsupported exploration action: %s", action.Type)
	}
	return err
}

func isUnsupportedKeycombinationError(output string, err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(output + " " + err.Error())
	return strings.Contains(text, "unknown command") ||
		strings.Contains(text, "invalid command") ||
		strings.Contains(text, "bad command") ||
		strings.Contains(text, "usage: input") ||
		strings.Contains(text, "error: unknown")
}

func offsetTapPoint(bounds Bounds, attempt int) (int, int) {
	cx, cy := bounds.Center()
	if attempt <= 0 || !bounds.Valid() {
		return cx, cy
	}
	w, h := bounds.Right-bounds.Left, bounds.Bottom-bounds.Top
	if w < 24 || h < 24 {
		return cx, cy
	}
	switch (attempt - 1) % 4 {
	case 0:
		return bounds.Left + w/4, cy
	case 1:
		return bounds.Left + (3*w)/4, cy
	case 2:
		return cx, bounds.Top + h/4
	default:
		return cx, bounds.Top + (3*h)/4
	}
}

func (m *Manager) executeTap(ctx context.Context, activity string, action Action) error {
	return m.executePoint(ctx, activity, action, "tap", "tap", strconv.Itoa(action.X), strconv.Itoa(action.Y))
}

func (m *Manager) failInput(loop *runLoop, err error) loopSignal {
	loop.consecutiveInputFailures++
	if loop.consecutiveInputFailures >= maximumConsecutiveCaptureFailures {
		m.finish("input_failed", err.Error())
		return loopStop
	}
	return loopContinue
}

func waitInterval(ctx context.Context, millis int) loopSignal {
	if waitAction(ctx, time.Duration(millis)*time.Millisecond) != nil {
		return loopStop
	}
	return loopContinue
}

func waitAction(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
