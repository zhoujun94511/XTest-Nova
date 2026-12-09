package exploration

import (
	"context"
	"testing"
	"time"
)

func TestStuckStateLeavesByBackThenColdStart(t *testing.T) {
	loop := &runLoop{}
	noteSemanticProgress(loop, "same", "com.example/.MainActivity", false)
	if pageIsStuck(loop, "com.example/.MainActivity", "same") {
		t.Fatal("one unchanged action was already stuck")
	}
	noteSemanticProgress(loop, "same", "com.example/.MainActivity", false)
	if !pageIsStuck(loop, "com.example/.MainActivity", "same") {
		t.Fatal("two unchanged actions did not stick")
	}
	noteSemanticProgress(loop, "next", "com.example/.MainActivity", true)
	if pageIsStuck(loop, "com.example/.MainActivity", "same") || loop.stuckReady {
		t.Fatal("a new semantic state stayed stuck")
	}

	manager := New(nil, nil, nil)
	now := time.Now().UTC()
	manager.state.Running = true
	manager.state.StartedAt = &now
	activity := "com.example/.MainActivity"
	covered := &runLoop{stuckReady: true, stuckActivity: activity, stuckSemantic: "page"}
	play := Analysis{Fingerprint: "page", Actions: []Action{{ID: "play", Type: "tap", Text: "Play"}}}
	choice := manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "page", analysis: play, tried: map[string]bool{}, actionAttempts: map[string]int{}}, play, activity, covered)
	if choice.signal != loopNext || choice.action.ID != "play" {
		t.Fatalf("stuck page skipped an untried control: %+v signal=%v", choice.action, choice.signal)
	}

	stuck := &runLoop{stuckReady: true, stuckActivity: activity, stuckSemantic: "gate"}
	empty := Analysis{Fingerprint: "gate"}
	node := &graphNode{semantic: "gate", analysis: empty, tried: map[string]bool{}, actionAttempts: map[string]int{}}
	choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1}, node, empty, activity, stuck)
	if choice.signal != loopNext || choice.action.Type != "back" {
		t.Fatalf("stuck page did not back out: %+v signal=%v", choice.action, choice.signal)
	}
	choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1}, node, empty, activity, stuck)
	if choice.signal != loopRestart || !stuck.stuckRelaunch {
		t.Fatalf("stuck page did not cold-start: signal=%v relaunch=%v", choice.signal, stuck.stuckRelaunch)
	}
	choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1}, node, empty, activity, stuck)
	if choice.signal != loopContinue || manager.state.StopReason != "" {
		t.Fatalf("stuck cold start ignored its cooldown: signal=%v reason=%s", choice.signal, manager.state.StopReason)
	}
}

func TestUnrevealingSwipeDoesNotTreatPixelsAsProgress(t *testing.T) {
	none := 0
	revealed := 1
	changed := true
	swipe := Action{Type: "swipe"}
	if sceneProgressed("same", "same", true, swipe, &ScrollEvidence{NewlyVisibleCandidates: &none}) {
		t.Fatal("pixels on an unrevealing swipe counted as a new scene")
	}
	if !sceneProgressed("same", "same", true, swipe, &ScrollEvidence{NewlyVisibleCandidates: &revealed}) {
		t.Fatal("a swipe that revealed controls was ignored")
	}
	if !sceneProgressed("same", "same", false, swipe, &ScrollEvidence{ValueChanged: &changed}) {
		t.Fatal("a swipe that changed the scrolled value was ignored")
	}
	if !sceneProgressed("same", "next", true, swipe, &ScrollEvidence{NewlyVisibleCandidates: &none}) {
		t.Fatal("a semantic change was discarded")
	}
	if !sceneProgressed("same", "same", true, Action{Type: "tap"}, nil) {
		t.Fatal("a visual transition from an ordinary tap was ignored")
	}
	if sceneProgressed("same", "same", true, Action{Type: "tap", Policy: "blackbox_grid_fallback"}, nil) {
		t.Fatal("a blackbox fallback pixel change counted as a new scene")
	}

	const activity = "com.example/.MainActivity"
	loop := &runLoop{}
	quiet := &ScrollEvidence{NewlyVisibleCandidates: &none}
	noteSemanticProgress(loop, "same", activity, sceneProgressed("same", "same", true, swipe, quiet))
	noteSemanticProgress(loop, "same", activity, sceneProgressed("same", "same", true, swipe, quiet))
	if !pageIsStuck(loop, activity, "same") {
		t.Fatal("two unrevealing swipes left the scene in place")
	}
}

func TestStuckNeedsConsecutiveActionsInOneVisit(t *testing.T) {
	const activity = "com.example/.MainActivity"
	m := New(nil, nil, nil)
	loop := &runLoop{pending: -1}
	page := Analysis{Fingerprint: "page", Actions: []Action{{ID: "open", Type: "tap"}}}
	other := Analysis{Fingerprint: "other", Actions: []Action{{ID: "edit", Type: "input"}}}
	config := Config{Package: "com.example"}
	record := func(source string, destination *Analysis) {
		t.Helper()
		if source != "" {
			m.steps = append(m.steps, Step{Number: len(m.steps) + 1, From: source, Action: Action{Type: "tap", ID: "open"}})
			loop.pending = len(m.steps) - 1
		}
		m.recordPageLocked(config, destination, activity, loop)
	}
	record("", &page)
	record("page", &page)
	record("page", &other)
	record("other", &page)
	record("page", &page)
	if loop.noProgress != 1 || loop.stuckReady {
		t.Fatal("revisiting a page inherited the previous visit's no-op")
	}
	record("page", &page)
	if !pageIsStuck(loop, activity, semanticStateKey(page, activity)) ||
		pageIsStuck(loop, activity, semanticStateKey(other, activity)) || !pageIsStuck(loop, activity, "") {
		t.Fatal("a confirmed stall did not respect page identity or the activity fallback")
	}
	record("", &other)
	record("", &page)
	if loop.noProgress != 0 || loop.stuckReady {
		t.Fatal("a passive page transition retained the stall")
	}
}

func TestRecoveryBreaksStuckWindow(t *testing.T) {
	const activity = "com.example/.Screen"
	for _, boundary := range []string{"external", "relaunch"} {
		t.Run(boundary, func(t *testing.T) {
			loop := &runLoop{}
			loop.observeRecoveryFocus("com.example", activity)
			noteSemanticProgress(loop, "A", activity, false)
			noteSemanticProgress(loop, "A", activity, false)
			loop.stuckBackSent = "A"
			if boundary == "external" {
				loop.observeRecoveryFocus("external.example", "")
				loop.observeRecoveryFocus("com.example", activity)
			} else {
				armStartupHold(loop, time.Now())
			}
			noteSemanticProgress(loop, "A", activity, false)
			if loop.stuckReady || loop.stuckBackSent != "" || loop.noProgress != 1 {
				t.Fatalf("%s left stale stall or sent-back evidence", boundary)
			}
		})
	}
}

func TestStuckOnboardingReturnsToOrdinaryExploration(t *testing.T) {
	manager := New(nil, nil, nil)
	now := time.Now().UTC()
	manager.state.Running = true
	manager.state.StartedAt = &now
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.TextView" text="Skip" bounds="[900,40][1040,140]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.TextView" text="Welcome" bounds="[100,500][900,700]" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" text="Continue" bounds="[400,2100][680,2200]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	special, found, err := inspectSpecialActivity(hierarchy, "com.example", "com.example", "com.example/.MainActivity", policy)
	if err != nil || !found || special.Kind != "onboarding" {
		t.Fatalf("missing onboarding scene: %+v, %v", special, err)
	}
	loop := &runLoop{specialAttempts: map[string]int{"onboarding|" + special.Fingerprint: policy.MaxAttempts}}
	signal := manager.handleSpecialScene(context.Background(), Config{Package: "com.example", DurationSeconds: 60, SpecialHandling: policy}, loop, "com.example", "com.example/.MainActivity", "", hierarchy)
	if signal != loopNext || manager.state.StopReason != "" || !loop.stuckReady || loop.stuckOnboardingScene != special.Fingerprint {
		t.Fatalf("signal=%v reason=%s", signal, manager.state.StopReason)
	}
	loop.observeStuckPage("com.example/.MainActivity", "ordinary-fingerprint")
	if !pageIsStuck(loop, "com.example/.MainActivity", "ordinary-fingerprint") || pageIsStuck(loop, "com.example/.MainActivity", "another-fingerprint") {
		t.Fatal("onboarding exhaustion escaped its semantic page")
	}
}
