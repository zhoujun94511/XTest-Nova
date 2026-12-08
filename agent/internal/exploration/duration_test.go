package exploration

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func TestDurationFloorIsOneMinute(t *testing.T) {
	missing := Config{Package: "com.example.app", MaxSteps: 10}
	if err := missing.normalize(); err != nil || missing.DurationSeconds != 60 || missing.MaxSteps != 0 {
		t.Fatalf("duration=%d maxSteps=%d err=%v", missing.DurationSeconds, missing.MaxSteps, err)
	}
	short := Config{Package: "com.example.app", DurationSeconds: 30}
	if err := short.normalize(); err != nil || short.DurationSeconds != 60 {
		t.Fatalf("duration=%d err=%v", short.DurationSeconds, err)
	}
	long := Config{Package: "com.example.app", DurationSeconds: 604801}
	if err := long.normalize(); err == nil {
		t.Fatal("duration above 604800 was accepted")
	}
}

func TestFullDurationExhaustionReobservesUntilDeadline(t *testing.T) {
	m := New(nil, nil, nil)
	start := time.Now().Add(-950 * time.Millisecond)
	m.state.StartedAt = &start
	m.state.Running = true
	cfg := Config{DurationSeconds: 1, RequireFullDuration: true}
	node := &graphNode{semantic: "spent"}
	loop := &runLoop{exhaustionRecoveries: map[string]int{"spent": 2}}
	if got := m.allowExhaustionRecovery(cfg, node, loop); got != loopWaitFrontier || !m.state.Running {
		t.Fatalf("signal=%v state=%s", got, m.state.StopReason)
	}
	if !m.waitForFrontier(context.Background(), cfg) || m.state.FrontierWaits != 1 || m.state.FrontierWaitMillis >= 1000 {
		t.Fatal("frontier wait did not respect remaining budget")
	}
	if got := m.allowExhaustionRecovery(cfg, node, loop); got != loopStop || m.state.StopReason != "duration_elapsed" {
		t.Fatalf("signal=%v reason=%s", got, m.state.StopReason)
	}
}

func TestTimedRoundReopensTriedActions(t *testing.T) {
	manager := New(nil, nil, nil)
	now := time.Now().UTC()
	manager.state.Running = true
	manager.state.StartedAt = &now
	action := Action{ID: "swipe-1", Type: "swipe"}
	node := &graphNode{
		semantic: "page", analysis: Analysis{Fingerprint: "fp", Actions: []Action{action}},
		tried: map[string]bool{"swipe-1": true}, actionAttempts: map[string]int{"swipe-1": 3},
	}
	manager.nodes["fp"] = node
	loop := &runLoop{exhaustedSemantic: node.semantic, exhaustedCaptures: minimumExhaustedCapturesBeforeStop}
	manager.mu.Lock()
	choice := manager.chooseActionLocked(Config{DurationSeconds: 60, Seed: 1, EnableScroll: true, MaxBacktracks: 20}, node, node.analysis, "com.example.app/.Main", loop)
	manager.mu.Unlock()
	if choice.signal != loopNext || choice.action.ID != "swipe-1" || manager.state.StopReason != "" {
		t.Fatalf("signal=%v action=%s reason=%s", choice.signal, choice.action.ID, manager.state.StopReason)
	}
}

func TestTimedRoundRestartsWhenNothingRemainsSelectable(t *testing.T) {
	manager := New(nil, nil, nil)
	now := time.Now().UTC()
	manager.state.Running = true
	manager.state.StartedAt = &now
	node := &graphNode{semantic: "page", analysis: Analysis{Fingerprint: "fp"}, tried: map[string]bool{}}
	manager.nodes["fp"] = node
	loop := &runLoop{exhaustedSemantic: node.semantic, exhaustedCaptures: minimumExhaustedCapturesBeforeStop}
	manager.mu.Lock()
	choice := manager.chooseActionLocked(Config{DurationSeconds: 60, MaxBacktracks: 20}, node, node.analysis, "com.example.app/.Main", loop)
	manager.mu.Unlock()
	if choice.signal != loopRestart || manager.state.StopReason != "" {
		t.Fatalf("signal=%v reason=%s", choice.signal, manager.state.StopReason)
	}
}

func TestExpiredDurationStopsInsteadOfStartingAnotherRound(t *testing.T) {
	manager := New(nil, nil, nil)
	started := time.Now().Add(-2 * time.Minute).UTC()
	manager.state.Running = true
	manager.state.StartedAt = &started
	action := Action{ID: "swipe-1", Type: "swipe"}
	node := &graphNode{
		semantic: "page", analysis: Analysis{Fingerprint: "fp", Actions: []Action{action}},
		tried: map[string]bool{"swipe-1": true}, actionAttempts: map[string]int{},
	}
	manager.nodes["fp"] = node
	loop := &runLoop{exhaustedSemantic: node.semantic, exhaustedCaptures: minimumExhaustedCapturesBeforeStop}
	manager.mu.Lock()
	choice := manager.chooseActionLocked(Config{DurationSeconds: 30, EnableScroll: true, MaxBacktracks: 20}, node, node.analysis, "com.example.app/.Main", loop)
	manager.mu.Unlock()
	if choice.signal != loopStop || manager.state.StopReason != "duration_elapsed" {
		t.Fatalf("signal=%v reason=%s", choice.signal, manager.state.StopReason)
	}
}

func TestLocalExhaustionReopensEntryForFreshWork(t *testing.T) {
	dev := &fixtureTestDevice{launcher: "com.example/.Entry"}
	m := New(dev, dev, dev)
	config := Config{Package: "com.example", DurationSeconds: 1800}
	start := time.Now().Add(-24 * time.Minute)
	m.config, m.state.StartedAt, m.state.Running = config, &start, true
	makePage := func(id string, actions ...Action) *graphNode {
		n := &graphNode{semantic: id, activity: "com.example/.Main", tried: map[string]bool{},
			analysis: Analysis{Fingerprint: id, Actions: actions}}
		m.nodes[id] = n
		return n
	}
	root := makePage("entry", Action{ID: "open", Type: "tap", Text: "Browse"})
	root.tried["open"] = true
	m.root = root.semantic
	child := makePage("catalog", Action{ID: "fresh", Type: "tap", Text: "Details"})
	terminal := makePage("exhausted")
	m.edges = []GraphEdge{{From: "entry", To: "catalog", ActionID: "open", DirectNavigation: true, fromSemantic: "entry", toSemantic: "catalog"}}
	loop := &runLoop{pending: -1, exhaustedSemantic: terminal.semantic, exhaustedCaptures: 2,
		exhaustionRecoveries: map[string]int{terminal.semantic: 2}, recoverySource: recoverySource{Semantic: terminal.semantic}}
	// A previously deferred route is the only path to the fresh control.
	open := root.analysis.Actions[0]
	m.navigationYield.entryReturns = map[[2]string]*entryReturnHistory{
		{root.semantic, exactEntryKey(open)}: {count: 2},
	}
	if !m.navigationYield.deferEntry(root, open, len(m.steps)) {
		t.Fatal("fixture did not defer the entry")
	}
	if got := m.chooseActionLocked(config, terminal, terminal.analysis, terminal.activity, loop); got.signal != loopRestart ||
		loop.frontierLauncherGoal == nil || loop.frontierLauncherGoal.TargetActionID != "fresh" || got.action.ID != "" {
		t.Fatalf("terminal response %+v, goal %+v", got, loop.frontierLauncherGoal)
	}
	if err := m.runRestart(context.Background(), config, loop, terminal.activity, pageGeneration{}); err != nil {
		t.Fatal(err)
	}
	if e := m.state.RecoveryActions; len(e) != 1 || e[0].Branch != "frontier_launcher" || e[0].TargetSemantic != child.semantic ||
		e[0].TargetActionID != "fresh" || e[0].Status != "executed" || e[0].BudgetMillis == nil {
		t.Fatalf("recovery evidence = %+v", e)
	}
	if len(dev.commands) != 2 || !strings.Contains(strings.Join(dev.commands[1], " "), "am start --activity-clear-top") || len(m.state.Relaunches) != 0 {
		t.Fatalf("reopening launcher ran extra commands: %v", dev.commands)
	}
	live := makePage("different-layout", Action{ID: "live", Type: "tap", Text: "Latest"})
	if choice := m.chooseActionLocked(config, live, live.analysis, live.activity, loop); choice.signal != loopNext || choice.action.ID != "live" {
		t.Fatalf("live layout selected %+v", choice)
	}
	loop.frontierLauncherAfter = time.Time{}
	m.steps = append(m.steps, Step{WorkEvidence: WorkRepeated, directLanding: true})
	if goal, _ := m.frontierLauncherWork(config, terminal, loop); goal != nil {
		t.Fatalf("repeated work renewed launcher budget: %+v", goal)
	}
	root.analysis.Actions = append(root.analysis.Actions, Action{ID: "alternative", Type: "tap", Text: "Browse more"})
	if goal, _ := m.frontierLauncherWork(config, terminal, loop); goal == nil || goal.TargetActionID != "alternative" {
		t.Fatalf("independent launcher goal suppressed: %+v", goal)
	}
	root.analysis.Actions = root.analysis.Actions[:1]
	m.steps = append(m.steps, Step{WorkEvidence: WorkNewFrontier, directLanding: true})
	if goal, _ := m.frontierLauncherWork(config, terminal, loop); goal == nil {
		t.Fatal("observed new work did not permit another bounded attempt")
	}
	loop.frontierLauncherAttempts = 3
	if goal, _ := m.frontierLauncherWork(config, terminal, loop); goal != nil {
		t.Fatalf("launcher budget exceeded: %+v", goal)
	}
}

func TestFrontierLauncherCooldownKeepsVerifiedWork(t *testing.T) {
	config := Config{Package: "com.example", DurationSeconds: 1800}
	m := New(nil, nil, nil)
	start := time.Now().Add(-24 * time.Minute)
	m.config, m.state.StartedAt, m.state.Running, m.root = config, &start, true, "entry"
	root := &graphNode{semantic: "entry", activity: "com.example/.Home", tried: map[string]bool{},
		analysis: Analysis{Fingerprint: "entry", Actions: []Action{{ID: "fresh", Type: "tap", Text: "Browse"}}}}
	m.nodes[m.root] = root
	terminal := &graphNode{semantic: "spent", activity: "com.example/.Child", analysis: Analysis{Fingerprint: "spent"}}
	loop := &runLoop{pending: -1, exhaustedSemantic: terminal.semantic, exhaustedCaptures: 2,
		exhaustionRecoveries: map[string]int{terminal.semantic: 2}, frontierLauncherAttempts: 1,
		frontierLauncherAfter: time.Now().Add(12 * time.Second)}
	m.steps = []Step{{WorkEvidence: WorkNewFrontier, directLanding: true}}
	selectNow := func() loopSignal {
		return m.chooseActionLocked(config, terminal, terminal.analysis, terminal.activity, loop).signal
	}
	if got := selectNow(); got != loopWaitLauncher || !m.state.Running || loop.frontierLauncherAttempts != 1 ||
		loop.frontierLauncherGoal != nil || len(m.state.RecoveryActions) > 0 {
		t.Fatalf("cooldown consumed recovery or ended session: signal=%v goal=%+v", got, loop.frontierLauncherGoal)
	}
	// A cancellation interrupts the same deadline wait used by the run loop.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitAction(ctx, time.Until(loop.frontierLauncherAfter)); err != context.Canceled {
		t.Fatalf("cooldown survived cancellation: %v", err)
	}
	start = time.Now().Add(-time.Duration(config.DurationSeconds)*time.Second + 20*time.Second)
	if goal, _ := m.frontierLauncherWork(config, terminal, loop); goal != nil {
		t.Fatalf("reserved a recovery without time after cooldown: %+v", goal)
	}
	start = time.Now().Add(-24 * time.Minute)
	root.tried["fresh"] = true
	if goal, _ := m.frontierLauncherWork(config, terminal, loop); goal != nil {
		t.Fatalf("waited without available work: %+v", goal)
	}
	delete(root.tried, "fresh")
	loop.frontierLauncherAfter = time.Now().Add(-time.Second)
	if got := selectNow(); got != loopRestart || loop.frontierLauncherGoal.TargetActionID != "fresh" || loop.frontierLauncherAttempts != 2 {
		t.Fatalf("expired cooldown failed to reconsider live work: signal=%v goal=%+v", got, loop.frontierLauncherGoal)
	}
}

func TestExhaustedEntryUsesConfirmedLauncherLanding(t *testing.T) {
	for _, scenario := range []string{"confirmed entry", "same fingerprint", "local work", "no goal", "intervening recovery", "interrupted step", "ordinary duration", "no observed entry",
		"separate exhausted root", "separate root has route", "separate entry blocked", "separate entry onboarding", "separate unsafe goal",
		"separate local work", "separate ordinary duration", "separate no evidence", "separate budget spent"} {
		t.Run(scenario, func(t *testing.T) {
			cfg := Config{Package: "com.example", DurationSeconds: 1800, RequireFullDuration: !strings.HasSuffix(scenario, "ordinary duration")}
			m := New(nil, nil, nil)
			t0 := time.Now().Add(-time.Minute)
			m.config, m.state.Running, m.state.StartedAt = cfg, true, &t0
			browse := Action{ID: "browse", Type: "tap", Text: "Browse"}
			root := &graphNode{activity: "com.example/.Content", semantic: "content", analysis: Analysis{Fingerprint: "initial", Actions: []Action{browse}}, tried: map[string]bool{"browse": true}}
			spent := *root
			spent.analysis.Fingerprint = "updated"
			if strings.HasPrefix(scenario, "separate ") {
				spent.semantic = "spent"
			}
			entry := &graphNode{activity: "com.example/.Home", semantic: "home", analysis: Analysis{Fingerprint: "home", Actions: []Action{browse}}, tried: map[string]bool{"browse": true}}
			child := &graphNode{activity: "com.example/.Catalog", semantic: "catalog", analysis: Analysis{Fingerprint: "catalog", Actions: []Action{{ID: "fresh", Type: "tap", Text: "Details"}}}}
			m.root = root.analysis.Fingerprint
			for _, n := range []*graphNode{root, &spent, entry, child} {
				m.nodes[n.analysis.Fingerprint] = n
			}
			m.edges = []GraphEdge{{From: "home", To: "catalog", ActionID: "browse", DirectNavigation: true, fromSemantic: "home", toSemantic: "catalog"}}
			i, ok := m.beginRelaunchLocked(cfg, recoverySource{Reason: "recovery"}, "recovery", t0)
			if !ok {
				t.Fatal("relaunch not recorded")
			}
			m.state.Relaunches[i].ExecutedAt = &t0
			m.observeRelaunchForeground(cfg.Package, cfg.Package, entry.activity, t0.Add(time.Second))
			s := Step{At: t0.Add(3 * time.Second), Action: browse, From: "home", Destination: "catalog", WorkEvidence: WorkNewFrontier, directLanding: true}
			switch scenario {
			case "same fingerprint":
				spent.analysis.Fingerprint = root.analysis.Fingerprint
			case "local work", "separate local work":
				spent.tried = nil
			case "separate root has route":
				other := &graphNode{activity: "com.example/.Other", semantic: "other", analysis: Analysis{Fingerprint: "other", Actions: []Action{{ID: "original", Type: "tap", Text: "Details"}}}}
				m.nodes["other"] = other
				m.edges = append(m.edges, GraphEdge{From: "initial", To: "other", ActionID: "browse", DirectNavigation: true, fromSemantic: root.semantic, toSemantic: other.semantic})
			case "separate entry blocked":
				cfg.ActivityMode, cfg.Activities = "blocklist", []string{".Home"}
			case "separate entry onboarding":
				entry.onboarding = true
			case "separate unsafe goal":
				child.analysis.Actions[0].Text = "Purchase"
				child.analysis.Actions[0].ResourceID = "com.example:id/purchase"
			case "separate budget spent":
				late := time.Now().Add(-30 * time.Minute)
				m.state.StartedAt = &late
			case "no goal":
				child.tried = map[string]bool{"fresh": true}
			case "intervening recovery":
				m.noteRecovery(recoverySource{}, "escape_back", "", t0.Add(2*time.Second), nil)
			case "interrupted step":
				s.Interruption = &StepInterruption{}
			case "no observed entry", "separate no evidence":
				m.activeRelaunch = 0
			}
			m.recordStepLocked(s)
			loop := &runLoop{pending: -1, exhaustedSemantic: spent.semantic, exhaustedCaptures: 2, exhaustionRecoveries: map[string]int{spent.semantic: 2}}
			signal := m.allowExhaustionRecovery(cfg, &spent, loop)
			if scenario == "confirmed entry" || scenario == "separate exhausted root" || scenario == "separate root has route" {
				want := "fresh"
				if scenario == "separate root has route" {
					want = "original"
				}
				if signal != loopRestart || loop.frontierLauncherGoal == nil || loop.frontierLauncherGoal.TargetActionID != want || loop.frontierLauncherAttempts != 1 {
					t.Fatalf("missing expected route to %q: signal=%v goal=%+v attempts=%d", want, signal, loop.frontierLauncherGoal, loop.frontierLauncherAttempts)
				}
			} else if signal == loopRestart {
				t.Fatalf("unexpected restart with goal %+v", loop.frontierLauncherGoal)
			}
		})
	}
}

func TestExhaustedUnknownLauncherProbesPublicEntryOnce(t *testing.T) {
	for _, scenario := range []string{"productive entry", "unresolvable", "excluded entry", "ordinary duration", "too late", "off target", "onboarding", "local work", "prior relaunch", "known route", "local recovery available"} {
		t.Run(scenario, func(t *testing.T) {
			cfg := Config{Package: "com.example", DurationSeconds: 1800, RequireFullDuration: scenario != "ordinary duration"}
			device := &fixtureTestDevice{launcher: "com.example/.PublicEntry"}
			m := New(device, device, device)
			start := time.Now().Add(-time.Minute)
			if scenario == "too late" {
				start = time.Now().Add(-30*time.Minute + 39*time.Second)
			}
			m.config, m.state.StartedAt, m.state.Running, m.root = cfg, &start, true, "initial"
			root := &graphNode{activity: "com.example/.Initial", semantic: "initial", analysis: Analysis{Fingerprint: "initial"}}
			work := Action{ID: "browse", Type: "tap", Text: "Browse"}
			spent := &graphNode{activity: "com.example/.Child", semantic: "child", analysis: Analysis{Fingerprint: "spent", Actions: []Action{work}}, tried: map[string]bool{work.ID: true}}
			m.nodes[m.root], m.nodes["spent"] = root, spent
			loop := &runLoop{pending: -1, exhaustedSemantic: spent.semantic, exhaustedCaptures: 2,
				recoverySource:       recoverySource{Foreground: cfg.Package, Activity: spent.activity, Semantic: spent.semantic},
				exhaustionRecoveries: map[string]int{spent.semantic: 2}}
			switch scenario {
			case "unresolvable":
				device.launcher = "no activity"
			case "excluded entry":
				cfg.ActivityMode, cfg.Activities = "blocklist", []string{".PublicEntry"}
			case "off target":
				loop.recoverySource.Foreground = "com.other"
			case "onboarding":
				spent.onboarding = true
			case "local work":
				spent.tried = nil
			case "prior relaunch":
				m.state.Relaunches = []RelaunchEvent{{Branch: "recovery", Status: "observed"}}
			case "known route":
				root.analysis.Actions = []Action{work}
			case "local recovery available":
				loop.exhaustionRecoveries[spent.semantic] = 1
			}
			signal := m.allowExhaustionRecovery(cfg, spent, loop)
			switch scenario {
			case "productive entry", "unresolvable", "excluded entry":
				if signal != loopRestart || !loop.launcherProbePending || loop.frontierLauncherGoal != nil {
					t.Fatalf("missing public-entry probe: signal=%v goal=%+v", signal, loop.frontierLauncherGoal)
				}
			case "known route":
				if signal != loopRestart || loop.launcherProbePending || loop.frontierLauncherGoal == nil {
					t.Fatalf("known goal lost priority: %+v", loop)
				}
				return
			default:
				if loop.launcherProbePending || signal == loopRestart {
					t.Fatalf("unexpected probe %v", signal)
				}
				return
			}
			if err := m.runRestart(context.Background(), cfg, loop, spent.activity, pageGeneration{}); err != nil {
				t.Fatal(err)
			}
			e := &m.state.Relaunches[0]
			if e.Branch != frontierLauncherProbe || e.TargetActionID != "" || e.TargetSemantic != "" || e.Semantic != spent.semantic ||
				len(device.commands) == 0 || strings.Join(device.commands[0], " ") != "cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.LAUNCHER -p com.example" {
				t.Fatalf("probe=%+v commands=%v", e, device.commands)
			}
			if scenario == "productive entry" {
				if e.ExecutedAt == nil || len(device.commands) != 2 || strings.Join(device.commands[1], " ") != "am start -f 0x10008000 -a android.intent.action.MAIN -c android.intent.category.LAUNCHER -n com.example/.PublicEntry" {
					t.Fatalf("unexpected launch: %+v %v", e, device.commands)
				}
				now := time.Now()
				m.observeRelaunchForeground(cfg.Package, cfg.Package, "com.example/.Routed", now)
				m.recordStepLocked(Step{At: now.Add(time.Second), Action: work, WorkEvidence: WorkNewFrontier, directLanding: true})
				m.seenSemantic = map[string]bool{"destination": true}
				m.semanticEdges = map[[2]string]bool{{"entry", "destination"}: true}
				m.updateRelaunchLocked(now.Add(relaunchObservationWindow), "")
				if e.Status != "observed" || e.ConfirmedActivity != "com.example/.Routed" || e.Actions != 1 || e.NewSemanticStates != 1 || e.NewSemanticEdges != 1 || e.ColdLaunch() || (m.state.CompletedRelaunches != nil && *m.state.CompletedRelaunches != 0) {
					t.Fatalf("probe yield=%+v", e)
				}
			} else if e.Status != "command_failed" || len(device.commands) != 1 {
				t.Fatalf("unexpected command after failed resolution: %+v %v", e, device.commands)
			}
			if again := m.allowExhaustionRecovery(cfg, spent, loop); again != loopWaitFrontier || loop.launcherProbePending {
				t.Fatalf("repeated probe: %v", again)
			}
		})
	}
}

func TestFrontierColdLaunchRevalidatesUnreachedWarmGoals(t *testing.T) {
	for _, scenario := range []string{"two unreached goals", "reachable child", "ordinary duration", "different landing", "same warm goal", "failed command", "intervening work", "intervening recovery", "goals already tried", "unreachable child", "insufficient budget"} {
		t.Run(scenario, func(t *testing.T) {
			device := &scriptedDevice{foreground: "com.example"}
			m := New(device, device, device)
			cfg := Config{Package: "com.example", DurationSeconds: 1800, RequireFullDuration: scenario != "ordinary duration"}
			start := time.Now().Add(-20 * time.Minute)
			if scenario == "insufficient budget" {
				start = time.Now().Add(-30*time.Minute + 39*time.Second)
			}
			m.config, m.state.StartedAt, m.state.Running, m.root = cfg, &start, true, "entry"
			root := &graphNode{activity: "com.example/.Home", semantic: "entry", analysis: Analysis{Fingerprint: "entry"}}
			for _, id := range []string{"one", "two"} {
				root.analysis.Actions = append(root.analysis.Actions, Action{ID: id, Text: id, Type: "tap"})
			}
			m.nodes[m.root] = root
			target := root
			if scenario == "reachable child" || scenario == "unreachable child" {
				target = &graphNode{activity: root.activity, semantic: "child", analysis: Analysis{Fingerprint: "child", Actions: root.analysis.Actions}}
				m.nodes[target.semantic] = target
				root.analysis.Actions = []Action{{ID: "enter", Type: "tap", Text: "Browse"}}
				root.tried = map[string]bool{"enter": true}
				if scenario == "reachable child" {
					m.edges = []GraphEdge{{From: "entry", To: "child", ActionID: "enter", DirectNavigation: true, fromSemantic: "entry", toSemantic: "child"}}
				}
			}
			spent := &graphNode{activity: "com.example/.Child", semantic: "spent", analysis: Analysis{Fingerprint: "spent"}}
			source := recoverySource{Foreground: cfg.Package, Activity: spent.activity, Semantic: spent.semantic}
			loop := &runLoop{pending: -1, exhaustedSemantic: spent.semantic, exhaustedCaptures: 2,
				recoverySource: source, exhaustionRecoveries: map[string]int{spent.semantic: 2},
				frontierLauncherAttempts: 2, lastLauncherGoal: [2]string{target.semantic, "two"},
				failedLauncherGoals: map[[2]string]bool{{target.semantic, "one"}: true}}
			for _, id := range []string{"one", "two"} {
				s := source
				s.TargetSemantic, s.TargetActionID = target.semantic, id
				m.noteRecovery(s, "frontier_launcher", "", time.Now().Add(-time.Minute), nil)
			}
			switch scenario {
			case "different landing":
				m.state.RecoveryActions[1].Semantic = "another"
			case "failed command":
				m.state.RecoveryActions[0].Status = "command_failed"
			case "same warm goal":
				m.state.RecoveryActions[1].TargetActionID = "one"
			case "intervening work":
				m.steps = []Step{{At: time.Now(), WorkEvidence: WorkNewFrontier, directLanding: true}}
			case "intervening recovery":
				m.state.Relaunches = []RelaunchEvent{{RequestedAt: time.Now()}}
			case "goals already tried":
				root.tried = map[string]bool{"one": true, "two": true}
			}
			signal := m.allowExhaustionRecovery(cfg, spent, loop)
			if scenario != "two unreached goals" && scenario != "reachable child" {
				if loop.frontierColdPending || (scenario == "goals already tried" || scenario == "unreachable child") && signal != loopWaitFrontier {
					t.Fatalf("unexpected recovery with goal %+v and signal %v", loop.frontierLauncherGoal, signal)
				}
				return
			}
			if signal != loopRestart || !loop.frontierColdPending || loop.frontierLauncherGoal == nil || loop.frontierLauncherGoal.TargetActionID != "one" {
				t.Fatalf("cold launch did not revalidate the earlier goal: signal=%v goal=%+v", signal, loop.frontierLauncherGoal)
			}
			if err := m.runRestart(context.Background(), cfg, loop, spent.activity, pageGeneration{}); err != nil {
				t.Fatal(err)
			}
			if len(m.state.Relaunches) != 1 || len(device.commands) != 2 || strings.Join(device.commands[0], " ") != "am force-stop com.example" ||
				strings.Join(device.commands[1], " ") != "sh /system/bin/monkey -p com.example -c android.intent.category.LAUNCHER 1" {
				t.Fatalf("relaunches=%+v commands=%v", m.state.Relaunches, device.commands)
			}
			r := m.state.Relaunches[0]
			if r.Branch != "frontier_launcher_cold" || r.ExecutedAt == nil || r.TargetSemantic != target.semantic || r.TargetActionID != "one" {
				t.Fatalf("missing cold launch evidence: %+v", r)
			}
			if again := m.allowExhaustionRecovery(cfg, spent, loop); again != loopWaitFrontier {
				t.Fatalf("repeated cold launch: %v", again)
			}
		})
	}
}

func TestFrontierRelaunchRequiresLatestProductiveWindow(t *testing.T) {
	for _, scenario := range []string{"productive", "same exhausted page", "no semantic growth", "no new edge", "unconfirmed", "interrupted observation", "only replay", "special action", "outside window", "missing safe goal", "too late", "latest failed"} {
		t.Run(scenario, func(t *testing.T) {
			m := New(nil, nil, nil)
			cfg := Config{Package: "com.example", DurationSeconds: 1800, RequireFullDuration: true}
			start := time.Now().Add(-12 * time.Minute)
			if scenario == "too late" {
				start = time.Now().Add(-30*time.Minute + 39*time.Second)
			}
			m.config, m.state.StartedAt, m.state.Running, m.root = cfg, &start, true, "entry"
			root := &graphNode{activity: "com.example/.Home", semantic: "entry"}
			root.analysis.Actions = []Action{{ID: "one", Text: "One", Type: "tap"}, {ID: "two", Text: "Two", Type: "tap"}}
			m.nodes[m.root] = root
			spent := &graphNode{activity: "com.example/.Content", semantic: "second"}
			at := time.Now().Add(-5 * time.Minute)
			end := at.Add(relaunchObservationWindow)
			e := RelaunchEvent{Branch: frontierColdLaunch, Semantic: "first", RequestedAt: at, ConfirmedAt: &at,
				ObservedUntil: &end, Status: "observed", NewSemanticStates: 8, NewSemanticEdges: 8, Actions: 13}
			step := Step{At: at.Add(time.Second), WorkEvidence: WorkNewFrontier, directLanding: true}
			switch scenario {
			case "same exhausted page":
				spent.semantic = e.Semantic
			case "no semantic growth":
				e.NewSemanticStates = 0
			case "no new edge":
				e.NewSemanticEdges = 0
			case "unconfirmed":
				e.ConfirmedAt = nil
			case "interrupted observation":
				e.Status = "restarted"
			case "only replay":
				step.WorkEvidence = WorkRepeated
			case "special action":
				step.Action.SpecialKind = "ad"
			case "outside window":
				step.At = end
			case "missing safe goal":
				root.tried = map[string]bool{"one": true, "two": true}
			case "latest failed":
				m.state.Relaunches = append(m.state.Relaunches, e)
				e.Status = "command_failed"
			}
			m.state.Relaunches = append(m.state.Relaunches, e, RelaunchEvent{Branch: "ad_recovery_cycle", RequestedAt: end.Add(time.Minute)})
			m.steps = []Step{step}
			loop := &runLoop{pending: -1, exhaustedSemantic: spent.semantic, exhaustedCaptures: 2,
				exhaustionRecoveries: map[string]int{spent.semantic: 2}}
			signal := m.allowExhaustionRecovery(cfg, spent, loop)
			if scenario != "productive" {
				if signal != loopWaitFrontier || loop.frontierLauncherGoal != nil {
					t.Fatalf("unexpected signal %v goal %+v", signal, loop.frontierLauncherGoal)
				}
				return
			}
			for i := 1; i <= 2; i++ {
				if signal != loopRestart || loop.frontierColdPending || loop.frontierLauncherAttempts != i {
					t.Fatalf("expected warm attempt %d, got %v %+v", i, signal, loop.frontierLauncherGoal)
				}
				goal := loop.frontierLauncherGoal
				m.noteRecovery(recoverySource{Activity: spent.activity, Semantic: spent.semantic, TargetSemantic: goal.TargetSemantic, TargetActionID: goal.TargetActionID},
					"frontier_launcher", "", time.Now(), nil)
				loop.frontierLauncherAfter = time.Time{}
				signal = m.allowExhaustionRecovery(cfg, spent, loop)
			}
			if signal != loopRestart || !loop.frontierColdPending || loop.frontierLauncherAttempts != 0 {
				t.Fatalf("two failed warm attempts did not allow the second cold launch")
			}
			m.state.Relaunches = append(m.state.Relaunches, RelaunchEvent{Branch: frontierColdLaunch})
			loop.frontierColdPending = false
			if signal = m.allowExhaustionRecovery(cfg, spent, loop); signal != loopWaitFrontier {
				t.Fatalf("budget allowed another sequence: %v", signal)
			}
		})
	}
}

func TestProductiveColdLaunchRevisitingExhaustedPageRequiresNewGoal(t *testing.T) {
	for _, child := range []bool{false, true} {
		t.Run(fmt.Sprintf("goal_in_child_%t", child), func(t *testing.T) {
			m := New(nil, nil, nil)
			cfg := Config{Package: "com.example", DurationSeconds: 1800, RequireFullDuration: true}
			start := time.Now().Add(-12 * time.Minute)
			m.config, m.state.StartedAt, m.state.Running, m.root = cfg, &start, true, "home"
			entry := &graphNode{semantic: "home", activity: "com.example/.Home", analysis: Analysis{Fingerprint: "home"}}
			m.nodes["home"] = entry
			target := entry
			if child {
				entry.analysis.Actions = []Action{{ID: "open", Text: "Browse", Type: "tap"}}
				entry.tried = map[string]bool{"open": true}
				target = &graphNode{semantic: "list", activity: entry.activity, analysis: Analysis{Fingerprint: "list"}}
				m.nodes["list"] = target
				m.edges = []GraphEdge{{From: "home", To: "list", ActionID: "open", fromSemantic: "home", toSemantic: "list", DirectNavigation: true}}
			}
			target.analysis.Actions = []Action{{ID: "old", Type: "tap", Text: "Details"}, {ID: "new", Type: "tap", Text: "Help"}}
			spent := &graphNode{semantic: "spent", activity: "com.example/.Content"}
			loop := &runLoop{pending: -1, exhaustedSemantic: spent.semantic, exhaustedCaptures: 2,
				exhaustionRecoveries: map[string]int{spent.semantic: 2}}
			// Two productive cold windows used the same target from different stuck pages.
			// This time we returned to the second page, with one different goal available.
			for i, source := range []string{"first", spent.semantic} {
				at := start.Add(time.Duration(i+1) * time.Minute)
				end := at.Add(relaunchObservationWindow)
				m.state.Relaunches = append(m.state.Relaunches, RelaunchEvent{Branch: frontierColdLaunch, Semantic: source,
					TargetSemantic: target.semantic, TargetActionID: "old", RequestedAt: at, ConfirmedAt: &at, ObservedUntil: &end,
					Status: "observed", NewSemanticStates: 2, NewSemanticEdges: 2})
				m.steps = append(m.steps, Step{At: at.Add(time.Second), WorkEvidence: WorkNewFrontier, directLanding: true})
			}
			if got := m.allowExhaustionRecovery(cfg, spent, loop); got != loopRestart || loop.frontierColdPending || loop.frontierLauncherGoal.TargetActionID != "new" {
				t.Fatalf("warm selection %v %+v", got, loop.frontierLauncherGoal)
			}
			m.noteRecovery(recoverySource{Activity: spent.activity, Semantic: spent.semantic, TargetSemantic: target.semantic, TargetActionID: "new"},
				"frontier_launcher", "", time.Now(), nil)
			loop.frontierLauncherAfter = time.Time{}
			if got := m.allowExhaustionRecovery(cfg, spent, loop); got != loopRestart || !loop.frontierColdPending || loop.frontierLauncherGoal.TargetActionID != "new" {
				t.Fatalf("cold selection %v %+v", got, loop.frontierLauncherGoal)
			}
			at := time.Now().Add(-time.Minute)
			end := at.Add(relaunchObservationWindow)
			m.state.Relaunches = append(m.state.Relaunches, RelaunchEvent{Branch: frontierColdLaunch, Semantic: spent.semantic,
				TargetSemantic: target.semantic, TargetActionID: "new", RequestedAt: at, ConfirmedAt: &at, ObservedUntil: &end,
				Status: "observed", NewSemanticStates: 1, NewSemanticEdges: 1})
			m.steps = append(m.steps, Step{At: at.Add(time.Second), WorkEvidence: WorkNewFrontier, directLanding: true})
			loop.frontierColdPending = false
			if got, _ := m.frontierLauncherWork(cfg, spent, loop); got != nil {
				t.Fatalf("exhausted page reused a spent cold goal %+v", got)
			}
		})
	}
}

func TestFrontierAfterOnboardingRequiresObservedLanding(t *testing.T) {
	for _, mode := range []string{"forward", "special_forward", "cold_launch", "unrelated_child", "later_wizard", "recovery", "visible_back", "gap", "changed_semantic"} {
		t.Run(mode, func(t *testing.T) {
			config := Config{Package: "com.example", DurationSeconds: 1800}
			m := New(nil, nil, nil)
			start := time.Now().Add(-24 * time.Minute)
			m.config, m.state.StartedAt, m.state.Running, m.root = config, &start, true, "wizard"
			wizard := &graphNode{activity: "com.example/.Intro", semantic: "wizard", onboarding: true}
			m.nodes[m.root] = wizard
			home := &graphNode{activity: "com.example/.Home", semantic: "home", tried: map[string]bool{},
				analysis: Analysis{Fingerprint: "home-layout", Actions: []Action{{ID: "browse", Type: "tap", Text: "Browse"}, {ID: "more", Type: "tap", Text: "Details"}}}}
			m.nodes[home.analysis.Fingerprint] = home
			loop := &runLoop{pending: -1, actionAttemptNumber: 1}
			advance := Step{From: "wizard", Destination: home.analysis.Fingerprint, At: time.Now().UTC(), Number: 1,
				Action: Action{Type: "tap", Text: "Continue"}, directLanding: true}
			switch mode {
			case "special_forward":
				advance.directLanding, advance.Action.SpecialKind = false, "onboarding"
				advance.SpecialLanding = &execution.SpecialLanding{Outcome: "changed", Foreground: config.Package, Activity: home.activity}
			case "cold_launch":
				at := time.Now().UTC()
				m.state.Relaunches = []RelaunchEvent{{ConfirmedAt: &at, RequestedAt: at.Add(-time.Second)}}
				m.activeRelaunch = 1
				advance.Action.Text = "Browse"
			case "unrelated_child":
				advance.Action.Text = "Help"
			case "later_wizard":
				loop.leftInitialOnboarding = true
			case "recovery":
				m.state.RecoveryActions = []RecoveryActionEvent{{RequestedAt: advance.At}}
			case "visible_back":
				home.analysis.Actions = append(home.analysis.Actions, Action{Type: "tap", Text: "Back"})
			case "gap":
				loop.familyObservationGap = true
			}
			m.steps = []Step{advance}
			m.chooseActionLocked(config, home, home.analysis, home.activity, loop)
			if mode == "changed_semantic" {
				home.semantic = "different"
			}
			terminal := &graphNode{semantic: "spent", activity: "com.example/.End", analysis: Analysis{Fingerprint: "spent"}}
			loop.exhaustedSemantic, loop.exhaustedCaptures = terminal.semantic, 2
			loop.exhaustionRecoveries = map[string]int{terminal.semantic: 2}
			got := m.chooseActionLocked(config, terminal, terminal.analysis, terminal.activity, loop)
			want := loopStop
			if mode == "forward" || mode == "special_forward" || mode == "cold_launch" {
				want = loopRestart
			}
			if got.signal != want || m.root != "wizard" || (want == loopRestart && loop.frontierLauncherGoal.TargetSemantic != "home") {
				t.Fatalf("signal=%v want=%v root=%q entry=%q goal=%+v", got.signal, want, m.root, loop.postOnboardingEntry, loop.frontierLauncherGoal)
			}
		})
	}
}

func TestLocalExhaustionPreservesTerminalBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		root   Action
		budget time.Duration
	}{
		{"only unnamed input", Action{ID: "opaque", Type: "tap"}, time.Minute},
		{"only destructive control", Action{ID: "remove", Type: "tap", Text: "Delete Account"}, time.Minute},
		{"no controls", Action{}, time.Minute},
		{"too little time", Action{ID: "info", Type: "tap", Text: "Details"}, 3 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(nil, nil, nil)
			start := time.Now().Add(tc.budget - time.Minute)
			config := Config{Package: "com.example", DurationSeconds: 60}
			m.state.Running, m.state.StartedAt, m.root = true, &start, "entry"
			m.nodes["entry"] = &graphNode{activity: "com.example/.Start", semantic: "home", analysis: Analysis{Actions: []Action{tc.root}}}
			m.nodes["orphan"] = &graphNode{activity: "com.example/.Details", semantic: "orphan", analysis: Analysis{Actions: []Action{{ID: "fresh", Type: "tap", Text: "Details"}}}}
			terminal := &graphNode{activity: "com.example/.Main", semantic: "terminal"}
			loop := &runLoop{exhaustedSemantic: terminal.semantic, exhaustedCaptures: 2, exhaustionRecoveries: map[string]int{terminal.semantic: 2}}
			if got := m.chooseActionLocked(config, terminal, terminal.analysis, terminal.activity, loop); got.signal != loopStop || m.state.StopReason != "frontier_exhausted" {
				t.Fatalf("terminal selected %+v; reason = %s", got, m.state.StopReason)
			}
		})
	}
}

func TestExhaustedActivityBacksOutBeforeColdStart(t *testing.T) {
	device := &scriptedDevice{}
	manager := New(device, device, device)
	config := Config{Package: "com.example"}
	loop := &runLoop{}
	if _, err := manager.restartExhaustedTarget(context.Background(), config, loop, "com.example/.RuleActivity"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.restartExhaustedTarget(context.Background(), config, loop, "com.example/.RuleActivity"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.restartExhaustedTarget(context.Background(), config, loop, "com.example/.RuleActivity"); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.restartExhaustedTarget(context.Background(), config, loop, "com.example/.RuleActivity"); err != nil {
		t.Fatal(err)
	}
	cold, err := manager.restartExhaustedTarget(context.Background(), config, loop, "com.example/.RuleActivity")
	if err != nil || !cold {
		t.Fatal(err)
	}
	device.mu.Lock()
	defer device.mu.Unlock()
	joined := make([]string, 0, len(device.commands))
	for _, command := range device.commands {
		joined = append(joined, strings.Join(command, " "))
	}
	commands := strings.Join(joined, "\n")
	if commands != "cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.LAUNCHER -p com.example\ninput keyevent BACK\nwm size\ninput swipe 8 1200 360 1200 350\ninput swipe 1072 1200 720 1200 350\ninput swipe 540 360 540 1320 350\nam force-stop com.example\nsh /system/bin/monkey -p com.example -c android.intent.category.LAUNCHER 1" {
		t.Fatalf("commands =\n%s", commands)
	}
	if manager.State().Recoveries != 5 || loop.escapeActivity != "" || loop.escapeAttempts != 0 {
		t.Fatalf("recoveries=%d activity=%s attempts=%d", manager.State().Recoveries, loop.escapeActivity, loop.escapeAttempts)
	}
}

const unhandledConsentHierarchy = `<hierarchy><node package="com.example" class="android.widget.FrameLayout" bounds="[0,0][400,400]" enabled="true" visible-to-user="true"><node package="com.example" class="android.widget.TextView" text="Privacy Policy" bounds="[0,0][400,80]" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.TextView" text="By tapping below" bounds="[0,100][400,180]" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" text="Decline" bounds="[0,200][200,300]" clickable="true" enabled="true" visible-to-user="true"/></node></hierarchy>`

func TestEscapeRestartsAtBackAfterResumingOrdinaryExploration(t *testing.T) {
	for _, singleActivity := range []bool{false, true} {
		t.Run(fmt.Sprintf("singleActivity=%t", singleActivity), func(t *testing.T) {
			ctx := context.Background()
			device := &fakeDevice{foreground: "com.example"}
			m := New(device, device, device)
			loop := &runLoop{pending: -1}
			config := Config{Package: "com.example", RequestID: "continuous-escape"}
			main, _ := device.ForegroundActivity(ctx)
			detail := "com.example/.Detail"
			if singleActivity {
				detail = main
			}
			for i := 0; i < maxStuckEscapeAttempts+2; i++ {
				card := Action{ID: fmt.Sprint(i), Text: fmt.Sprintf("Item %c", 'A'+i), Type: "tap"}
				list := m.recordPageLocked(config, &Analysis{Fingerprint: "list-" + card.ID, Actions: []Action{card}}, main, loop)
				if loop.escapeAttempts != 0 {
					t.Fatalf("attempts survived return to list: %d", loop.escapeAttempts)
				}
				m.mu.Lock()
				choice := m.chooseActionLocked(config, list, list.analysis, main, loop)
				if choice.action != card || m.executeChosen(ctx, config, loop, list, list.analysis, main, card) != loopContinue {
					t.Fatalf("list entry %s not executed", card.ID)
				}
				var choiceAtDetail chosenAction
				for capture := 0; capture < minimumExhaustedCapturesBeforeStop; capture++ {
					node := m.recordPageLocked(config, &Analysis{Fingerprint: "detail"}, detail, loop)
					choiceAtDetail = m.chooseActionLocked(config, node, node.analysis, detail, loop)
				}
				if choiceAtDetail.signal != loopRestart {
					t.Fatalf("visit %d got signal %d", i, choiceAtDetail.signal)
				}
				if err := m.runRestart(ctx, config, loop, detail, pageGeneration{activity: detail}); err != nil {
					t.Fatal(err)
				}
				if got := strings.Join(device.commands[len(device.commands)-1], " "); got != "input keyevent BACK" {
					t.Fatalf("visit %d got %s", i, got)
				}
			}
			if len(m.state.Relaunches) != 0 {
				t.Fatalf("unnecessary relaunches: %+v", m.state.Relaunches)
			}
		})
	}
}

func TestContinuouslyExhaustedPageCompletesOneEscapeLadder(t *testing.T) {
	ctx := context.Background()
	device := &scriptedDevice{}
	m := New(device, device, device)
	m.state.Running = true
	loop := &runLoop{pending: -1}
	config := Config{Package: "com.example"}
	activity := "com.example/.Detail"
	for i := 0; i < 20; i++ {
		// Raw layouts change, but all captures still describe the same empty page.
		node := m.recordPageLocked(config, &Analysis{Fingerprint: fmt.Sprint(i)}, activity, loop)
		choice := m.chooseActionLocked(config, node, node.analysis, activity, loop)
		switch choice.signal {
		case loopRestart:
			if err := m.runRestart(ctx, config, loop, activity, pageGeneration{activity: activity}); err != nil {
				t.Fatal(err)
			}
		case loopStop:
			if len(m.state.Relaunches) != 1 || m.state.Relaunches[0].Branch != "escape_ladder_exhausted" ||
				m.state.Relaunches[0].ExecutedAt == nil || m.state.Recoveries != maxStuckEscapeAttempts+1 || m.state.StopReason != "frontier_exhausted" {
				t.Fatalf("recoveries=%d relaunches=%+v stop=%s", m.state.Recoveries, m.state.Relaunches, m.state.StopReason)
			}
			return
		}
	}
	t.Fatal("persistent exhaustion never stopped")
}

func TestEmptyFocusBetweenExhaustedCapturesPreservesRecovery(t *testing.T) {
	ctx := context.Background()
	device := &scriptedDevice{}
	m := New(device, device, device)
	m.state.Running = true
	loop := &runLoop{pending: -1}
	config := Config{Package: "com.example"}
	activity := "com.example/.Detail"
	page := Analysis{Fingerprint: "detail"}
	for i := 0; i < 20; i++ {
		loop.observeRecoveryFocus(config.Package, activity)
		node := m.recordPageLocked(config, &page, activity, loop)
		switch m.chooseActionLocked(config, node, page, activity, loop).signal {
		case loopRestart:
			if err := m.runRestart(ctx, config, loop, activity, pageGeneration{activity: activity}); err != nil {
				t.Fatal(err)
			}
			loop.observeRecoveryFocus("", "")
			if loop.recoverySource != (recoverySource{}) || m.recoverOffTarget(ctx, config, loop, "", "", "") != loopContinue {
				t.Fatalf("unknown focus was attributed to a page: %+v", loop.recoverySource)
			}
		case loopStop:
			if len(m.state.Relaunches) != 1 || m.state.Relaunches[0].ExecutedAt == nil || m.state.Recoveries != maxStuckEscapeAttempts+1 || m.state.StopReason != "frontier_exhausted" {
				t.Fatalf("ended with %d recoveries and %d relaunches, reason=%s", m.state.Recoveries, len(m.state.Relaunches), m.state.StopReason)
			}
			return
		}
	}
	t.Fatal("recovery did not finish")
}

func TestConfirmedFocusChangeAfterGapEndsEscape(t *testing.T) {
	for _, tc := range []struct {
		name, pkg, activity string
	}{
		{"differentActivity", "com.example", "com.example/.List"},
		{"differentPackageWithoutActivity", "com.other", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loop := &runLoop{}
			loop.observeRecoveryFocus("com.example", "com.example/.Detail")
			loop.escapeActivity, loop.escapePage, loop.escapeAttempts = "com.example/.Detail", "detail", 2
			loop.revisitedEntry = &navigationEntry{destination: "detail"}
			loop.observeRecoveryFocus("com.example", "")
			loop.observeRecoveryFocus("", "")
			if loop.escapeAttempts != 2 || loop.revisitedEntry == nil {
				t.Fatal("missing focus ended a recovery episode")
			}
			loop.observeRecoveryFocus(tc.pkg, tc.activity)
			if loop.escapeAttempts != 0 || loop.revisitedEntry != nil || loop.lastFocusActivity != tc.activity ||
				loop.recoverySource != (recoverySource{Foreground: tc.pkg, Activity: tc.activity}) {
				t.Fatalf("changed focus did not end recovery: attempts=%d focus=%+v", loop.escapeAttempts, loop.recoverySource)
			}
		})
	}
}

func TestTimedUnhandledSpecialSceneRestarts(t *testing.T) {
	manager := New(nil, nil, nil)
	now := time.Now().UTC()
	manager.state.Running = true
	manager.state.StartedAt = &now
	loop := &runLoop{}
	const paywall = `<hierarchy><node package="com.example" text="Start trial" clickable="true" bounds="[0,0][100,50]"/></hierarchy>`
	signal := manager.handleSpecialScene(context.Background(), Config{Package: "com.example", DurationSeconds: 60, SpecialHandling: SpecialHandling{PaywallPolicy: policyDismiss}}, loop, "com.example", "com.example/.Main", "", paywall)
	if signal != loopRestart || manager.state.StopReason != "" || !manager.state.Running {
		t.Fatalf("signal=%v state=%#v", signal, manager.state)
	}
}

func TestUnavailableConsentChoiceStopsTimedSession(t *testing.T) {
	for _, consentPolicy := range []string{policyPause, policyAccept} {
		t.Run(consentPolicy, func(t *testing.T) {
			manager := New(nil, nil, nil)
			now := time.Now().UTC()
			manager.state.Running = true
			manager.state.StartedAt = &now
			loop := &runLoop{}
			signal := manager.handleSpecialScene(context.Background(), Config{Package: "com.example", DurationSeconds: 60, SpecialHandling: SpecialHandling{ConsentPolicy: consentPolicy}}, loop, "com.example", "com.example/.Main", "", unhandledConsentHierarchy)
			if signal != loopStop || manager.state.StopReason != "policy_required" {
				t.Fatalf("signal=%v reason=%s", signal, manager.state.StopReason)
			}
		})
	}
}

func TestTimedExternalRecoveryColdStartsAfterBoundedAttempts(t *testing.T) {
	device := &scriptedDevice{foreground: "com.other"}
	manager := New(device, device, device)
	now := time.Now().UTC()
	manager.state.Running = true
	manager.state.StartedAt = &now
	loop := &runLoop{pending: -1, externalAttempts: map[string]int{"com.other": 3}, startupReleased: true, exhaustedCaptures: 2}
	signal := manager.recoverOffTarget(context.Background(), Config{Package: "com.example", DurationSeconds: 60, IntervalMillis: 100}, loop, "com.other", "com.other/.Main", "")
	if signal != loopContinue || manager.State().StopReason != "" || len(loop.externalAttempts) != 0 || loop.startupReleased || loop.exhaustedCaptures != 0 || !loop.initialSettleUntil.After(now) {
		t.Fatalf("signal=%v reason=%s attempts=%v released=%v until=%s", signal, manager.State().StopReason, loop.externalAttempts, loop.startupReleased, loop.initialSettleUntil)
	}
	device.mu.Lock()
	defer device.mu.Unlock()
	joined := make([]string, 0, len(device.commands))
	for _, command := range device.commands {
		joined = append(joined, strings.Join(command, " "))
	}
	commands := strings.Join(joined, "\n")
	if commands != "am force-stop com.example\nsh /system/bin/monkey -p com.example -c android.intent.category.LAUNCHER 1" {
		t.Fatalf("commands =\n%s", commands)
	}
}

func TestForeignAdReturnsToTargetWithoutStartingAdRecovery(t *testing.T) {
	const target, foreign = "example.target", "example.other"
	config := Config{Package: target, DurationSeconds: 60, IntervalMillis: 100}
	if err := config.SpecialHandling.normalize(); err != nil {
		t.Fatal(err)
	}
	for _, component := range []string{"com.google.android.gms.ads.AdActivity", ".Feed"} {
		t.Run(component, func(t *testing.T) {
			device := &scriptedDevice{foreground: foreign}
			manager := New(device, device, device)
			loop := &runLoop{pending: -1, externalAttempts: map[string]int{}, specialAttempts: map[string]int{}}
			activity := foreign + "/" + component
			ctx := context.Background()
			tree := `<hierarchy><node package="example.other" text="Sponsored"/><node package="example.other" text="Close ad" bounds="[10,10][50,50]" clickable="true"/></hierarchy>`
			if got := manager.handleSpecialScene(ctx, config, loop, foreign, activity, "", tree); got != loopNext {
				t.Fatalf("foreign page consumed special dispatch: %v", got)
			}
			if got := manager.recoverOffTarget(ctx, config, loop, foreign, activity, ""); got != loopContinue {
				t.Fatalf("external recovery signal = %v", got)
			}
			state := manager.State()
			if state.AdEncounters != 0 || state.AdRecoveryAttempts != 0 || loop.adRecoveryCycleKey != "" ||
				len(state.RecoveryActions) != 1 || state.RecoveryActions[0].Branch != "external_back_and_resume" {
				t.Fatalf("ad encounters=%d attempts=%d cycle=%q recoveries=%+v", state.AdEncounters, state.AdRecoveryAttempts, loop.adRecoveryCycleKey, state.RecoveryActions)
			}
		})
	}
}

func TestAdRecoveryCycleEscalatesAcrossExternalSurfaces(t *testing.T) {
	device := &scriptedDevice{foreground: "com.android.vending"}
	manager := New(device, device, device)
	now := time.Now().UTC()
	manager.state.Running = true
	manager.state.StartedAt = &now
	config := Config{Package: "com.example", DurationSeconds: 60, IntervalMillis: 100}
	loop := &runLoop{
		pending:                 -1,
		externalAttempts:        map[string]int{},
		adRecoveryCycleKey:      "com.example|com.example/com.google.android.gms.ads.AdActivity",
		adRecoveryCycleAttempts: maxAdRecoveryCycleAttempts - 1,
	}
	signal := manager.recoverOffTarget(context.Background(), config, loop, "com.android.vending", "com.android.vending/com.google.android.finsky.activities.MainActivity", "")
	if signal != loopContinue || manager.State().StopReason != "" {
		t.Fatalf("signal=%v reason=%s", signal, manager.State().StopReason)
	}
	state := manager.State()
	if state.AdRecoveryAttempts != 1 || len(state.Relaunches) != 1 || state.Relaunches[0].Branch != "ad_recovery_cycle" {
		t.Fatalf("ad recovery state=%+v relaunches=%+v", state.AdRecoveryAttempts, state.Relaunches)
	}
	device.mu.Lock()
	defer device.mu.Unlock()
	commands := strings.Join(flattenCommands(device.commands), "\n")
	if !strings.Contains(commands, "am force-stop com.example") || !strings.Contains(commands, "monkey -p com.example") {
		t.Fatalf("commands =\n%s", commands)
	}
}

func TestEmptyForegroundWaitsWithoutLeaving(t *testing.T) {
	device := &scriptedDevice{}
	manager := New(device, device, device)
	loop := &runLoop{pending: -1, externalAttempts: map[string]int{}}
	signal := manager.recoverOffTarget(context.Background(), Config{Package: "com.example", IntervalMillis: 100}, loop, "", "", "")
	if signal != loopContinue || len(loop.externalAttempts) != 0 {
		t.Fatalf("signal=%v attempts=%v", signal, loop.externalAttempts)
	}
	device.mu.Lock()
	defer device.mu.Unlock()
	if len(device.commands) != 0 {
		t.Fatalf("commands = %#v", device.commands)
	}
}

func TestResolvedLauncherBacksOnceBeforeColdStart(t *testing.T) {
	device := &fixtureTestDevice{launcher: "com.example/.a.b"}
	manager := New(device, device, device)
	loop := &runLoop{}
	activity := "com.example/com.example.a.b"
	config := Config{Package: "com.example"}
	cold, err := manager.restartExhaustedTarget(context.Background(), config, loop, activity)
	if err != nil || cold || loop.escapeAttempts != 1 {
		t.Fatalf("cold=%v err=%v attempts=%d", cold, err, loop.escapeAttempts)
	}
	cold, err = manager.restartExhaustedTarget(context.Background(), config, loop, activity)
	if err != nil || !cold {
		t.Fatalf("second cold=%v err=%v", cold, err)
	}
	cold, err = manager.restartExhaustedTarget(context.Background(), config, loop, activity)
	if err != nil || cold {
		t.Fatalf("third cold=%v err=%v", cold, err)
	}
	device.mu.Lock()
	defer device.mu.Unlock()
	joined := strings.Join(flattenCommands(device.commands), "\n")
	if strings.Count(joined, "resolve-activity") != 1 || strings.Count(joined, "input keyevent BACK") != 1 || strings.Count(joined, "am force-stop com.example") != 1 || strings.Contains(joined, "input swipe") {
		t.Fatalf("commands =\n%s", joined)
	}
}

func TestBackToLauncherEvidenceIsPageLocal(t *testing.T) {
	ctx := context.Background()
	const pkg = "net.example"
	const activity = pkg + "/.RoutingActivity"
	device := &fixtureTestDevice{launcher: pkg + "/.LauncherAlias"}
	manager := New(device, device, device)
	loop := &runLoop{pending: -1}
	loop.observeRecoveryFocus(pkg, activity)
	if manager.isEntryRecovery(ctx, pkg, activity, "detail", loop) {
		t.Fatal("an unrelated class name was taken as evidence of an entry")
	}
	loop.escapeActivity, loop.escapePage, loop.escapeAttempts = activity, "dash", 1
	loop.observeRecoveryFocus("", "")
	loop.observeRecoveryFocus("com.android.launcher3", "com.android.launcher3/.Launcher")
	if !manager.isEntryRecovery(ctx, pkg, activity, "dash", loop) || manager.isEntryRecovery(ctx, pkg, activity, "detail", loop) {
		t.Fatal("BACK reaching the launcher should protect only the recorded source page")
	}
}

func TestUnseenTapsRotateBeforeARepeatedControl(t *testing.T) {
	manager := New(nil, nil, nil)
	now := time.Now().UTC()
	manager.state.Running = true
	manager.state.StartedAt = &now
	actions := []Action{
		{ID: "alpha", Type: "tap", Description: "Alpha", Class: "android.view.ViewGroup", X: 100, Y: 200, Bounds: Bounds{Left: 0, Top: 100, Right: 200, Bottom: 300}},
		{ID: "beta", Type: "tap", Description: "Beta", Class: "android.view.ViewGroup", X: 400, Y: 200, Bounds: Bounds{Left: 300, Top: 100, Right: 500, Bottom: 300}},
		{ID: "login", Type: "tap", Text: "Sign in", Class: "android.widget.Button", X: 300, Y: 800, Bounds: Bounds{Left: 100, Top: 700, Right: 500, Bottom: 900}},
	}
	seen := map[string]bool{}
	for index := 0; index < 2; index++ {
		analysis := Analysis{Fingerprint: string(rune('a' + index)), Actions: actions}
		node := &graphNode{semantic: "page", analysis: analysis, tried: map[string]bool{}, actionAttempts: map[string]int{}}
		choice := manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, node, analysis, "com.example/.MainActivity", &runLoop{})
		if choice.signal != loopNext || choice.action.Text == "Sign in" || seen[choice.action.Description] {
			t.Fatalf("choice=%+v seen=%v", choice.action, seen)
		}
		seen[choice.action.Description] = true
	}
	if len(seen) != 2 {
		t.Fatalf("seen=%v", seen)
	}
}

func TestLadderCooldownWaitsOnTheClock(t *testing.T) {
	manager := New(nil, nil, nil)
	now := time.Now().UTC()
	manager.state.Running = true
	manager.state.StartedAt = &now
	manager.state.Steps = 254
	node := &graphNode{semantic: "rewards", analysis: Analysis{Fingerprint: "fp"}, tried: map[string]bool{}, actionAttempts: map[string]int{}}
	loop := &runLoop{
		exhaustedSemantic: node.semantic, exhaustedCaptures: minimumExhaustedCapturesBeforeStop,
		ladderCooldownUntil: time.Now().Add(time.Minute),
	}
	manager.mu.Lock()
	choice := manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true, MaxBacktracks: 20}, node, node.analysis, "live.shorttv.apps/.MainActivity", loop)
	manager.mu.Unlock()
	if choice.signal != loopContinue || manager.state.StopReason != "" {
		t.Fatalf("signal=%v reason=%s", choice.signal, manager.state.StopReason)
	}
	loop.ladderCooldownUntil = time.Now().Add(-time.Second)
	loop.exhaustedCaptures = minimumExhaustedCapturesBeforeStop
	manager.mu.Lock()
	choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true, MaxBacktracks: 20}, node, node.analysis, "live.shorttv.apps/.MainActivity", loop)
	manager.mu.Unlock()
	if choice.signal != loopRestart {
		t.Fatalf("signal=%v", choice.signal)
	}
}

func TestExhaustedPageTapsVisibleBackBeforeRestart(t *testing.T) {
	manager := New(nil, nil, nil)
	now := time.Now().UTC()
	manager.state.Running = true
	manager.state.StartedAt = &now
	manager.blockedEdges = map[string]bool{}
	analysis := Analysis{Fingerprint: "page", Actions: []Action{
		{ID: "task", Type: "tap", ResourceID: "live.shorttv.apps:id/task_card_view"},
		{ID: "back", Type: "tap", ResourceID: "live.shorttv.apps:id/navigation_iv", Text: "Back"},
	}}
	node := &graphNode{semantic: "page", analysis: analysis, tried: map[string]bool{}, actionAttempts: map[string]int{}}
	for _, action := range analysis.Actions {
		manager.blockedEdges[explorationEdgeKey(node.semantic, semanticActionKey(action))] = true
	}
	choice := manager.chooseActionLocked(Config{DurationSeconds: 30, EnableScroll: true, Seed: 1}, node, analysis, "live.shorttv.apps/.MainActivity", &runLoop{exhaustedCaptures: 2, exhaustedSemantic: "page"})
	if choice.signal != loopNext || choice.action.ResourceID != "live.shorttv.apps:id/navigation_iv" {
		t.Fatalf("choice=%+v", choice)
	}
}

func TestHomeScreenResumeDoesNotForceStop(t *testing.T) {
	device := &scriptedDevice{foreground: "com.miui.home"}
	manager := New(device, device, device)
	manager.state.Running = true
	loop := &runLoop{pending: -1, externalAttempts: map[string]int{"com.miui.home": 3}}
	signal := manager.recoverOffTarget(context.Background(), Config{Package: "live.shorttv.apps", DurationSeconds: 60, IntervalMillis: 100}, loop, "com.miui.home", "com.miui.home/.Launcher", "")
	if signal != loopContinue || len(loop.externalAttempts) != 1 {
		t.Fatalf("signal=%v attempts=%v", signal, loop.externalAttempts)
	}
	device.mu.Lock()
	joined := strings.Join(flattenCommands(device.commands), "\n")
	device.mu.Unlock()
	if strings.Contains(joined, "force-stop") || strings.Contains(joined, "keyevent BACK") || strings.Count(joined, "monkey -p") != 1 {
		t.Fatalf("commands =\n%s", joined)
	}
	again := manager.recoverOffTarget(context.Background(), Config{Package: "live.shorttv.apps", DurationSeconds: 60, IntervalMillis: 100}, loop, "com.miui.home", "com.miui.home/.Launcher", "")
	if again != loopContinue {
		t.Fatalf("signal=%v", again)
	}
	device.mu.Lock()
	joined = strings.Join(flattenCommands(device.commands), "\n")
	device.mu.Unlock()
	if strings.Count(joined, "monkey -p") != 1 {
		t.Fatalf("home resume repeated:\n%s", joined)
	}
}

func TestSystemOverlayUsesHomeAfterBackAndDefersCleanup(t *testing.T) {
	device := &scriptedDevice{foreground: "NotificationShade"}
	manager := New(device, device, device)
	manager.state.Running = true
	loop := &runLoop{pending: -1, externalAttempts: map[string]int{"NotificationShade": 1}}
	config := Config{Package: "com.example", DurationSeconds: 60, IntervalMillis: 100}

	if signal := manager.recoverOffTarget(context.Background(), config, loop, "NotificationShade", "NotificationShade", ""); signal != loopContinue {
		t.Fatalf("signal=%v", signal)
	}
	if !loop.homeRecoveryPending || loop.homeRecoveryTarget != config.Package || loop.homeRecoverySurface != "NotificationShade" {
		t.Fatalf("home recovery state=%+v", loop)
	}
	device.mu.Lock()
	commands := strings.Join(flattenCommands(device.commands), "\n")
	device.mu.Unlock()
	if strings.Contains(commands, "keyevent BACK") || !strings.Contains(commands, "keyevent HOME") || !strings.Contains(commands, "monkey -p com.example") {
		t.Fatalf("commands=%s", commands)
	}

	before := len(strings.Split(commands, "\n"))
	if signal := manager.recoverOffTarget(context.Background(), config, loop, "NotificationShade", "NotificationShade", ""); signal != loopContinue {
		t.Fatalf("repeat signal=%v", signal)
	}
	device.mu.Lock()
	after := len(device.commands)
	device.mu.Unlock()
	if after != before {
		t.Fatalf("duplicate system escape commands=%d before=%d", after, before)
	}

	loop.observeRecoveryFocus(config.Package, config.Package+"/.MainActivity")
	loop.confirmHomeRecoveryFocus(config.Package, config.Package)
	if loop.homeRecoveryPending || loop.homeRecoveryTarget != "" || loop.homeRecoverySurface != "" || len(loop.externalAttempts) != 0 {
		t.Fatalf("recovery state was not cleared after target focus=%+v", loop)
	}
}

func TestSystemOverlayUsesBackBeforeHome(t *testing.T) {
	device := &scriptedDevice{foreground: "com.android.systemui"}
	manager := New(device, device, device)
	manager.state.Running = true
	loop := &runLoop{pending: -1, externalAttempts: map[string]int{}}
	config := Config{Package: "com.example", IntervalMillis: 100}

	if signal := manager.recoverOffTarget(context.Background(), config, loop, "com.android.systemui", "com.android.systemui/.NotificationShade", ""); signal != loopContinue {
		t.Fatalf("first signal=%v", signal)
	}
	device.mu.Lock()
	first := strings.Join(flattenCommands(device.commands), "\n")
	device.mu.Unlock()
	if !strings.Contains(first, "keyevent BACK") || strings.Contains(first, "keyevent HOME") {
		t.Fatalf("first recovery commands=%s", first)
	}

	if signal := manager.recoverOffTarget(context.Background(), config, loop, "com.android.systemui", "com.android.systemui/.NotificationShade", ""); signal != loopContinue {
		t.Fatalf("second signal=%v", signal)
	}
	device.mu.Lock()
	joined := strings.Join(flattenCommands(device.commands), "\n")
	device.mu.Unlock()
	if !strings.Contains(joined, "keyevent HOME") || strings.Count(joined, "keyevent HOME") != 1 {
		t.Fatalf("second recovery commands=%s", joined)
	}
}

func TestSettingsSurfaceUsesHomeAfterBack(t *testing.T) {
	device := &scriptedDevice{foreground: "com.android.settings"}
	manager := New(device, device, device)
	manager.state.Running = true
	loop := &runLoop{pending: -1, externalAttempts: map[string]int{"com.android.settings": 1}}
	config := Config{Package: "com.example", IntervalMillis: 100}
	if signal := manager.recoverOffTarget(context.Background(), config, loop, "com.android.settings", "com.android.settings/.Settings", ""); signal != loopContinue {
		t.Fatalf("signal=%v", signal)
	}
	device.mu.Lock()
	joined := strings.Join(flattenCommands(device.commands), "\n")
	device.mu.Unlock()
	if !strings.Contains(joined, "keyevent HOME") || !strings.Contains(joined, "monkey -p com.example") || strings.Contains(joined, "keyevent BACK") {
		t.Fatalf("settings recovery commands=%s", joined)
	}
}

func TestSystemOverlayHomeRecoveryHonorsExternalBudget(t *testing.T) {
	device := &scriptedDevice{foreground: "NotificationShade"}
	manager := New(device, device, device)
	manager.state.Running = true
	loop := &runLoop{pending: -1, externalAttempts: map[string]int{"NotificationShade": 1}}
	config := Config{Package: "com.example", IntervalMillis: 100}

	if signal := manager.recoverOffTarget(context.Background(), config, loop, "NotificationShade", "NotificationShade", ""); signal != loopContinue {
		t.Fatalf("first signal=%v", signal)
	}
	loop.settleUntil = time.Now().Add(-time.Second)
	if signal := manager.recoverOffTarget(context.Background(), config, loop, "NotificationShade", "NotificationShade", ""); signal != loopContinue {
		t.Fatalf("second signal=%v", signal)
	}
	loop.settleUntil = time.Now().Add(-time.Second)
	if signal := manager.recoverOffTarget(context.Background(), config, loop, "NotificationShade", "NotificationShade", ""); signal != loopContinue {
		t.Fatalf("budget signal=%v", signal)
	}
	if len(loop.externalAttempts) != 0 {
		t.Fatalf("external budget was not reset=%v", loop.externalAttempts)
	}
	device.mu.Lock()
	joined := strings.Join(flattenCommands(device.commands), "\n")
	device.mu.Unlock()
	if !strings.Contains(joined, "am force-stop com.example") {
		t.Fatalf("bounded recovery did not cold restart target=%s", joined)
	}
	if strings.Count(joined, "keyevent HOME") != 1 {
		t.Fatalf("HOME escape repeated despite per-surface limit=%s", joined)
	}
}

func TestOrdinaryExternalRecoveryDoesNotUseHome(t *testing.T) {
	device := &scriptedDevice{foreground: "com.other"}
	manager := New(device, device, device)
	manager.state.Running = true
	loop := &runLoop{pending: -1, externalAttempts: map[string]int{"com.other": 1}}
	if signal := manager.recoverOffTarget(context.Background(), Config{Package: "com.example", IntervalMillis: 100}, loop, "com.other", "com.other/.Main", ""); signal != loopContinue {
		t.Fatalf("signal=%v", signal)
	}
	device.mu.Lock()
	joined := strings.Join(flattenCommands(device.commands), "\n")
	device.mu.Unlock()
	if !strings.Contains(joined, "keyevent BACK") || strings.Contains(joined, "keyevent HOME") {
		t.Fatalf("ordinary external recovery commands=%s", joined)
	}
}

func TestEntryBackResumesWithoutBackingExternalApp(t *testing.T) {
	const pkg, entry = "com.example", "com.example/.Entry"
	for _, tc := range []struct {
		name, external string
		mutate         func(*Manager, *runLoop)
		resumeOnly     bool
	}{
		{name: "immediate outside landing", external: "org.other", resumeOnly: true},
		{name: "intervening input attempt", external: "org.other", mutate: func(_ *Manager, l *runLoop) { l.actionAttemptNumber++ }},
		{name: "intervening recovery", external: "org.other", mutate: func(m *Manager, _ *runLoop) {
			m.noteRecovery(recoverySource{}, "handoff_back", "", time.Now(), nil)
		}},
		{name: "entry remained foreground", external: "org.other", mutate: func(_ *Manager, l *runLoop) { l.observeRecoveryFocus(pkg, entry) }},
		{name: "system picker", external: "com.google.android.providers.media.module"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dev := &scriptedDevice{foreground: pkg}
			m := New(dev, dev, dev)
			m.state.Running = true
			config := Config{Package: pkg}
			loop := &runLoop{pending: -1, launcherLookupDone: true, launcherComponent: entry,
				externalAttempts: map[string]int{}, exhaustionRecoveries: map[string]int{"spent": 1}}
			loop.observeRecoveryFocus(pkg, entry)
			loop.recoverySource = recoverySource{Activity: entry, Foreground: pkg, Semantic: "spent", Reason: "frontier_exhausted"}
			if err := m.runRestart(context.Background(), config, loop, entry, pageGeneration{}); err != nil {
				t.Fatal(err)
			}
			if b := loop.entryBack; b == nil || b.semantic != "spent" {
				t.Fatal("missing entry back")
			}
			if tc.mutate != nil {
				tc.mutate(m, loop)
			}
			foreign := tc.external + "/.Main"
			loop.observeRecoveryFocus(tc.external, foreign)
			loop.settleUntil = time.Time{}
			m.recoverOffTarget(context.Background(), config, loop, tc.external, foreign, "")
			events := m.state.RecoveryActions
			if got := events[len(events)-1]; got.Status != "executed" || (got.Branch == "entry_back_resume") != tc.resumeOnly {
				t.Fatalf("unexpected resume after entry back: %+v", got)
			}
			commands := strings.Join(flattenCommands(dev.commands), "\n")
			if got := strings.Count(commands, "keyevent BACK"); (got == 1) != tc.resumeOnly || !strings.Contains(commands, "monkey -p "+pkg) {
				t.Fatalf("commands = %s", commands)
			}
			if tc.resumeOnly {
				loop.observeRecoveryFocus(pkg, entry)
				n := &graphNode{semantic: "spent", activity: entry}
				if got := m.allowExhaustionRecovery(config, n, loop); got != loopStop || m.state.StopReason != "frontier_exhausted" {
					t.Fatalf("same exhausted entry requested another BACK: %v %s", got, m.state.StopReason)
				}
			}
		})
	}
}

func TestEntryBackDoesNotExhaustNewWork(t *testing.T) {
	b := entryBackRecovery{activity: "app/.Entry", semantic: "entry", attempt: 5, resumed: true}
	node := &graphNode{activity: b.activity, semantic: b.semantic}
	for _, tc := range []struct {
		attempt, recoveries int
		semantic            string
	}{
		{6, 1, "entry"}, {5, 0, "entry"}, {5, 1, "another"},
	} {
		m := New(nil, nil, nil)
		node.semantic = tc.semantic
		loop := &runLoop{entryBack: &b, actionAttemptNumber: tc.attempt, exhaustionRecoveries: map[string]int{tc.semantic: tc.recoveries}}
		if got := m.allowExhaustionRecovery(Config{}, node, loop); got != loopNext {
			t.Fatalf("new work lost its recovery budget: %+v", tc)
		}
	}
}

func flattenCommands(commands [][]string) []string {
	joined := make([]string, 0, len(commands))
	for _, command := range commands {
		joined = append(joined, strings.Join(command, " "))
	}
	return joined
}

func TestExternalRecoveryRelaunchesAfterBoundedAttempts(t *testing.T) {
	device := &scriptedDevice{foreground: "com.other"}
	manager := New(device, device, device)
	manager.state.Running = true
	loop := &runLoop{pending: -1, externalAttempts: map[string]int{"com.other": 3}}
	signal := manager.recoverOffTarget(context.Background(), Config{Package: "com.example", IntervalMillis: 100}, loop, "com.other", "com.other/.Main", "")
	if signal != loopContinue || manager.State().StopReason == "safety_stop" {
		t.Fatalf("signal=%v reason=%s err=%s", signal, manager.State().StopReason, manager.State().Error)
	}
	device.mu.Lock()
	defer device.mu.Unlock()
	joined := strings.Join(flattenCommands(device.commands), "\n")
	if !strings.Contains(joined, "force-stop com.example") || !strings.Contains(joined, "monkey -p com.example") {
		t.Fatalf("commands =\n%s", joined)
	}
}
func TestBackControlUsesAccessibleMeaning(t *testing.T) {
	for _, tc := range []struct {
		id, text, description string
		want                  bool
	}{
		{"sample:id/arbitrary", "←", "Navigate up", true},
		{"sample:id/back", "", "", true},
		{"sample:id/back", "Open drawer", "", false},
		{"sample:id/navigation_iv", "", "", false},
		{"sample:id/background", "", "", false},
	} {
		if got := isVisibleBackControl(Action{Type: "tap", ResourceID: tc.id, Text: tc.text, Description: tc.description}); got != tc.want {
			t.Errorf("isVisibleBackControl(%+v) = %v", tc, got)
		}
	}
}
