package exploration

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func (m *Manager) noteExternalLandingLocked(config Config, loop *runLoop, pkg, activity string, at time.Time) {
	loop.familyEntry = nil
	loop.activityVisit = nil
	loop.visibleExitEntry = nil
	step := &m.steps[loop.pending]
	if step.Interruption != nil {
		return
	}
	step.Destination = "external:" + pkg
	step.Interruption = &StepInterruption{Package: pkg, Activity: activity, At: at}
	if isStoreCheckout(pkg, activity) {
		step.Interruption.CheckoutControlBasis = "unavailable"
	}
	m.interruptPendingReplayLocked(loop)
	if step.CooldownReplay != nil {
		revisit := *step.CooldownReplay
		revisit.Outcome = "interrupted"
		step.CooldownReplay = &revisit
	}
	loop.interruptedStepNumber = loop.pending + 1
	if source := m.nodes[step.From]; source != nil {
		m.navigationYield.noteListRow(source.activity, source.semantic, "", step.Action, len(m.steps))
		delete(m.navigationYield.dismissedEntries, [2]string{source.activity, exactEntryKey(step.Action)})
		if !source.onboarding && !loop.pendingNoteBlocked && !m.navigationInterruptedSince(step.At) {
			loop.clearProgressAd(source.activity, *step)
			if key := m.noteExternalEntryLocked(loop, source, step.Action, pkg, activity, len(m.steps)); key != "" {
				step.Interruption.CheckoutControlBasis = "resource_id"
				if step.Action.ResourceID == "" {
					step.Interruption.CheckoutControlBasis = "offer_context"
				}
				step.Interruption.CheckoutControlSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(source.activity+"\x00"+key)))
			}
		}
		m.blockEdgeLocked(source.semantic, semanticActionKey(step.Action))
		m.qTable.observeTransition(source.structural, structuralActionKey(step.Action), "", TransitionOutcome{ExternalEscape: true})
		m.widgetCooldown.observe(source.activity, step.Action, source.analysis.screenWidth, source.analysis.screenHeight, false)
	}
	loop.pendingNoteBlocked = true
	m.state.ExternalActions++
	m.receipts.Finish(step.StepID, execution.ReceiptExecuted, "", "", observationID(config.RequestID, step.Number+1, step.Destination), step.Destination)
}

func (m *Manager) recordPageLocked(config Config, analysis *Analysis, activity string, loop *runLoop) *graphNode {
	loop.expandedChoices = nil
	analysis.ObservationID = observationID(config.RequestID, len(m.steps)+1, analysis.Fingerprint)
	node := m.nodes[analysis.Fingerprint]
	newState := node == nil
	currentSemantic := semanticStateKey(*analysis, activity)
	if button := loop.onboardingEntryButton; button != "" && loop.onboardingActivity == activity {
		// Consecutive wizard pages often expose identical Back and Continue controls.
		// Bind Continue to the prompt witnessed with the same button disabled.
		if analysis.disabledBottomButton == button && len(analysis.Actions) == 1 && isOnboardingBack(analysis.Actions[0]) {
			loop.onboardingPrompt = analysis.wizardPrompt
		}
		if len(analysis.Actions) == 2 && loop.onboardingPrompt != "" && analysis.wizardPrompt == loop.onboardingPrompt &&
			slices.ContainsFunc(analysis.Actions, isOnboardingBack) && slices.ContainsFunc(analysis.Actions, func(a Action) bool { return a.ID == button }) {
			key := sha256.Sum256([]byte(currentSemantic + "\n" + loop.onboardingPrompt))
			currentSemantic = fmt.Sprintf("%x", key[:12])
		}
	}
	if v := loop.activityVisit; v != nil && (loop.familyObservationGap || loop.pending < 0 && (activity != v.child || analysis.Fingerprint != v.fingerprint)) {
		loop.activityVisit = nil
	}
	loop.observeStuckPage(activity, currentSemantic)
	if loop.escapeAttempts > 0 && (loop.escapePage != currentSemantic || loop.escapeActivity != activity) {
		loop.resetEscape()
	}
	if entry := loop.revisitedEntry; entry != nil && (entry.destination != currentSemantic || loop.pending >= 0) {
		loop.revisitedEntry = nil
	}
	observedAt := time.Now().UTC()
	observedReturn := false
	entryParentSemantic := ""
	if v := loop.familyEntry; v != nil && v.escapeBack > 0 {
		if !loop.familyObservationGap && loop.pending < 0 && v.entryStep+1 == len(m.steps) && v.escapeBack == len(m.state.RecoveryActions) &&
			activity == v.key[0] && (currentSemantic == v.source || activity != v.destinationActivity) {
			entry := &m.steps[v.entryStep]
			if entry.Interruption == nil && currentSemantic == v.source {
				m.navigationYield.finishFamilyVisit(v, true, len(m.steps))
				if m.navigationYield.exhaustedDestinations == nil {
					m.navigationYield.exhaustedDestinations = make(map[string]int)
				}
				m.navigationYield.exhaustedDestinations[v.destination]++
			}
			if entry.Interruption == nil && entry.directLanding && entry.KnownPathReplay != nil && !*entry.KnownPathReplay &&
				strings.HasPrefix(activity, config.Package+"/") && strings.HasPrefix(v.destinationActivity, config.Package+"/") {
				entry.ExhaustedChildReturn = &ExhaustedChildReturn{RecoveryNumber: v.escapeBack, ParentSemantic: v.source, ActualSemantic: currentSemantic}
				m.navigationYield.noteImmediateChildReturn(v, len(m.steps))
				if currentSemantic != v.source {
					v.returnFingerprint, v.exitThrough = analysis.Fingerprint, v.entryStep
					loop.visibleExitEntry = v
				}
			}
		}
		loop.familyEntry = nil
	}
	if v := loop.familyEntry; v != nil {
		returned := currentSemantic == v.source || (activity == v.key[0] && activity != v.destinationActivity)
		hasInput := loop.pending >= 0
		exitInput := false
		if hasInput {
			step := m.steps[loop.pending]
			a := step.Action
			entry := m.steps[v.entryStep]
			exitInput = a.Backtrack || a.Type == "back" || isVisibleBackControl(a) || a.Recovery || isAdDismissControl(firstNonEmpty(a.Text, a.Description), a.ResourceID)
			// Learn an unlabelled exit only from two consecutive, attributed
			// taps. A new state in the source Activity can be a forward branch.
			from := m.nodes[step.From]
			if !loop.pendingNoteBlocked && loop.pending == v.entryStep+1 && step.From == entry.Destination && !m.navigationInterruptedSince(entry.At) && from != nil && from.semantic == v.destination &&
				(entry.KnownPathReplay == nil || entry.Number+1 == step.Number) {
				if returned && entry.directLanding && entry.Interruption == nil && step.Interruption == nil &&
					entry.KnownPathReplay != nil && !*entry.KnownPathReplay && activity == v.key[0] && activity != v.destinationActivity {
					entryParentSemantic = v.source
				}
				if a.Type == "tap" && navigationControl(a) {
					knownExit := entry.KnownPathReplay != nil && isVisibleBackControl(a)
					observedReturn = returned && (m.seenSemantic[currentSemantic] || knownExit)
					m.navigationYield.observeReturnControl(v, a, observedReturn, currentSemantic == v.source, len(m.steps))
				}
				if entry.KnownPathReplay != nil && !*entry.KnownPathReplay && entry.directLanding {
					if observedReturn {
						loop.visibleExitEntry = v
						v.exitThrough = loop.pending
						if currentSemantic != v.source {
							v.returnFingerprint = analysis.Fingerprint
						}
						m.steps[v.entryStep].VisibleExit = &VisibleExit{StepID: step.StepID, ExactParent: currentSemantic == v.source}
						m.navigationYield.updateLocalRoute(v, func(route *localLanding) { route.visibleExit = true })
						if step.WorkEvidence == WorkRepeated {
							m.navigationYield.noteImmediateChildReturn(v, len(m.steps))
						}
					} else if !exitInput && (step.WorkEvidence == WorkNewFrontier || (navigationControl(a) && !m.seenSemantic[currentSemantic])) {
						m.navigationYield.updateLocalRoute(v, func(route *localLanding) { route.childWork = true })
						delete(m.navigationYield.childReturns, [3]string{v.key[0], v.key[1], v.destination})
					}
				}
			}
		}
		if returned || hasInput || currentSemantic != v.destination {
			if !loop.pendingNoteBlocked {
				immediateReturn := returned && (!hasInput || exitInput || observedReturn)
				// A click on an unchanged destination and the next unrelated tap
				// after source-list churn are not evidence of a useful branch.
				advanced := hasInput && !exitInput && currentSemantic != v.destination && !m.seenSemantic[currentSemantic] &&
					(v.destinationActivity != v.key[0] || activity == v.destinationActivity)
				if (immediateReturn || advanced) && loop.visibleExitEntry != v {
					m.navigationYield.finishFamilyVisit(v, immediateReturn, len(m.steps))
				}
			}
			loop.familyEntry = nil
		}
	}
	if loop.interruptedStepNumber > 0 {
		index := loop.interruptedStepNumber - 1
		step := &m.steps[index]
		// Replace the value so concurrent snapshots can continue reading the
		// original interruption without racing the later recovery observation.
		recovered := *step.Interruption
		recovered.RecoveredDestination, recovered.RecoveredAt = analysis.Fingerprint, &observedAt
		step.Interruption = &recovered
		if loop.pending == index {
			loop.pending, loop.pendingNoteBlocked = -1, false
		}
		loop.interruptedStepNumber = 0
	}
	m.updateRelaunchLocked(observedAt, "")
	loop.recoverySource = recoverySource{Foreground: config.Package, Activity: activity, Semantic: currentSemantic, Reason: "frontier_exhausted"}
	newSemantic := !m.seenSemantic[currentSemantic]
	// A guard can change the action set without changing the raw fingerprint.
	// Save the source identity before updating the destination node in place.
	var fromSemantic, fromActivity string
	var sourceNode *graphNode
	if loop.pending >= 0 {
		if from := m.nodes[m.steps[loop.pending].From]; from != nil {
			sourceNode = from
			fromSemantic, fromActivity = from.semantic, from.activity
			step := &m.steps[loop.pending]
			if step.Action.Type == "tap" && navigationControl(step.Action) && !isVisibleBackControl(step.Action) &&
				step.KnownPathReplay != nil && !*step.KnownPathReplay && !step.Action.checkable && !from.onboarding && !loop.onboardingActive &&
				step.Action.Policy == "" && fromActivity != "" && fromActivity == activity && !loop.pendingNoteBlocked &&
				step.Interruption == nil && !m.navigationInterruptedSince(step.At) {
				step.PageProgress = comparePageCandidates(from.analysis.Actions, analysis.Actions)
				step.PageProgress.BreakBefore = loop.pending == 0 || m.navigationInterruptedSince(m.steps[loop.pending-1].At)
				step.PageProgress.NewState = newSemantic
				step.PageProgress.NewEdge = fromSemantic != currentSemantic && !m.semanticEdges[[2]string{fromSemantic, currentSemantic}]
			}
			if step.Action.Type == "swipe" && !step.Action.Backtrack && !loop.pendingNoteBlocked &&
				step.Interruption == nil && !m.navigationInterruptedSince(step.At) {
				step.ScrollEvidence = measureScroll(step.Action, from.analysis, *analysis, activity != "" && activity == fromActivity)
			}
			if step := m.steps[loop.pending]; step.Action.Type == "long_press" && !loop.pendingNoteBlocked && step.Interruption == nil && fromSemantic != currentSemantic && !m.navigationInterruptedSince(step.At) {
				m.noteLongPressPageChange(from, step.Action)
			}
			if !loop.pendingNoteBlocked && fromActivity == activity && fromSemantic != currentSemantic {
				loop.expandedChoices = newlyExpandedChoices(from.analysis, *analysis, m.steps[loop.pending].Action)
			}
		}
	}
	if newSemantic {
		clear(loop.frontierAttempts)
		clear(loop.exhaustionRecoveries)
		if len(m.seenSemantic) > 0 {
			m.cycles.resetProgressWindow()
		}
		m.seenSemantic[currentSemantic] = true
	}
	if node == nil {
		m.noteSafetyDecisionsLocked(policyFilteredControls(analysis.FilteredReasons), analysis.FilteredReasons["payment_submission"])
		node = &graphNode{activity: activity, tried: map[string]bool{}, actionAttempts: map[string]int{}}
		m.nodes[analysis.Fingerprint] = node
	}
	// A capture can change the currently allowed controls without changing
	// its raw fingerprint (session guards are applied after hashing).
	node.analysis = *analysis
	node.semantic = currentSemantic
	currentStruct := structuralStateKey(*analysis, activity)
	newStruct := m.qTable.observeState(currentStruct)
	node.structural = currentStruct
	for _, candidate := range analysis.Actions {
		if candidate.Type == "input" {
			m.inputFields[inputFieldKey(activity, candidate)] = true
		}
	}
	if activity != "" {
		m.activities[activity] = struct{}{}
		if node.activity == "" {
			node.activity = activity
		}
	}
	if loop.pending >= 0 {
		pendingStep := &m.steps[loop.pending]
		if d := loop.dependency; d != nil && pendingStep.Number > d.lastActionStep && !loop.pendingNoteBlocked && !pendingStep.Action.Backtrack && !pendingStep.Action.Recovery && len(analysis.Actions) > 0 {
			d.event.ResumedStep = pendingStep.Number
			m.publishDependencyLocked(config, d, "resumed", "ordinary target action observed on an actionable page after the load error", time.Now().UTC())
			loop.dependency = nil
		}
		pendingStep.Destination = analysis.Fingerprint
		pendingStep.directLanding = !loop.pendingNoteBlocked
		m.observeVisibleExitWorkLocked(loop, newSemantic)
		if pendingStep.directLanding {
			loop.observeReplayLanding(pendingStep, fromSemantic, currentSemantic, activity)
		} else {
			m.interruptPendingReplayLocked(loop)
		}
		receipt, _ := m.receipts.Finish(pendingStep.StepID, execution.ReceiptExecuted, "", "", observationID(config.RequestID, pendingStep.Number+1, analysis.Fingerprint), analysis.Fingerprint)
		loop.settledReceipt = receipt
		if pendingStep.Action.listRow != nil {
			destination := ""
			if sourceNode != nil && !sourceNode.onboarding && !loop.onboardingActive && !loop.familyObservationGap &&
				fromActivity != "" && activity != fromActivity && strings.HasPrefix(activity, config.Package+"/") &&
				pendingStep.directLanding && pendingStep.Interruption == nil && !m.navigationInterruptedSince(pendingStep.At) &&
				receipt.Status == execution.ReceiptExecuted && receipt.SourceFingerprint == pendingStep.From &&
				receipt.ActionFingerprint == actionFingerprint(pendingStep.Action) && receipt.SettledFingerprint == analysis.Fingerprint &&
				listRowCounts(sourceNode.analysis.Actions, pendingStep.Action.listRow)[pendingStep.Action.listRow.name] == 1 &&
				eligibleListRow(pendingStep.Action, nil) && (receipt.PolicyRisk == "clean" ||
				receipt.PolicyRisk == "unknown" && pendingStep.Action.auditLabel.reason == "multiple_child_labels") {
				destination = analysis.Fingerprint
			}
			m.navigationYield.noteListRow(fromActivity, fromSemantic, destination, pendingStep.Action, len(m.steps))
		}
		m.observePanelEntry(loop, fromActivity, fromSemantic, activity, currentSemantic, newSemantic)
		if parent := m.advanceActivityVisit(loop, config, *pendingStep, receipt, fromActivity, fromSemantic, activity, observedReturn); parent != "" {
			entryParentSemantic = parent
		}
		edge := GraphEdge{StepID: pendingStep.StepID, From: pendingStep.From, ActionID: pendingStep.Action.ID, To: analysis.Fingerprint}
		newEdge := false
		if fromSemantic != "" && fromSemantic != currentSemantic {
			pair := [2]string{fromSemantic, currentSemantic}
			newEdge = !m.semanticEdges[pair]
			if newEdge {
				if m.semanticEdges == nil {
					m.semanticEdges = make(map[[2]string]bool)
				}
				m.semanticEdges[pair] = true
			}
		}
		if n := len(m.state.ExternalAlternatives); n > 0 && pendingStep.directLanding && pendingStep.Interruption == nil && !m.navigationInterruptedSince(pendingStep.At) {
			result := &m.state.ExternalAlternatives[n-1]
			if result.StepID == pendingStep.StepID && result.Executed {
				result.DirectLanding, result.NewState, result.NewEdge = true, newSemantic, newEdge
			}
		}
		if fromSemantic != "" && pendingStep.directLanding && pendingStep.Interruption == nil && navigationControl(pendingStep.Action) {
			if !m.navigationInterruptedSince(pendingStep.At) {
				loop.clearProgressAd(fromActivity, *pendingStep)
			}
			if (newSemantic || newEdge) && !m.navigationInterruptedSince(pendingStep.At) {
				delete(loop.externalEntries, [2]string{fromActivity, pendingStep.Action.ID})
			}
			// A verified stay on the same page counts as a landing for this
			// control, but cannot be traversed to reach another page.
			edge.fromSemantic, edge.toSemantic = fromSemantic, currentSemantic
			edge.DirectNavigation = fromSemantic != currentSemantic
			edge.entryParentSemantic = entryParentSemantic
			edge.cleanChildHop = edge.DirectNavigation && fromActivity == activity && receipt.PolicyRisk == "clean" && cleanChildRouteAction(pendingStep.Action, nil, true)
		}
		m.edges = append(m.edges, edge)
		if pendingStep.Action.Type == "swipe" && !pendingStep.Action.Backtrack {
			// A raw page fingerprint intentionally excludes mutable range values.
			// Use the measured scroll evidence so a changed slider or newly
			// exposed candidate is counted as progress even when the page stays
			// on the same graph node.
			if scrollActionMadeProgress(*pendingStep, analysis.Fingerprint) {
				m.state.ScrollProgress++
				// A same-page range or container change consumed an attempt but
				// produced work. Keep the action eligible until a measured stall
				// reaches the normal bounded retry limit.
				if sourceNode != nil && pendingStep.From == analysis.Fingerprint {
					if attempts := sourceNode.actionAttempts[pendingStep.Action.ID]; attempts > 0 {
						sourceNode.actionAttempts[pendingStep.Action.ID] = attempts - 1
					}
					delete(sourceNode.tried, pendingStep.Action.ID)
				}
			} else {
				m.state.ScrollStalls++
			}
		}
		actionKey := semanticActionKey(pendingStep.Action)
		if fromSemantic != "" && !loop.pendingNoteBlocked && navigationControl(pendingStep.Action) {
			m.navigationYield.note(fromActivity, fromSemantic, actionKey, newSemantic, newEdge)
			if edge.DirectNavigation && pendingStep.Action.Type == "tap" && !observedReturn && !isVisibleBackControl(pendingStep.Action) {
				loop.familyEntry = &familyVisit{key: [2]string{fromActivity, pendingStep.Action.familyShape}, source: fromSemantic,
					destination: currentSemantic, destinationActivity: activity, control: actionKey, exactControl: exactEntryKey(pendingStep.Action), entryStep: loop.pending, newDestination: newSemantic,
					entryRecoveries: len(m.state.RecoveryActions)}
				if loop.familyDispatchEvents > 0 && loop.familyDispatchEvents != 1+len(m.state.RecoveryActions)+len(m.state.Relaunches) {
					loop.familyObservationGap = true
				}
				m.navigationYield.noteLocalLanding(loop.familyEntry, len(m.steps))
			}
			if edge.DirectNavigation && !newSemantic && pendingStep.Action.Type == "tap" && !isVisibleBackControl(pendingStep.Action) {
				loop.revisitedEntry = &navigationEntry{activity: fromActivity, page: fromSemantic, control: actionKey, destination: currentSemantic}
			}
		}
		if fromSemantic == "" {
			fromSemantic = pendingStep.From
		}
		if fromSemantic == currentSemantic {
			m.state.IneffectiveActions++
			if isVisibleBackControl(pendingStep.Action) && loop.pending > 0 {
				previous := m.steps[loop.pending-1].Action
				if previous.Type == "tap" && !isVisibleBackControl(previous) {
					m.blockEdgeLocked(fromSemantic, semanticActionKey(previous))
				}
			}
			if pendingStep.Action.Type == "swipe" && !pendingStep.Action.Backtrack {
				if loop.samePageSwipes == nil {
					loop.samePageSwipes = map[string]int{}
				}
				stallKey := fromSemantic + "\x00" + actionKey
				if scrollActionMadeProgress(*pendingStep, analysis.Fingerprint) {
					// Progress invalidates the consecutive-stall budget for this
					// semantic control while retaining its normal attempt limit.
					delete(loop.samePageSwipes, stallKey)
				} else {
					loop.samePageSwipes[stallKey]++
					if loop.samePageSwipes[stallKey] >= maxStableScrollAttempts {
						m.blockEdgeLocked(fromSemantic, actionKey)
					}
				}
			}
		} else {
			m.state.EffectiveActions++
		}
		visualProgressed := visuallyChanged(loop.pendingVisual, loop.lastVisual)
		if visualProgressed {
			// In single-Activity rendered apps (Flutter, Unity, games), a
			// visual transition exposes a new virtual screen at the same
			// Activity name; clear visual cell cooldowns immediately.
			loop.visualTried = nil
		}
		if !loop.pendingNoteBlocked {
			progress := fromSemantic != currentSemantic || visualProgressed
			if visualProgressed && fromSemantic == currentSemantic {
				m.state.VisualEffectiveActions++
			}
			if e := pendingStep.ScrollEvidence; e != nil {
				progress = progress || (e.NewlyVisibleCandidates != nil && *e.NewlyVisibleCandidates > 0) || (e.ValueChanged != nil && *e.ValueChanged)
			}
			noteSemanticProgress(loop, currentSemantic, activity, progress)
			if sourceNode != nil {
				// Dual-channel retry for unresponsive taps: when an ordinary
				// clickable control yields no hierarchy or visual change on its
				// first attempt and Nova's accessibility ACTION_CLICK channel
				// is available, release the first-attempt reservation once so
				// action_execution can retry via offsetTapPoint + InjectClickNode.
				if !progress && pendingStep.From == analysis.Fingerprint &&
					pendingStep.Action.Type == "tap" && !pendingStep.Action.Backtrack && !pendingStep.Action.Recovery &&
					pendingStep.Action.SpecialKind == "" && !pendingStep.Action.exposedBackdrop &&
					pendingStep.Action.Policy != "visible_leaf_probe" && !pendingStep.Action.checkable &&
					!isVisibleBackControl(pendingStep.Action) && pendingStep.Action.Bounds.Valid() &&
					sourceNode.actionAttempts[pendingStep.Action.ID] == 1 && m.fastInjector != nil {
					delete(sourceNode.tried, pendingStep.Action.ID)
					m.unmarkSemanticAction(sourceNode.activity, sourceNode.semantic, pendingStep.Action)
				}
				outcome := TransitionOutcome{
					NewActivity:        fromActivity != "" && activity != "" && fromActivity != activity,
					NewStructuralState: newStruct,
					LocalProgress:      progress,
					ImmediateReturn:    observedReturn,
				}
				m.qTable.observeTransition(sourceNode.structural, structuralActionKey(pendingStep.Action), currentStruct, outcome)
				structuralProgress := outcome.NewActivity || outcome.NewStructuralState || (progress && !observedReturn && sourceNode.structural != currentStruct)
				m.widgetCooldown.observeTransition(sourceNode.activity, pendingStep.Action, sourceNode.analysis.screenWidth, sourceNode.analysis.screenHeight, len(m.steps), progress && !observedReturn, structuralProgress)
			}
		}
		loop.pendingVisual = visualSignature{}
		if pendingStep.Action.Backtrack {
			actionKey = "backtrack"
			expected := m.parents[pendingStep.From]
			if expected == "" || expected != analysis.Fingerprint {
				m.blockEdgeLocked(fromSemantic, actionKey)
			}
		} else if m.activityMemory != nil && activity != "" && !loop.pendingNoteBlocked {
			m.activityMemory.note(actionKey, activity)
			if len(m.steps)%20 == 0 {
				_ = m.activityMemory.save()
			}
		}
		cycleFrom, cycleTo := fromSemantic, currentSemantic
		if fromActivity != "" && activity != "" && fromActivity != activity {
			cycleFrom, cycleTo = "activity:"+fromActivity, "activity:"+activity
		}
		if period := observeExplorationCycle(&m.cycles, pendingStep.Action, cycleFrom, actionKey, cycleTo, fromSemantic); period > 0 {
			m.state.CycleDetections++
			reportedPeriod, reason := period, "repeated_cycle"
			if period > cycleMaxPeriod {
				reportedPeriod, reason = 0, "repeated_transition"
			}
			m.state.LastCycle = &CycleEvent{At: time.Now().UTC(), Period: reportedPeriod, Repetitions: cycleRepetitions, From: cycleFrom, Action: actionKey, To: cycleTo, Reason: reason}
			if period <= cycleMaxPeriod && len(m.cycles.history) >= period {
				for _, sample := range m.cycles.history[len(m.cycles.history)-period:] {
					m.blockEdgeLocked(sample.blockFrom, sample.action)
				}
			} else {
				m.blockEdgeLocked(fromSemantic, actionKey)
			}
			if armStallEscalation(currentSemantic, time.Now(), loop.escalationCooldownUntil, loop.escalationCoolState) {
				loop.escalationArmed = currentSemantic
			}
		}
		if !pendingStep.Action.Backtrack && newState && pendingStep.From != analysis.Fingerprint {
			m.parents[analysis.Fingerprint] = pendingStep.From
			m.returns[analysis.Fingerprint] = inverseAction(pendingStep.Action, analysis.Fingerprint, pendingStep.From)
		}
		loop.pending = -1
		loop.pendingNoteBlocked = false
	}
	if m.root == "" {
		m.root = analysis.Fingerprint
	}
	m.state.CurrentFingerprint = analysis.Fingerprint
	m.state.CurrentObservationID = analysis.ObservationID
	m.state.CurrentNodeCount = analysis.NodeCount
	m.state.CurrentCandidateCount = len(analysis.Actions)
	m.state.CurrentFilteredCount = analysis.Filtered
	m.state.CurrentFilteredReasons = analysis.FilteredReasons
	m.state.CurrentUsableCount, m.state.CurrentHistoryBlocked = m.candidateCountsLocked(node, activity)
	m.updateRelaunchLocked(observedAt, "")
	m.refreshCountsLocked()
	return node
}

// A return to the source Activity can unlock a different control. Follow its
// contiguous replay hops until an ordinary execution or a new page supplies
// evidence. A gap, recovery or missing observation has no scheduling effect.
func (m *Manager) observeVisibleExitWorkLocked(loop *runLoop, newPage bool) {
	v := loop.visibleExitEntry
	if v == nil || (v.escapeBack == 0 && loop.pending == v.entryStep+1) {
		return
	}
	entry := &m.steps[v.entryStep]
	step := &m.steps[loop.pending]
	prev := &m.steps[v.exitThrough]
	loop.visibleExitEntry = nil
	expectedFrom := prev.Destination
	interrupted := m.navigationInterruptedSince(entry.At)
	if v.escapeBack > 0 {
		expectedFrom = v.returnFingerprint
		events := m.state.Relaunches
		interrupted = v.escapeBack != len(m.state.RecoveryActions) || (len(events) > 0 && !events[len(events)-1].RequestedAt.Before(entry.At))
	}
	if loop.pending != v.exitThrough+1 || prev.Number+1 != step.Number || expectedFrom != step.From ||
		!step.directLanding || step.Interruption != nil || step.KnownPathReplay == nil || interrupted {
		return
	}
	work := step.WorkEvidence
	if newPage && (navigationControl(step.Action) || work == WorkNewFrontier) {
		work = "new_page"
	} else if *step.KnownPathReplay && v.escapeBack == 0 {
		v.exitThrough = loop.pending
		loop.visibleExitEntry = v
		return
	}
	if (work == WorkRepeated && step.Action.Type != "input" && step.Action.Type != "long_press" && !navigationControl(step.Action)) ||
		(work != WorkNewFrontier && work != WorkRepeated && work != "new_page") {
		return
	}
	if v.escapeBack == 0 {
		exit := *entry.VisibleExit
		exit.Work, exit.ResultStepID = work, step.StepID
		entry.VisibleExit = &exit
		if work == WorkRepeated {
			m.navigationYield.updateLocalRoute(v, func(route *localLanding) {
				route.repeatedAfterExit++
				route.lastRepeatedExit = len(m.steps)
			})
		}
	}
	// Credit a return path from this particular parent layout only when its
	// changed layout immediately exposes a productive control absent at entry.
	directExit := v.escapeBack > 0 || v.exitThrough == v.entryStep+1
	if !directExit || *step.KnownPathReplay || step.From != v.returnFingerprint || work == WorkRepeated || loop.familyObservationGap {
		return
	}
	source := m.nodes[entry.From]
	if source == nil || source.semantic != v.source || source.activity != v.key[0] {
		return
	}
	actionKey := semanticActionKey(step.Action)
	if slices.ContainsFunc(source.analysis.Actions, func(a Action) bool { return semanticActionKey(a) == actionKey }) {
		return
	}
	key := [3]string{v.source, v.key[1], v.exactControl}
	route := m.navigationYield.localLandings[key]
	route.parentVariantWork = true
	m.navigationYield.localLandings[key] = route
}

func observeExplorationCycle(guard *cycleGuard, action Action, from, actionKey, to, blockFrom string) int {
	// A bounded input corpus intentionally produces several transitions on the
	// same page. Treating those as navigation cycles creates false positives;
	// input repetition is controlled independently by inputTried.
	if action.Type == "input" {
		return 0
	}
	// A feed pager keeps the same controls while the video changes. That swipe
	// is already limited by the scroll attempt budget; blocking it as a cycle
	// ends the session after a few identical pages.
	if action.Type == "swipe" && !action.Backtrack && from == to {
		return 0
	}
	return guard.observe(from, actionKey, to, blockFrom)
}

func inputExecutionKey(activity string, action Action) string {
	return activity + "\x00" + action.ID
}

func inputFieldKey(activity string, action Action) string {
	identity := stableInputFieldIdentity(action.ResourceID, action.Description, action.Class, action.Description, action.Bounds)
	return activity + "\x00" + identity
}

func backAction(from, parent string) Action {
	sum := sha256.Sum256([]byte("back:" + from + ":" + parent))
	return Action{ID: fmt.Sprintf("%x", sum[:8]), Type: "back", Description: "DFS backtrack", Backtrack: true}
}

func inverseAction(action Action, from, parent string) Action {
	if action.Type != "swipe" {
		return backAction(from, parent)
	}
	sum := sha256.Sum256([]byte("reverse-swipe:" + from + ":" + parent + ":" + action.ID))
	direction := "backward"
	if action.Direction == "backward" {
		direction = "forward"
	} else if action.Direction == "horizontal" {
		direction = "horizontal"
	}
	return Action{
		ID: fmt.Sprintf("%x", sum[:8]), Type: "swipe", Direction: direction, Backtrack: true,
		X: action.EndX, Y: action.EndY, EndX: action.X, EndY: action.Y,
		Bounds: action.Bounds, ResourceID: action.ResourceID, Class: action.Class, Description: "DFS scroll backtrack",
	}
}
