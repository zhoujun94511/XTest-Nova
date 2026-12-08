package exploration

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func (m *Manager) handleSpecialScene(ctx context.Context, config Config, loop *runLoop, foreground, activity, windowVersion, hierarchy string) loopSignal {
	if foreground == config.Package {
		if !activeSystemOverlayInHierarchy(hierarchy, config.Package) {
			clear(loop.externalAttempts)
		}
		if loop.pickerPhase != "" {
			for key := range loop.specialAttempts {
				if strings.HasPrefix(key, "system_picker|") {
					delete(loop.specialAttempts, key)
				}
			}
		}
		loop.pickerPhase = ""
		if activity != "" && activity != loop.pickerExitActivity {
			loop.pickerExitActivity, loop.pickerExitAttempts = "", 0
		}
	}
	var special SpecialEvent
	var specialFound bool
	var err error
	wizard := wizardObservation{prior: foreground == config.Package && activity != "" && loop.onboardingActivity == activity}
	const protected = "protected_confirmation"
	page := onPage(ctx)
	if foreground == config.Package && page != nil && page.removal.reason != "" {
		back := specialBackAction(protected, foreground, activity)
		back.Recovery, back.Policy, back.SpecialKind = true, policyDismiss, protected
		special = SpecialEvent{Kind: protected, Foreground: foreground, Reason: page.removal.reason,
			Policy: policyDismiss, Outcome: "action", Action: &back, Fingerprint: specialFingerprint(protected, foreground, activity)}
		specialFound = true
	} else {
		delete(loop.specialAttempts, protected)
		special, specialFound, err = inspectSpecialWithWizard(hierarchy, config.Package, foreground, activity, config.SpecialHandling, &wizard, loop.rejectedAdCandidates)
	}
	loop.numericPicker = wizard.numericPicker
	loop.currentSpecialScene = specialFound
	if err != nil {
		loop.consecutiveParseFailures++
		if loop.consecutiveParseFailures >= maximumConsecutiveCaptureFailures {
			m.finish("safety_stop", err.Error())
			return loopStop
		}
		return waitInterval(ctx, config.IntervalMillis)
	}
	nextPickerPhase := ""
	if specialFound {
		m.endLoadingWait(loop, "special", time.Now().UTC())
	}
	if specialFound && special.Kind == "system_picker" {
		special, nextPickerPhase = m.preparePicker(ctx, foreground, activity, hierarchy, loop.pickerPhase, config)
	}
	control := ""
	if special.Action != nil {
		control = special.Action.ID
		if special.Action.Type == "back" {
			control = "back"
		}
	}
	if specialFound && m.observeSpecial(config, loop, special, foreground, activity, windowVersion, control) {
		return waitInterval(ctx, config.IntervalMillis)
	}
	if specialFound && special.Kind == "system_picker" && loop.pickerPhase == "dismiss" {
		return loopNext
	}
	if !specialFound && foreground != "" && foreground != config.Package {
		m.settleSpecial(config, loop, "external", foreground, activity, windowVersion, "external:"+foreground)
	}
	loop.onboardingActive = specialFound && special.Kind == "onboarding"
	if loop.stuckOnboardingScene != "" && (!loop.onboardingActive || loop.stuckOnboardingScene != special.Fingerprint) {
		loop.resetStuckWindow()
	}
	if loop.onboardingActive {
		loop.onboardingActivity = activity
		loop.onboardingRule = wizard.rule
	} else if specialFound || foreground != config.Package || activity != loop.onboardingActivity {
		loop.onboardingActivity = ""
		loop.onboardingRule = ""
		loop.onboardingWaitUntil = time.Time{}
	}
	if specialFound && special.Kind == "ad" {
		m.mu.Lock()
		if !loop.adActive {
			loop.adActive, loop.adStartedAt = true, time.Now()
			if loop.adAwaitingWork.IsZero() {
				loop.adAwaitingWork = loop.adStartedAt
				m.startAdWindowLocked(loop, config, activity)
			}
			loop.adTriedControls = make(map[[4]string]bool)
			loop.adBackAt = time.Time{}
			loop.adEncounterSequence++
			m.state.AdEncounters++
		}
		m.state.LastAdType, m.state.LastAdPhase = special.AdType, special.AdPhase
		m.mu.Unlock()
	} else if loop.adActive && foreground == config.Package {
		m.mu.Lock()
		m.state.AdWaitMillis += time.Since(loop.adStartedAt).Milliseconds()
		m.mu.Unlock()
		loop.adActive = false
	}
	if !loop.adAwaitingWork.IsZero() && foreground == config.Package && (!specialFound || special.Kind != "ad") {
		m.mu.Lock()
		w := &m.state.AdRecoveryWindows[len(m.state.AdRecoveryWindows)-1]
		if w.FirstNonAdAt.IsZero() {
			w.FirstNonAdAt = time.Now().UTC()
			w.FirstNonAdActivity = activity
		}
		m.mu.Unlock()
	}
	if !specialFound || (special.Kind != "load_failure" && special.Action != nil && onPage(ctx).blocks(*special.Action)) {
		return loopNext
	}
	if special.Kind == "onboarding" && loop.stuckOnboardingScene == special.Fingerprint && loop.stuckActivity == activity {
		return loopNext
	}
	m.mu.Lock()
	attemptKey := special.Kind + "|" + special.Fingerprint
	if special.Kind == protected {
		attemptKey = protected
		if loop.specialAttempts[attemptKey] >= 2 {
			m.noteSafetyDecisionsLocked(1, 0)
			m.finishLocked("safety_stop", "irreversible confirmation remained visible after two Back actions")
			m.mu.Unlock()
			return loopStop
		}
	}
	if special.Kind == "ad" {
		// Full-screen ad WebViews animate and mutate text while the same
		// interruption remains active. Bind the budget to the encounter,
		// otherwise each new page fingerprint could reset the attempt cap.
		attemptKey = fmt.Sprintf("ad|%d|%s", loop.adEncounterSequence, activity)
	}
	if special.Kind == "purchase_failure" {
		// The failure copy changes between attempts. Keep one budget for the
		// activity, and stop selecting purchase controls after the first one.
		attemptKey = "purchase_failure|" + activity
		loop.purchaseBlocked = true
	}
	if special.Kind == "load_failure" {
		delay := m.prepareDependencyLocked(ctx, config, loop, &special, activity, hierarchy)
		if special.Outcome == "dependency_blocked" {
			m.finishLocked("dependency_blocked", "")
			m.mu.Unlock()
			return loopStop
		}
		if delay > 0 {
			m.mu.Unlock()
			if waitAction(ctx, delay) != nil {
				return loopStop
			}
			return loopContinue
		}
	}
	if special.Outcome == "wait" {
		started, exists := loop.specialWaitStarted[attemptKey]
		if !exists {
			started = time.Now()
			loop.specialWaitStarted[attemptKey] = started
		}
		waitLimit := special.WaitLimitSeconds
		if waitLimit <= 0 {
			waitLimit = config.SpecialHandling.AdMaxWaitSeconds
		}
		if time.Since(started) < time.Duration(waitLimit)*time.Second {
			last := special
			m.state.LastSpecial = &last
			m.mu.Unlock()
			return waitInterval(ctx, min(config.IntervalMillis, 1000))
		}
		if special.FallbackAction != nil {
			fallback := *special.FallbackAction
			special.Action = &fallback
			special.Outcome = "fallback_action"
		}
	} else {
		delete(loop.specialWaitStarted, attemptKey)
	}
	adControl := [4]string{activity, windowVersion, special.AdPhase, control}
	if special.Kind == "ad" && special.Action != nil && special.Action.Type == "tap" && loop.adTriedControls[adControl] {
		back := specialBackAction("ad", foreground, activity)
		special.Action = &back
		special.Outcome = "fallback_action"
	}
	// Back can dismiss an opaque creative immediately. If it did not, give the
	// creative time to expose a close control before spending another attempt.
	if special.Kind == "ad" && special.Action != nil && special.Action.Type == "back" &&
		time.Since(loop.adStartedAt) < time.Duration(config.SpecialHandling.AdMaxWaitSeconds)*time.Second {
		now := time.Now()
		w := &m.state.AdRecoveryWindows[len(m.state.AdRecoveryWindows)-1]
		branch := ""
		if foreground == config.Package && loop.specialAttempts[attemptKey] < config.SpecialHandling.MaxAttempts &&
			loop.adRecoveryCycleAttempts < maxAdRecoveryCycleAttempts && m.hasTimedAdBudget(&config, loop, now) {
			switch {
			case w.WarmLauncherStatus == "" && !loop.adBackAt.IsZero() && now.Sub(loop.adBackAt) >= initialAsyncSettleDuration:
				branch = "ad_warm_launcher"
				w.WarmLauncherStatus = "requested"
			case w.WarmLauncherStatus == "executed" && w.RelaunchAt.IsZero() &&
				m.observedWarmAdReturn(w.StartedAt, activity, loop, now):
				branch = timedAdCold
			}
		}
		if branch != "" {
			loop.specialAttempts[attemptKey]++
			loop.adRecoveryCycleAttempts++
			m.state.AdRecoveryAttempts++
			special.Outcome, special.Action = branch, nil
			special.Reason = "bounded ad recovery before the session deadline"
			m.state.LastSpecial = &special
			if branch == timedAdCold {
				loop.recoverySource = recoverySource{Foreground: foreground, Activity: activity, SceneFingerprint: special.Fingerprint, Reason: timedAdCold}
				m.mu.Unlock()
				return loopRestart
			}
			m.mu.Unlock()
			m.resumeTimedAd(ctx, &config, loop, activity, &special)
			return loopContinue
		}
		if !loop.adBackAt.IsZero() {
			// After Back fails and the creative has played for at least 12s,
			// probe compact top-corner WebView/icon-font skip/close glyphs
			// (which often expose clickable="false" in ad SDKs).
			if isKnownAdActivity(activity) && time.Since(loop.adBackAt) >= 12*time.Second {
				filter := adCandidateFilter{rejected: loop.rejectedAdCandidates, activity: activity, scene: adScene{Type: special.AdType, Phase: special.AdPhase}, now: now}
				if cornerAction, ok := findDelayedAdCornerNode(hierarchy, foreground, filter); ok {
					cornerKey := [4]string{activity, windowVersion, special.AdPhase, cornerAction.ID}
					if !loop.adTriedControls[cornerKey] {
						special.Action = &cornerAction
						special.Outcome = "action"
						special.Reason = "delayed top-corner ad icon probe after Back"
						adControl = cornerKey
						control = cornerAction.ID
						goto dispatchSpecial
					}
				}
				if !config.SkipScreenshots && len(config.BlockedRegions) == 0 {
					m.mu.Unlock()
					visAction, visOK := m.locateVisualAction(ctx, loop, activity, IntentDismissAd, onPage(ctx))
					m.mu.Lock()
					if m.stopRequested {
						m.mu.Unlock()
						return loopStop
					}
					if visOK {
						visKey := [4]string{activity, windowVersion, special.AdPhase, visAction.ID}
						if !loop.adTriedControls[visKey] {
							special.Action = &visAction
							special.Outcome = "action"
							special.Reason = "visual locator ad dismiss probe after Back"
							adControl = visKey
							control = visAction.ID
							goto dispatchSpecial
						}
					}
				}
			}
			special.WaitLimitSeconds = config.SpecialHandling.AdMaxWaitSeconds
			special.Reason = "ad remains after Back; observing for a dismiss control"
			special.Outcome, special.FallbackAction, special.Action = "wait", special.Action, nil
			m.state.LastSpecial = &special
			m.mu.Unlock()
			return waitInterval(ctx, min(config.IntervalMillis, 1000))
		}
	}
dispatchSpecial:
	if loop.specialAttempts[attemptKey] > 0 && special.FallbackAction != nil && special.Kind != "load_failure" && special.Kind != "ad" {
		fallback := *special.FallbackAction
		special.Action = &fallback
		special.Outcome = "fallback_action"
	}
	last := special
	loop.recoverySource.SceneFingerprint = special.Fingerprint
	loop.recoverySource.Reason = "special_" + special.Kind
	m.state.LastSpecial = &last
	if special.Outcome == "explore" {
		m.mu.Unlock()
		return loopNext
	}
	if (special.Outcome != "action" && special.Outcome != "fallback_action") || special.Action == nil {
		reason := "special_unhandled"
		if special.Outcome == "policy_required" {
			reason = "policy_required"
			if special.Kind == "paywall" {
				m.noteSafetyDecisionsLocked(1, 1)
			} else {
				m.noteSafetyDecisionsLocked(1, 0)
			}
		}
		if reason == "special_unhandled" {
			return m.restartSpecialLocked(&config, loop, &last, special.Reason)
		}
		m.finishLocked(reason, special.Reason)
		m.mu.Unlock()
		return loopStop
	}
	if special.Kind == "ad" {
		// Keep the breaker across ad Activity and external review/install
		// handoffs. Those package changes reset the ordinary per-surface
		// attempt map, which previously allowed the same ad to reopen forever.
		cycleKey := config.Package + "|" + activity
		if loop.adRecoveryCycleKey != cycleKey {
			loop.adRecoveryCycleKey = cycleKey
			loop.adRecoveryCycleAttempts = 0
		}
		loop.adRecoveryCycleAttempts++
		m.state.AdRecoveryAttempts++
		if loop.adRecoveryCycleAttempts >= maxAdRecoveryCycleAttempts {
			// The external sheet can switch focus after each escape gesture.
			// Carry the exhausted budget to runRestart across that focus change.
			loop.recoverySource.Reason = adRecoveryCycle
			return m.restartSpecialLocked(&config, loop, &last, "repeated ad recovery cycle; restarting the target")
		}
	}
	if special.Kind != protected && special.Kind != "load_failure" && loop.specialAttempts[attemptKey] >= config.SpecialHandling.MaxAttempts {
		if special.Kind == "onboarding" {
			loop.resetStuckWindow()
			loop.stuckOnboardingScene = special.Fingerprint
			loop.stuckActivity = activity
			loop.stuckReady = true
			last.Outcome = "explore"
			last.Reason = "onboarding did not change; the stuck path leaves the page"
			m.state.LastSpecial = &last
			m.mu.Unlock()
			return loopNext
		}
		if special.Kind == "purchase_failure" {
			m.blockPendingTapLocked(loop)
			m.mu.Unlock()
			return loopRestart
		}
		return m.restartSpecialLocked(&config, loop, &last, "special scene did not change; restarting the session")
	}
	if special.Kind == "purchase_failure" {
		m.blockPendingTapLocked(loop)
	}
	if special.Kind != "load_failure" {
		loop.specialAttempts[attemptKey]++
	}
	loop.actionAttemptNumber++
	stepNumber := loop.actionAttemptNumber
	stepID := fmt.Sprintf("%s:step-%06d", config.RequestID, stepNumber)
	observation := observationID(config.RequestID, stepNumber, special.Fingerprint)
	actionDigest := actionFingerprint(*special.Action)
	m.mu.Unlock()

	var freshFingerprint string
	var freshErr error
	if special.Kind == protected {
		freshFingerprint = special.Fingerprint
		var pkg, currentActivity, token, document string
		pkg, currentActivity, token, document, freshErr = m.capture(ctx)
		if freshErr == nil {
			var fresh pageExclusions
			fresh.automatic = true
			freshErr = fresh.update(config, currentActivity, document)
			if freshErr == nil && (pkg != foreground || currentActivity != activity || changedWindowToken(windowVersion, token) || fresh.removal.reason == "") {
				freshErr = errors.New("protected confirmation changed before Back")
			}
		}
	} else if nextPickerPhase != "" {
		freshFingerprint = special.Fingerprint
		freshErr = m.validatePicker(ctx, special, activity, windowVersion, loop.pickerPhase, config)
	} else {
		freshFingerprint, freshErr = m.validateSpecialObservation(ctx, config, special, activity, windowVersion, wizard.prior, loop.rejectedAdCandidates)
	}
	risk, riskSource := actionPolicyRisk(*special.Action, onPage(ctx))
	receipt, duplicate, receiptErr := m.receipts.Accept(execution.ActionReceipt{StepID: stepID, ObservationID: observation, SourceFingerprint: special.Fingerprint, ActionFingerprint: actionDigest, PolicyRisk: risk, PolicyRiskSource: riskSource})
	if receiptErr != nil {
		m.finish("safety_stop", receiptErr.Error())
		return loopStop
	}
	if duplicate {
		if receipt.Status == execution.ReceiptFailed || receipt.Status == execution.ReceiptRejected {
			m.finish("input_failed", receipt.Error)
			return loopStop
		}
		return loopContinue
	}
	if freshErr != nil {
		message := "special scene changed before action execution"
		if freshErr != nil {
			message = freshErr.Error()
		}
		m.receipts.Finish(stepID, execution.ReceiptRejected, "stale_observation", message, "", freshFingerprint)
		m.mu.Lock()
		m.state.StaleActions++
		if special.Kind != "load_failure" {
			loop.specialAttempts[attemptKey]--
		}
		m.mu.Unlock()
		return loopContinue
	}
	commandCtx, cancel := context.WithTimeout(ctx, actionTimeout(*special.Action))
	started := time.Now().UTC()
	err = m.executeAction(context.WithValue(commandCtx, incidentStepKey{}, stepID), activity, *special.Action)
	cancel()
	source := recoverySource{Foreground: foreground, Activity: activity, SceneFingerprint: special.Fingerprint, Reason: "special_" + special.Kind}
	m.noteRecovery(source, special.Action.Type, stepID, started, err)
	if errors.Is(err, ErrTargetScreenOff) {
		m.receipts.Finish(stepID, execution.ReceiptRejected, "screen_off", err.Error(), "", "")
		return loopStop
	}
	if err != nil {
		m.receipts.Finish(stepID, execution.ReceiptFailed, "input_failed", err.Error(), "", "")
		return m.failInput(loop, err)
	}
	loop.consecutiveInputFailures = 0
	loop.onboardingWaitUntil = time.Time{}
	loop.resetStuckWindow()
	if nextPickerPhase != "" {
		loop.pickerPhase = nextPickerPhase
		if nextPickerPhase == "dismiss" && loop.pickerExitActivity == "" {
			loop.pickerExitActivity = loop.lastOnTarget.activity
			loop.pickerExitAttempts = 0
		}
	}
	m.receipts.Finish(stepID, execution.ReceiptExecuted, "", "", "", "")
	loop.settleUntil = time.Now().Add(transitionSettleDuration)
	loop.settleGeneration = pageGeneration{activity: activity, windowVersion: windowVersion}
	loop.settleForeground = special.Foreground
	loop.emptyCaptures = 0
	loop.exhaustedSemantic = ""
	loop.exhaustedCaptures = 0
	m.mu.Lock()
	if receipt.PolicyRisk == "clean" && special.Policy == policyDismiss {
		switch special.Kind {
		case "purchase_confirmation", "paywall":
			m.noteSafetyDecisionsLocked(1, 1)
		case protected:
			m.noteSafetyDecisionsLocked(1, 0)
		}
	}
	step := Step{Number: stepNumber, StepID: stepID, ObservationID: observation, DispatchedAt: started, At: time.Now().UTC(), From: special.Fingerprint, Action: *special.Action, OnboardingRule: special.OnboardingRule}
	if special.Kind == "load_failure" {
		m.dependencyActionLocked(config, loop, special, step)
	}
	m.recordStepLocked(step)
	loop.pendingSpecial = &pendingSpecialLanding{step: len(m.steps) - 1, foreground: foreground,
		generation: pageGeneration{activity: activity, windowVersion: windowVersion}, control: control, adScene: adScene{special.AdType, special.AdPhase}}
	if loop.pending >= 0 {
		m.interruptPendingReplayLocked(loop)
		loop.pendingNoteBlocked = true
	}
	m.state.Steps = len(m.steps)
	m.state.Recoveries++
	m.state.SpecialActions++
	if special.Kind == "ad" {
		if special.Action.Type == "back" {
			loop.adBackAt = step.At
			m.state.AdBackFallbacks++
		} else {
			loop.adTriedControls[adControl] = true
			m.state.AdCloseActions++
		}
	}
	lastAction := *special.Action
	m.state.LastAction = &lastAction
	m.refreshCountsLocked()
	m.mu.Unlock()
	return waitInterval(ctx, config.IntervalMillis)
}

// Release the scene lock before transferring control to the escape ladder.
func (m *Manager) restartSpecialLocked(config *Config, loop *runLoop, last *SpecialEvent, reason string) loopSignal {
	defer m.mu.Unlock()
	if m.durationElapsedLocked(*config) {
		m.finishLocked("duration_elapsed", "")
		return loopStop
	}
	last.Outcome, last.Reason = "restart", reason
	m.state.LastSpecial = last
	loop.allowColdStart = true
	return loopRestart
}

// loadFailureBackoff keeps a dependency outage from producing a tight Retry
// loop while preserving responsiveness when the page changes. The interval
// doubles per attempt and is capped so a single error page cannot consume the
// entire exploration budget without yielding to other recovery logic.
func loadFailureBackoff(attempt, intervalMillis int) time.Duration {
	base := time.Duration(intervalMillis) * time.Millisecond
	if base < 500*time.Millisecond {
		base = 500 * time.Millisecond
	}
	backoff := base
	for i := 1; i < attempt && backoff < 4*time.Second; i++ {
		backoff *= 2
	}
	if backoff > 4*time.Second {
		return 4 * time.Second
	}
	return backoff
}
