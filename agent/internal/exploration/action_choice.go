package exploration

import (
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	minimumExhaustedCapturesBeforeStop = 2
	maximumConsecutiveUnstableCaptures = 20
	maximumConsecutiveCaptureFailures  = 5
)

type chosenAction struct {
	action Action
	signal loopSignal
}

func isOnboardingAdvanceLabel(label string) bool {
	lex := activeLexicon()
	return slices.Contains(lex.onboardingForwardMarkers, label) || slices.Contains(lex.onboardingSkipMarkers, label)
}

func isOnboardingAdvance(a Action) bool {
	return a.Type == "tap" && isOnboardingAdvanceLabel(normalizeSpecial(firstNonEmpty(a.Text, a.Description)))
}

func isOnboardingBack(a Action) bool {
	if isVisibleBackControl(a) {
		return true
	}
	if a.Type != "tap" {
		return false
	}
	_, ok := activeLexicon().wizardBackSet[normalizeSpecial(firstNonEmpty(a.Text, a.Description))]
	return ok
}

// Only promote a named, ordinary tap. A resource entry alone describes the
// implementation and cannot establish what the user would be choosing.
func forwardBeforeBack(a Action, page *pageExclusions) bool {
	lex := activeLexicon()
	label := normalizeSpecial(firstNonEmpty(a.Text, a.Description))
	return a.Bounds.Valid() && panelEntry(a) && !a.selected && cleanChildRouteAction(a, page, false) &&
		strings.IndexFunc(label, unicode.IsLetter) >= 0 && !oneOf(label, "icon", "image", "button", "buy", "purchase", "pay", "购买", "付款", "支付") &&
		!isOnboardingBack(a) && !confirmationControl(label) && !currencyPrice.MatchString(label) &&
		!subscriptionSubmitLabel(label) && !hasAdContentEvidence(label) && !containsAny(label, lex.adRewardMarkers) && !containsAny(label, lex.subscriptionOfferMarkers)
}

// Only an ordinary entry into a different page or an observed return to an
// ordinary page justifies leaving a wizard after its forward wait expires.
func (m *Manager) onboardingTimeoutExit(node *graphNode, activity string, loop *runLoop) (Action, string) {
	if loop.onboardingExitAttempts[[2]string{activity, node.semantic}] {
		return Action{}, ""
	}
	for _, back := range node.analysis.Actions {
		if !isOnboardingBack(back) || m.selectionBlocked(node, activity, back, loop) {
			continue
		}
		if len(m.steps) > 0 {
			entry := m.steps[len(m.steps)-1]
			parent := m.nodes[entry.From]
			if parent != nil && parent.semantic != node.semantic && entry.directLanding && entry.Destination == node.analysis.Fingerprint &&
				entry.Interruption == nil && !m.navigationInterruptedSince(entry.At) && isOrdinaryWizardEntry(entry.Action) {
				return back, entry.StepID
			}
		}
		for i := len(m.steps) - 1; i >= 0; i-- {
			returned := &m.steps[i]
			if returned.From != node.analysis.Fingerprint || returned.Action.ID != back.ID || !returned.directLanding || returned.Interruption != nil {
				continue
			}
			parent := m.nodes[returned.Destination]
			if parent != nil && !parent.onboarding && parent.semantic != node.semantic {
				return back, returned.StepID
			}
		}
	}
	return Action{}, ""
}

func isOrdinaryWizardEntry(a Action) bool {
	return (a.Type == "tap" || a.Type == "long_press") && !a.checkable && !isOnboardingAdvance(a) && !isOnboardingBack(a) &&
		!a.Recovery && !a.Backtrack && a.SpecialKind == ""
}

func (m *Manager) wizardListChoice(config Config, node *graphNode, loop *runLoop) Action {
	if config.SpecialHandling.Mode == specialModeDisabled || loop.onboardingActivity == "" ||
		loop.onboardingActivity != node.activity || !isWizardActivity(node.activity) {
		return Action{}
	}
	firstLabel := map[string]string{}
	repeatedRows := map[string]bool{}
	var hasBack, hasContainerScroll bool
	for i := range node.analysis.Actions {
		a := &node.analysis.Actions[i]
		if a.Type == "swipe" && a.swipeRole == ScrollRoleContainer {
			hasContainerScroll = true
		}
		if a.Type != "tap" {
			continue
		}
		if isOnboardingBack(*a) {
			hasBack = true
			continue
		}
		label := firstNonEmpty(a.Text, a.Description)
		if a.familyShape == "" || label == "" {
			continue
		}
		if first := firstLabel[a.familyShape]; first == "" {
			firstLabel[a.familyShape] = label
		} else if first != label {
			repeatedRows[a.familyShape] = true
		}
	}
	if !hasBack || !hasContainerScroll || len(repeatedRows) == 0 {
		return Action{}
	}
	choice, _ := m.selectActionBlocked(node, config, func(a Action) bool {
		return !repeatedRows[a.familyShape] || a.Type != "tap" || !cleanChildRouteAction(a, nil, false) ||
			m.selectionBlocked(node, node.activity, a, loop) || m.seenSemanticAction(node.activity, node.semantic, semanticActionKey(a))
	})
	return choice
}

// A generic Continue becomes evidence of a wizard when its direct landing
// contains just forward/back navigation. Keep that context across choice or
// loading steps and drop it when ordinary business controls appear.
func (m *Manager) onboardingContinuation(node *graphNode, activity string, loop *runLoop) bool {
	prior := loop.onboardingActivity != "" && loop.onboardingActivity == activity
	forward, back, choices := false, false, 0
	for _, a := range node.analysis.Actions {
		switch {
		case isOnboardingAdvance(a) || (prior && a.ID != "" && a.ID == loop.onboardingEntryButton):
			forward = true
		case isOnboardingBack(a):
			back = true
		case a.Type == "tap" && a.checkable:
			choices++
		case a.Type == "input" || a.Type == "swipe":
		default:
			return false
		}
	}
	if prior {
		return forward || back || choices >= 2 || len(node.analysis.Actions) == 0
	}
	if !back || len(m.steps) == 0 {
		return false
	}
	prev := m.steps[len(m.steps)-1]
	from := m.nodes[prev.From]
	if from == nil || !prev.directLanding || prev.Destination != node.analysis.Fingerprint || prev.From == prev.Destination || prev.Interruption != nil {
		return false
	}
	if from.activity != "" && from.activity != activity && isWizardActivity(activity) && prev.Action.Type == "tap" &&
		isOrdinaryWizardEntry(prev.Action) && len(node.analysis.Actions) == 1 && node.analysis.disabledBottomButton != "" {
		loop.onboardingEntryButton = node.analysis.disabledBottomButton
		loop.onboardingPrompt = node.analysis.wizardPrompt
		return true
	}
	return forward && from.activity == activity && len(from.analysis.Actions) == 1 && isOnboardingAdvance(prev.Action)
}

func (m *Manager) unchangedOnboardingExit(node *graphNode) bool {
	if len(m.steps) == 0 {
		return false
	}
	prev := &m.steps[len(m.steps)-1]
	source := m.nodes[prev.From]
	return prev.Action.Policy == "onboarding_timeout_exit" && prev.directLanding && prev.Interruption == nil &&
		prev.Destination == node.analysis.Fingerprint && source != nil && source.semantic == node.semantic
}

// An onboarding root is one-time navigation. Keep the first ordinary landing
// reached by its forward flow, or independently witnessed after a cold launch.
func (m *Manager) observePostOnboardingEntry(config Config, node *graphNode, loop *runLoop) {
	root := m.nodes[m.root]
	if root == nil || !root.onboarding || node.onboarding || node == root || loop.familyObservationGap ||
		loop.postOnboardingEntry != "" || !activityAllowed(config, node.activity) || !strings.HasPrefix(node.activity, config.Package+"/") {
		return
	}
	if slices.ContainsFunc(node.analysis.Actions, isOnboardingBack) || !slices.ContainsFunc(node.analysis.Actions, func(a Action) bool {
		return !isOnboardingAdvance(a) && a.Policy != "visible_leaf_probe" && cleanChildRouteAction(a, nil, false)
	}) {
		return
	}
	confirmed := false
	if m.activeRelaunch > 0 {
		e := m.state.Relaunches[m.activeRelaunch-1]
		confirmed = e.ConfirmedAt != nil && e.Actions == 0 && !m.navigationInterruptedSince(*e.ConfirmedAt)
	}
	if !confirmed && !loop.leftInitialOnboarding && len(m.steps) > 0 {
		s := m.steps[len(m.steps)-1]
		if s.Number == loop.actionAttemptNumber && s.Destination == node.analysis.Fingerprint && s.From != s.Destination &&
			s.Interruption == nil && !m.navigationInterruptedSince(s.At) && isOnboardingAdvance(s.Action) {
			source := m.nodes[s.From]
			confirmed = s.directLanding && source != nil && source.onboarding && !s.Action.Backtrack && !s.Action.Recovery
			if l := s.SpecialLanding; s.Action.SpecialKind == "onboarding" && l != nil {
				confirmed = l.Outcome == "changed" && l.Foreground == config.Package && l.Activity == node.activity
			}
		}
	}
	if confirmed {
		loop.postOnboardingEntry, loop.postOnboardingSemantic = node.analysis.Fingerprint, node.semantic
	}
}

func (m *Manager) chooseActionLocked(config Config, node *graphNode, analysis Analysis, activity string, loop *runLoop) (choice chosenAction) {
	loop.familyReturnChoice = nil
	loop.displacedPanelEntry = nil
	loop.displacedListRow = nil
	loop.deferredBackActionID = ""
	loop.deferredRangeActionID = ""
	loop.returnCandidateReview = nil
	loop.plannedLanding = nil
	loop.parentContinuation = nil
	loop.plannedCooldownReplay = nil
	loop.replacedRepeatedActionID = ""
	loop.verifyReplayGoalID = ""
	hasForward := slices.ContainsFunc(analysis.Actions, isOnboardingAdvance)
	unchangedExit := m.unchangedOnboardingExit(node)
	listChoice := m.wizardListChoice(config, node, loop)
	onboardingPage := loop.onboardingActive || unchangedExit || listChoice.ID != "" || (config.SpecialHandling.Mode != specialModeDisabled && !loop.numericPicker && m.onboardingContinuation(node, activity, loop))
	node.onboarding = onboardingPage
	m.observePostOnboardingEntry(config, node, loop)
	if onboardingPage {
		if !loop.onboardingActive {
			if unchangedExit {
				loop.onboardingRule = "timeout_exit_unchanged"
			} else if loop.onboardingEntryButton != "" && node.analysis.disabledBottomButton == loop.onboardingEntryButton {
				loop.onboardingRule = "wizard_entry_disabled_control"
			} else if loop.onboardingActivity != activity {
				loop.onboardingRule = "direct_forward_transition"
			} else if loop.onboardingRule == "" {
				loop.onboardingRule = "prior_wizard_navigation"
			}
		}
		loop.onboardingActivity = activity
		if config.SpecialHandling.OnboardingPolicy == policyPause {
			m.finishLocked("policy_required", "onboarding requires an explicit policy")
			return chosenAction{signal: loopStop}
		}
		if listChoice.ID != "" {
			loop.onboardingRule = "wizard_list_choice"
			loop.onboardingWaitUntil = time.Time{}
			m.reserveSemanticAction(activity, node.semantic, listChoice)
			return chosenAction{action: listChoice, signal: loopNext}
		}
	} else {
		loop.onboardingActivity = ""
		loop.onboardingRule = ""
		loop.onboardingEntryButton = ""
		loop.onboardingPrompt = ""
	}
	if onboardingPage && !slices.ContainsFunc(analysis.Actions, func(a Action) bool { return !isOnboardingBack(a) }) {
		// Some wizards briefly expose only Back while the next step loads.
		// Recapture first and record a distinct terminal reason on timeout.
		now := time.Now()
		if loop.onboardingWaitUntil.IsZero() {
			loop.onboardingWaitUntil = now.Add(initialAsyncSettleDuration)
		}
		event := &SpecialEvent{Kind: "onboarding", Policy: policyAdvance, Outcome: "wait", Foreground: config.Package,
			Fingerprint: analysis.Fingerprint, OnboardingRule: loop.onboardingRule, Reason: "waiting for an enabled forward control", WaitLimitSeconds: int(initialAsyncSettleDuration / time.Second)}
		m.state.LastSpecial = event
		if !now.Before(loop.onboardingWaitUntil) {
			if back, entryID := m.onboardingTimeoutExit(node, activity, loop); back.ID != "" {
				back.Recovery, back.Policy = true, "onboarding_timeout_exit"
				event.Action, event.Outcome, event.EvidenceStepID = &back, "bounded_exit", entryID
				event.Reason = "forward wait expired on a branch with observed navigation and an enabled return control"
				return chosenAction{action: back, signal: loopNext}
			}
			event.Outcome, event.Reason = "blocked", "no enabled forward control appeared before the wait expired"
			m.finishLocked("onboarding_blocked", "")
			return chosenAction{signal: loopStop}
		}
		return chosenAction{signal: loopContinue}
	}
	loop.onboardingWaitUntil = time.Time{}
	onboardingForwardPage := onboardingPage && hasForward
	if option, confirm, strong := startupPicker(&analysis, activity); strong {
		accepted := loop.startupLanguageAccepted[activity]
		if option.ID != "" && (!loop.leftInitialOnboarding || accepted != "") && !pageIsStuck(loop, activity, node.semantic) {
			var next Action
			if accepted == "" && !option.selected {
				next = option
			} else if (accepted == "" && option.selected) || accepted == semanticActionKey(option) {
				next = confirm
			}
			if next.ID != "" && !m.seenSemanticAction(activity, node.semantic, semanticActionKey(next)) &&
				!m.blockedEdges[explorationEdgeKey(node.semantic, semanticActionKey(next))] && !m.opensKnownCheckout(node, activity, next) {
				m.reserveSemanticAction(activity, node.semantic, next)
				return chosenAction{action: next, signal: loopNext}
			}
		}
	}

	// Cover controls that this activity has not executed yet. External account
	// actions stay out of this pass so a sign-in button does not outrank the
	// rest of the page. The ordinary pass still sees them when nothing else remains.
	// A new semantic page may reopen a tap that was executed on another page
	// within the same Activity. The semantic page scope prevents repeated taps
	// on the same logical state without starving single-Activity applications.
	y := &m.navigationYield
	step := len(m.steps)
	if y.exhaustedDestinations[node.semantic] > 0 {
		if _, found := m.frontierWork(config, node, loop, loop.familyEntry); found {
			y.exhaustedDestinations[node.semantic] = 0
		}
	}
	deferLocal := func(a Action) bool {
		if deferred, measured := y.localEntryPriority(node, a, step); measured {
			return deferred
		}
		return y.deferEntry(node, a, step) || y.deferFamily(node, a, step)
	}
	seenReason := func(action Action) string {
		if m.selectionBlocked(node, activity, action, loop) || (onboardingPage && isOnboardingBack(action)) {
			return "selection_blocked"
		}
		if action.Type == "tap" && m.seenSemanticAction(activity, node.semantic, semanticActionKey(action)) {
			return "semantic_action_seen"
		}
		if action.familyShape != "" && y.deferEntry(node, action, step) {
			if _, measured := y.localEntryPriority(node, action, step); !measured {
				return "entry_history"
			}
		}
		return ""
	}
	seenTap := func(a Action) bool { return seenReason(a) != "" }
	avoidExternal := false
	if !onboardingPage && len(loop.externalEntries) > 0 {
		hasCooled := slices.ContainsFunc(analysis.Actions, func(a Action) bool {
			return loop.externalEntryCooling(activity, a, step) && !seenTap(a) && !node.tried[a.ID]
		})
		avoidExternal = hasCooled && slices.ContainsFunc(analysis.Actions, func(a Action) bool {
			return !loop.externalEntryCooling(activity, a, step) && !seenTap(a) && !node.tried[a.ID] &&
				!deferLocal(a) && cleanChildRouteAction(a, nil, false) && m.eligibleFrontierWork(config, node, a, loop)
		})
	}
	// Count each eligible control once. The weighted selector can evaluate a
	// control in more than one pass and must not inflate the recorded count.
	var cooled map[string]bool
	var unresolved map[string]bool
	recoveryCandidates := 0
	var review *ReturnCandidateReview
	var reviewedIDs map[string]string
	if !onboardingPage && y.recoveryParents[activity] {
		review = &ReturnCandidateReview{Reasons: make(map[string]int)}
		reviewedIDs = make(map[string]string)
		if m.state.ReturnCandidateAudit == nil {
			m.state.ReturnCandidateAudit = &ReturnCandidateAudit{}
		}
		defer func() {
			m.state.ReturnCandidateAudit.observe(review)
			if choice.signal == loopNext {
				review.SelectedReason = reviewedIDs[choice.action.ID]
				loop.returnCandidateReview = review
			}
		}()
	}
	if !onboardingPage && (len(y.childReturns) > 0 || review != nil) {
		for _, a := range analysis.Actions {
			if cooled[a.ID] || reviewedIDs[a.ID] != "" {
				continue
			}
			reason := m.returnCandidateReason(config, node, loop, a, step, seenReason, deferLocal)
			if review != nil {
				reviewedIDs[a.ID] = reason
				review.count(a.ID, reason)
			}
			switch reason {
			case "unresolved_recovery_entry":
				if unresolved == nil {
					unresolved = make(map[string]bool)
				}
				unresolved[a.ID] = true
				continue
			case "cooled_recovery":
				recoveryCandidates++
			case "cooled_ordinary":
			default:
				continue
			}
			if cooled == nil {
				cooled = make(map[string]bool)
			}
			cooled[a.ID] = true
		}
	}
	// Keep a safe route selectable even when its return history is poor;
	// a risky fallback on the same page does not qualify as an alternative.
	hasCoolingSafe := slices.ContainsFunc(analysis.Actions, func(a Action) bool {
		return !node.tried[a.ID] && deferLocal(a) && !seenTap(a) && m.eligibleFrontierWork(config, node, a, loop)
	})
	localBlocked := func(a Action) bool {
		if avoidExternal && loop.externalEntryCooling(activity, a, step) {
			return true
		}
		return seenTap(a) || ((hasCoolingSafe || len(cooled) != 0) && !m.eligibleFrontierWork(config, node, a, loop)) ||
			(recoveryCandidates > 0 && !cleanChildRouteAction(a, nil, false))
	}
	preferred := func(action Action) bool {
		if v := loop.familyEntry; v != nil && v.destination == node.semantic && action.Type == "tap" {
			if m.navigationYield.deferReturn(v, action, len(m.steps)) {
				return true
			}
		}
		return localBlocked(action) || cooled[action.ID] || isExternalRisk(action) || deferLocal(action) ||
			(action.Type == "long_press" && m.alreadyExecuted(node, action))
	}
	// Inspect the actual choice, including a saved replay goal. A cooldown
	// only changes it if a fresh and safe control is available on this page.
	if !onboardingPage && (len(y.dismissedEntries) != 0 || len(loop.progressAds) != 0) {
		defer func() {
			if choice.signal != loopNext {
				return
			}
			panel := y.cooledPanel(activity, choice.action, step)
			adSource := loop.cooledProgressAd(activity, choice.action, step)
			if panel == "" && adSource == "" {
				return
			}
			alternative, ok := m.selectActionBlocked(node, config, func(a Action) bool {
				return preferred(a) || unresolved[a.ID] || m.alreadyExecuted(node, a) || y.cooledPanel(activity, a, step) != "" ||
					loop.cooledProgressAd(activity, a, step) != "" ||
					panelDismiss(a) || !m.eligibleFrontierWork(config, node, a, loop) || !cleanChildRouteAction(a, nil, false)
			})
			if !ok {
				return
			}
			m.releaseSemanticAction(activity, node.semantic, choice.action)
			m.reserveSemanticAction(activity, node.semantic, alternative)
			loop.plannedLanding, loop.plannedCooldownReplay, loop.parentContinuation = nil, nil, nil
			loop.familyReturnChoice, loop.replacedRepeatedActionID, loop.externalAlternativeID = nil, "", ""
			loop.displacedListRow = nil
			if adSource != "" {
				loop.externalAlternativeID = alternative.ID
				loop.progressAdAlternative = ExternalAlternative{DisplacedActionID: choice.action.ID, AdSourceStepID: adSource}
			} else {
				loop.displacedPanelEntry = &PanelEntryChoice{ActionID: choice.action.ID, Destination: panel}
			}
			loop.verifyReplayGoalID = alternative.ID
			choice = chosenAction{action: alternative, signal: loopNext}
		}()
	}
	selected := func(action Action) chosenAction {
		if avoidExternal && !loop.externalEntryCooling(activity, action, step) {
			loop.externalAlternativeID = action.ID
		}
		if len(cooled) != 0 {
			selection := "alternative"
			if cooled[action.ID] {
				selection = "fallback"
			}
			loop.familyReturnChoice = &FamilyReturnChoice{CooledCandidates: len(cooled), RecoveryCandidates: recoveryCandidates, Selection: selection}
		}
		return chosenAction{action: action, signal: loopNext}
	}
	var parentGoal Action
	var parentEvidence *ParentContinuation
	if origin := m.parentGoalOrigin(node, loop); origin != nil {
		parentGoal, parentEvidence = m.parentGoalChoice(config, node, loop, origin)
		if parentEvidence != nil && parentEvidence.Kind == "route_hop" {
			if !cooled[parentGoal.ID] && !unresolved[parentGoal.ID] && !(avoidExternal && loop.externalEntryCooling(activity, parentGoal, step)) {
				loop.parentContinuation = parentEvidence
				return selected(parentGoal)
			}
			loop.plannedLanding, parentEvidence = nil, nil
		}
	}
	chooseLocal := func(action Action, primary bool) chosenAction {
		plannedGoal := false
		if parentEvidence != nil && !preferred(parentGoal) && !unresolved[parentGoal.ID] {
			loop.parentContinuation = parentEvidence
			if m.alreadyExecuted(node, action) {
				loop.replacedRepeatedActionID = action.ID
			}
			action = parentGoal
		} else if target, ok := m.reachedReplayWork(config, node, loop, action); ok && !preferred(target) && !unresolved[target.ID] {
			plannedGoal = true
			if m.alreadyExecuted(node, action) {
				loop.replacedRepeatedActionID = action.ID
			} else if target.ID != action.ID {
				loop.verifyReplayGoalID = target.ID
			}
			action = target
		}
		// The ordinary selector can sample an entry whose ownership is unknown.
		// Only displace its actual choice when a fresh, clean local alternative
		// exists. executeChosen rechecks the alternative against the live page.
		if unresolved[action.ID] {
			alternative, ok := m.selectActionBlocked(node, config, func(a Action) bool {
				return preferred(a) || m.alreadyExecuted(node, a) || !m.eligibleFrontierWork(config, node, a, loop) ||
					!cleanChildRouteAction(a, nil, false)
			})
			if ok {
				loop.familyReturnChoice = &FamilyReturnChoice{CooledCandidates: len(cooled) + 1,
					RecoveryCandidates: recoveryCandidates + 1, Selection: "alternative", DisplacedActionID: action.ID}
				loop.replacedRepeatedActionID = ""
				m.reserveSemanticAction(activity, node.semantic, alternative)
				return chosenAction{action: alternative, signal: loopNext}
			}
		}
		considerBack := primary && len(loop.expandedChoices) == 0 && isVisibleBackControl(action) && !loop.currentSpecialScene && !loop.numericPicker &&
			!pageIsStuck(loop, activity, node.semantic) && !loop.deferredBackPages[[2]string{activity, node.semantic}]
		considerScrollReturn := !onboardingPage && !plannedGoal && !loop.currentSpecialScene && !loop.numericPicker &&
			m.replayScrollReturnsToSource(node, loop, action)
		considerRange := !onboardingPage && !plannedGoal && !loop.currentSpecialScene && !loop.numericPicker &&
			m.repeatedRangeSample(node, action, loop)
		considerListPeer := len(loop.expandedChoices) == 0 && len(y.listRows) != 0
		if !onboardingPage && !plannedGoal && parentEvidence == nil && loop.verifyReplayGoalID == "" && loop.plannedLanding == nil &&
			loop.plannedCooldownReplay == nil && loop.parentContinuation == nil && (considerBack || considerScrollReturn || considerRange || considerListPeer) && !preferred(action) {
			// A replay target already chosen by the ordinary selector needs no
			// correction in reachedReplayWork. Preserve that goal as well.
			if len(m.steps) > 0 {
				hop := &m.steps[len(m.steps)-1]
				goal := hop.ReplayLanding
				if goal != nil && hop.directLanding && hop.Interruption == nil && hop.Number == loop.actionAttemptNumber &&
					hop.Destination == node.analysis.Fingerprint && goal.TargetActionID == action.ID &&
					goal.TargetSemantic == node.semantic && goal.ActualSemantic == node.semantic && !m.navigationInterruptedSince(hop.At) {
					m.reserveSemanticAction(activity, node.semantic, action)
					return selected(action)
				}
			}
			blockedPeer := func(peer Action) bool {
				return preferred(peer) || unresolved[peer.ID] || m.alreadyExecuted(node, peer) ||
					y.cooledPanel(activity, peer, step) != "" || !m.eligibleFrontierWork(config, node, peer, loop)
			}
			if considerBack || considerScrollReturn || considerRange {
				alternative, ok := m.selectActionBlocked(node, config, func(peer Action) bool {
					return !forwardBeforeBack(peer, nil) || blockedPeer(peer) || loop.externalEntryCooling(activity, peer, step) ||
						loop.cooledProgressAd(activity, peer, step) != "" || !uniqueActionID(analysis.Actions, peer.ID)
				})
				if ok {
					if considerRange {
						loop.deferredRangeActionID = action.ID
					} else if considerScrollReturn {
						loop.replacedRepeatedActionID, loop.verifyReplayGoalID = action.ID, alternative.ID
					} else {
						loop.deferredBackActionID = action.ID
					}
					m.reserveSemanticAction(activity, node.semantic, alternative)
					return selected(alternative)
				}
			}
			if considerListPeer {
				alternative, evidence := m.freshListPeer(node, config, action, step, blockedPeer)
				if evidence != nil {
					action = alternative
					loop.displacedListRow = evidence
					loop.verifyReplayGoalID = action.ID
				}
			}
		}
		m.reserveSemanticAction(activity, node.semantic, action)
		return selected(action)
	}
	if !onboardingPage && len(loop.expandedChoices) > 0 {
		// Prefer the least visited safe option across variants of this activity.
		// After this observation the ordinary scheduler resumes.
		least := math.MaxInt
		for _, a := range analysis.Actions {
			if loop.expandedChoices[a.ID] && !node.tried[a.ID] && !preferred(a) {
				attempts := m.navigationYield.byActivity[[2]string{activity, semanticActionKey(a)}].attempts
				least = min(least, attempts)
			}
		}
		choice, ok := m.selectActionBlocked(node, config, func(a Action) bool {
			return !loop.expandedChoices[a.ID] || preferred(a) ||
				m.navigationYield.byActivity[[2]string{activity, semanticActionKey(a)}].attempts != least
		})
		if ok {
			return chooseLocal(choice, false)
		}
	}
	if action, ok := m.selectActionBlocked(node, config, preferred); ok {
		return chooseLocal(action, true)
	}
	action, ok := m.selectActionBlocked(node, config, localBlocked)
	if ok {
		if deferLocal(action) || cooled[action.ID] {
			if hop, found := m.frontierHop(config, node, loop); found {
				if recoveryCandidates == 0 || cleanChildRouteAction(hop, nil, true) {
					return selected(hop)
				}
				loop.plannedLanding, loop.plannedCooldownReplay = nil, nil
			}
		}
		return chooseLocal(action, false)
	}
	if hop, found := m.frontierHop(config, node, loop); found {
		return chosenAction{action: hop, signal: loopNext}
	}
	returnAction, hasReturn := m.returns[analysis.Fingerprint]
	returnBlocked := m.blockedEdges[explorationEdgeKey(node.semantic, "backtrack")]
	if onboardingForwardPage && !loop.lastActionWasBacktrack && config.EnableBacktrack && hasReturn && !returnBlocked && m.returnAttempts[analysis.Fingerprint] == 0 && m.state.Backtracks < config.MaxBacktracks {
		if loop.escalationArmed == node.semantic {
			coolEscalation(loop, node.semantic)
		}
		m.returnAttempts[analysis.Fingerprint]++
		return chosenAction{action: returnAction, signal: loopNext}
	}
	if onboardingForwardPage && !loop.lastActionWasBacktrack && loop.escalationArmed == node.semantic && config.EnableBacktrack && hasReturn && m.state.Backtracks < config.MaxBacktracks {
		coolEscalation(loop, node.semantic)
		m.returnAttempts[analysis.Fingerprint]++
		return chosenAction{action: returnAction, signal: loopNext}
	}
	if loop.escalationArmed == node.semantic {
		coolEscalation(loop, node.semantic)
	}
	if loop.pickerExitActivity != "" && loop.pickerExitActivity == activity {
		if loop.pickerExitAttempts >= 2 {
			return chosenAction{signal: m.finishOrReobserveLocked(config, "no actionable route resumed after leaving the blocked picker source")}
		}
		return chosenAction{signal: loopRestart}
	}
	if loop.exhaustedSemantic != node.semantic {
		loop.exhaustedSemantic = node.semantic
		loop.exhaustedSince = time.Now().UTC()
		loop.exhaustedCaptures = 1
	} else {
		loop.exhaustedCaptures++
	}
	if loop.recoverySource.Reason == "frontier_exhausted" {
		loop.recoverySource.BlockedSince = loop.exhaustedSince
	}
	// Opaque canvas (0 controls, a render surface, or 1-2 wrappers on a tiny
	// tree): sample the interior until this semantic scene stops changing.
	// A stuck scene leaves through the normal back and cold-start path
	// instead of filling the rest of the duration with the same fallbacks.
	opaqueCanvas := len(analysis.Actions) == 0 ||
		analysis.hasRenderSurface ||
		(len(analysis.Actions) <= 2 && analysis.TargetNodeCount > 0 && analysis.TargetNodeCount <= 12)
	blackboxLimit := 120
	if config.DurationSeconds > 60 {
		blackboxLimit = max(blackboxLimit, config.DurationSeconds*2)
	}
	if !onboardingPage && !pageIsStuck(loop, activity, node.semantic) && opaqueCanvas && !analysis.unsafeForBlindGestures && len(config.BlockedRegions) == 0 &&
		config.RenderFallbackMode != "off" && m.blackbox != nil && analysis.screenWidth > 0 && analysis.screenHeight > 0 &&
		(config.RenderFallbackMode == "continuous" || m.blackbox.stepCounts[activity] < blackboxLimit) {
		if m.durationElapsedLocked(config) {
			m.finishLocked("duration_elapsed", "")
			return chosenAction{signal: loopStop}
		}
		if fallback, ok := m.blackbox.nextAction(activity, analysis.screenWidth, analysis.screenHeight, config.Seed, nil); ok {
			loop.exhaustedSemantic = ""
			loop.exhaustedCaptures = 0
			return chosenAction{action: fallback, signal: loopNext}
		}
	}
	if pageIsStuck(loop, activity, node.semantic) {
		if m.durationElapsedLocked(config) {
			m.finishLocked("duration_elapsed", "")
			return chosenAction{signal: loopStop}
		}
		choice := stuckLeave(loop, node.semantic, analysis)
		if choice.signal != loopContinue {
			if signal := m.allowExhaustionRecovery(config, node, loop); signal != loopNext {
				return chosenAction{signal: signal}
			}
		}
		return choice
	}
	if loop.exhaustedCaptures < minimumExhaustedCapturesBeforeStop {
		return chosenAction{signal: loopContinue}
	}
	if m.durationElapsedLocked(config) {
		m.finishLocked("duration_elapsed", "")
		return chosenAction{signal: loopStop}
	}
	if time.Now().Before(loop.ladderCooldownUntil) {
		return chosenAction{signal: loopContinue}
	}
	if signal := m.allowExhaustionRecovery(config, node, loop); signal != loopNext {
		return chosenAction{signal: signal}
	}
	// Retry a local scroll without reopening already traversed pages, input
	// cases, or scroll directions that have already stalled repeatedly.
	for _, action := range node.analysis.Actions {
		if action.Type == "swipe" {
			key := semanticActionKey(action)
			stallKey := node.semantic + "\x00" + key
			if loop.samePageSwipes[stallKey] >= 2 || m.blockedEdges[explorationEdgeKey(node.semantic, key)] {
				continue
			}
			delete(node.tried, action.ID)
		}
	}
	loop.exhaustedSemantic = ""
	loop.exhaustedCaptures = 0
	action, ok = m.selectActionBlocked(node, config, seenTap)
	if ok {
		m.reserveSemanticAction(activity, node.semantic, action)
		return chosenAction{action: action, signal: loopNext}
	}
	if !onboardingPage {
		if back, backOK := visibleBackControl(analysis.Actions); backOK && loop.backEscapeState != node.semantic {
			loop.backEscapeState = node.semantic
			return chosenAction{action: back, signal: loopNext}
		}
		// Blackbox safety net: when an opaque or semi-opaque target screen
		// (Flutter/Unity/Canvas/hybrid) exposes 0..2 controls and has exhausted
		// ordinary exploration, fall back to safe interior grid exploration
		// before escalating to a cold restart.
		if len(analysis.Actions) <= 2 && !analysis.unsafeForBlindGestures && len(config.BlockedRegions) == 0 && config.RenderFallbackMode != "off" && m.blackbox != nil &&
			analysis.screenWidth > 0 && analysis.screenHeight > 0 && m.blackbox.stepCounts[activity] < 12 {
			if fallback, ok := m.blackbox.nextAction(activity, analysis.screenWidth, analysis.screenHeight, config.Seed, nil); ok {
				return chosenAction{action: fallback, signal: loopNext}
			}
		}
	}
	loop.allowColdStart = false
	return chosenAction{signal: loopRestart}
}

func semanticActionScope(activity, scene string) string {
	return activity + "\x00" + scene
}

func (m *Manager) seenSemanticAction(activity, scene, key string) bool {
	scope := semanticActionScope(activity, scene)
	return m.semanticActionSeen[scope][key] || m.pendingActionSeen[scope][key]
}

func (m *Manager) reserveSemanticAction(activity, scene string, action Action) {
	if action.Type != "tap" {
		return
	}
	if m.pendingActionSeen == nil {
		m.pendingActionSeen = map[string]map[string]bool{}
	}
	scope := semanticActionScope(activity, scene)
	if m.pendingActionSeen[scope] == nil {
		m.pendingActionSeen[scope] = map[string]bool{}
	}
	m.pendingActionSeen[scope][semanticActionKey(action)] = true
}

func (m *Manager) markSemanticAction(activity, scene string, action Action) {
	if action.Type != "tap" {
		return
	}
	if m.semanticActionSeen == nil {
		m.semanticActionSeen = map[string]map[string]bool{}
	}
	scope := semanticActionScope(activity, scene)
	if m.semanticActionSeen[scope] == nil {
		m.semanticActionSeen[scope] = map[string]bool{}
	}
	m.semanticActionSeen[scope][semanticActionKey(action)] = true
	if m.pendingActionSeen != nil {
		delete(m.pendingActionSeen[scope], semanticActionKey(action))
	}
}

func (m *Manager) releaseSemanticAction(activity, scene string, action Action) {
	if action.Type != "tap" || m.pendingActionSeen == nil {
		return
	}
	delete(m.pendingActionSeen[semanticActionScope(activity, scene)], semanticActionKey(action))
}

func (m *Manager) unmarkSemanticAction(activity, scene string, action Action) {
	if action.Type != "tap" {
		return
	}
	scope := semanticActionScope(activity, scene)
	key := semanticActionKey(action)
	if m.pendingActionSeen != nil {
		delete(m.pendingActionSeen[scope], key)
	}
	if m.semanticActionSeen != nil {
		delete(m.semanticActionSeen[scope], key)
	}
}

func coolEscalation(loop *runLoop, semantic string) {
	loop.escalationArmed = ""
	loop.escalationCoolState = semantic
	loop.escalationCooldownUntil = time.Now().Add(stallEscalationCooldown)
}

func (m *Manager) stopIfDurationElapsed(config Config) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.durationElapsedLocked(config) {
		return false
	}
	m.finishLocked("duration_elapsed", "")
	return true
}

func (m *Manager) durationElapsedLocked(config Config) bool {
	if config.DurationSeconds <= 0 || m.state.StartedAt == nil {
		return false
	}
	return !time.Now().Before(m.state.StartedAt.Add(time.Duration(config.DurationSeconds) * time.Second))
}

func (m *Manager) selectionBlocked(node *graphNode, activity string, action Action, loop *runLoop) bool {
	if m.longPressCooling(node, action) || removalControl(action.Text, action.Description, action.ResourceID) {
		return true
	}
	actions := node.analysis.Actions
	if _, _, strong := startupPicker(&node.analysis, activity); strong && action.Type == "tap" && !isVisibleBackControl(action) {
		return true
	}
	if isLanguageSwitch(action) || isLanguageChoice(activity, action) || blocksNamedLanguageResource(activity, actions, action) || blocksLanguagePickerTap(activity, actions, action) {
		return true
	}
	if isLanguageSettingsActivity(activity) && action.Type != "swipe" && action.Type != "back" && !isVisibleBackControl(action) {
		return true
	}
	return loop.purchaseBlocked && isPurchaseControl(action) ||
		m.opensKnownCheckout(node, activity, action) ||
		m.blockedEdges[explorationEdgeKey(node.semantic, semanticActionKey(action))] ||
		(action.Type == "input" && m.inputTried[inputExecutionKey(activity, action)])
}
