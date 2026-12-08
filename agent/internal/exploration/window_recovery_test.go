package exploration

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func TestFrontierLauncherObservationWindowMatchesLaunchKind(t *testing.T) {
	if got := frontierLauncherObservationWindow(false); got != initialAsyncSettleDuration {
		t.Fatalf("warm launcher window=%s, want %s", got, initialAsyncSettleDuration)
	}
	if got := frontierLauncherObservationWindow(true); got != relaunchObservationWindow {
		t.Fatalf("cold launcher window=%s, want %s", got, relaunchObservationWindow)
	}
}

func TestTargetWindowLossAndRecovery(t *testing.T) {
	m := &Manager{state: State{WindowRecoveryMetrics: execution.MeasuredWindowRecovery()}}
	loop := &runLoop{}
	now := time.Now()
	missing := Analysis{ForeignNodeCount: 4}
	for i := 0; i < 2; i++ {
		if got := m.observeTargetWindow(loop, true, missing, now.Add(time.Duration(i)*time.Second)); got != "target_window_missing" {
			t.Fatal(got)
		}
	}
	// Returning from an external app starts a new consecutive-miss interval.
	m.observeTargetWindow(loop, false, Analysis{TargetNodeCount: 1}, now.Add(2*time.Second))
	if *m.state.TargetWindowRecoveries != 0 {
		t.Fatal("off-target foreground confirmed recovery")
	}
	if got := m.observeTargetWindow(loop, true, missing, now.Add(20*time.Second)); got != "target_window_missing" || loop.missingTargetCaptures != 1 {
		t.Fatalf("new interval: %s, %d", got, loop.missingTargetCaptures)
	}
	for i := 21; i < 23; i++ {
		m.observeTargetWindow(loop, true, Analysis{TargetNodeCount: 1}, now.Add(time.Duration(i)*time.Second))
	}
	if *m.state.TargetWindowMisses != 3 || *m.state.TargetWindowRecoveries != 1 || *m.state.TargetWindowRecoveryMillis != 1000 {
		t.Fatalf("window counters: %+v", m.state)
	}

	for i, elapsed := range []time.Duration{0, time.Second, 2 * time.Second, 7999 * time.Millisecond, 8 * time.Second} {
		got := m.observeTargetWindow(loop, true, missing, now.Add(10*time.Second+elapsed))
		if (i < 4 && got != "target_window_missing") || (i == 4 && got != "target_window_unavailable") {
			t.Fatalf("capture %d at %v: %s", i+1, elapsed, got)
		}
	}
	short := &runLoop{}
	m.observeTargetWindow(short, true, missing, now)
	if got := m.observeTargetWindow(short, true, missing, now.Add(9*time.Second)); got != "target_window_missing" {
		t.Fatalf("only two captures: %s", got)
	}
}

func TestMissingColdEntryWindowStopsAtObservationDeadline(t *testing.T) {
	const pkg, entry = "sample.target", "sample.target/.Entry"
	now := time.Unix(100, 0)
	m := New(nil, nil, nil)
	i, _ := m.beginRelaunchLocked(Config{Package: pkg}, recoverySource{}, "stuck_after_back", now.Add(-time.Second))
	m.state.Relaunches[i].ExecutedAt = &now
	m.observeRelaunchForeground(pkg, pkg, entry, now)
	missing := Analysis{Activity: entry, ForeignNodeCount: 2}
	loop := &runLoop{}
	for _, elapsed := range []time.Duration{0, time.Second, 2 * time.Second, 8 * time.Second, relaunchObservationWindow - time.Millisecond} {
		if got := m.observeTargetWindow(loop, true, missing, now.Add(elapsed)); got != "target_window_missing" {
			t.Fatalf("at %s: %s", elapsed, got)
		}
	}
	if got := m.observeTargetWindow(loop, true, missing, now.Add(relaunchObservationWindow)); got != "target_window_unavailable" {
		t.Fatalf("expired cold entry: %s", got)
	}
}

type relaunchExecutor struct {
	commandExecutor
	fail string
}

func (e *relaunchExecutor) Run(_ context.Context, name string, args ...string) (string, error) {
	if name == e.fail {
		return "", errors.New("command failed")
	}
	return "", nil
}

func TestRelaunchRequiresSuccessfulCommandsAndTargetForeground(t *testing.T) {
	config := Config{Package: "com.example"}
	for _, failed := range []string{"am", "sh", ""} {
		t.Run("fail-"+failed, func(t *testing.T) {
			m := &Manager{executor: &relaunchExecutor{fail: failed}, state: State{WindowRecoveryMetrics: execution.MeasuredWindowRecovery()}}
			_, err := m.relaunchTarget(context.Background(), config, recoverySource{Reason: "test"}, "test")
			if (err != nil) != (failed != "") {
				t.Fatal(err)
			}
			m.observeRelaunchForeground("com.other", config.Package, "", time.Now().UTC())
			if *m.state.CompletedRelaunches != 0 {
				t.Fatal("launcher request alone counted as completed")
			}
			m.observeRelaunchForeground(config.Package, config.Package, "", time.Now().UTC())
			m.observeRelaunchForeground(config.Package, config.Package, "", time.Now().UTC())
			want := 0
			if failed == "" {
				want = 1
			}
			if *m.state.CompletedRelaunches != want {
				t.Fatalf("completed=%d, want %d", *m.state.CompletedRelaunches, want)
			}
		})
	}
}

func TestConfirmedRelaunchDoesNotInventAnEdgeFromPreviousProcess(t *testing.T) {
	device := &scriptedDevice{}
	m := New(device, device, device)
	config := Config{Package: "com.example"}
	loop := &runLoop{stuckRelaunch: true, pending: 0}
	m.steps = []Step{{From: "old-page", Action: Action{Type: "tap"}}}
	if err := m.runRestart(context.Background(), config, loop, "com.example/.Dialog", pageGeneration{}); err != nil {
		t.Fatal(err)
	}
	m.observeRelaunchForeground(config.Package, config.Package, "com.example/.Start", time.Now().UTC())
	page := Analysis{Fingerprint: "start"}
	m.recordPageLocked(config, &page, "com.example/.Start", loop)
	if m.steps[0].Destination != "" || len(m.edges) != 0 || m.state.Relaunches[0].NewSemanticEdges != 0 {
		t.Fatalf("steps=%+v edges=%+v event=%+v", m.steps, m.edges, m.state.Relaunches[0])
	}
}

func TestBudgetSkipDoesNotForceStopOrSupersedeObservation(t *testing.T) {
	device := &scriptedDevice{}
	m := New(device, device, device)
	config := Config{Package: "com.example", DurationSeconds: 60}
	start := time.Now().UTC().Add(-45 * time.Second)
	m.state.StartedAt = &start
	source := recoverySource{Foreground: "com.example", Activity: "com.example/.Detail", Semantic: "page", Reason: "frontier_exhausted"}
	index, issued := m.beginRelaunchLocked(config, source, "stuck_after_back", start)
	if !issued {
		t.Fatal("initial decision skipped")
	}
	m.state.Relaunches[index].ExecutedAt = &start
	confirmed := time.Now().UTC().Add(-3 * time.Second)
	m.observeRelaunchForeground("com.example", config.Package, "com.example/.Home", confirmed)
	loop := &runLoop{stuckRelaunch: true, recoverySource: source}
	for i := 0; i < 2; i++ {
		loop.stuckRelaunch = true
		cold, err := m.restartExhaustedTarget(context.Background(), config, loop, source.Activity)
		if cold || err != nil {
			t.Fatalf("budget skip cold=%v err=%v", cold, err)
		}
	}
	if len(device.commands) != 0 || len(m.state.Relaunches) != 2 || m.activeRelaunch != 1 {
		t.Fatalf("commands=%v events=%+v active=%d", device.commands, m.state.Relaunches, m.activeRelaunch)
	}
	skipped := m.state.Relaunches[1]
	if skipped.Status != "skipped_budget" || skipped.Activity != source.Activity || skipped.Semantic != source.Semantic ||
		skipped.ExecutedAt != nil || skipped.BudgetMillis == nil || *skipped.BudgetMillis >= 16000 {
		t.Fatalf("%+v", skipped)
	}
	m.state.Running = true
	m.finishLocked("stopped", "")
	first := m.state.Relaunches[0]
	if first.Status != "session_ended" || first.ObservationMillis < 3000 || first.MaxNoActionMillis != first.ObservationMillis ||
		first.Activity != source.Activity || first.ConfirmedActivity != "com.example/.Home" {
		t.Fatalf("%+v", first)
	}
}

type delayedEntryDevice struct {
	fakeDevice
	startCapture chan struct{}
	readyAt      time.Time
	entryTree    string
}

func (d *delayedEntryDevice) ForegroundActivity(ctx context.Context) (string, error) {
	select {
	case <-d.startCapture:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if time.Now().Before(d.readyAt) {
		return "com.example/.Entry", nil
	}
	return "com.example/.Home", nil
}

func (d *delayedEntryDevice) Hierarchy(context.Context) (string, error) {
	if time.Now().Before(d.readyAt) {
		return d.entryTree, nil
	}
	return pageA, nil
}

func TestColdEntryRunWaitsForFirstAction(t *testing.T) {
	for _, tc := range []struct{ name, tree string }{
		{"target shell", `<hierarchy><node package="com.example" class="android.widget.FrameLayout" bounds="[0,0][200,200]" visible-to-user="true"/></hierarchy>`},
		{"no target nodes", `<hierarchy><node package="com.android.systemui" class="android.view.View" bounds="[0,0][200,30]" visible-to-user="true"/></hierarchy>`},
	} {
		t.Run(tc.name, func(t *testing.T) { testColdEntryRun(t, tc.tree) })
	}
}

func testColdEntryRun(t *testing.T, entryTree string) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		dev := &delayedEntryDevice{fakeDevice: fakeDevice{foreground: "com.example"}, startCapture: make(chan struct{}), readyAt: start.Add(10 * time.Second), entryTree: entryTree}
		commands := func() []string {
			dev.mu.Lock()
			defer dev.mu.Unlock()
			return flattenCommands(dev.commands)
		}
		m := New(dev, dev, dev)
		cfg := Config{RequestID: "delayed-entry", Package: "com.example", DurationSeconds: 60, IntervalMillis: 100, Execute: true}
		mustStartExploration(t, m, cfg)
		defer m.Stop(context.Background())
		if cold, err := m.relaunchTarget(context.Background(), cfg, recoverySource{Reason: "frontier_exhausted"}, "stuck_after_back"); err != nil || !cold {
			t.Fatalf("cold launch failed: cold=%v err=%v", cold, err)
		}
		time.Sleep(100 * time.Millisecond)
		close(dev.startCapture)
		time.Sleep(8600 * time.Millisecond)
		synctest.Wait()
		launchCommands := []string{"am force-stop com.example", "sh /system/bin/monkey -p com.example -c android.intent.category.LAUNCHER 1"}
		state := m.State()
		if e := state.Relaunches[0]; !state.Running || e.ConfirmedActivity != "com.example/.Entry" || e.EmptyEntryDeferrals == 0 ||
			len(m.Receipts()) != 0 || !slices.Equal(commands(), launchCommands) {
			t.Fatalf("at 8.7s: running=%v entry=%+v commands=%v", state.Running, e, commands())
		}
		time.Sleep(1400 * time.Millisecond)
		synctest.Wait()
		steps, receipts := m.Steps(), m.Receipts()
		if got := commands(); !slices.Equal(got, append(launchCommands, "input tap 100 50")) {
			t.Fatalf("first home input after 10s: commands=%v", got)
		}
		if len(steps) != 1 || len(receipts) != 1 || steps[0].Action.Type != "tap" || receipts[0].Status != execution.ReceiptExecuted ||
			receipts[0].StepID != steps[0].StepID || receipts[0].SourceFingerprint != steps[0].From ||
			receipts[0].FinishedAt == nil || receipts[0].FinishedAt.Before(dev.readyAt) || !m.State().Running {
			t.Fatalf("missing dispatched home action: steps=%+v receipts=%+v", steps, receipts)
		}
		if *state.TargetWindowMisses > 0 && *m.State().TargetWindowRecoveries != 1 {
			t.Fatal("first accessible business page did not complete the missing-window interval")
		}
	})
}

func TestEmptyColdEntryCanRouteBeforeEscape(t *testing.T) {
	const pkg, entry = "example.app", "example.app/.Entry"
	cfg := Config{Package: pkg}
	at := time.Unix(100, 0)
	for _, scenario := range []string{"next activity", "same activity ready", "external focus", "unknown focus", "recovery command", "special step", "deadline", "warm probe"} {
		t.Run(scenario, func(t *testing.T) {
			m := New(nil, nil, nil)
			branch := "stuck_after_back"
			if scenario == "warm probe" {
				branch = frontierLauncherProbe
			}
			i, _ := m.beginRelaunchLocked(cfg, recoverySource{}, branch, at.Add(-time.Second))
			m.state.Relaunches[i].ExecutedAt = &at
			m.observeRelaunchForeground(pkg, pkg, entry, at)
			now := at.Add(initialAsyncSettleDuration + time.Second)
			if got := m.holdEmptyColdEntryLocked(entry, 0, now); got != (scenario != "warm probe") {
				t.Fatalf("empty entry after initial settle: held=%v", got)
			}
			switch scenario {
			case "next activity":
				m.observeRelaunchForeground(pkg, pkg, pkg+"/.Home", now)
			case "same activity ready":
				if m.holdEmptyColdEntryLocked(entry, 1, now) {
					t.Fatal("blocked a live control")
				}
			case "external focus":
				m.observeRelaunchForeground("other.app", pkg, "other.app/.Entry", now)
			case "unknown focus":
				m.observeRelaunchForeground("", pkg, "", now)
			case "recovery command":
				m.noteRecovery(recoverySource{}, "shell_back", "", now, nil)
			case "special step":
				m.recordStepLocked(Step{At: now, Action: Action{SpecialKind: "permission"}})
			case "deadline":
				now = at.Add(relaunchObservationWindow)
			}
			m.observeRelaunchForeground(pkg, pkg, entry, now)
			if m.holdEmptyColdEntryLocked(entry, 0, now) {
				t.Fatal("interrupted or expired entry hold was rearmed")
			}
			want := 1
			if scenario == "warm probe" {
				want = 0
			}
			if n := m.State().Relaunches[i].EmptyEntryDeferrals; n != want {
				t.Fatalf("empty entry deferrals=%d want=%d", n, want)
			}
		})
	}
}

func TestRelaunchObservationCountsUniqueCoverageAndGaps(t *testing.T) {
	m := New(nil, nil, nil)
	at := time.Unix(100, 0).UTC()
	config := Config{Package: "com.example"}
	m.seenSemantic["A"] = true
	m.semanticEdges = map[[2]string]bool{{"A", "B"}: true}
	index, _ := m.beginRelaunchLocked(config, recoverySource{Reason: "off_target", Foreground: "another", Activity: "another/.Home"}, "external_attempt_limit", at)
	m.state.Relaunches[index].ExecutedAt = &at
	confirmed := at.Add(time.Second)
	m.observeRelaunchForeground(config.Package, config.Package, "com.example/.Home", confirmed)
	snapshot := m.State()
	m.seenSemantic["C"] = true
	m.semanticEdges[[2]string{"B", "C"}] = true
	m.edges = append(m.edges, GraphEdge{}, GraphEdge{}, GraphEdge{})
	m.recordStepLocked(Step{At: confirmed.Add(4 * time.Second)})
	m.recordStepLocked(Step{At: confirmed.Add(21 * time.Second)})
	m.recordStepLocked(Step{At: confirmed.Add(30 * time.Second)})
	m.seenSemantic["late"] = true
	m.semanticEdges[[2]string{"C", "late"}] = true
	m.updateRelaunchLocked(confirmed.Add(time.Minute), "session_ended")
	event := m.state.Relaunches[0]
	if event.Status != "observed" || event.ObservationMillis != 30000 || event.NewSemanticStates != 1 || event.NewSemanticEdges != 1 ||
		event.Actions != 2 || event.MaxNoActionMillis != 17000 || event.Semantic != "" || event.Foreground != "another" {
		t.Fatalf("%+v", event)
	}
	if snapshot.Relaunches[0].Status != "observing" || snapshot.Relaunches[0].Actions != 0 {
		t.Fatal("live snapshot mutated")
	}
}

func TestRepeatedRelaunchClosesPreviousWindow(t *testing.T) {
	m := New(nil, nil, nil)
	at := time.Unix(100, 0).UTC()
	config := Config{Package: "com.example"}
	for i := 0; i < 5; i++ {
		now := at.Add(time.Duration(i*8) * time.Second)
		index, issued := m.beginRelaunchLocked(config, recoverySource{Reason: "frontier_exhausted"}, "stuck_after_back", now)
		if !issued {
			t.Fatal("unexpected budget skip")
		}
		m.state.Relaunches[index].ExecutedAt = &now
		if i != 2 {
			m.observeRelaunchForeground(config.Package, config.Package, "com.example/.Main", now)
		}
	}
	m.updateRelaunchLocked(at.Add(38*time.Second), "session_ended")
	for index, event := range m.state.Relaunches {
		if (index > 0) != event.Repeated || (index < 4 && event.Status != "restarted") {
			t.Fatalf("%d %+v", index, event)
		}
		switch index {
		case 2:
			if event.ConfirmedAt != nil || event.ObservationMillis != 0 {
				t.Fatalf("unconfirmed %+v", event)
			}
		case 4:
			if event.Status != "session_ended" || event.MaxNoActionMillis != 6000 {
				t.Fatalf("tail %+v", event)
			}
		default:
			if event.ObservationMillis != 8000 || event.MaxNoActionMillis != 8000 {
				t.Fatalf("%+v", event)
			}
		}
	}
}
