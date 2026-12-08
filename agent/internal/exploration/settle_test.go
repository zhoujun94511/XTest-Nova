package exploration

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestBusinessLoadingWaitEndsOnWorkAndHasOneDeadline(t *testing.T) {
	const progress = `<node class="android.widget.ProgressBar" package="example" visible-to-user="true" bounds="[1,1][30,30]"/>`
	const button = `<node class="android.widget.Button" package="example" text="Inspect" clickable="true" visible-to-user="true" bounds="[40,40][80,80]"/>`
	parse := func(xml string) Analysis {
		t.Helper()
		a, err := Analyze("<hierarchy>"+xml+"</hierarchy>", "example", Rules{})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	const activity = "example/.Screen"
	at := time.Now().UTC()
	for _, tc := range []struct {
		name, xml string
		wait      bool
	}{
		{"empty spinner", progress, true},
		{"back and spinner", progress + strings.Replace(button, "Inspect", "Back", 1), true},
		{"ordinary work", progress + button, false},
		{"foreign spinner", strings.Replace(progress, `package="example"`, `package="other"`, 1), false},
		{"invisible spinner", strings.Replace(progress, `visible-to-user="true"`, `visible-to-user="false"`, 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(nil, nil, nil)
			a := parse(tc.xml)
			if got := m.loadingWaitRemaining(&runLoop{}, activity, a, at); (got > 0) != tc.wait {
				t.Fatalf("wait=%v actions=%+v", got, a.Actions)
			}
		})
	}
	m := New(nil, nil, nil)
	loop := &runLoop{}
	spinner := parse(progress)
	spinner.Actions = []Action{{Type: "tap", Policy: "visible_leaf_probe"}}
	if got := m.loadingWaitRemaining(loop, activity, spinner, at); got != initialAsyncSettleDuration {
		t.Fatal(got)
	}
	m.observeLoadingFocus(loop, "example", "", "", at.Add(time.Second))
	spinner.Fingerprint = "next-animation-frame"
	if got := m.loadingWaitRemaining(loop, activity, spinner, at.Add(7*time.Second)); got != time.Second {
		t.Fatal("animated spinner restarted the wait", got)
	}
	for _, elapsed := range []time.Duration{8 * time.Second, 10 * time.Second} {
		if m.loadingWaitRemaining(loop, activity, spinner, at.Add(elapsed)) != 0 {
			t.Fatal("deadline failed to release ordinary recovery")
		}
	}
	if waits := m.State().LoadingWaits; len(waits) != 1 || waits[0].Outcome != "timeout" || waits[0].EndedAt.Sub(waits[0].StartedAt) != 8*time.Second {
		t.Fatal(waits)
	}
	m.loadingWaitRemaining(loop, activity, parse(progress+button), at.Add(12*time.Second))
	for _, tc := range []struct{ pkg, activity, outcome string }{
		{"example", "example/.Next", "activity_changed"}, {"external", "external/.Picker", "external"}, {"example", activity, "ready"},
	} {
		m.loadingWaitRemaining(loop, activity, spinner, at.Add(13*time.Second))
		m.observeLoadingFocus(loop, "example", tc.pkg, tc.activity, at.Add(14*time.Second))
		if tc.outcome == "ready" {
			m.loadingWaitRemaining(loop, activity, parse(progress+button), at.Add(14*time.Second))
		}
		waits := m.State().LoadingWaits
		if got := waits[len(waits)-1]; got.Outcome != tc.outcome || got.EndedAt.Sub(got.StartedAt) != time.Second {
			t.Fatal(got)
		}
	}
}

func TestExhaustionRecoveryCarriesObservedStart(t *testing.T) {
	m := New(nil, nil, nil)
	config := Config{Package: "example"}
	loop := &runLoop{pending: -1}
	const activity = "example/.Branch"
	a := Analysis{Fingerprint: "empty"}
	node := m.recordPageLocked(config, &a, activity, loop)
	start := time.Now().UTC()
	m.chooseActionLocked(config, node, a, activity, loop)
	first := loop.recoverySource.BlockedSince
	if first.Before(start) || first.After(time.Now()) {
		t.Fatal(first)
	}
	m.recordPageLocked(config, &a, activity, loop)
	m.chooseActionLocked(config, node, a, activity, loop)
	m.noteRecovery(loop.recoverySource, "escape_back", "", time.Now().UTC(), nil)
	if !m.State().RecoveryActions[0].BlockedSince.Equal(first) {
		t.Fatal("recovery lost the first exhausted observation")
	}
}

func TestSettleReleasesOnActivityOrWindowChange(t *testing.T) {
	now := time.Unix(100, 0)
	until := now.Add(transitionSettleDuration)
	baseline := pageGeneration{activity: "com.example/.Splash", windowVersion: "17"}
	same := pageGeneration{activity: "com.example/.Main", windowVersion: "17"}
	if settleReady(now, until, baseline, baseline, baseline) {
		t.Fatal("unchanged page ended the wait")
	}
	if !settleReady(now, until, baseline, baseline, same) {
		t.Fatal("activity change kept waiting")
	}
	changed := pageGeneration{activity: "com.example/.Splash", windowVersion: "18"}
	if settleReady(now, until, baseline, baseline, changed) {
		t.Fatal("first relayout ended the wait")
	}
	if !settleReady(now, until, baseline, changed, changed) {
		t.Fatal("repeated relayout kept waiting")
	}
	if !settleReady(until, until, baseline, baseline, baseline) {
		t.Fatal("deadline kept waiting")
	}
	if !settleReady(now, time.Time{}, baseline, baseline, baseline) {
		t.Fatal("inactive wait blocked the page")
	}
}

func TestStartupHoldIgnoresSingleRelayout(t *testing.T) {
	now := time.Unix(100, 0)
	until := now.Add(initialAsyncSettleDuration)
	var baseline pageGeneration
	released := false
	splash := pageGeneration{activity: "com.example/.SplashActivity", windowVersion: "4"}
	if !observeStartup(now, until, splash.activity, &baseline, &released, splash) || released {
		t.Fatal("first splash frame was not held")
	}
	if !observeStartup(now, until, splash.activity, &baseline, &released, splash) {
		t.Fatal("same splash window was released")
	}
	next := pageGeneration{activity: "com.example/.SplashActivity", windowVersion: "5"}
	if !observeStartup(now, until, next.activity, &baseline, &released, next) || released {
		t.Fatal("one splash relayout released the hold")
	}
	moved := pageGeneration{activity: "com.example/.OtherSplash", windowVersion: "5"}
	if observeStartup(now, until, moved.activity, &baseline, &released, moved) || !released {
		t.Fatal("a different startup activity stayed held")
	}
}

func TestColdRelaunchRearmsStartupHold(t *testing.T) {
	now := time.Unix(100, 0)
	loop := &runLoop{startupReleased: true, initialSettleUntil: now, startupGeneration: pageGeneration{activity: "com.example/.SplashActivity", windowVersion: "4"}, emptyCaptures: 3, exhaustedCaptures: 2, exhaustedSemantic: "old"}
	armStartupHold(loop, now)
	var baseline pageGeneration
	if !observeStartup(now, loop.initialSettleUntil, "com.example/.SplashActivity", &baseline, &loop.startupReleased, pageGeneration{activity: "com.example/.SplashActivity", windowVersion: "9"}) || loop.startupReleased {
		t.Fatal("relaunch did not hold the new splash")
	}
	if loop.emptyCaptures != 0 || loop.exhaustedCaptures != 0 || loop.exhaustedSemantic != "" {
		t.Fatal("relaunch kept the previous empty-page exhaustion")
	}
}

type tokenFocusDevice struct {
	fakeDevice
	token     string
	nextToken string
}

func (d *tokenFocusDevice) ForegroundFocus(context.Context) (string, string, error) {
	return "com.example/com.example.MainActivity", d.token, nil
}

func (d *tokenFocusDevice) Hierarchy(context.Context) (string, error) {
	d.token = d.nextToken
	return pageA, nil
}

func TestCaptureAndInputCheckWindowReplacement(t *testing.T) {
	device := &tokenFocusDevice{token: "A", nextToken: "B"}
	manager := New(device, device, device)
	ctx := context.Background()
	if _, _, _, _, err := manager.capture(ctx); !errors.Is(err, errUnstableCapture) {
		t.Fatalf("window changed mid-capture: %v", err)
	}
	_, activity, token, _, err := manager.capture(ctx)
	if err != nil || token != "B" {
		t.Fatalf("stable capture token=%q err=%v", token, err)
	}
	config := Config{Package: "com.example"}
	if _, err := manager.validateDispatch(ctx, config, activity, token, "fp", nil, childDispatchNone); err != nil {
		t.Fatal(err)
	}
	device.token = "C"
	if _, err := manager.validateDispatch(ctx, config, activity, token, "fp", nil, childDispatchNone); err == nil {
		t.Fatal("input accepted for replaced window")
	}
	if _, err := manager.validateSpecialObservation(ctx, config, SpecialEvent{Foreground: "com.example"}, activity, token, false, nil); err == nil {
		t.Fatal("special input accepted for replaced window")
	}
	device.token = ""
	if _, err := manager.validateDispatch(ctx, config, activity, "", "fp", nil, childDispatchNone); err != nil {
		t.Fatal("missing tokens broke legacy foreground provider", err)
	}
}

func TestEmptyPageStillNeedsRepeatedCapturesAfterRelease(t *testing.T) {
	now := time.Unix(100, 0)
	current := pageGeneration{activity: "com.example/.Main", windowVersion: "8"}
	baseline := pageGeneration{activity: "com.example/.Splash", windowVersion: "4"}
	if !deferEmptyPage(false, now, now.Add(transitionSettleDuration), baseline, baseline, current, 1) {
		t.Fatal("a single empty capture was accepted")
	}
	if deferEmptyPage(false, now, now.Add(transitionSettleDuration), baseline, baseline, current, minimumEmptyCapturesBeforeExhaustion) {
		t.Fatal("confirmed empty page stayed deferred")
	}
}
