package exploration

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOpaqueAdWaitAfterBackUsesOneEncounterDeadline(t *testing.T) {
	const pkg = "com.example"
	const activity = pkg + "/com.google.android.gms.ads.AdActivity"
	const frame = `<hierarchy><node package="com.example" bounds="[0,0][800,1200]">`
	const end = `</node></hierarchy>`
	const opaque = frame + end
	const closeReady = frame + `<node text="Close" clickable="true" bounds="[700,0][800,100]"/>` + end
	for _, ready := range []bool{true, false} {
		device := &stableActivityDevice{activity: activity, scriptedDevice: scriptedDevice{foreground: pkg}}
		m := New(device, device, device)
		cfg := Config{Package: pkg, RequestID: "opaque-ad"}
		if err := cfg.SpecialHandling.normalize(); err != nil {
			t.Fatal(err)
		}
		loop := &runLoop{pending: -1, specialAttempts: map[string]int{}}
		observe := func(hierarchy string) {
			t.Helper()
			loop.settleUntil = time.Time{}
			if signal := m.handleSpecialScene(context.Background(), cfg, loop, pkg, activity, "", hierarchy); signal != loopContinue {
				t.Fatalf("unexpected signal %v", signal)
			}
		}
		observe(opaque)
		if len(m.steps) != 1 || m.steps[0].Action.Type != "back" {
			t.Fatalf("first recovery actions: %+v", m.steps)
		}
		observe(opaque)
		if len(m.steps) != 1 || m.state.LastSpecial.Outcome != "wait" || m.state.AdRecoveryAttempts != 1 {
			t.Fatalf("ad wait consumed an attempt: %+v", m.state.LastSpecial)
		}
		if ready {
			observe(closeReady)
			if len(m.steps) != 2 || m.steps[1].Action.Text != "Close" {
				t.Fatalf("delayed close was missed: %+v", m.steps)
			}
		} else {
			loop.adStartedAt = time.Now().Add(-time.Duration(cfg.SpecialHandling.AdMaxWaitSeconds) * time.Second)
			observe(opaque)
			if len(m.steps) != 2 || m.steps[1].Action.Type != "back" || m.state.AdEncounters != 1 {
				t.Fatalf("expired ad deadline did not resume recovery: %+v", m.steps)
			}
		}
	}
}

func TestAdSpecialBreakerSurvivesExternalReviewFocus(t *testing.T) {
	const pkg = "com.example"
	const ad = pkg + "/com.google.android.gms.ads.AdActivity"
	const hierarchy = `<hierarchy><node package="com.example" bounds="[0,0][800,1200]"/></hierarchy>`
	device := &stableActivityDevice{activity: ad, scriptedDevice: scriptedDevice{foreground: pkg}}
	m := New(device, device, device)
	cfg := Config{Package: pkg, RequestID: "cycle"}
	if err := cfg.SpecialHandling.normalize(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	start := time.Now().Add(-2 * time.Minute)
	m.state.AdRecoveryWindows = []AdRecoveryWindow{{StartedAt: start, Outcome: "awaiting_work"}}
	loop := &runLoop{
		pending: -1, adActive: true, adStartedAt: start, adAwaitingWork: start,
		adRecoveryCycleKey: pkg + "|" + ad, adRecoveryCycleAttempts: maxAdRecoveryCycleAttempts - 3,
		specialAttempts: map[string]int{"ad|0|" + ad: cfg.SpecialHandling.MaxAttempts},
	}
	observe := func() {
		t.Helper()
		loop.observeRecoveryFocus(pkg, ad)
		loop.settleUntil = time.Time{}
		if signal := m.handleSpecialScene(ctx, cfg, loop, pkg, ad, "", hierarchy); signal != loopRestart {
			t.Fatalf("expected bounded recovery, got %v", signal)
		}
		if err := m.runRestart(ctx, cfg, loop, ad, pageGeneration{activity: ad}); err != nil {
			t.Fatal(err)
		}
	}
	observe()
	if loop.escapeAttempts != 1 || len(m.state.Relaunches) != 0 {
		t.Fatal("ordinary escape did not get its first Back")
	}
	loop.observeRecoveryFocus("other.example", "other.example/.Sheet")
	if loop.escapeAttempts != 0 || loop.adRecoveryCycleAttempts != maxAdRecoveryCycleAttempts-1 {
		t.Fatal("focus changed the shared interruption budget")
	}
	observe()
	cmds := strings.Join(flattenCommands(device.commands), "\n")
	if len(m.state.Relaunches) != 1 || m.state.Relaunches[0].Branch != adRecoveryCycle || m.state.Relaunches[0].ExecutedAt == nil ||
		strings.Count(cmds, "am force-stop "+pkg) != 1 || strings.Count(cmds, "input keyevent BACK") != 1 || strings.Contains(cmds, "input swipe") ||
		loop.adRecoveryCycleAttempts != 0 || m.state.AdRecoveryWindows[0].Outcome != "awaiting_work" {
		t.Fatalf("exhausted shared budget did not reach cold restart: %+v, commands %s", m.state.Relaunches, cmds)
	}
}

func TestExhaustedAdCycleRequiresBudgetAndSuccessfulColdCommand(t *testing.T) {
	for _, shortBudget := range []bool{true, false} {
		d := &fakeDevice{}
		m := New(d, d, d)
		cfg := Config{Package: "example.app", DurationSeconds: 90}
		start := time.Now()
		if shortBudget {
			start = start.Add(-89 * time.Second)
		}
		m.state.StartedAt = &start
		ctx := context.Background()
		loop := &runLoop{adRecoveryCycleKey: "cycle", adRecoveryCycleAttempts: maxAdRecoveryCycleAttempts,
			recoverySource: recoverySource{Activity: "example.app/.Interrupted", Reason: adRecoveryCycle}}
		if !shortBudget {
			m.executor = &rejectedColdDevice{fakeDevice: d}
		}
		err := m.runRestart(ctx, cfg, loop, loop.recoverySource.Activity, pageGeneration{})
		if len(m.state.Relaunches) != 1 || m.state.Relaunches[0].ExecutedAt != nil || loop.adRecoveryCycleAttempts != maxAdRecoveryCycleAttempts {
			t.Fatalf("unsuccessful cycle marked as recovered: %+v", m.state.Relaunches)
		}
		event := m.state.Relaunches[0]
		if shortBudget {
			if err != nil || event.Status != "skipped_budget" || len(d.commands) != 0 {
				t.Fatalf("short budget: %+v, %v", event, err)
			}
		} else if err == nil || event.Status != "command_failed" {
			t.Fatalf("failed command: %+v, %v", event, err)
		}
	}
}

type rejectedColdDevice struct{ *fakeDevice }

func (*rejectedColdDevice) Run(context.Context, string, ...string) (string, error) {
	return "", context.DeadlineExceeded
}

type timedAdDevice struct {
	fixtureTestDevice
	activity  string
	failStart bool
}

func (d *timedAdDevice) ForegroundActivity(context.Context) (string, error) { return d.activity, nil }

func (d *timedAdDevice) Run(ctx context.Context, name string, args ...string) (string, error) {
	out, err := d.fixtureTestDevice.Run(ctx, name, args...)
	if d.failStart && name == "am" && args[0] == "start" {
		return "Error: activity failed to start", nil
	}
	return out, err
}

func TestTimedAdNearDeadlineReopensLauncherOnceAfterBack(t *testing.T) {
	const pkg, activity = "com.example", "com.example/com.google.android.gms.ads.AdActivity"
	const frame = `<hierarchy><node package="com.example" bounds="[0,0][800,1200]">`
	const opaque = frame + `</node></hierarchy>`
	const ready = frame + `<node package="com.example" text="Close" clickable="true" bounds="[700,0][800,100]"/></node></hierarchy>`
	for _, tc := range []struct {
		name, launcher, next, status string
		remaining                    int
		full, freshBack              bool
	}{
		{"timed late ad", pkg + "/.Main", opaque, "executed", 34, true, false},
		{"unresolved launcher", "", opaque, "command_failed", 34, true, false},
		{"ample ad observation time", pkg + "/.Main", opaque, "", 100, true, false},
		{"cannot observe recovery", pkg + "/.Main", opaque, "", 10, true, false},
		{"Back still settling", pkg + "/.Main", opaque, "", 34, true, true},
		{"dismiss became available", pkg + "/.Main", ready, "", 34, true, false},
		{"ordinary session", pkg + "/.Main", opaque, "", 34, false, false},
		{"launcher blocked by policy", pkg + "/.Blocked", opaque, "command_failed", 34, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			device := &timedAdDevice{fixtureTestDevice: fixtureTestDevice{launcher: tc.launcher}, activity: activity}
			device.foreground = pkg
			m := New(device, device, device)
			cfg := Config{Package: pkg, RequestID: "late-ad", RequireFullDuration: tc.full, DurationSeconds: 120,
				ActivityMode: "blocklist", Activities: []string{pkg + "/.Blocked"}}
			if err := cfg.SpecialHandling.normalize(); err != nil {
				t.Fatal(err)
			}
			start := time.Now().Add(time.Duration(tc.remaining-cfg.DurationSeconds) * time.Second)
			m.state.StartedAt = &start
			loop := &runLoop{pending: -1, specialAttempts: map[string]int{}}
			observe := func(tree string) {
				t.Helper()
				device.hierarchy = tree
				loop.settleUntil = time.Time{}
				if got := m.handleSpecialScene(context.Background(), cfg, loop, pkg, activity, "", tree); got != loopContinue {
					t.Fatalf("unexpected loop signal %d", got)
				}
			}
			observe(opaque)
			loop.adStartedAt = time.Now().Add(-9 * time.Second)
			if !tc.freshBack {
				loop.adBackAt = loop.adStartedAt
			}
			observe(tc.next)
			if tc.status != "" {
				observe(opaque)
			}
			w := m.state.AdRecoveryWindows[0]
			if w.WarmLauncherStatus != tc.status || w.Outcome != "awaiting_work" || m.state.AdBackFallbacks != 1 {
				t.Fatalf("window=%+v backs=%d", w, m.state.AdBackFallbacks)
			}
			cmds := strings.Join(flattenCommands(device.commands), "\n")
			wantLaunch := 0
			if tc.status == "executed" {
				wantLaunch = 1
			}
			if strings.Count(cmds, "am start --activity-clear-top") != wantLaunch || strings.Contains(cmds, "force-stop") {
				t.Fatalf("commands: %s", cmds)
			}
			if tc.status != "" && (len(m.state.RecoveryActions) != 2 || m.state.RecoveryActions[1].Branch != "ad_warm_launcher") {
				t.Fatalf("recovery events: %+v", m.state.RecoveryActions)
			}
			if tc.next == ready && (len(m.steps) != 2 || m.steps[1].Action.Text != "Close") {
				t.Fatalf("available close was skipped: %+v", m.steps)
			}
		})
	}
}

func TestAdColdLaunchRequiresVerifiedWarmFailureWithinSameWindow(t *testing.T) {
	const pkg, ad = "com.example", "com.example/com.google.android.gms.ads.AdActivity"
	const opaque = `<hierarchy><node package="com.example" bounds="[0,0][800,1200]"/></hierarchy>`
	for _, tc := range []struct {
		name             string
		warmAge, seconds int
		returned, reset  bool
	}{
		{"observed returning ad", 3, 46, true, true},
		{"ad never left", 9, 44, false, true},
		{"enough time for commands and settle", 9, 19, false, true},
		{"launcher still settling", 2, 46, false, false},
		{"short remaining budget", 9, 12, true, false},
		{"insufficient time for two commands", 9, 17, true, false},
		{"launcher outside allowlist", 9, 46, true, false},
		{"foreign launcher", 9, 46, true, false},
		{"previous window", 9, 46, true, false},
		{"different activity", 9, 46, true, false},
		{"successful ordinary work", 9, 46, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &timedAdDevice{fixtureTestDevice: fixtureTestDevice{launcher: pkg + "/.Main"}, activity: ad}
			d.foreground, d.hierarchy = pkg, opaque
			m := New(d, d, d)
			cfg := Config{Package: pkg, RequireFullDuration: true, DurationSeconds: 60, RequestID: "warm-return"}
			if err := cfg.SpecialHandling.normalize(); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			start := now.Add(time.Duration(tc.seconds-60) * time.Second)
			warm := now.Add(-time.Duration(tc.warmAge) * time.Second)
			m.state.StartedAt = &start
			window := AdRecoveryWindow{StartedAt: start, WarmLauncherStatus: "executed", Outcome: "awaiting_work"}
			loop := &runLoop{adActive: true, adBackAt: start, adStartedAt: start, adAwaitingWork: start, specialAttempts: map[string]int{}, pending: -1}
			if tc.returned {
				loop.adStartedAt, loop.adBackAt = now, time.Time{}
			}
			e := RecoveryActionEvent{recoverySource: recoverySource{Activity: ad}, Branch: "ad_warm_launcher", RequestedAt: warm, FinishedAt: warm, Status: "executed"}
			switch tc.name {
			case "launcher outside allowlist":
				cfg.ActivityMode, cfg.Activities = "allowlist", []string{ad}
			case "foreign launcher":
				d.launcher = "other.example/.Main"
			case "previous window":
				window.StartedAt = now
			case "different activity":
				e.Activity = pkg + "/other.AdActivity"
			case "successful ordinary work":
				window.WorkAt, window.Outcome = now, "source_page"
				loop.adActive, loop.adAwaitingWork = false, time.Time{}
			}
			m.state.AdRecoveryWindows = append(m.state.AdRecoveryWindows, window)
			m.state.RecoveryActions = append(m.state.RecoveryActions, e)
			for i := 0; i < 2; i++ {
				loop.settleUntil = time.Time{}
				if got := m.handleSpecialScene(context.Background(), cfg, loop, pkg, ad, "", opaque); got == loopRestart {
					if err := m.runRestart(context.Background(), cfg, loop, ad, pageGeneration{activity: ad}); err != nil {
						t.Fatal(err)
					}
				} else if got != loopContinue {
					t.Fatalf("signal=%d", got)
				}
			}
			last := m.state.AdRecoveryWindows[len(m.state.AdRecoveryWindows)-1]
			cmds := strings.Join(flattenCommands(d.commands), "\n")
			want := 0
			if tc.reset {
				want = 1
			}
			if !last.RelaunchAt.IsZero() != tc.reset || strings.Count(cmds, "am force-stop "+pkg) != want ||
				strings.Count(cmds, "-n "+pkg+"/.Main") != want || strings.Contains(cmds, "pm clear") ||
				m.state.AdRecoveries != 0 || last.Outcome != "awaiting_work" {
				t.Fatalf("status=%+v commands=%s", last, cmds)
			}
			events := m.state.Relaunches
			switch {
			case tc.reset:
				if len(events) != 1 || events[0].Branch != timedAdCold || events[0].ExecutedAt == nil ||
					events[0].ConfirmedAt != nil || events[0].Status != "requested" {
					t.Fatalf("unconfirmed cold command: %+v", events)
				}
				m.observeRelaunchForeground(pkg, pkg, ad, time.Now())
				if events[0].Status != "observing" || m.state.AdColdRecoveries != 0 {
					t.Fatalf("ad foreground counted as useful work: %+v", events)
				}
			case tc.name == "launcher outside allowlist" || tc.name == "foreign launcher":
				if len(events) != 1 || events[0].Status != "command_failed" || events[0].ExecutedAt != nil {
					t.Fatalf("launcher preflight: %+v", events)
				}
			case tc.name == "insufficient time for two commands":
				if len(events) != 1 || events[0].Status != "skipped_budget" {
					t.Fatalf("unobserved short recovery: %+v", events)
				}
			default:
				if len(events) != 0 {
					t.Fatalf("unexpected cold event: %+v", events)
				}
			}
		})
	}
}

func TestAdColdLaunchReportsFailureAfterProcessStopped(t *testing.T) {
	const pkg = "test.example"
	d := &timedAdDevice{fixtureTestDevice: fixtureTestDevice{launcher: pkg + "/.Main"}, failStart: true}
	m := New(d, d, d)
	start := time.Now().UTC()
	m.state.AdRecoveryWindows = []AdRecoveryWindow{{StartedAt: start, Outcome: "awaiting_work"}}
	loop := &runLoop{recoverySource: recoverySource{Foreground: pkg, Activity: pkg + "/.AdActivity", Reason: timedAdCold}}
	if err := m.runRestart(context.Background(), Config{Package: pkg}, loop, loop.recoverySource.Activity, pageGeneration{}); err == nil {
		t.Fatal("lost launch error after force-stop")
	}
	cmds := strings.Join(flattenCommands(d.commands), "\n")
	if !strings.Contains(cmds, "am force-stop "+pkg+"\nam start") ||
		len(m.state.Relaunches) != 1 || m.state.Relaunches[0].Status != "command_failed" ||
		m.state.Relaunches[0].ExecutedAt != nil || !m.state.AdRecoveryWindows[0].RelaunchAt.IsZero() {
		t.Fatalf("commands=%s relaunches=%+v", cmds, m.state.Relaunches)
	}
}

func TestWizardContextEndsAtPaywallWithinSameActivity(t *testing.T) {
	const activity = "com.example/.Main"
	const hierarchy = `<hierarchy><node package="com.example" class="android.view.View" bounds="[0,0][800,800]">
		<node package="com.example" text="Monthly subscription" bounds="[20,80][400,160]"/>
		<node package="com.example" text="Skip" bounds="[20,320][200,420]" clickable="true"/>
		<node package="com.example" text="Continue" bounds="[30,520][420,620]" clickable="true"/>
	</node></hierarchy>`
	config := Config{Package: "com.example", EnableBacktrack: true, MaxBacktracks: 5}
	if err := config.SpecialHandling.normalize(); err != nil {
		t.Fatal(err)
	}
	manager := New(nil, nil, nil)
	loop := &runLoop{onboardingActive: true, onboardingActivity: activity}
	if result := manager.handleSpecialScene(context.Background(), config, loop, config.Package, activity, "", hierarchy); result != loopNext {
		t.Fatalf("paywall policy returned %v", result)
	}
	if loop.onboardingActive || loop.onboardingActivity != "" || manager.State().LastSpecial.Kind != "paywall" {
		t.Fatalf("paywall retained wizard context: %+v", manager.State().LastSpecial)
	}
	// Every candidate has already been tried. The cached DFS edge would
	// previously have been selected because this page also exposes Continue.
	analysis := Analysis{Fingerprint: "offer", Actions: []Action{{ID: "continue", Type: "tap", Description: "Continue"}}}
	manager.returns["offer"] = Action{Type: "back", Backtrack: true}
	node := &graphNode{analysis: analysis, semantic: "offer", tried: map[string]bool{"continue": true}}
	if choice := manager.chooseActionLocked(config, node, analysis, activity, loop); choice.action.Backtrack {
		t.Fatal("paywall selected a wizard DFS edge")
	}
}

func TestNumericScrollPickerRequiresWizardContext(t *testing.T) {
	const pkg = "com.example"
	const container = `<node package="com.example" action-ids="4096" bounds="[0,50][300,400]">
		<node package="com.example" clickable="true" checkable="true" bounds="[0,50][300,130]"><node package="com.example" text="٢"/></node>
		<node package="com.example" clickable="true" checkable="true" bounds="[0,130][300,210]"><node package="com.example" text="٣"/></node>
	</node>`
	const back = `<node package="com.example" clickable="true" text="Back" bounds="[0,0][200,50]"/>`
	const next = `<node package="com.example" clickable="true" bounds="[0,400][300,450]"><node package="com.example" text="Next"/></node>`
	const welcome = `<node package="com.example" text="Welcome"/>`
	const subscription = `<node package="com.example" text="Monthly subscription"/>`
	const other = `<node package="com.example" clickable="true" text="Next week" bounds="[0,450][300,500]"/>`

	for _, tc := range []struct {
		name, body, policy, want   string
		prior, disabled, blockNext bool
	}{
		{name: "ordinary direct landing from a sole forward control", body: back + container + next},
		{name: "guided picker", body: back + container + next, prior: true, want: "onboarding"},
		{name: "exact forward dispatch", body: back + other + container + next, prior: true, want: "onboarding"},
		{name: "no back", body: container + next, prior: true},
		{name: "explicit first page", body: welcome + container + next, want: "onboarding"},
		{name: "non scrolling choice form", body: back + strings.Replace(container, `action-ids="4096"`, "", 1) + next, want: "onboarding"},
		{name: "disabled policy", body: back + container + next, prior: true, disabled: true},
		{name: "paywall wins", body: back + container + next + subscription, prior: true, want: "paywall"},
		{name: "onboarding pause", body: back + container + next, prior: true, policy: policyPause, want: "onboarding"},
		{name: "blocked forward control", body: back + container + next, prior: true, blockNext: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hierarchy := "<hierarchy>" + tc.body + "</hierarchy>"
			device := &fakeDevice{foreground: pkg, hierarchy: hierarchy}
			cfg := DefaultConfig()
			cfg.Package, cfg.FreshnessMode, cfg.IntervalMillis = pkg, freshnessStrict, 0
			if tc.disabled {
				cfg.SpecialHandling.Mode = specialModeDisabled
			}
			if tc.policy != "" {
				cfg.SpecialHandling.OnboardingPolicy = tc.policy
			}
			if err := cfg.SpecialHandling.normalize(); err != nil {
				t.Fatal(err)
			}
			page := &pageExclusions{automatic: true}
			if tc.blockNext {
				page.areas = []Bounds{{Left: 0, Top: 400, Right: 300, Bottom: 450}}
			}
			ctx := context.WithValue(context.Background(), regionContextKey{}, page)
			activity, _ := device.ForegroundActivity(ctx)
			m := New(device, device, device)
			loop := &runLoop{pending: -1, specialAttempts: map[string]int{}}
			if tc.prior {
				loop.onboardingActivity = activity
			}
			signal := m.handleSpecialScene(ctx, cfg, loop, pkg, activity, "", hierarchy)
			event := m.State().LastSpecial
			if tc.want != "" {
				if event == nil || event.Kind != tc.want {
					t.Fatalf("signal=%v special=%+v", signal, event)
				}
				if tc.want == "onboarding" && tc.policy != policyPause {
					if len(m.steps) != 1 || event.OnboardingRule == "" || m.steps[0].OnboardingRule != event.OnboardingRule {
						t.Fatalf("missing classifier evidence in executed step: %+v", m.steps)
					}
					if signal != loopContinue || len(device.commands) != 1 || strings.Join(device.commands[0], " ") != "input tap 150 425" {
						t.Fatalf("special=%+v commands=%v", event, device.commands)
					}
				} else if len(device.commands) != 0 || (tc.policy == policyPause && event.Outcome != "policy_required") {
					t.Fatalf("special=%+v commands=%v", event, device.commands)
				}
				return
			}
			if signal != loopNext || event != nil || len(device.commands) != 0 {
				t.Fatalf("signal=%v special=%+v commands=%v", signal, event, device.commands)
			}
			a, err := Analyze(hierarchy, pkg, Rules{})
			if err != nil {
				t.Fatal(err)
			}
			page.filter(&a)
			from := Action{ID: "next", Type: "tap", Text: "Next"}
			m.nodes["previous"] = &graphNode{activity: activity, analysis: Analysis{Actions: []Action{from}}}
			m.steps = []Step{{From: "previous", Destination: a.Fingerprint, Action: from, directLanding: true}}
			node := m.recordPageLocked(cfg, &a, activity, loop)
			choice := m.chooseActionLocked(cfg, node, a, activity, loop)
			if choice.signal != loopNext || choice.action.ID == "" || page.blocks(choice.action) || node.onboarding != tc.blockNext {
				t.Fatalf("choice=%+v onboarding=%v", choice, node.onboarding)
			}
		})
	}
}

func TestWizardContextEndsOnConfirmedFocusChangeOrColdRestart(t *testing.T) {
	const pkg, activity = "com.example", "com.example/.Main"
	for _, change := range []string{"package", "activity", "restart"} {
		t.Run(change, func(t *testing.T) {
			loop := &runLoop{pending: -1, onboardingActivity: activity, onboardingActive: true, numericPicker: true, onboardingWaitUntil: time.Now()}
			loop.observeRecoveryFocus(pkg, activity)
			loop.observeRecoveryFocus("", "")
			if loop.onboardingActivity != activity {
				t.Fatal("missing focus sample cleared the wizard")
			}
			switch change {
			case "package":
				loop.observeRecoveryFocus("example.external", "")
			case "activity":
				loop.observeRecoveryFocus(pkg, pkg+"/.Other")
			case "restart":
				device := &scriptedDevice{}
				manager := New(device, device, device)
				loop.stuckRelaunch = true
				if err := manager.runRestart(context.Background(), Config{Package: pkg}, loop, activity, pageGeneration{}); err != nil {
					t.Fatal(err)
				}
			}
			if loop.onboardingActivity != "" || loop.onboardingActive || loop.numericPicker || !loop.onboardingWaitUntil.IsZero() {
				t.Fatal("retained wizard context across " + change)
			}
		})
	}
}

func TestWizardContinuationEndsOnOrdinaryPage(t *testing.T) {
	const activity = "com.example/.Main"
	manager := New(nil, nil, nil)
	loop := &runLoop{onboardingActivity: activity}
	back := Action{ID: "back", Type: "tap", Description: "Back"}
	for _, tc := range []struct {
		screen, label string
		retain        bool
	}{
		{"next-step", "Next", true},
		{"dashboard", "Search", false},
		{"form", "Next", false},
	} {
		next := Action{ID: tc.label, Type: "tap", Description: tc.label}
		analysis := Analysis{Fingerprint: tc.screen, Actions: []Action{back, next}}
		node := &graphNode{semantic: tc.screen, analysis: analysis, tried: map[string]bool{}, actionAttempts: map[string]int{}}
		choice := manager.chooseActionLocked(Config{DurationSeconds: 60, Seed: 1}, node, analysis, activity, loop)
		if (loop.onboardingActivity != "") != tc.retain || (tc.retain && choice.action.ID != next.ID) {
			t.Fatalf("screen=%s remaining wizard=%q choice=%+v", tc.screen, loop.onboardingActivity, choice)
		}
	}
}

func TestOnboardingUsesIndependentNavigationEvidence(t *testing.T) {
	const ordinary = `<node text="Section A" clickable="true" bounds="[0,0][90,40]"/><node text="Section B" clickable="true" bounds="[0,40][90,80]"/>`
	const next = `<node text="Next" clickable="true" bounds="[0,100][100,150]"/>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body, rule string
	}{
		{"document mentions navigation in prose", `<node text="Welcome to the guide. Skip these examples and continue to the next chapter."/>` + ordinary, ""},
		{"document contains navigation resource names", `<node resource-id="example:id/welcome_next"/>` + ordinary, ""},
		{"independent links and page navigation", ordinary + next, ""},
		{"unavailable navigation alongside links", ordinary + `<node text="Continue" clickable="true" enabled="false" bounds="[0,100][100,150]"/>`, ""},
		{"structured selections", strings.ReplaceAll(ordinary, `clickable="true"`, `clickable="true" checkable="true"`) + next, "forward_and_choices"},
		{"intro with forward control", `<node text="Bienvenue"/>` + next, "welcome_and_forward"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event, found, err := inspectSpecialActivity("<hierarchy>"+tc.body+"</hierarchy>", "example", "example", "example/.Main", policy)
			if err != nil || found != (tc.rule != "") || event.OnboardingRule != tc.rule {
				t.Fatalf("event=%+v found=%v err=%v", event, found, err)
			}
		})
	}
}

func TestWizardWaitsForChoicesBeforeReturning(t *testing.T) {
	const pkg = "example"
	const activity = pkg + "/.SetupWizard"
	const back = `<node text="Back" clickable="true" bounds="[0,0][80,80]"/>`
	const next = `<node text="Continue" enabled="false" clickable="true" bounds="[0,400][400,480]"/>`
	const option = `<node text="Beginner" clickable="true" bounds="[0,100][400,200]"/>`
	d := &fakeDevice{foreground: pkg}
	m := New(d, d, d)
	cfg := Config{Package: pkg, DurationSeconds: 60}
	if err := cfg.SpecialHandling.normalize(); err != nil {
		t.Fatal(err)
	}
	loop := &runLoop{pending: -1}
	for _, choices := range []string{"", option} {
		hierarchy := "<hierarchy>" + back + choices + next + "</hierarchy>"
		if signal := m.handleSpecialScene(context.Background(), cfg, loop, pkg, activity, "", hierarchy); signal != loopNext {
			t.Fatalf("choice page intercepted: %v", signal)
		}
		analysis, err := Analyze(hierarchy, pkg, Rules{})
		if err != nil {
			t.Fatal(err)
		}
		node := m.recordPageLocked(cfg, &analysis, activity, loop)
		c := m.chooseActionLocked(cfg, node, analysis, activity, loop)
		if !node.onboarding || (choices == "" && (c.signal != loopContinue || c.action.ID != "")) ||
			(choices != "" && (c.signal != loopNext || c.action.Text != "Beginner")) {
			t.Fatalf("choices=%q selection=%+v onboarding=%v", choices, c, node.onboarding)
		}
	}
	ordinary := "<hierarchy>" + back + next + "</hierarchy>"
	if _, found, err := inspectSpecialActivity(ordinary, pkg, pkg, pkg+"/.Reader", cfg.SpecialHandling); err != nil || found {
		t.Fatalf("ordinary page claimed as wizard: %v %v", found, err)
	}
}

func TestWizardChoiceListPrefersAnUntriedRow(t *testing.T) {
	const activity = "example/.SetupWizard"
	const hierarchy = `<hierarchy><node text="Back" package="example" clickable="true" bounds="[0,0][40,40]"/>
		<node class="android.widget.ScrollView" package="example" scrollable="true" bounds="[0,100][400,700]">
		<node class="android.view.View" resource-id="example:id/row" package="example" clickable="true" bounds="[0,120][400,220]"><node text="Alpha"/></node>
		<node class="android.view.View" resource-id="example:id/row" package="example" clickable="true" bounds="[0,230][400,330]"><node text="Beta"/></node></node></hierarchy>`
	analysis, err := Analyze(hierarchy, "example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, activity, prior string
		tried, want           bool
	}{
		{"fresh choice", activity, activity, false, true},
		{"exhausted choices", activity, activity, true, false},
		{"unconfirmed wizard", activity, "", false, false},
		{"ordinary business list", "example/.Catalog", "example/.Catalog", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(nil, nil, nil)
			cfg := Config{Package: "example", DurationSeconds: 60}
			loop := &runLoop{pending: -1, onboardingActivity: tc.prior}
			n := m.recordPageLocked(cfg, &analysis, tc.activity, loop)
			for _, a := range analysis.Actions {
				if !isOnboardingBack(a) && (tc.tried || a.Description == "Alpha") {
					n.tried[a.ID] = true
				}
			}
			c := m.chooseActionLocked(cfg, n, analysis, tc.activity, loop)
			if n.onboarding != tc.want || (tc.want && c.action.Description != "Beta") ||
				(tc.tried && !isOnboardingBack(c.action)) {
				t.Fatalf("onboarding=%v choice=%+v", n.onboarding, c)
			}
		})
	}
}

func TestWizardEntryWaitsForItsObservedButton(t *testing.T) {
	const activity = "example/.IntroFlow"
	const xml = `<hierarchy screen-width="400" screen-height="800"><node package="example" text="Back" clickable="true" visible-to-user="true" bounds="[0,0][80,60]"/>
		<node package="example" text="Journey plans" class="android.widget.TextView" visible-to-user="true" bounds="[40,190][340,260]"/>
		<node package="example" text="Avança" class="android.widget.TextView" visible-to-user="true" clickable="true" enabled="false" bounds="[20,690][380,765]"/></hierarchy>`
	disabled, err := Analyze(xml, "example", Rules{})
	if err != nil || len(disabled.Actions) != 1 || disabled.disabledBottomButton == "" {
		t.Fatalf("disabled primary control: %+v err=%v", disabled, err)
	}
	enabled, err := Analyze(strings.Replace(xml, `enabled="false"`, `enabled="true"`, 1), "example", Rules{})
	if err != nil || len(enabled.Actions) != 2 {
		t.Fatalf("enabled primary control: %+v err=%v", enabled, err)
	}
	for _, test := range []struct {
		name, from, to string
		direct, wait   bool
	}{
		{"direct entry", "example/.Home", activity, true, true},
		{"ordinary detail", "example/.Home", "example/.Detail", true, false},
		{"indirect landing", "example/.Home", activity, false, false},
		{"same activity", activity, activity, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := New(nil, nil, nil)
			cfg := Config{Package: "example", DurationSeconds: 60}
			loop := &runLoop{pending: -1}
			m.nodes["parent"] = &graphNode{activity: test.from, semantic: "parent"}
			m.steps = []Step{{From: "parent", Destination: disabled.Fingerprint, Action: Action{Type: "tap", Text: "Explore"}, directLanding: test.direct}}
			n := m.recordPageLocked(cfg, &disabled, test.to, loop)
			c := m.chooseActionLocked(cfg, n, disabled, test.to, loop)
			if n.onboarding != test.wait || (test.wait && (c.signal != loopContinue || c.action.ID != "")) {
				t.Fatalf("onboarding=%v choice=%+v", n.onboarding, c)
			}
			if test.wait {
				n = m.recordPageLocked(cfg, &enabled, test.to, loop)
				c = m.chooseActionLocked(cfg, n, enabled, test.to, loop)
				if !n.onboarding || c.action.ID != disabled.disabledBottomButton {
					t.Fatalf("enabled control was missed: %+v", c)
				}
				firstPage := n.semantic
				m.markSemanticAction(activity, firstPage, c.action)
				secondXML := strings.Replace(xml, "Journey plans", "Learning goals", 1)
				secondShell, err := Analyze(secondXML, "example", Rules{})
				if err != nil {
					t.Fatal(err)
				}
				m.recordPageLocked(cfg, &secondShell, activity, loop)
				secondReady, err := Analyze(strings.Replace(secondXML, `enabled="false"`, `enabled="true"`, 1), "example", Rules{})
				if err != nil {
					t.Fatal(err)
				}
				n = m.recordPageLocked(cfg, &secondReady, activity, loop)
				c = m.chooseActionLocked(cfg, n, secondReady, activity, loop)
				if n.semantic == firstPage || c.action.ID != disabled.disabledBottomButton {
					t.Fatalf("a second witnessed prompt was deduplicated: %+v", c)
				}
				m.markSemanticAction(activity, n.semantic, c.action)
				c = m.chooseActionLocked(cfg, n, secondReady, activity, loop)
				if c.action.ID == disabled.disabledBottomButton {
					t.Fatal("an unchanged wizard prompt reopened the same button")
				}
			}
		})
	}
}

func TestOrdinaryWizardLinkReleasesSameActivityDocument(t *testing.T) {
	const pkg = "example"
	ctx := context.Background()
	d := &fakeDevice{foreground: pkg}
	m := New(d, d, d)
	activity, _ := d.ForegroundActivity(ctx)
	cfg := Config{Package: pkg, RequestID: "same-activity", DurationSeconds: 100}
	loop := &runLoop{pending: -1, onboardingActive: true, onboardingActivity: activity, onboardingRule: "skip_and_forward"}
	link := Action{ID: "chapter", Type: "tap", Text: "Chapter one"}
	wizard := m.recordPageLocked(cfg, &Analysis{Fingerprint: "wizard", Actions: []Action{link}}, activity, loop)
	c := m.chooseActionLocked(cfg, wizard, wizard.analysis, activity, loop)
	if !wizard.onboarding || c.action.ID != link.ID {
		t.Fatalf("link selection=%+v wizard=%v", c, wizard.onboarding)
	}
	m.mu.Lock()
	if m.executeChosen(ctx, cfg, loop, wizard, wizard.analysis, activity, c.action) != loopContinue ||
		m.steps[0].OnboardingRule != "ordinary_control_released_context" || loop.onboardingActivity != "" {
		t.Fatalf("executed link retained wizard context %+v", m.steps)
	}
	const hierarchy = `<hierarchy><node text="Please continue reading the following material."/><node text="Back" clickable="true" bounds="[0,0][100,60]"/></hierarchy>`
	if signal := m.handleSpecialScene(ctx, cfg, loop, pkg, activity, "", hierarchy); signal != loopNext {
		t.Fatalf("document intercepted as a special scene: %v", signal)
	}
	analysis, err := Analyze(hierarchy, pkg, Rules{})
	if err != nil {
		t.Fatal(err)
	}
	document := m.recordPageLocked(cfg, &analysis, activity, loop)
	c = m.chooseActionLocked(cfg, document, analysis, activity, loop)
	if document.onboarding || c.signal != loopNext || !isVisibleBackControl(c.action) || !loop.onboardingWaitUntil.IsZero() {
		t.Fatalf("document did not select the ordinary return: %+v", c)
	}
}

func TestOnboardingTimeoutAllowsOneEvidencedExit(t *testing.T) {
	ctx := context.Background()
	d := &fakeDevice{foreground: "example"}
	m := New(d, d, d)
	activity, _ := d.ForegroundActivity(ctx)
	cfg := Config{Package: "example", RequestID: "bounded-exit", DurationSeconds: 100}
	m.state.Running = true
	loop := &runLoop{pending: -1, onboardingActivity: activity, onboardingRule: "direct_forward_transition"}
	link := Action{ID: "link", Type: "tap", Text: "Reference"}
	back := Action{ID: "go", Type: "tap", Text: "Retour"}
	parent := m.recordPageLocked(cfg, &Analysis{Fingerprint: "parent", Actions: []Action{link}}, activity, loop)
	m.steps = []Step{{StepID: "observed-entry", From: parent.analysis.Fingerprint, Action: link}}
	loop.pending = 0
	current := Analysis{Fingerprint: "child", Actions: []Action{back}}
	node := m.recordPageLocked(cfg, &current, activity, loop)
	if a := m.chooseActionLocked(cfg, node, current, activity, loop); a.signal != loopContinue || m.state.LastSpecial.Outcome != "wait" {
		t.Fatalf("skipped bounded wait %+v", a)
	}
	loop.onboardingWaitUntil = time.Now().Add(-time.Second)
	c := m.chooseActionLocked(cfg, node, current, activity, loop)
	if c.signal != loopNext || c.action.ID != back.ID || !c.action.Recovery || m.state.LastSpecial.EvidenceStepID != "observed-entry" {
		t.Fatalf("missing linked recovery: %+v event=%+v", c, m.state.LastSpecial)
	}
	m.mu.Lock()
	if m.executeChosen(ctx, cfg, loop, node, current, activity, c.action) != loopContinue || m.steps[1].OnboardingEvidenceStepID != "observed-entry" {
		t.Fatalf("failed to execute and archive bounded return: %+v", m.steps)
	}
	node = m.recordPageLocked(cfg, &current, activity, loop)
	if c = m.chooseActionLocked(cfg, node, current, activity, loop); c.signal != loopContinue {
		t.Fatalf("unchanged exit was repeated immediately: %+v", c)
	}
	loop.onboardingWaitUntil = time.Now().Add(-time.Second)
	c = m.chooseActionLocked(cfg, node, current, activity, loop)
	if c.signal != loopStop || m.state.StopReason != "onboarding_blocked" || m.state.LastSpecial.OnboardingRule != "timeout_exit_unchanged" || len(d.commands) != 1 {
		t.Fatalf("recovery budget did not stop repeated return: %+v event=%+v commands=%v", c, m.state.LastSpecial, d.commands)
	}
}

func TestOnboardingTimeoutUsesAttributedReturnToOrdinaryPage(t *testing.T) {
	m := New(nil, nil, nil)
	back := Action{ID: "back", Type: "tap", Text: "Back"}
	node := &graphNode{semantic: "child", analysis: Analysis{Fingerprint: "child", Actions: []Action{back}}}
	parent := &graphNode{semantic: "ordinary"}
	m.nodes["child"], m.nodes["parent"] = node, parent
	m.steps = []Step{{StepID: "prior-return", From: "child", Action: back, Destination: "parent", directLanding: true}}
	loop := &runLoop{}
	if a, evidence := m.onboardingTimeoutExit(node, "activity", loop); a.ID != back.ID || evidence != m.steps[0].StepID {
		t.Fatalf("missing prior return evidence: %+v %q", a, evidence)
	}
	parent.onboarding = true
	if a, _ := m.onboardingTimeoutExit(node, "activity", loop); a.ID != "" {
		t.Fatalf("backtracked into a genuine wizard: %+v", a)
	}
	parent.onboarding = false
	m.steps[0].Interruption = &StepInterruption{Package: "external"}
	if a, _ := m.onboardingTimeoutExit(node, "activity", loop); a.ID != "" {
		t.Fatalf("used interrupted return as evidence: %+v", a)
	}
	m.steps[0].Interruption = nil
	m.blockEdgeLocked(node.semantic, semanticActionKey(back))
	if a, _ := m.onboardingTimeoutExit(node, "activity", loop); a.ID != "" {
		t.Fatalf("used a history-blocked control for recovery: %+v", a)
	}
}

func TestLocalizedWizardWaitsForForwardInsteadOfReplayingBack(t *testing.T) {
	const pkg, activity = "com.example", "com.example/.Main"
	config := Config{Package: pkg, DurationSeconds: 1800}
	if err := config.SpecialHandling.normalize(); err != nil {
		t.Fatal(err)
	}
	m := New(nil, nil, nil)
	m.state.Running = true
	loop := &runLoop{pending: -1}
	control := func(label, y string, checkable bool) string {
		extra := ""
		if checkable {
			extra = ` checkable="true"`
		}
		return `<node package="com.example" clickable="true" enabled="true" content-desc="` + label + `" bounds="[0,` + y + `][100,800]"` + extra + `/>`
	}
	back, next := control("Retour", "0", false), control("Continuer", "90", false)
	page := func(body string) *graphNode {
		t.Helper()
		a, err := Analyze("<hierarchy>"+body+"</hierarchy>", pkg, Rules{})
		if err != nil {
			t.Fatal(err)
		}
		return m.recordPageLocked(config, &a, activity, loop)
	}
	initial := page(next)
	m.steps = append(m.steps, Step{From: initial.analysis.Fingerprint, Action: initial.analysis.Actions[0]})
	loop.pending = 0
	second := page(back + next)
	choose := func(n *graphNode) chosenAction {
		return m.chooseActionLocked(config, n, n.analysis, activity, loop)
	}
	if c := choose(second); !second.onboarding || c.action.Description != "Continuer" {
		t.Fatalf("unrecognized guided transition: %+v", c)
	}
	choices := page(back + control("Alpha", "20", true) + control("Beta", "40", true))
	if c := choose(choices); !choices.onboarding || !c.action.checkable {
		t.Fatalf("did not select an enabled option: %+v", c)
	}
	backOnly := page(back)
	m.edges = append(m.edges, GraphEdge{From: backOnly.analysis.Fingerprint, To: choices.analysis.Fingerprint,
		ActionID: backOnly.analysis.Actions[0].ID, DirectNavigation: true, fromSemantic: backOnly.semantic, toSemantic: choices.semantic})
	if c := choose(backOnly); c.signal != loopContinue || c.action.ID != "" || loop.onboardingWaitUntil.IsZero() {
		t.Fatalf("did not wait for a forward control: %+v", c)
	}
	if a, ok := m.frontierHop(config, backOnly, loop); ok {
		t.Fatalf("replayed reverse navigation into choices: %+v", a)
	}
	forward := page(back + control("Suivant", "80", false))
	if c := choose(forward); c.action.Description != "Suivant" || !loop.onboardingWaitUntil.IsZero() {
		t.Fatalf("did not resume after forward control appeared: %+v", c)
	}
	if c := choose(backOnly); c.signal != loopContinue {
		t.Fatalf("did not open new wait for a later step: %+v", c)
	}
	loop.onboardingWaitUntil = time.Now().Add(-time.Second)
	if c := choose(backOnly); c.signal != loopStop || m.state.StopReason != "onboarding_blocked" || m.state.LastSpecial.Outcome != "blocked" {
		t.Fatalf("terminal action=%+v state=%+v", c, m.state)
	}
}

func TestLoadFailureBackoffIsBoundedAndExponential(t *testing.T) {
	if got := loadFailureBackoff(1, 100); got != 500*time.Millisecond {
		t.Fatalf("first backoff = %s, want 500ms", got)
	}
	if got := loadFailureBackoff(2, 250); got != time.Second {
		t.Fatalf("second backoff = %s, want 1s", got)
	}
	if got := loadFailureBackoff(20, 250); got != 4*time.Second {
		t.Fatalf("bounded backoff = %s, want 4s", got)
	}
}

type recoveringDependencyDevice struct {
	fakeDevice
	taps atomic.Int32
}

func (d *recoveringDependencyDevice) Hierarchy(context.Context) (string, error) {
	if d.taps.Load() == 0 {
		return loadHierarchy, nil
	}
	return sampleHierarchy, nil
}

func (d *recoveringDependencyDevice) Run(ctx context.Context, name string, args ...string) (string, error) {
	if name == "input" && len(args) > 0 && args[0] == "tap" {
		d.taps.Add(1)
	}
	return d.fakeDevice.Run(ctx, name, args...)
}

func TestDependencyRecoveredSessionContinuesExploring(t *testing.T) {
	device := &recoveringDependencyDevice{fakeDevice: fakeDevice{foreground: "com.example"}}
	m := New(device, device, device)
	config := Config{RequestID: "load-recovers", Package: "com.example", Execute: true, IntervalMillis: 100}
	if _, err := m.Start(config); err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background())
	for deadline := time.Now().Add(6 * time.Second); time.Now().Before(deadline); {
		state := m.State()
		if d := state.LastDependency; d != nil && d.Outcome == "resumed" {
			if d.RetryCount != 1 || d.ResumedStep < 2 || device.taps.Load() < 2 {
				t.Fatalf("dependency=%+v taps=%d", d, device.taps.Load())
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("session failed to resume: %+v", m.State())
}

func TestDependencyRouteRequiresKnownSafeControlOnChangedLayout(t *testing.T) {
	m := New(nil, nil, nil)
	tab := Action{Type: "tap", ID: "library", ResourceID: "com.example:id/tab_library", Text: "Library"}
	src := &graphNode{activity: "com.example/.Home", semantic: "home", analysis: Analysis{Actions: []Action{tab}}}
	dest := &graphNode{activity: "com.example/.Library", semantic: "library", analysis: Analysis{Actions: []Action{{Type: "tap", ID: "read", Text: "Read"}}}}
	m.nodes["src"], m.nodes["dest"] = src, dest
	m.edges = []GraphEdge{{From: "src", To: "dest", ActionID: tab.ID, DirectNavigation: true, fromSemantic: src.semantic, toSemantic: dest.semantic}}
	changed := *src
	changed.semantic = "home-with-error"
	loop := &runLoop{}
	if hop, ok := m.dependencyRoute(context.Background(), Config{}, loop, &changed); !ok || hop != tab {
		t.Fatalf("known safe route = %+v, %v", hop, ok)
	}
	changed.analysis.Actions = append(changed.analysis.Actions, tab)
	if _, ok := m.dependencyRoute(context.Background(), Config{}, loop, &changed); ok {
		t.Fatal("ambiguous tab selected")
	}
}

const loadHierarchy = `<hierarchy><node package="com.example" class="android.widget.FrameLayout" bounds="[0,0][1080,2400]"><node package="com.example" text="Server error" bounds="[100,800][900,1000]"/><node package="com.example" text="Retry" clickable="true" enabled="true" bounds="[100,1100][900,1250]"/></node></hierarchy>`

func TestDependencyRetryEscapeAndStop(t *testing.T) {
	device := &fakeDevice{foreground: "com.example", hierarchy: loadHierarchy}
	m := New(device, device, device)
	start := time.Now().Add(-time.Second)
	m.state.Running, m.state.StartedAt = true, &start
	cfg := Config{RequestID: "dep", Package: "com.example", IntervalMillis: 1, DurationSeconds: 60, SpecialHandling: SpecialHandling{MaxAttempts: 2}}
	loop := &runLoop{pending: -1}
	activity, _ := device.ForegroundActivity(context.Background())
	scene := func() loopSignal {
		return m.handleSpecialScene(context.Background(), cfg, loop, cfg.Package, activity, "", loadHierarchy)
	}
	moved := strings.Replace(loadHierarchy, "[100,1100][900,1250]", "[100,1200][900,1350]", 1)
	if scene() != loopContinue || m.handleSpecialScene(context.Background(), cfg, loop, cfg.Package, activity, "", moved) != loopContinue || len(m.steps) != 1 || m.state.LastDependency.Outcome != "wait" {
		t.Fatalf("consecutive observations retried: %+v", m.state.LastDependency)
	}
	changed := strings.Replace(loadHierarchy, "Server error", "Unable to load", 1)
	if m.handleSpecialScene(context.Background(), cfg, loop, cfg.Package, activity, "", changed) != loopContinue || len(m.steps) != 2 || m.state.LastDependency.RetryCount != 2 {
		t.Fatalf("second retry: %+v", m.state.LastDependency)
	}
	loop.dependency.nextAction = time.Time{}
	if scene() != loopContinue || len(m.steps) != 3 || m.steps[2].Action.Type != "back" || m.state.LastDependency.EscapeStep != 3 {
		t.Fatalf("escape: %+v %+v", m.steps, m.state.LastDependency)
	}
	if scene() != loopContinue || m.state.LastDependency.Outcome != "wait" {
		t.Fatal("escape did not wait for navigation to settle")
	}
	loop.dependency.nextAction = time.Time{}
	if scene() != loopStop || m.state.StopReason != "dependency_blocked" || m.state.Error != "" || m.state.LastDependency.RemainingMillis <= 0 || m.state.LastDependency.RetryCount != 2 {
		t.Fatalf("unexplained stop: %+v", m.state)
	}
}

func TestDependencyResumesOnOrdinaryActionAndKeepsEmptyLandingBlocked(t *testing.T) {
	for _, actionable := range []bool{false, true} {
		m := New(nil, nil, nil)
		m.state.Running = true
		m.config = Config{RequestID: "resumed", Package: "com.example"}
		d := &dependencyEncounter{event: DependencyEvent{RetryCount: 1}, lastActionStep: 1}
		loop := &runLoop{dependency: d, pending: 0}
		m.steps = []Step{{Number: 2, From: "old", Action: Action{Type: "tap", ID: "open"}}}
		landing := Analysis{Fingerprint: "landed"}
		if actionable {
			landing.Actions = []Action{{Type: "tap", ID: "more", Text: "More"}}
		}
		node := m.recordPageLocked(m.config, &landing, "com.example/.Main", loop)
		loop.exhaustionRecoveries = map[string]int{node.semantic: 2}
		m.allowExhaustionRecovery(m.config, node, loop)
		if actionable {
			if loop.dependency != nil || m.state.LastDependency.ResumedStep != 2 || m.state.StopReason != "frontier_exhausted" {
				t.Fatalf("resumed=%+v stop=%s", m.state.LastDependency, m.state.StopReason)
			}
		} else if m.state.StopReason != "dependency_blocked" {
			t.Fatalf("empty landing ended as %q", m.state.StopReason)
		}
	}
}
