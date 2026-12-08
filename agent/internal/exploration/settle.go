package exploration

import (
	"strings"
	"time"
)

const (
	minimumEmptyCapturesBeforeExhaustion = 3
	transitionSettleDuration             = 1500 * time.Millisecond
	initialAsyncSettleDuration           = 8 * time.Second
)

// The deadline belongs to a continuous loading episode. Animation or window
// token changes in the same Activity do not open a new wait budget.
type LoadingWaitEvent struct {
	Activity  string    `json:"activity"`
	StartedAt time.Time `json:"startedAt"`
	EndedAt   time.Time `json:"endedAt,omitzero"`
	Outcome   string    `json:"outcome"`
}

func (m *Manager) observeLoadingFocus(loop *runLoop, target, foreground, activity string, now time.Time) {
	if loop.loadingActivity == "" {
		return
	}
	if foreground != "" && foreground != target {
		m.endLoadingWait(loop, "external", now)
	} else if foreground == target && activity != "" && activity != loop.loadingActivity {
		m.endLoadingWait(loop, "activity_changed", now)
	}
}

func (m *Manager) loadingWaitRemaining(loop *runLoop, activity string, a Analysis, now time.Time) time.Duration {
	if activity == "" {
		return 0
	}
	loading := a.visibleProgressBar
	if loading {
		for _, action := range a.Actions {
			if action.Type != "back" && !isVisibleBackControl(action) && action.Policy != "visible_leaf_probe" {
				loading = false
				break
			}
		}
	}
	if !loading {
		m.endLoadingWait(loop, "ready", now)
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if loop.loadingActivity == "" {
		loop.exhaustedSemantic, loop.exhaustedSince = "", time.Time{}
		loop.loadingActivity = activity
		m.state.LoadingWaits = append(m.state.LoadingWaits, LoadingWaitEvent{Activity: activity, StartedAt: now, Outcome: "waiting"})
	}
	e := &m.state.LoadingWaits[len(m.state.LoadingWaits)-1]
	if e.Outcome != "waiting" {
		return 0
	}
	if remaining := e.StartedAt.Add(initialAsyncSettleDuration).Sub(now); remaining > 0 {
		return remaining
	}
	e.Outcome, e.EndedAt = "timeout", now
	return 0
}

func (m *Manager) endLoadingWait(loop *runLoop, outcome string, now time.Time) {
	if loop.loadingActivity == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	loop.loadingActivity = ""
	e := &m.state.LoadingWaits[len(m.state.LoadingWaits)-1]
	if e.Outcome == "waiting" {
		e.Outcome, e.EndedAt = outcome, now
	}
}

// armStartupHold starts another startup wait after a cold relaunch. The first
// eight seconds belong to the original session and do not cover the splash that
// comes back from force-stop.
func armStartupHold(loop *runLoop, now time.Time) {
	loop.resetStuckWindow()
	loop.initialSettleUntil = now.Add(initialAsyncSettleDuration)
	loop.startupGeneration = pageGeneration{}
	loop.startupReleased = false
	loop.emptyCaptures = 0
	loop.exhaustedSemantic = ""
	loop.exhaustedCaptures = 0
	loop.resetEscape()
	loop.revisitedEntry = nil
	loop.familyEntry = nil
	loop.visibleExitEntry = nil
}

func isAsyncStartupActivity(activity string) bool {
	name := activitySimpleName(activity)
	if strings.Contains(name, "launcher") {
		return false
	}
	return containsFragment(name, "splash", "startup", "launch", "loading", "routing")
}

// pageGeneration is the activity and the focused window token.
type pageGeneration struct {
	activity      string
	windowVersion string
}

// settleReady reports whether ordinary graph construction may proceed. The
// deadline remains the upper bound. A new activity proceeds immediately. A new
// window token proceeds only after the same token is seen twice, so one
// transient focus change does not enter the graph. An empty token waits.
func settleReady(now, until time.Time, baseline, previous, current pageGeneration) bool {
	if until.IsZero() || !now.Before(until) {
		return true
	}
	if baseline.activity != "" && current.activity != "" && baseline.activity != current.activity {
		return true
	}
	if baseline.windowVersion == "" || previous.windowVersion == "" || current.windowVersion == "" {
		return false
	}
	if previous.activity != current.activity || previous.windowVersion != current.windowVersion {
		return false
	}
	return baseline.windowVersion != current.windowVersion
}

// observeStartup keeps an empty startup page out of the graph until its
// activity changes or the startup deadline passes.
func observeStartup(now, until time.Time, activity string, baseline *pageGeneration, released *bool, current pageGeneration) bool {
	if released == nil || *released || !now.Before(until) || !isAsyncStartupActivity(activity) {
		return false
	}
	if baseline.activity == "" && baseline.windowVersion == "" {
		*baseline = current
		return true
	}
	if baseline.activity != "" && current.activity != "" && baseline.activity != current.activity {
		*released = true
		return false
	}
	return true
}

// deferEmptyPage is true while an empty hierarchy must not be stored. A released
// settle or startup hold still requires the usual run of empty captures.
func deferEmptyPage(holdStartup bool, now, settleUntil time.Time, baseline, previous, current pageGeneration, emptyCaptures int) bool {
	return holdStartup || !settleReady(now, settleUntil, baseline, previous, current) || emptyCaptures < minimumEmptyCapturesBeforeExhaustion
}
