package exploration

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

// Link a successful BACK from the exhausted entry to the next observed
// foreground, then to the return to that same entry. Inputs or other
// recovery commands invalidate the link.
type entryBackRecovery struct {
	activity, semantic, externalActivity string
	attempt, events                      int
	resumed                              bool
}

func (m *Manager) recoverOffTarget(ctx context.Context, config Config, loop *runLoop, foreground, activity, windowVersion string) loopSignal {
	source := recoverySource{Foreground: foreground, Activity: activity, Reason: "off_target"}
	if foreground == "" {
		return waitInterval(ctx, config.IntervalMillis)
	}
	if foreground != config.Package && time.Now().Before(loop.settleUntil) && (isTransientController(foreground) || foreground == loop.settleForeground) {
		return waitInterval(ctx, config.IntervalMillis)
	}
	// An advertising SDK can hand focus to an external review/install surface
	// and then reopen the same ad Activity after every BACK or launcher resume.
	// Count the whole interruption across those package changes. The per-surface
	// counter below cannot detect this cycle because it is cleared whenever the
	// target briefly regains focus.
	if foreground == config.Package && isKnownAdActivity(activity) && loop.adRecoveryCycleKey == "" {
		loop.adRecoveryCycleKey = foreground + "|" + activity
	}
	if loop.adRecoveryCycleKey != "" && (foreground != config.Package || isKnownAdActivity(activity)) &&
		!isHomeSurface(foreground, activity) {
		if m.noteAdRecoveryAttempt(loop) {
			source.Reason = adRecoveryCycle
			loop.resetAdRecoveryCycle()
			_, err := m.relaunchTarget(ctx, config, source, adRecoveryCycle)
			if err != nil {
				m.finish("safety_stop", fmt.Sprintf("restart target after repeated ad recovery: %v", err))
				return loopStop
			}
			loop.pending = -1
			loop.pendingNoteBlocked = false
			loop.settleUntil = time.Now().Add(transitionSettleDuration)
			loop.settleGeneration = pageGeneration{activity: activity, windowVersion: windowVersion}
			loop.settleForeground = ""
			return loopContinue
		}
	}
	if foreground != config.Package && isHomeSurface(foreground, activity) {
		if time.Now().Before(loop.homeResumeAfter) {
			return waitInterval(ctx, config.IntervalMillis)
		}
		loop.homeResumeAfter = time.Now().Add(homeResumeCooldown)
		launchErr := m.resumeTarget(ctx, config.Package, source, "home_resume", false)
		if launchErr != nil {
			m.finish("safety_stop", fmt.Sprintf("resume target from the home screen: %v", launchErr))
			return loopStop
		}
		loop.pending = -1
		loop.pendingNoteBlocked = false
		loop.settleUntil = time.Now().Add(transitionSettleDuration)
		loop.settleGeneration = pageGeneration{activity: activity, windowVersion: windowVersion}
		loop.settleForeground = ""
		m.mu.Lock()
		m.state.Recoveries++
		m.mu.Unlock()
		return waitInterval(ctx, config.IntervalMillis)
	}
	pendingBacktrack := false
	if foreground != config.Package && loop.pending >= 0 {
		m.mu.Lock()
		pendingBacktrack = loop.pending < len(m.steps) && m.steps[loop.pending].Action.Backtrack
		m.mu.Unlock()
	}
	if pendingBacktrack {
		launchErr := m.resumeTarget(ctx, config.Package, source, "backtrack_resume", false)
		if launchErr != nil {
			m.finish("safety_stop", fmt.Sprintf("restore target after backtrack: %v", launchErr))
			return loopStop
		}
		loop.pending = -1
		loop.pendingNoteBlocked = false
		loop.emptyCaptures = 0
		loop.exhaustedSemantic = ""
		loop.exhaustedCaptures = 0
		loop.settleUntil = time.Now().Add(transitionSettleDuration)
		loop.settleGeneration = pageGeneration{activity: activity, windowVersion: windowVersion}
		loop.settleForeground = ""
		m.mu.Lock()
		m.state.Recoveries++
		m.mu.Unlock()
		return waitInterval(ctx, config.IntervalMillis)
	}
	if foreground != config.Package {
		const maxExternalRecoveries = 3
		// A HOME recovery is already in flight. Avoid issuing duplicate HOME
		// events while Android is still reporting the same system surface. The
		// marker is cleared after the target hierarchy is observed without the
		// system overlay. Foreground package alone is insufficient here.
		if loop.homeRecoveryPending && loop.homeRecoverySurface == foreground && time.Now().Before(loop.settleUntil) {
			return waitInterval(ctx, config.IntervalMillis)
		}
		if loop.externalAttempts[foreground] >= maxExternalRecoveries {
			if isSystemPicker(foreground) && loop.pickerPhase == "dismiss" {
				m.mu.Lock()
				signal := m.finishOrReobserveLocked(config, "system picker still owns the foreground after bounded return attempts")
				m.mu.Unlock()
				if signal == loopWaitFrontier && m.waitForFrontier(ctx, config) {
					return loopContinue
				}
				return loopStop
			}
			m.mu.Lock()
			elapsed := m.durationElapsedLocked(config)
			if elapsed {
				m.finishLocked("duration_elapsed", "")
			}
			m.mu.Unlock()
			if elapsed {
				return loopStop
			}
			cold, err := m.relaunchTarget(ctx, config, source, "external_attempt_limit")
			if err != nil {
				m.finish("safety_stop", fmt.Sprintf("restart target after leaving the package: %v", err))
				return loopStop
			}
			if !cold {
				return waitInterval(ctx, config.IntervalMillis)
			}
			clear(loop.externalAttempts)
			loop.homeRecoveryPending = false
			loop.homeRecoveryUsed = false
			loop.homeRecoveryTarget = ""
			loop.homeRecoverySurface = ""
			armStartupHold(loop, time.Now())
			loop.pending = -1
			loop.pendingNoteBlocked = false
			loop.emptyCaptures = 0
			loop.exhaustedSemantic = ""
			loop.exhaustedCaptures = 0
			loop.settleUntil = time.Now().Add(transitionSettleDuration)
			loop.settleGeneration = pageGeneration{activity: activity, windowVersion: windowVersion}
			loop.settleForeground = ""
			return waitInterval(ctx, config.IntervalMillis)
		}
		loop.externalAttempts[foreground]++
		m.mu.Lock()
		m.state.Recoveries++
		if loop.adActive {
			m.state.AdExternalRecoveries++
		}
		b := loop.entryBack
		fromEntry := b != nil && activity != "" && b.externalActivity == activity && b.attempt == loop.actionAttemptNumber &&
			b.events == len(m.state.RecoveryActions)+len(m.state.Relaunches)
		m.mu.Unlock()
		branch := "external_back_and_resume"
		if fromEntry {
			branch = "entry_back_resume"
		}
		useHome := !fromEntry && !loop.homeRecoveryUsed && isSystemRecoverySurface(foreground, activity) && loop.externalAttempts[foreground] > 1
		if useHome {
			loop.homeRecoveryPending = true
			loop.homeRecoveryUsed = true
			loop.homeRecoveryTarget = config.Package
			loop.homeRecoverySurface = foreground
			branch = "system_home_resume"
		}
		var launchErr error
		if useHome {
			launchErr = m.resumeTargetFromHome(ctx, config.Package, source, branch)
		} else {
			launchErr = m.resumeTarget(ctx, config.Package, source, branch, !fromEntry)
		}
		if launchErr != nil {
			m.finish("safety_stop", fmt.Sprintf("restore target from external package %s: %v", foreground, launchErr))
			return loopStop
		}
		if fromEntry {
			b.resumed = true
			b.events++
		}
		if !useHome {
			loop.pending = -1
			loop.pendingNoteBlocked = false
			loop.emptyCaptures = 0
			loop.exhaustedSemantic = ""
			loop.exhaustedCaptures = 0
		}
		loop.settleUntil = time.Now().Add(transitionSettleDuration)
		loop.settleGeneration = pageGeneration{activity: activity, windowVersion: windowVersion}
		loop.settleForeground = ""
		return waitInterval(ctx, config.IntervalMillis)
	}
	return loopNext
}

func (m *Manager) resumeTarget(ctx context.Context, pkg string, source recoverySource, branch string, back bool) (err error) {
	started := time.Now().UTC()
	defer func() { m.noteRecovery(source, branch, "", started, err) }()
	if back {
		backCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err = m.runInput(backCtx, "input", "keyevent", "BACK")
		cancel()
		if err != nil {
			return err
		}
	}
	launchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err = m.runInput(launchCtx, "sh", "/system/bin/monkey", "-p", pkg, "-c", "android.intent.category.LAUNCHER", "1")
	return err
}

func (m *Manager) resumeTargetFromHome(ctx context.Context, pkg string, source recoverySource, branch string) (err error) {
	started := time.Now().UTC()
	defer func() { m.noteRecovery(source, branch, "", started, err) }()
	homeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	_, err = m.runInput(homeCtx, "input", "keyevent", "HOME")
	cancel()
	if err != nil {
		return err
	}
	launchCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err = m.runInput(launchCtx, "sh", "/system/bin/monkey", "-p", pkg, "-c", "android.intent.category.LAUNCHER", "1")
	return err
}

func (m *Manager) runRestart(ctx context.Context, config Config, loop *runLoop, activity string, generation pageGeneration) error {
	m.settleSpecial(config, loop, "interrupted", "", "", "", "")
	m.mu.Lock()
	recoveryCount := len(m.state.RecoveryActions)
	m.mu.Unlock()
	cold, err := m.restartExhaustedTarget(ctx, config, loop, activity)
	m.mu.Lock()
	if cold || len(m.state.RecoveryActions) > recoveryCount {
		loop.entryBack = nil
		if !cold && len(m.state.RecoveryActions) == recoveryCount+1 {
			ev := m.state.RecoveryActions[recoveryCount]
			if ev.Branch == "shell_back" && ev.Status == "executed" && ev.Reason == "frontier_exhausted" &&
				ev.Foreground == config.Package && ev.Activity == activity && ev.Semantic != "" {
				loop.entryBack = &entryBackRecovery{activity: activity, semantic: ev.Semantic, attempt: loop.actionAttemptNumber,
					events: len(m.state.RecoveryActions) + len(m.state.Relaunches)}
			}
		}
		if v := loop.familyEntry; v != nil {
			// An exhausted child's first BACK can close a direct entry without
			// producing another graph step. Keep it only until we see where it landed.
			loop.familyEntry = nil
			if !cold && !loop.pendingNoteBlocked && !loop.familyObservationGap && v.entryRecoveries == recoveryCount && loop.pending < 0 && len(m.steps) == v.entryStep+1 &&
				len(m.state.RecoveryActions) == recoveryCount+1 {
				e := m.state.RecoveryActions[recoveryCount]
				if e.Branch == "escape_back" && e.Status == "executed" && e.Reason == "frontier_exhausted" &&
					e.Semantic == v.destination && e.Activity == v.destinationActivity {
					v.escapeBack = recoveryCount + 1
					loop.familyEntry = v
				}
			}
		}
		m.interruptPendingReplayLocked(loop)
		loop.pendingNoteBlocked = true
	}
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if cold {
		// Replacing the target task breaks the pending UI transition.
		m.endLoadingWait(loop, "relaunch", time.Now().UTC())
		loop.pending, loop.pendingNoteBlocked = -1, false
		clear(loop.specialAttempts)
		loop.resetOnboarding()
		if loop.adActive {
			m.mu.Lock()
			m.state.AdWaitMillis += time.Since(loop.adStartedAt).Milliseconds()
			m.mu.Unlock()
		}
		loop.adActive = false
		loop.adEncounterSequence++
		loop.resetAdRecoveryCycle()
		armStartupHold(loop, time.Now())
	}
	loop.settleUntil = time.Now().Add(transitionSettleDuration)
	loop.settleGeneration = generation
	loop.settleForeground = ""
	return nil
}

const maxStuckEscapeAttempts = 4
const shellRelaunchCooldown = 30 * time.Second
const homeResumeCooldown = 8 * time.Second

const (
	escapeLeftToRight = 1
	escapeRightToLeft = 2
	escapeTopToBottom = 3
)

func (loop *runLoop) resetEscape() {
	loop.escapeActivity = ""
	loop.escapePage = ""
	loop.escapeAttempts = 0
}

func (loop *runLoop) resetOnboarding() {
	loop.onboardingEntryButton = ""
	loop.onboardingPrompt = ""
	loop.onboardingActive = false
	loop.onboardingRule = ""
	loop.numericPicker = false
	loop.onboardingActivity = ""
	loop.onboardingWaitUntil = time.Time{}
}

func (loop *runLoop) observeRecoveryFocus(foreground, activity string) {
	// Keep the raw capture for event attribution. Compare only confirmed focus
	// values so a gap in system focus reporting does not end a recovery.
	loop.recoverySource = recoverySource{Foreground: foreground, Activity: activity}
	if b := loop.entryBack; b != nil {
		resolved := foreground != "" && strings.HasPrefix(activity, foreground+"/")
		switch {
		case b.attempt != loop.actionAttemptNumber || !resolved:
			loop.entryBack = nil
		case b.resumed && activity == b.activity:
			b.externalActivity = ""
		case b.resumed && activity == b.externalActivity:
			// Launch command succeeded but the same external activity is still visible.
		case !b.resumed && loop.lastFocusActivity == b.activity && loop.lastFocusPackage != foreground &&
			!isTransientController(foreground) && !isHomeSurface(foreground, activity):
			b.externalActivity = activity
		default:
			loop.entryBack = nil
		}
	}
	packageChanged := foreground != "" && loop.lastFocusPackage != "" && foreground != loop.lastFocusPackage
	activityChanged := activity != "" && loop.lastFocusActivity != "" && activity != loop.lastFocusActivity
	if foreground == "" || activity == "" || packageChanged {
		loop.familyObservationGap = true
		loop.activityVisit = nil
	}
	if v := loop.activityVisit; v != nil && activityChanged && (loop.pending < 0 || loop.lastFocusActivity != v.child) {
		loop.activityVisit = nil
	}
	if v := loop.familyEntry; v != nil && v.escapeBack > 0 && (packageChanged ||
		activity != "" && activity != v.destinationActivity && activity != v.key[0]) {
		loop.familyEntry = nil
	}
	if packageChanged || activityChanged {
		loop.exhaustedSemantic, loop.exhaustedSince = "", time.Time{}
		if packageChanged {
			loop.visibleExitEntry = nil
		}
		loop.resetOnboarding()
		loop.resetStuckWindow()
		if packageChanged && loop.escapeAttempts == 1 && loop.escapeActivity != "" && loop.escapeActivity == loop.lastFocusActivity && isHomeSurface(foreground, activity) {
			if loop.backToHomePages == nil {
				loop.backToHomePages = make(map[[2]string]bool)
			}
			loop.backToHomePages[[2]string{loop.escapeActivity, loop.escapePage}] = true
		}
		loop.revisitedEntry = nil
		loop.resetEscape()
	}
	if foreground != "" {
		loop.lastFocusPackage = foreground
	}
	if activity != "" || packageChanged {
		loop.lastFocusActivity = activity
	}
}

// confirmHomeRecoveryFocus retires a system-surface recovery only after the
// analyzed hierarchy confirms that no active or focused external system window
// is covering the target. Foreground package alone is insufficient because
// Android can continue reporting the target activity under a notification shade.
func (loop *runLoop) confirmHomeRecoveryFocus(foreground, target string) {
	if !loop.homeRecoveryPending || foreground != target {
		return
	}
	delete(loop.externalAttempts, loop.homeRecoverySurface)
	loop.homeRecoveryPending = false
	loop.homeRecoveryUsed = false
	loop.homeRecoveryTarget = ""
	loop.homeRecoverySurface = ""
	loop.pending = -1
	loop.pendingNoteBlocked = false
	loop.emptyCaptures = 0
	loop.exhaustedSemantic = ""
	loop.exhaustedCaptures = 0
}

func (m *Manager) restartExhaustedTarget(ctx context.Context, config Config, loop *runLoop, activity string) (bool, error) {
	source := loop.recoverySource
	if source.Reason == "" {
		source.Reason = "frontier_exhausted"
	}
	source.Activity = activity
	if source.Reason == timedAdCold || source.Reason == adRecoveryCycle {
		return m.relaunchTarget(ctx, config, source, source.Reason)
	}
	if loop.launcherProbePending {
		loop.launcherProbePending = false
		loop.resetEscape()
		return m.relaunchTarget(ctx, config, source, frontierLauncherProbe)
	}
	if goal := loop.frontierLauncherGoal; goal != nil {
		loop.frontierLauncherGoal = nil
		source.TargetSemantic, source.TargetActionID = goal.TargetSemantic, goal.TargetActionID
		if loop.frontierColdPending {
			loop.frontierColdPending = false
			loop.resetEscape()
			return m.relaunchTarget(ctx, config, source, frontierColdLaunch)
		}
		err := m.launchRecoveryEntry(ctx, Config{Package: config.Package}, source, "frontier_launcher")
		if err == nil {
			m.mu.Lock()
			m.state.Recoveries++
			m.mu.Unlock()
			loop.resetEscape()
			loop.resetStuckWindow()
			armStartupHold(loop, time.Now())
		}
		return false, err
	}
	if activity != "" && activity == loop.pickerExitActivity {
		source.Reason = "picker_prerequisite_unavailable"
		source.BlockedSince = time.Time{}
		loop.pickerExitAttempts++
		switch loop.pickerExitAttempts {
		case 1:
			return false, m.pressBack(ctx, source, "picker_source_back")
		case 2:
			// Reopen the launcher activity and unwind the blocked child stack
			// without force-stopping the application process.
			return false, m.launchRecoveryEntry(ctx, Config{Package: config.Package}, source, "picker_source_launcher")
		}
	}
	if loop.stuckRelaunch {
		loop.stuckRelaunch = false
		loop.resetEscape()
		return m.relaunchTarget(ctx, config, source, "stuck_after_back")
	}
	// Special-scene budgets already account for changing text and animations
	// within an encounter. Keep those recoveries together by scene kind.
	page := firstNonEmpty(source.Semantic, source.Reason)
	if loop.escapeActivity != activity || loop.escapePage != page {
		loop.resetEscape()
		loop.escapeActivity, loop.escapePage = activity, page
	}
	// Avoid repeated edge gestures at a verified entry or where the first
	// escape BACK has already returned this session to the Android launcher.
	if !loop.allowColdStart && m.isEntryRecovery(ctx, config.Package, activity, page, loop) {
		// The dialog is still this activity, so the four-gesture ladder is not
		// used: those edge swipes leave the app. One BACK, and if the same
		// activity is still exhausted, force-stop and relaunch. The next kill
		// waits out the clock so a shell does not bounce.
		if time.Now().Before(loop.ladderCooldownUntil) {
			return false, nil
		}
		if loop.escapeAttempts == 0 {
			loop.escapeAttempts = 1
			return false, m.pressBack(ctx, source, "shell_back")
		}
		loop.resetEscape()
		loop.ladderCooldownUntil = time.Now().Add(shellRelaunchCooldown)
		return m.relaunchTarget(ctx, config, source, "shell_after_back")
	}
	if loop.escapeAttempts >= maxStuckEscapeAttempts {
		loop.resetEscape()
		return m.relaunchTarget(ctx, config, source, "escape_ladder_exhausted")
	}
	if isKnownAdActivity(activity) {
		if loop.adRecoveryCycleKey == "" {
			loop.adRecoveryCycleKey = config.Package + "|" + activity
		}
		if m.noteAdRecoveryAttempt(loop) {
			source.Reason = adRecoveryCycle
			loop.resetAdRecoveryCycle()
			return m.relaunchTarget(ctx, config, source, adRecoveryCycle)
		}
	}
	loop.escapeAttempts++
	switch loop.escapeAttempts {
	case 1:
		return false, m.pressBack(ctx, source, "escape_back")
	case 2:
		return false, m.swipeEscape(ctx, loop, source, escapeLeftToRight)
	case 3:
		return false, m.swipeEscape(ctx, loop, source, escapeRightToLeft)
	default:
		return false, m.swipeEscape(ctx, loop, source, escapeTopToBottom)
	}
}

const maxAdRecoveryCycleAttempts = 8
const adRecoveryCycle = "ad_recovery_cycle"

func (loop *runLoop) resetAdRecoveryCycle() {
	loop.adRecoveryCycleKey = ""
	loop.adRecoveryCycleAttempts = 0
	loop.adHomeAttempted = false
}

func (m *Manager) noteAdRecoveryAttempt(loop *runLoop) bool {
	loop.adRecoveryCycleAttempts++
	m.mu.Lock()
	m.state.AdRecoveryAttempts++
	m.mu.Unlock()
	return loop.adRecoveryCycleAttempts >= maxAdRecoveryCycleAttempts
}

// Resolve and reopen the public target entry under the applicable Activity policy.
func (m *Manager) launchRecoveryEntry(ctx context.Context, config Config, source recoverySource, branch string) error {
	started := time.Now().UTC()
	command, cancel := context.WithTimeout(ctx, relaunchCommandTimeout)
	err := m.startTargetLauncher(command, config, false)
	cancel()
	m.noteRecovery(source, branch, "", started, err)
	return err
}

func (m *Manager) reopenTargetLauncher(ctx context.Context, pkg string) error {
	return m.startTargetLauncher(ctx, Config{Package: pkg}, false)
}

func (m *Manager) startTargetLauncher(ctx context.Context, config Config, newTask bool) error {
	component, err := m.allowedLauncher(ctx, config)
	if err != nil {
		return err
	}
	return m.launchComponent(ctx, component, newTask)
}

func (m *Manager) allowedLauncher(ctx context.Context, config Config) (string, error) {
	component, err := m.resolveTargetLauncher(ctx, config.Package)
	if err == nil && !activityAllowed(config, component) {
		err = fmt.Errorf("launcher activity excluded: %s", component)
	}
	return component, err
}

func (m *Manager) launchComponent(ctx context.Context, component string, newTask bool) error {
	args := []string{"start"}
	if newTask {
		// Intent.FLAG_ACTIVITY_NEW_TASK | Intent.FLAG_ACTIVITY_CLEAR_TASK.
		args = append(args, "-f", "0x10008000")
	} else {
		args = append(args, "--activity-clear-top")
	}
	out, err := m.runInput(ctx, "am", append(args, "-a", "android.intent.action.MAIN", "-c", "android.intent.category.LAUNCHER", "-n", component)...)
	if err == nil && strings.Contains(out, "Error:") {
		return fmt.Errorf("reopen target launcher: %s", out)
	}
	return err
}

func (m *Manager) resolveTargetLauncher(ctx context.Context, pkg string) (string, error) {
	resolved, err := m.executor.Run(ctx, "cmd", "package", "resolve-activity", "--brief", "-a", "android.intent.action.MAIN", "-c", "android.intent.category.LAUNCHER", "-p", pkg)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Fields(resolved) {
		host, class, ok := strings.Cut(line, "/")
		if !ok || host != pkg || class == "" || strings.Contains(class, "/") {
			continue
		}
		return line, nil
	}
	return "", fmt.Errorf("no launcher activity resolved for %s", pkg)
}

func (m *Manager) swipeEscape(ctx context.Context, loop *runLoop, source recoverySource, direction int) error {
	width, height := loop.screenWidth, loop.screenHeight
	if width <= 0 || height <= 0 {
		output, err := m.executor.Run(ctx, "wm", "size")
		if err == nil {
			width, height, _ = screenSize(output)
		}
		if width <= 0 || height <= 0 {
			width, height = 1080, 2400
		}
		loop.screenWidth, loop.screenHeight = width, height
	}
	x, y, endX, endY := escapeSwipe(width, height, direction)
	commandCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if onPage(ctx).blocks(Action{Type: "swipe", X: x, Y: y, EndX: endX, EndY: endY}) {
		return m.pressBack(ctx, source, "excluded_swipe_back")
	}
	started := time.Now().UTC()
	_, err := m.runInput(commandCtx, "input", "swipe", strconv.Itoa(x), strconv.Itoa(y), strconv.Itoa(endX), strconv.Itoa(endY), "350")
	branches := [...]string{escapeLeftToRight: "escape_swipe_right", escapeRightToLeft: "escape_swipe_left", escapeTopToBottom: "escape_swipe_down"}
	m.noteRecovery(source, branches[direction], "", started, err)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.state.Recoveries++
	m.mu.Unlock()
	return nil
}

// escapeSwipe follows gesture navigation: back starts at the left or right
// edge and moves inward. A downward swipe stays below the status bar and above
// the bottom home zone, so it can dismiss a sheet without opening notifications
// or sending the app to the background.
func escapeSwipe(width, height, direction int) (x, y, endX, endY int) {
	inset := 8
	if inset*4 >= width {
		inset = 1
	}
	midY := height / 2
	switch direction {
	case escapeRightToLeft:
		return width - inset, midY, width * 2 / 3, midY
	case escapeTopToBottom:
		return width / 2, height * 15 / 100, width / 2, height * 55 / 100
	default:
		return inset, midY, width / 3, midY
	}
}

func isHomePackage(name string) bool {
	return isHomeSurface(name, "")
}

func isHomeSurface(foreground, activity string) bool {
	name := activitySimpleName(activity)
	if strings.HasSuffix(name, "activitylauncher") {
		return false
	}
	if homePackage(foreground) {
		return true
	}
	if _, ok := activeLexicon().homeActivitySet[name]; ok {
		return true
	}
	return launcherSegment(name)
}

func homePackage(name string) bool {
	value := strings.ToLower(strings.TrimSpace(name))
	if value == "" {
		return false
	}
	if strings.HasSuffix(value, ".home") {
		return true
	}
	segment := value
	if cut := strings.LastIndex(value, "."); cut >= 0 {
		segment = value[cut+1:]
	}
	return launcherSegment(segment)
}

func launcherSegment(segment string) bool {
	index := strings.LastIndex(segment, "launcher")
	if index < 0 {
		return false
	}
	for _, char := range segment[index+len("launcher"):] {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}

var handoffActivitySuffixes = []string{"shareactivity", "sharesheetactivity", "chooseractivity", "resolveractivity", "sendintentactivity"}

func isHandoffSurface(foreground, activity, hierarchy string) bool {
	name := activitySimpleName(activity)
	if (foreground == "android" || foreground == "com.android.intentresolver" || foreground == "com.google.android.intentresolver") &&
		(name == "chooseractivity" || name == "resolveractivity") {
		return true
	}
	handoffClass := false
	for _, suffix := range handoffActivitySuffixes {
		if strings.HasSuffix(name, suffix) {
			handoffClass = true
			break
		}
	}
	if !handoffClass {
		return false
	}
	nodes, _ := visibleSpecialNodes(hierarchy)
	for _, node := range nodes {
		if node.Package != foreground {
			continue
		}
		for _, label := range []string{node.Text, node.Description} {
			if _, ok := activeLexicon().handoffSet[normalizeSpecial(label)]; ok {
				return true
			}
		}
	}
	return false
}

const surfaceCooldown = 60 * time.Second

type surfaceHold struct {
	until time.Time
}

// nextSurfaceRecovery leaves a handoff page once. The same page stays quiet
// for the cooldown, including if the app opens it again. Other controls on
// the page underneath remain available, and the cooldown does not relaunch.
func nextSurfaceRecovery(now, until time.Time) (string, time.Time) {
	if !until.IsZero() && now.Before(until) {
		return "wait", until
	}
	return "back", now.Add(surfaceCooldown)
}

func (m *Manager) isEntryRecovery(ctx context.Context, pkg, activity, page string, loop *runLoop) bool {
	if !strings.HasPrefix(activity, pkg+"/") || isKnownAdActivity(activity) {
		return false
	}
	if loop.backToHomePages[[2]string{activity, page}] {
		return true
	}
	if !loop.launcherLookupDone {
		probe, cancel := context.WithTimeout(ctx, time.Second)
		loop.launcherComponent, _ = m.resolveTargetLauncher(probe, pkg)
		cancel()
		loop.launcherLookupDone = true
	}
	// Foreground focus may expand a relative Android component class name.
	expand := func(component string) string {
		return strings.Replace(component, pkg+"/.", pkg+"/"+pkg+".", 1)
	}
	return expand(activity) == expand(loop.launcherComponent)
}

func isVisibleBackControl(action Action) bool {
	if action.Type != "tap" || action.Backtrack {
		return false
	}
	visibleBack := activeLexicon().visibleBackSet
	for _, label := range []string{action.Text, action.Description} {
		if label == "" {
			continue
		}
		if _, ok := visibleBack[normalizeSpecial(label)]; ok {
			return true
		}
	}
	return strings.TrimSpace(action.Text) == "" && strings.TrimSpace(action.Description) == "" && resourceEntry(action.ResourceID) == "back"
}

func visibleBackControl(actions []Action) (Action, bool) {
	for _, action := range actions {
		if isVisibleBackControl(action) {
			return action, true
		}
	}
	return Action{}, false
}

func (m *Manager) pressBack(ctx context.Context, source recoverySource, branch string) error {
	commandCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	started := time.Now().UTC()
	_, err := m.runInput(commandCtx, "input", "keyevent", "BACK")
	m.noteRecovery(source, branch, "", started, err)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.state.Recoveries++
	m.mu.Unlock()
	return nil
}

func (m *Manager) relaunchTarget(ctx context.Context, config Config, source recoverySource, branch string) (bool, error) {
	started := time.Now().UTC()
	m.mu.Lock()
	index, execute := m.beginRelaunchLocked(config, source, branch, started)
	m.mu.Unlock()
	if !execute {
		return false, nil
	}
	var err error
	optional := branch == frontierLauncherProbe
	if branch == frontierLauncherProbe {
		probeCtx, cancel := context.WithTimeout(ctx, relaunchCommandTimeout)
		err = m.startTargetLauncher(probeCtx, config, true)
		cancel()
	} else {
		var launcher string
		if branch == timedAdCold {
			resolveCtx, cancel := context.WithTimeout(ctx, relaunchCommandTimeout)
			launcher, err = m.allowedLauncher(resolveCtx, config)
			cancel()
			m.mu.Lock()
			budget := m.remainingBudgetLocked(config, time.Now())
			m.mu.Unlock()
			if err == nil && budget != nil && *budget < timedAdColdReserve.Milliseconds() {
				err = errAdColdBudget
			}
			optional = err != nil
		}
		if err == nil {
			err = m.coldLaunch(ctx, config.Package, launcher, started, source.Reason)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	event := &m.state.Relaunches[index]
	now := time.Now().UTC()
	if err != nil {
		event.Status, event.Error = "command_failed", err.Error()
		event.ObservedUntil = &now
		m.activeRelaunch = 0
		if err == errAdColdBudget {
			event.Status = "skipped_budget"
		}
		if optional {
			// An unavailable public entry exhausts this optional attempt.
			return false, ctx.Err()
		}
		return false, err
	}
	event.ExecutedAt = &now
	if windows := m.state.AdRecoveryWindows; branch != frontierLauncherProbe && len(windows) > 0 {
		w := &windows[len(windows)-1]
		if w.WorkAt.IsZero() && !started.Before(w.StartedAt) {
			w.RelaunchAt, w.RelaunchReason, w.RelaunchBranch = now, event.Reason, event.Branch
		}
	}
	m.state.Recoveries++
	return true, nil
}

func (m *Manager) coldLaunch(ctx context.Context, pkg, launcher string, started time.Time, reason string) error {
	stopCtx, cancel := context.WithTimeout(ctx, relaunchCommandTimeout)
	_, err := m.runInput(stopCtx, "am", "force-stop", pkg)
	cancel()
	if err == nil {
		if s, _ := ctx.Value(incidentSessionKey{}).(*incidentSession); s != nil {
			s.relaunches = append(s.relaunches, runner.RelaunchWindow{Start: started, End: time.Now().Add(2 * time.Second), Reason: reason})
		}
		launchCtx, cancelLaunch := context.WithTimeout(ctx, relaunchCommandTimeout)
		if launcher != "" {
			err = m.launchComponent(launchCtx, launcher, false)
		} else {
			_, err = m.runInput(launchCtx, "sh", "/system/bin/monkey", "-p", pkg, "-c", "android.intent.category.LAUNCHER", "1")
		}
		cancelLaunch()
	}
	return err
}
