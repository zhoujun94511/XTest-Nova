package exploration

import "time"

// stuckNoProgressLimit is the number of actions that stay on one semantic
// state before that state is stuck. Leaving then uses one back and, if the
// state remains, one cold start. The cooldown is the existing stall clock.
const stuckNoProgressLimit = 2

func (loop *runLoop) resetStuckWindow() {
	loop.noProgress = 0
	loop.stuckSemantic = ""
	loop.stuckActivity = ""
	loop.stuckOnboardingScene = ""
	loop.stuckBackSent = ""
	loop.stuckReady = false
}

func (loop *runLoop) observeStuckPage(activity, semantic string) {
	// A passive transition also ends the visit, even with no pending action.
	semanticChanged := loop.stuckSemantic != "" && semantic != "" && loop.stuckSemantic != semantic
	activityChanged := loop.stuckActivity != "" && activity != "" && loop.stuckActivity != activity
	if semanticChanged || activityChanged {
		loop.resetStuckWindow()
	}
	if semantic != "" {
		loop.stuckSemantic = semantic
	}
	if activity != "" {
		loop.stuckActivity = activity
	}
}

func noteSemanticProgress(loop *runLoop, semantic, activity string, progressed bool) {
	if loop == nil {
		return
	}
	if progressed {
		loop.resetStuckWindow()
		return
	}
	if activity == "" && semantic == "" {
		return
	}
	loop.observeStuckPage(activity, semantic)
	loop.noProgress++
	if loop.noProgress >= stuckNoProgressLimit {
		loop.stuckReady = true
	}
}

func pageIsStuck(loop *runLoop, activity, semantic string) bool {
	if loop == nil || !loop.stuckReady {
		return false
	}
	if loop.stuckSemantic != "" && semantic != "" {
		return loop.stuckSemantic == semantic
	}
	return activity != "" && loop.stuckActivity == activity
}

func stuckLeave(loop *runLoop, semantic string, analysis Analysis) chosenAction {
	if loop.stuckBackSent != semantic {
		loop.stuckBackSent = semantic
		if back, ok := visibleBackControl(analysis.Actions); ok {
			return chosenAction{action: back, signal: loopNext}
		}
		return chosenAction{action: Action{Type: "back", ID: "back"}, signal: loopNext}
	}
	if loop.escalationCoolState == semantic && time.Now().Before(loop.escalationCooldownUntil) {
		return chosenAction{signal: loopContinue}
	}
	loop.escalationCoolState = semantic
	loop.escalationCooldownUntil = time.Now().Add(stallEscalationCooldown)
	loop.stuckRelaunch = true
	return chosenAction{signal: loopRestart}
}
