package exploration

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func TestReachedReplayGoalBeforeRepeatedLocalAction(t *testing.T) {
	scroll := Action{ID: "scroll", Type: "swipe", Direction: "forward"}
	goal := Action{ID: "details", Type: "tap", Text: "Details"}
	for _, test := range []struct {
		name   string
		change func(*graphNode, *Step, *runLoop)
		want   Action
	}{
		{name: "verified final landing", want: goal},
		{name: "unexpected hop landed at final goal", change: func(_ *graphNode, s *Step, _ *runLoop) {
			s.ReplayLanding.ExpectedSemantic = "intermediate"
			s.ReplayLanding.Outcome = "mismatched"
		}, want: goal},
		{name: "unverified plan retains new ordinary action", change: func(n *graphNode, _ *Step, _ *runLoop) {
			delete(n.actionAttempts, scroll.ID)
		}, want: scroll},
		{name: "goal absent from live actions", change: func(n *graphNode, _ *Step, _ *runLoop) {
			n.analysis.Actions = []Action{scroll}
		}, want: scroll},
		{name: "goal already tried", change: func(n *graphNode, _ *Step, _ *runLoop) {
			n.tried[goal.ID] = true
		}, want: scroll},
		{name: "unsafe goal", change: func(n *graphNode, _ *Step, _ *runLoop) {
			n.analysis.Actions[1].Text = "Delete my account"
		}, want: scroll},
		{name: "intermediate page", change: func(_ *graphNode, s *Step, _ *runLoop) {
			s.ReplayLanding.TargetSemantic = "later"
		}, want: scroll},
		{name: "page changed since landing", change: func(_ *graphNode, s *Step, _ *runLoop) {
			s.Destination = "older-snapshot"
		}, want: scroll},
		{name: "interrupted observation", change: func(_ *graphNode, s *Step, _ *runLoop) {
			s.Interruption = &StepInterruption{}
		}, want: scroll},
		{name: "intervening unsuccessful input", change: func(_ *graphNode, _ *Step, l *runLoop) {
			l.actionAttemptNumber++
		}, want: scroll},
		{name: "onboarding policy", change: func(_ *graphNode, _ *Step, l *runLoop) {
			l.onboardingActive = true
		}, want: scroll},
	} {
		t.Run(test.name, func(t *testing.T) {
			device := &fakeDevice{foreground: "com.example"}
			m := New(device, device, device)
			config := Config{RequestID: "goal", Package: "com.example", EnableScroll: true}
			loop := &runLoop{actionAttemptNumber: 17}
			activity, _ := device.ForegroundActivity(context.Background())
			node := &graphNode{activity: activity, semantic: "list",
				analysis: Analysis{Fingerprint: "live", Actions: []Action{scroll, goal}},
				tried:    map[string]bool{}, actionAttempts: map[string]int{scroll.ID: 1},
				nonScrollSelections: maxNonScrollSelectionsBeforeScroll}
			m.steps = []Step{{Number: 17, directLanding: true, Destination: "live",
				ReplayLanding: &ReplayLanding{ExpectedSemantic: "list", ActualSemantic: "list",
					TargetSemantic: "list", TargetActionID: goal.ID, Outcome: "matched"}}}
			if test.change != nil {
				test.change(node, &m.steps[0], loop)
			}
			choice := m.chooseActionLocked(config, node, node.analysis, node.activity, loop)
			if choice.signal != loopNext || choice.action != test.want || loop.plannedLanding != nil {
				t.Fatalf("local choice %+v with plan %+v, want %s", choice, loop.plannedLanding, test.want.ID)
			}
			if (loop.replacedRepeatedActionID == scroll.ID) != (test.want == goal) {
				t.Fatalf("replacement evidence %q for %s", loop.replacedRepeatedActionID, choice.action.ID)
			}
			m.mu.Lock()
			if m.executeChosen(context.Background(), config, loop, node, node.analysis, activity, choice.action) != loopContinue {
				t.Fatal("local selection failed to execute")
			}
			steps := m.Steps()
			last := steps[len(steps)-1]
			if last.Action != test.want || (last.ReplacedRepeatedActionID == scroll.ID) != (test.want == goal) {
				t.Fatalf("missing executed selection evidence: %+v", last)
			}
			if receipts := m.receipts.All(); len(receipts) != 1 || receipts[0].PolicyRisk != "clean" {
				t.Fatalf("ordinary execution missing policy evidence: %+v", receipts)
			}
		})
	}
}

func newExactReplayScenario(t *testing.T) (parentScenario, Action, Action) {
	t.Helper()
	xml := plannedButtonXML + localButtonXML
	s := newParentScenario(t, xml, xml)
	hop := s.m.steps[0].ReplayLanding
	hop.ExpectedActivity, hop.ParentRoute = "", nil
	hop.ExpectedSemantic, hop.Outcome = s.live.semantic, "matched"
	goal, other := s.live.analysis.Actions[0], s.live.analysis.Actions[1]
	s.loop.expandedChoices = map[string]bool{other.ID: true}
	return s, goal, other
}

func TestReachedReplayGoalBeforeFreshLocalAction(t *testing.T) {
	for _, changed := range []bool{false, true} {
		s, goal, _ := newExactReplayScenario(t)
		next := s.m.chooseActionLocked(s.config, s.live, s.live.analysis, s.live.activity, s.loop)
		if next.signal != loopNext || next.action.ID != goal.ID || s.loop.verifyReplayGoalID != goal.ID || s.loop.replacedRepeatedActionID != "" {
			t.Fatalf("verified goal did not take precedence over the fresh local option: %+v", next)
		}
		if changed {
			s.device.hierarchy = strings.Replace(s.device.hierarchy, `clickable="true"`, `clickable="true" checkable="true"`, 1)
		}
		s.m.mu.Lock()
		s.m.executeChosen(context.Background(), s.config, s.loop, s.live, s.live.analysis, s.live.activity, next.action)
		receipts := s.m.receipts.All()
		if len(receipts) != 2 {
			t.Fatalf("expected hop and goal receipts: %+v", receipts)
		}
		r := receipts[0]
		if r.StepID == s.m.steps[0].StepID {
			r = receipts[1]
		}
		if changed {
			if r.Status != execution.ReceiptRejected || r.ErrorCode != "stale_observation" || len(s.device.commands) != 0 {
				t.Fatalf("control changed before dispatch: %+v commands=%v", r, s.device.commands)
			}
		} else if r.Status != execution.ReceiptExecuted || r.ActionFingerprint != actionFingerprint(goal) ||
			len(s.m.steps) != 2 || s.m.steps[1].WorkEvidence != WorkNewFrontier || len(s.device.commands) != 1 {
			t.Fatalf("missing fresh planned input: %+v commands=%v", r, s.device.commands)
		}
	}
}

func TestFreshLocalActionSurvivesUnverifiedReplayGoal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(parentScenario, Action)
	}{
		{"inactive receipt", func(s parentScenario, _ Action) { s.loop.settledReceipt.InterruptedBy = "external" }},
		{"wrong receipt", func(s parentScenario, _ Action) { s.loop.settledReceipt.StepID = "other" }},
		{"gap", func(s parentScenario, _ Action) { s.loop.familyObservationGap = true }},
		{"changed identity", func(s parentScenario, _ Action) { s.m.steps[0].ReplayLanding.targetActionDigest = "previous" }},
		{"duplicate identity", func(s parentScenario, a Action) { s.live.analysis.Actions = append(s.live.analysis.Actions, a) }},
		{"tried goal", func(s parentScenario, a Action) { s.live.tried[a.ID] = true }},
		{"unsafe goal", func(s parentScenario, _ Action) { s.live.analysis.Actions[0].checkable = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, goal, other := newExactReplayScenario(t)
			tc.mutate(s, goal)
			next := s.m.chooseActionLocked(s.config, s.live, s.live.analysis, s.live.activity, s.loop)
			if next.signal != loopNext || next.action != other || s.loop.verifyReplayGoalID != "" {
				t.Fatalf("unverified goal displaced fresh work: %+v", next)
			}
		})
	}
}

func TestReplayLandingRepeatedReturnScroll(t *testing.T) {
	for _, tc := range []struct {
		name, want string
	}{
		{"two returns and a fresh button", "peer"},
		{"alternative changes before dispatch", "peer"},
		{"original goal available", "goal"},
		{"only one previous return", "scroll"},
		{"scroll now has another destination", "scroll"},
		{"interrupted receipt", "scroll"},
		{"only unsafe or tried alternatives", "scroll"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, goal, peer := newExactReplayScenario(t)
			scroll := Action{ID: "sideways", Type: "swipe", Direction: "horizontal", Class: "android.widget.HorizontalScrollView"}
			s.live.analysis.Actions = append(s.live.analysis.Actions, scroll)
			s.live.actionAttempts[scroll.ID] = 2
			s.live.nonScrollSelections = maxNonScrollSelectionsBeforeScroll
			s.live.tried[goal.ID] = true
			s.loop.expandedChoices = nil
			landing := s.m.steps[0].ReplayLanding
			landing.SourceSemantic = "opener"
			returnEdge := GraphEdge{From: s.live.analysis.Fingerprint, ActionID: scroll.ID, DirectNavigation: true,
				fromSemantic: s.live.semantic, toSemantic: landing.SourceSemantic}
			s.m.edges = []GraphEdge{returnEdge, returnEdge}
			switch tc.name {
			case "original goal available":
				delete(s.live.tried, goal.ID)
			case "only one previous return":
				s.m.edges = s.m.edges[:1]
			case "scroll now has another destination":
				s.m.edges[1].toSemantic = "details"
			case "interrupted receipt":
				s.loop.settledReceipt.InterruptedBy = "navigation"
			case "only unsafe or tried alternatives":
				s.live.analysis.Actions[1].Text = "Delete my account"
			}
			next := s.m.chooseActionLocked(s.config, s.live, s.live.analysis, s.live.activity, s.loop)
			want := map[string]string{"goal": goal.ID, "peer": peer.ID, "scroll": scroll.ID}[tc.want]
			if next.signal != loopNext || next.action.ID != want {
				t.Fatalf("choice %+v, want %s", next, tc.want)
			}
			if tc.want == "peer" {
				if s.loop.verifyReplayGoalID != peer.ID || s.loop.replacedRepeatedActionID != scroll.ID {
					t.Fatalf("missing live verification and displacement evidence for %s", peer.ID)
				}
				changed := tc.name == "alternative changes before dispatch"
				if changed {
					s.device.hierarchy = strings.Replace(s.device.hierarchy, localButtonXML, strings.Replace(localButtonXML, "Diagram", "Delete my account", 1), 1)
				}
				s.m.mu.Lock()
				s.m.executeChosen(context.Background(), s.config, s.loop, s.live, s.live.analysis, s.live.activity, next.action)
				if changed {
					if len(s.device.commands) != 0 || len(s.m.steps) != 1 {
						t.Fatal("dispatched an alternative after the live control changed")
					}
					return
				}
				last := s.m.steps[len(s.m.steps)-1]
				if last.Action.ID != peer.ID || last.WorkEvidence != WorkNewFrontier || last.ReplacedRepeatedActionID != scroll.ID {
					t.Fatalf("fresh alternative was not dispatched: %+v", last)
				}
			}
		})
	}
}

func TestFrontierNeverReplaysPersistedAccountRemovalAction(t *testing.T) {
	m := New(nil, nil, nil)
	action := Action{ID: "old-delete", Type: "tap", Text: "Delete my account"}
	source := &graphNode{semantic: "source", activity: "com.example/.Main", analysis: Analysis{Actions: []Action{action}}}
	destination := &graphNode{semantic: "destination", activity: "com.example/.Settings", analysis: Analysis{Actions: []Action{{ID: "safe", Type: "tap", Text: "About"}}}}
	m.nodes[source.analysis.Fingerprint] = source
	m.nodes[destination.analysis.Fingerprint] = destination
	m.edges = []GraphEdge{{From: source.analysis.Fingerprint, To: destination.analysis.Fingerprint, ActionID: action.ID,
		DirectNavigation: true, fromSemantic: source.semantic, toSemantic: destination.semantic}}
	if _, ok := m.frontierHop(Config{Package: "com.example"}, source, &runLoop{}); ok {
		t.Fatal("persisted account-removal action was selected for replay")
	}
}

func TestFrontierRebindsObservedRouteAcrossLayouts(t *testing.T) {
	device := &fakeDevice{foreground: "com.example"}
	manager := New(device, device, device)
	activity, _ := device.ForegroundActivity(context.Background())
	config := Config{Package: "com.example", RequestID: "route"}
	loop := &runLoop{pending: -1}
	page := func(fp string, actions ...Action) *graphNode {
		a := Analysis{Fingerprint: fp, Actions: actions}
		return manager.recordPageLocked(config, &a, activity, loop)
	}
	record := func(from *graphNode, action Action) {
		manager.markSemanticAction(activity, from.semantic, action)
		from.tried[action.ID] = true
		manager.steps = append(manager.steps, Step{From: from.analysis.Fingerprint, Action: action})
		loop.pending = len(manager.steps) - 1
	}
	tab := Action{ID: "old-tab", Type: "tap", Text: "Library", X: 20, Y: 80}
	open := Action{ID: "open", Type: "tap", Text: "Open"}
	read := Action{ID: "read", Type: "tap", Text: "Read"}
	root := page("root-old", tab)
	record(root, tab)
	middle := page("middle", open)
	record(middle, open)
	end := page("end", read)

	moved := tab
	moved.ID, moved.X = "new-tab", 250
	current := page("root-new", moved)
	choose := func(node *graphNode) chosenAction {
		return manager.chooseActionLocked(config, node, node.analysis, activity, loop)
	}
	choice := choose(current)
	if choice.signal != loopNext || choice.action != moved || loop.plannedLanding == nil {
		t.Fatalf("expected first hop at new coordinates: %+v", choice)
	}
	manager.mu.Lock()
	if manager.executeChosen(context.Background(), config, loop, current, current.analysis, activity, choice.action) != loopContinue {
		t.Fatal("failed to execute first hop")
	}
	planned := manager.Steps()[2].ReplayLanding
	if planned == nil || planned.SourceSemantic != current.semantic || planned.ExpectedSemantic != middle.semantic ||
		planned.TargetSemantic != end.semantic || planned.TargetActionID != read.ID || planned.Outcome != "unobserved" {
		t.Fatalf("multi-hop plan=%+v", planned)
	}
	encoded, err := json.Marshal(manager.Steps()[2])
	var archived Step
	if err != nil || json.Unmarshal(encoded, &archived) != nil || archived.ReplayLanding.ParentRoute == nil || archived.ReplayLanding.ParentRoute.Selection != "graph" {
		t.Fatalf("executed hop lost its decision in the archive: %s", encoded)
	}
	var legacy Step
	if err := json.Unmarshal([]byte(`{"knownPathReplay":true,"replayLanding":{"outcome":"matched"}}`), &legacy); err != nil || legacy.ReplayLanding.ParentRoute != nil {
		t.Fatalf("unexpected parent-route evidence on legacy step: %+v", legacy)
	}
	// A nondeterministic control lands back on the root. A second capture
	// must not retry that route until actual coverage advances.
	page("root-new", moved)
	landed := manager.Steps()[2].ReplayLanding
	if landed.ActualSemantic != current.semantic || landed.Outcome != "mismatched" || planned.Outcome != "unobserved" {
		t.Fatalf("same-page miss=%+v previous snapshot=%+v", landed, planned)
	}
	if _, ok := manager.frontierHop(config, current, loop); ok {
		t.Fatal("repeated a hop after it landed on the same page")
	}
	if commands := flattenCommands(device.commands); len(commands) != 1 || commands[0] != "input tap 250 80" {
		t.Fatalf("commands=%v", commands)
	}
	if choice = choose(middle); choice.action != open || loop.plannedLanding == nil {
		t.Fatalf("second hop=%+v", choice)
	}
	if choice = choose(end); choice.action != read || loop.plannedLanding != nil {
		t.Fatalf("ordinary new action=%+v", choice)
	}
}

func TestFrontierMultiDestinationUsesRecentLandingDistribution(t *testing.T) {
	m := New(nil, nil, nil)
	config := Config{Package: "com.example"}
	loop := &runLoop{pending: -1}
	open := Action{ID: "open", Type: "tap", Text: "Open"}
	source := &graphNode{semantic: "root", activity: "com.example/.Main", tried: map[string]bool{},
		analysis: Analysis{Fingerprint: "root-old", Actions: []Action{open}}}
	current := &graphNode{semantic: source.semantic, activity: source.activity, tried: map[string]bool{},
		analysis: Analysis{Fingerprint: "root-current", Actions: []Action{{ID: "open-live", Type: "tap", Text: "Open"}}}}
	first := &graphNode{semantic: "first", activity: source.activity, tried: map[string]bool{},
		analysis: Analysis{Fingerprint: "first-page", Actions: []Action{{ID: "first-work", Type: "tap", Text: "Read first"}}}}
	recent := &graphNode{semantic: "recent", activity: source.activity, tried: map[string]bool{},
		analysis: Analysis{Fingerprint: "recent-page", Actions: []Action{{ID: "recent-work", Type: "tap", Text: "Read recent"}}}}
	m.nodes[source.analysis.Fingerprint] = source
	m.nodes[first.analysis.Fingerprint] = first
	m.nodes[recent.analysis.Fingerprint] = recent
	m.edges = []GraphEdge{
		{From: source.analysis.Fingerprint, To: first.analysis.Fingerprint, ActionID: open.ID, DirectNavigation: true, fromSemantic: source.semantic, toSemantic: first.semantic},
		{From: source.analysis.Fingerprint, To: recent.analysis.Fingerprint, ActionID: open.ID, DirectNavigation: true, fromSemantic: source.semantic, toSemantic: recent.semantic},
		{From: source.analysis.Fingerprint, To: recent.analysis.Fingerprint, ActionID: open.ID, DirectNavigation: true, fromSemantic: source.semantic, toSemantic: recent.semantic},
	}

	got, ok := m.frontierHop(config, current, loop)
	if !ok || got.ID != current.analysis.Actions[0].ID || loop.plannedLanding == nil || loop.plannedLanding.ExpectedSemantic != recent.semantic {
		t.Fatalf("frontier=%+v planned=%+v, want recent destination", got, loop.plannedLanding)
	}
}

func TestFrontierPrefersReliableFirstHopToSelectedWork(t *testing.T) {
	m := New(nil, nil, nil)
	cfg := Config{Package: "com.example"}
	loop := &runLoop{pending: -1}
	tap := func(id string) Action { return Action{ID: id, Type: "tap", Text: id} }
	first, second, third := tap("alpha"), tap("beta"), tap("gamma")
	onward, work := tap("delta"), tap("epsilon")
	page := func(id string, actions ...Action) *graphNode {
		n := &graphNode{semantic: id, activity: "com.example/.Main", tried: map[string]bool{}, analysis: Analysis{Fingerprint: id, Actions: actions}}
		m.nodes[id] = n
		return n
	}
	source := page("S", first, second, third)
	left, right, other := page("L", onward), page("R", onward), page("O", onward)
	goal, otherGoal, empty := page("T", work), page("U", work), page("E")
	observe := func(from *graphNode, action Action, to *graphNode, n int) {
		for range n {
			m.edges = append(m.edges, GraphEdge{From: from.analysis.Fingerprint, To: to.analysis.Fingerprint, ActionID: action.ID,
				DirectNavigation: from != to, fromSemantic: from.semantic, toSemantic: to.semantic})
		}
		from.tried[action.ID] = true
	}
	want := func(action Action, landing *graphNode) {
		t.Helper()
		got, ok := m.frontierHop(cfg, source, loop)
		if !ok || got != action || loop.plannedLanding.ExpectedSemantic != landing.semantic || loop.plannedLanding.TargetSemantic != goal.semantic || loop.plannedLanding.TargetActionID != work.ID {
			t.Fatalf("hop %+v, plan %+v; want %s through %s to %s", got, loop.plannedLanding, action.ID, landing.semantic, goal.semantic)
		}
	}
	observe(source, first, left, 3)
	observe(source, first, empty, 3)
	observe(left, onward, goal, 1)
	observe(source, third, other, 4)
	observe(other, onward, otherGoal, 1)
	// The most predictable first hop can only reach different work.
	want(first, left)
	observe(source, second, right, 1)
	observe(source, second, empty, 1)
	observe(right, onward, goal, 1)
	// 3/6 and 1/2 retain stable first-seen order.
	want(first, left)
	want(first, left)
	// A stay reduces the rate for the first control to 3/7. The second
	// control now wins with fewer absolute observations of its first hop.
	observe(source, first, source, 1)
	want(second, right)
	loop.missedReplays = map[replayEdge]replayRetry{{source.semantic, semanticActionKey(second), right.semantic}: replayRetrySpent}
	want(first, left)
	// A landing outside the recent window remains available when it is the
	// only route to the selected work.
	observe(source, first, empty, frontierRouteHistoryLimit)
	want(first, left)
}

func TestFrontierSwitchesWeakLandingOnlyForConfirmedDirectWork(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		stays, hits, altStays int
		block                 string
		wantAlternative       bool
	}{
		{name: "one in three against two confirmed arrivals", stays: 2, hits: 2, wantAlternative: true},
		{name: "zero recent hits after observation window rolls", stays: frontierRouteHistoryLimit, hits: 2, wantAlternative: true},
		{name: "original prediction still tied", stays: 1, hits: 2},
		{name: "single witness for other route", stays: 2, hits: 1},
		{name: "other prediction only tied", stays: 2, hits: 2, altStays: 2},
		{name: "other landing already exhausted", stays: 2, hits: 2, block: "tried"},
		{name: "other landing has only a toggle", stays: 2, hits: 2, block: "toggle"},
		{name: "other first hop is a toggle", stays: 2, hits: 2, block: "hop"},
		{name: "other route spent its retry", stays: 2, hits: 2, block: "retry"},
		{name: "other landing is an onboarding page", stays: 2, hits: 2, block: "onboarding"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(nil, nil, nil)
			cfg := Config{Package: "com.example"}
			loop := &runLoop{pending: -1}
			tap := func(text string) Action { return Action{ID: text, Type: "tap", Text: text} }
			first, second, work, otherWork := tap("Browse"), tap("Explore"), tap("Details"), tap("Preview")
			second.checkable = tc.block == "hop"
			otherWork.checkable = tc.block == "toggle"
			page := func(id string, actions ...Action) *graphNode {
				n := &graphNode{semantic: id, activity: "com.example/.Main", tried: map[string]bool{}, analysis: Analysis{Fingerprint: id, Actions: actions}}
				m.nodes[id] = n
				return n
			}
			source, goal, other := page("S", first, second), page("T", work), page("U", otherWork)
			observe := func(action Action, dest *graphNode, times int) {
				source.tried[action.ID] = true
				for range times {
					m.edges = append(m.edges, GraphEdge{From: source.semantic, To: dest.semantic, ActionID: action.ID,
						DirectNavigation: dest != source, fromSemantic: source.semantic, toSemantic: dest.semantic})
				}
			}
			observe(first, goal, 1)
			observe(first, source, tc.stays)
			observe(second, other, tc.hits)
			observe(second, source, tc.altStays)
			other.tried[otherWork.ID] = tc.block == "tried"
			other.onboarding = tc.block == "onboarding"
			if tc.block == "retry" {
				loop.missedReplays = map[replayEdge]replayRetry{{source.semantic, semanticActionKey(second), other.semantic}: replayRetrySpent}
			}
			got, ok := m.frontierHop(cfg, source, loop)
			p := loop.plannedLanding
			if !ok || p == nil {
				t.Fatal("lost the only confirmed fallback")
			}
			if !tc.wantAlternative {
				if got != first || p.ExpectedSemantic != goal.semantic || p.TargetActionID != work.ID || p.AlternativeFrontier != nil {
					t.Fatalf("lost original work: %+v %+v", got, p)
				}
				return
			}
			if got != second || p.ExpectedSemantic != other.semantic || p.TargetSemantic != other.semantic || p.TargetActionID != otherWork.ID {
				t.Fatalf("did not choose direct reachable work: %+v %+v", got, p)
			}
			d := p.AlternativeFrontier
			if d == nil || d.PreviousHits != min(1, frontierRouteHistoryLimit-tc.stays) || d.PreviousSamples != min(frontierRouteHistoryLimit, tc.stays+1) ||
				d.SelectedHits != tc.hits || d.SelectedSamples != tc.hits+tc.altStays || d.PreviousActionID != first.ID || d.PreviousExpectedSemantic != goal.semantic ||
				d.PreviousTargetSemantic != goal.semantic || d.PreviousTargetActionID != work.ID {
				t.Fatalf("incorrect pre-dispatch evidence: %+v", d)
			}
		})
	}
}

func TestFrontierCountsOnlyObservedStaysInControlLandingRate(t *testing.T) {
	m := New(nil, nil, nil)
	cfg := Config{Package: "com.example"}
	loop := &runLoop{pending: -1}
	tap := func(id string) Action { return Action{ID: id, Type: "tap", Text: id} }
	left, right, work := tap("alpha"), tap("beta"), tap("gamma")
	page := func(id string, actions ...Action) *graphNode {
		return m.recordPageLocked(cfg, &Analysis{Fingerprint: id, Actions: actions}, "com.example/.Main", loop)
	}
	source, goal := page("S", left, right), page("T", work)
	execute := func(action Action, dest *graphNode, interrupted bool) {
		source.tried[action.ID] = true
		m.steps = append(m.steps, Step{From: source.analysis.Fingerprint, Action: action})
		loop.pending, loop.pendingNoteBlocked = len(m.steps)-1, interrupted
		next := dest.analysis
		m.recordPageLocked(cfg, &next, dest.activity, loop)
	}
	execute(left, goal, false)
	execute(right, goal, false)
	execute(left, source, true)
	want := func(action Action) {
		t.Helper()
		got, ok := m.frontierHop(cfg, source, loop)
		if !ok || got != action || loop.plannedLanding.TargetSemantic != goal.semantic {
			t.Fatalf("hop %+v, plan %+v; want %s", got, loop.plannedLanding, action.ID)
		}
	}
	want(left)
	execute(left, source, false)
	last := m.edges[len(m.edges)-1]
	if last.DirectNavigation {
		t.Fatal("a stay became a traversable edge")
	}
	score := m.frontierRouteDistribution()[frontierRouteKey{source.semantic, semanticActionKey(left), goal.semantic}]
	if score.count != 1 || score.total != 2 {
		t.Fatalf("landing rate included an interruption or omitted the observed stay: %+v", score)
	}
	want(right)
}

func TestFrontierChoosesWitnessedReturnOnlyWithLiveParentWork(t *testing.T) {
	m := New(nil, nil, nil)
	cfg := Config{Package: "example.catalog"}
	loop := &runLoop{pending: -1}
	tap := func(id string) Action { return Action{ID: id, Type: "tap", Text: id} }
	enter, leave, alternate := tap("Open entry"), tap("Triangle"), tap("Next panel")
	work := tap("Read")
	page := func(id string, actions ...Action) *graphNode {
		return m.recordPageLocked(cfg, &Analysis{Fingerprint: id, Actions: actions}, "example.catalog/."+id, loop)
	}
	parent := page("Parent", enter, work)
	child := page("Child", leave, alternate)
	other := page("Other", tap("Other work"))
	stale := page("Stale", tap("Untried elsewhere"))
	visit := func(from *graphNode, action Action, to *graphNode) {
		from.tried[action.ID] = true
		m.markSemanticAction(from.activity, from.semantic, action)
		m.steps = append(m.steps, Step{Number: len(m.steps) + 1, From: from.analysis.Fingerprint, Action: action})
		loop.pending = len(m.steps) - 1
		analysis := to.analysis
		m.recordPageLocked(cfg, &analysis, to.activity, loop)
	}
	want := func(action Action, to *graphNode) {
		t.Helper()
		got, ok := m.frontierHop(cfg, child, loop)
		if !ok || got.ID != action.ID || loop.plannedLanding.ExpectedSemantic != to.semantic || loop.plannedLanding.TargetSemantic != to.semantic {
			t.Fatalf("action=%+v plan=%+v want %s via %s", got, loop.plannedLanding, to.semantic, action.ID)
		}
	}
	// Seed both observed exits without a preceding entry into the child.
	for _, route := range []struct {
		action Action
		to     *graphNode
	}{{alternate, other}, {leave, parent}} {
		m.edges = append(m.edges, GraphEdge{From: child.analysis.Fingerprint, To: route.to.analysis.Fingerprint, ActionID: route.action.ID,
			DirectNavigation: true, fromSemantic: child.semantic, toSemantic: route.to.semantic})
	}
	visit(parent, enter, child)
	want(alternate, other)
	for i := 0; i < 2; i++ {
		visit(child, leave, parent)
		visit(parent, enter, child)
	}
	want(leave, parent)
	if loop.plannedLanding.TargetActionID != work.ID {
		t.Fatalf("parent replay did not identify untried work: %+v", loop.plannedLanding)
	}
	decision := func() *ParentRouteDecision { return loop.plannedLanding.ParentRoute }
	if d := decision(); d.ParentSemantic != parent.semantic || d.Entry != "continuous" || d.Evidence != "witnessed_parent_edge" || d.Work != "found" || d.Selection != "parent" || d.ExactParentReturns != 2 {
		t.Fatalf("missing witnessed parent decision: %+v", d)
	}
	parent.tried[work.ID] = true
	want(alternate, other)
	if d := decision(); d.Work != "no_work_in_searched_routes" || d.Selection != "graph" {
		t.Fatalf("missing exhausted search: %+v", d)
	}
	delete(parent.tried, work.ID)
	loop.missedReplays = map[replayEdge]replayRetry{{child.semantic, semanticActionKey(leave), parent.semantic}: replayRetryAvailable}
	want(alternate, other)
	if d := decision(); !d.RetryDeferred || d.RetrySpent || d.Work != "first_hop_filtered" {
		t.Fatalf("missing deferred parent retry: %+v", d)
	}
	loop.missedReplays = map[replayEdge]replayRetry{{child.semantic, semanticActionKey(leave), parent.semantic}: replayRetrySpent}
	want(alternate, other)
	if d := decision(); !d.RetrySpent || d.FirstHopRetry || d.Work != "first_hop_filtered" {
		t.Fatalf("missing spent parent retry: %+v", d)
	}
	clear(loop.missedReplays)
	m.steps[len(m.steps)-1].Interruption = &StepInterruption{Package: "example.external"}
	want(alternate, other)
	if d := decision(); d.Entry != "discontinuous" || d.Work != "not_searched" {
		t.Fatalf("interrupted entry misreported: %+v", d)
	}
	m.steps[len(m.steps)-1].Interruption = nil
	// The control has returned to parents before but this graph has no recorded
	// edge to today's parent. The older competing landing still has untried work.
	m.edges = []GraphEdge{
		{From: child.analysis.Fingerprint, To: stale.analysis.Fingerprint, ActionID: leave.ID,
			DirectNavigation: true, fromSemantic: child.semantic, toSemantic: stale.semantic},
		{From: child.analysis.Fingerprint, To: other.analysis.Fingerprint, ActionID: alternate.ID,
			DirectNavigation: true, fromSemantic: child.semantic, toSemantic: other.semantic},
	}
	want(alternate, other)
	if d := decision(); !d.OtherLandingReturn || d.Evidence != "no_observed_parent_edge" || d.Work != "not_searched" || d.Selection != "graph" {
		t.Fatalf("ambiguous hop outranked a viable alternative: %+v", d)
	}
	other.tried[other.analysis.Actions[0].ID] = true
	want(leave, stale)
	if d := decision(); d.Selection != "return_to_other_landing" || d.ControlReturns != 2 {
		t.Fatalf("only available route lost its decision: %+v", d)
	}
	// The same live input has an independently witnessed route to the parent
	// and a stale destination. Its existing parent retry is useful only when
	// the graph leads onward to eligible work.
	m.edges = append(m.edges, GraphEdge{From: child.analysis.Fingerprint, To: parent.analysis.Fingerprint, ActionID: leave.ID,
		DirectNavigation: true, fromSemantic: child.semantic, toSemantic: parent.semantic})
	key := replayEdge{child.semantic, semanticActionKey(leave), parent.semantic}
	loop.missedReplays[key] = replayRetryAvailable
	delete(other.tried, other.analysis.Actions[0].ID)
	want(alternate, other)
	other.tried[other.analysis.Actions[0].ID] = true
	want(leave, parent)
	if d := decision(); d.Selection != "parent_retry" || !d.FirstHopRetry || !d.RetryDeferred || d.Work != "found" || loop.plannedLanding.TargetActionID != work.ID {
		t.Fatalf("same input did not plan its evidenced parent frontier: %+v", d)
	}
	if loop.missedReplays[key] != replayRetryAvailable {
		t.Fatal("a planning pass consumed the execution retry")
	}
	parent.tried[work.ID] = true
	want(leave, stale)
	if d := decision(); d.Selection != "return_to_other_landing" || d.FirstHopRetry || d.Work != "no_work_in_searched_routes" {
		t.Fatalf("exhausted parent displaced the remaining reachable frontier: %+v", d)
	}
	delete(parent.tried, work.ID)
	loop.missedReplays[key] = replayRetrySpent
	want(leave, stale)
	if d := decision(); !d.RetrySpent || d.FirstHopRetry || d.Selection != "return_to_other_landing" {
		t.Fatalf("spent retry reactivated: %+v", d)
	}
}

func TestFreshEntryReviewsChildActivityBeforeParentReplay(t *testing.T) {
	for _, tc := range []struct {
		name  string
		depth int
		want  string
	}{
		{"container", 1, "child_preferred"},
		{"two observed hops", 2, "child_preferred"},
		{"more than two hops", 3, "parent_retained"},
		{"also exits Activity", 1, "parent_retained"},
		{"range descriptor", 1, "parent_retained"},
		{"range class", 1, "parent_retained"},
		{"unclassified swipe", 1, "parent_retained"},
		{"scroll disabled", 1, "parent_retained"},
		{"checkable input", 1, "parent_retained"},
		{"onboarding destination", 1, "parent_retained"},
		{"indirect observation", 1, "parent_retained"},
		{"missed edge", 1, "parent_retained"},
		{"goal already tried", 1, "parent_retained"},
		{"unsafe goal", 1, "parent_retained"},
		{"risky owner on first hop", 1, "parent_retained"},
		{"unknown first hop", 1, "parent_retained"},
		{"risky owner on second hop", 2, "parent_retained"},
		{"risky owner on goal", 1, "parent_retained"},
		{"unknown goal", 1, "parent_retained"},
		{"risky goal before clean goal", 1, "child_preferred"},
		{"historical receipt not clean", 1, "parent_retained"},
		{"observed external landing", 1, "parent_retained"},
		{"also exits package", 1, "parent_retained"},
		{"entry during replay", 1, ""},
		{"entry interrupted", 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(nil, nil, nil)
			cfg := Config{Package: "example", EnableScroll: tc.name != "scroll disabled"}
			tap := func(id string) Action { return Action{ID: id, Type: "tap", Text: id} }
			leave, next, goal := tap("Leave"), tap("Next"), tap("Inspect")
			ownedPayment := Action{ID: "anonymous", Type: "tap", auditLabel: ownedAuditLabel(&xmlNode{Description: "Confirm payment"}, "owner_parent")}
			unknown := Action{ID: "anonymous", Type: "tap"}
			scroll := Action{ID: "scroll", Type: "swipe", Direction: "forward", Class: "android.widget.ScrollView"}
			switch tc.name {
			case "range descriptor":
				scroll.swipeRole = ScrollRoleRange
			case "range class":
				scroll.Class = "android.widget.SeekBar"
			case "unclassified swipe":
				scroll.Class = "example.Custom"
			case "checkable input":
				scroll = tap("Option")
				scroll.checkable = true
			case "unsafe goal":
				goal.Text = "Delete my account"
			case "risky owner on first hop":
				scroll = ownedPayment
			case "unknown first hop":
				scroll = unknown
			case "risky owner on second hop":
				next = ownedPayment
			case "risky owner on goal":
				goal = ownedPayment
			case "unknown goal":
				goal = unknown
			}
			node := func(name, activity string, actions ...Action) *graphNode {
				n := &graphNode{semantic: name, activity: activity, analysis: Analysis{Fingerprint: name, Actions: actions}, tried: map[string]bool{}}
				m.nodes[name] = n
				return n
			}
			connect := func(from *graphNode, a Action, to *graphNode, direct bool) {
				m.edges = append(m.edges, GraphEdge{From: from.semantic, To: to.semantic, ActionID: a.ID, DirectNavigation: direct, fromSemantic: from.semantic, toSemantic: to.semantic,
					cleanChildHop: direct && from.activity == to.activity && tc.name != "historical receipt not clean"})
				from.tried[a.ID] = true
			}
			parent := node("outer", "example/.Outer", tap("Pending"))
			child := node("entry", "example/.Inner", leave, scroll)
			destination := node("goal", child.activity, goal)
			prior := child
			connect(child, leave, parent, true)
			firstLanding := destination
			for depth := 1; depth <= tc.depth; depth++ {
				dest := destination
				if depth < tc.depth {
					dest = node("intermediate-"+string(rune('A'+depth)), child.activity, next)
				}
				a := next
				if depth == 1 {
					firstLanding = dest
					a = scroll
				}
				connect(prior, a, dest, tc.name != "indirect observation")
				prior = dest
			}
			replay := tc.name == "entry during replay"
			entry := Step{StepID: "entry", From: parent.semantic, Destination: child.semantic, directLanding: true, KnownPathReplay: &replay}
			loop := &runLoop{familyEntry: &familyVisit{key: [2]string{parent.activity}, source: parent.semantic, destination: child.semantic, destinationActivity: child.activity}}
			switch tc.name {
			case "also exits Activity":
				connect(child, scroll, parent, true)
			case "also exits package":
				connect(child, scroll, node("foreign", "outside/.Picker"), true)
			case "risky goal before clean goal":
				destination.analysis.Actions = []Action{ownedPayment, unknown, goal}
			case "observed external landing":
				m.steps = []Step{{From: child.semantic, Action: scroll}}
				m.noteExternalLandingLocked(cfg, &runLoop{pending: 0}, "outside", "outside/.Picker", entry.At)
			case "onboarding destination":
				destination.onboarding = true
			case "missed edge":
				loop.missedReplays = map[replayEdge]replayRetry{{child.semantic, semanticActionKey(scroll), firstLanding.semantic}: replayRetryAvailable}
			case "goal already tried":
				destination.tried[goal.ID] = true
			case "entry interrupted":
				entry.Interruption = &StepInterruption{}
			}
			m.steps = []Step{entry}
			got, ok := m.frontierHop(cfg, child, loop)
			if !ok || loop.plannedLanding == nil || loop.plannedLanding.ParentRoute == nil {
				t.Fatal("no eligible plan")
			}
			landing := loop.plannedLanding
			d := landing.ParentRoute
			if d.ChildActivitySearch != tc.want {
				t.Fatalf("unexpected search decision: %+v", d)
			}
			if tc.want == "child_preferred" {
				if got.ID != scroll.ID || d.Selection != "child" || d.ChildRouteHops != tc.depth || d.ReplacedTargetSemantic != parent.semantic ||
					landing.ExpectedSemantic != firstLanding.semantic || landing.TargetSemantic != destination.semantic || landing.TargetActionID != goal.ID {
					t.Fatalf("wrong child route: %+v %+v", landing, d)
				}
			} else if got.ID != leave.ID || landing.TargetSemantic != parent.semantic || d.ChildRouteHops != 0 || d.ReplacedTargetSemantic != "" {
				t.Fatalf("did not preserve original exit: %+v %+v", landing, d)
			} else if tc.want == "parent_retained" && (landing.ExpectedActivity != parent.activity || landing.ExpectedSemantic != "") {
				t.Fatalf("exit from an unverified entry context predicted a specific layout: %+v", landing)
			}
		})
	}
}

func TestOnlyCleanSettledActionsWitnessChildRoutes(t *testing.T) {
	for _, tc := range []struct {
		name, receiptRisk string
		want              bool
	}{
		{"executed clean", "clean", true},
		{"historical unknown", "unknown", false},
		{"historical payment", "dangerous", false},
		{"missing receipt", "", false},
		{"interrupted attempt", "clean", false},
		{"cross activity", "clean", false},
		{"recovery observation", "clean", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(nil, nil, nil)
			cfg := Config{Package: "example"}
			activity := "example/.Top"
			loop := &runLoop{pending: -1}
			action := Action{ID: "page", Type: "tap", Text: "Another view"}
			m.recordPageLocked(cfg, &Analysis{Fingerprint: "source", Actions: []Action{action}}, activity, loop)
			if tc.receiptRisk != "" {
				_, _, err := m.receipts.Accept(execution.ActionReceipt{StepID: "move", ObservationID: "observed", SourceFingerprint: "source",
					ActionFingerprint: actionFingerprint(action), PolicyRisk: tc.receiptRisk})
				if err != nil {
					t.Fatal(err)
				}
			}
			m.steps = []Step{{StepID: "move", Number: 1, From: "source", Action: action}}
			loop.pending = 0
			switch tc.name {
			case "interrupted attempt":
				m.steps[0].Interruption = &StepInterruption{Kind: "anr"}
			case "cross activity":
				activity = "example/.Other"
			case "recovery observation":
				loop.pendingNoteBlocked = true
			}
			m.recordPageLocked(cfg, &Analysis{Fingerprint: "destination", Actions: []Action{{ID: "goal", Type: "tap", Text: "Inspect"}}}, activity, loop)
			if len(m.edges) != 1 || m.edges[0].cleanChildHop != tc.want {
				t.Fatalf("unexpected child route witness: %+v", m.edges)
			}
		})
	}
}

func TestParentReplayConditionsPredictionAndRetryOnEntry(t *testing.T) {
	tap := func(id string) Action { return Action{ID: id, Type: "tap", Text: id} }
	leave := tap("Leave")
	m := New(nil, nil, nil)
	cfg := Config{Package: "example"}
	outer, inner := "example/.Outer", "example/.Inner"
	node := func(id, activity string, actions ...Action) *graphNode {
		n := &graphNode{semantic: id, activity: activity, tried: map[string]bool{}, analysis: Analysis{Fingerprint: id, Actions: actions}}
		m.nodes[id] = n
		return n
	}
	parent := node("entering-parent", outer, tap("Start"))
	child := node("child", inner, leave)
	stale := node("different-parent-layout", outer, tap("Work"))
	edge := GraphEdge{From: child.semantic, To: stale.semantic, ActionID: leave.ID, DirectNavigation: true,
		fromSemantic: child.semantic, toSemantic: stale.semantic, entryParentSemantic: "unrelated-entry"}
	m.edges = []GraphEdge{edge}
	replay := false
	loop := &runLoop{actionAttemptNumber: 1, familyEntry: &familyVisit{key: [2]string{outer}, source: parent.semantic, destination: child.semantic, destinationActivity: inner}}
	m.steps = []Step{{Number: 1, StepID: "entry", KnownPathReplay: &replay, From: parent.semantic, Destination: child.semantic, directLanding: true}}
	semanticKey := replayEdge{child.semantic, semanticActionKey(leave), stale.semantic}
	activityKey := replayEdge{child.semantic, semanticActionKey(leave), "activity:" + outer}
	loop.missedReplays = map[replayEdge]replayRetry{semanticKey: replayRetrySpent}
	plan := func(wantBasis, target string) *ReplayLanding {
		t.Helper()
		action, ok := m.frontierHop(cfg, child, loop)
		p := loop.plannedLanding
		if !ok || action.ID != leave.ID || p.TargetSemantic != target || p.ParentRoute.PredictionBasis != wantBasis || p.ParentRoute.ParentActivity != outer {
			t.Fatalf("unexpected plan %+v", p)
		}
		return p
	}
	p := plan("parent_activity_only", stale.semantic)
	if p.ExpectedActivity != outer || p.ExpectedSemantic != "" || p.ParentRoute.FirstHopRetry || p.ParentRoute.ChildSearchReason != "no_eligible_internal_hop" {
		t.Fatalf("claimed an exact landing based on another parent: %+v", p)
	}
	for _, tc := range []struct{ actual, activity, outcome string }{
		{parent.semantic, outer, "activity_matched"},
		{"another-inner-layout", inner, "activity_mismatched"},
		{"observed-without-activity", "", "unobserved"},
		{"", "", "interrupted"},
	} {
		s := Step{Action: leave, ReplayLanding: p}
		loop.observeReplayLanding(&s, child.semantic, tc.actual, tc.activity)
		if got := s.ReplayLanding; got.Outcome != tc.outcome || got.ActualSemantic != tc.actual || got.ActualActivity != tc.activity {
			t.Fatalf("actual %s/%s: %+v", tc.activity, tc.actual, got)
		}
	}
	if loop.missedReplays[activityKey] != replayRetryAvailable || loop.missedReplays[semanticKey] != replayRetrySpent ||
		!plan("parent_activity_only", stale.semantic).ParentRoute.FirstHopRetry {
		t.Fatal("semantic and Activity retry budgets were mixed")
	}
	// Dispatching the authorized retry consumes only its Activity quota.
	loop.missedReplays[activityKey] = replayRetrySpent
	if _, ok := m.frontierHop(cfg, child, loop); ok {
		t.Fatal("a spent Activity retry was reused")
	}
	// With conflicting history and a spent Activity retry, one observation
	// from today's entry cannot justify another exact route for an ordinary tap.
	verified := node("verified-layout", outer, tap("Inspect"))
	confirmed := edge
	confirmed.To, confirmed.toSemantic, confirmed.entryParentSemantic = verified.semantic, verified.semantic, parent.semantic
	m.edges = append(m.edges, confirmed)
	if _, ok := m.frontierHop(cfg, child, loop); ok {
		t.Fatal("one contextual sample promoted a variable landing despite the spent Activity retry")
	}
	m.edges = append(m.edges, confirmed)
	p = plan("same_entry_transition", verified.semantic)
	if p.ExpectedSemantic != verified.semantic || p.ExpectedActivity != "" {
		t.Fatalf("lost a verified contextual prediction: %+v", p)
	}
	delete(loop.missedReplays, activityKey)
	delete(loop.missedReplays, semanticKey)
	// Make the older, unrelated layout the more frequent prediction. The
	// same live input should plan its known contextual route first.
	m.edges = append(m.edges, edge, edge)
	plan("same_entry_transition", verified.semantic)
	confirmed.To, confirmed.toSemantic = parent.semantic, parent.semantic
	m.edges = []GraphEdge{confirmed}
	plan("entry_parent_edge", parent.semantic)
}

func TestDirectReturnRemembersItsConsecutiveEntry(t *testing.T) {
	for _, tc := range []struct {
		name        string
		wantContext bool
	}{
		{"new ordinary entry", true},
		{"replayed entry", false},
		{"intervening input attempt", false},
		{"recovery before return", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(nil, nil, nil)
			cfg := Config{Package: "example"}
			loop := &runLoop{pending: -1}
			enter := Action{ID: "enter", Type: "tap", Text: "Open"}
			leave := Action{ID: "leave", Type: "tap", Text: "Navigate up"}
			outer, inner := "example/.Parent", "example/.Child"
			capture := func(fp, activity string, a Action) *graphNode {
				return m.recordPageLocked(cfg, &Analysis{Fingerprint: fp, Actions: []Action{a}}, activity, loop)
			}
			parent := capture("parent", outer, enter)
			ordinary := false
			replay := tc.name == "replayed entry"
			m.steps = []Step{{StepID: "enter", Number: 1, From: "parent", Action: enter, KnownPathReplay: &replay}}
			loop.pending = 0
			capture("child", inner, leave)
			number := 2
			if tc.name == "intervening input attempt" {
				number++
			}
			m.steps = append(m.steps, Step{StepID: "leave", Number: number, From: "child", Action: leave, KnownPathReplay: &ordinary})
			loop.pending = 1
			loop.pendingNoteBlocked = tc.name == "recovery before return"
			capture("different-layout", outer, Action{ID: "next", Type: "tap", Text: "Inspect"})
			edge := m.edges[len(m.edges)-1]
			if (edge.entryParentSemantic == parent.semantic) != tc.wantContext {
				t.Fatalf("wrong entry context on observed edge: %+v", edge)
			}
		})
	}
}

func TestFrontierMultiDestinationFallsBackWhenRecentLandingIsExhausted(t *testing.T) {
	m := New(nil, nil, nil)
	config := Config{Package: "com.example"}
	loop := &runLoop{pending: -1}
	open := Action{ID: "open", Type: "tap", Text: "Open"}
	source := &graphNode{semantic: "root", activity: "com.example/.Main", tried: map[string]bool{},
		analysis: Analysis{Fingerprint: "root-old", Actions: []Action{open}}}
	current := &graphNode{semantic: source.semantic, activity: source.activity, tried: map[string]bool{},
		analysis: Analysis{Fingerprint: "root-current", Actions: []Action{{ID: "open-live", Type: "tap", Text: "Open"}}}}
	first := &graphNode{semantic: "first", activity: source.activity, tried: map[string]bool{},
		analysis: Analysis{Fingerprint: "first-page", Actions: []Action{{ID: "first-work", Type: "tap", Text: "Read first"}}}}
	recent := &graphNode{semantic: "recent", activity: source.activity, tried: map[string]bool{"recent-work": true},
		analysis: Analysis{Fingerprint: "recent-page", Actions: []Action{{ID: "recent-work", Type: "tap", Text: "Read recent"}}}}
	m.nodes[source.analysis.Fingerprint] = source
	m.nodes[first.analysis.Fingerprint] = first
	m.nodes[recent.analysis.Fingerprint] = recent
	m.edges = []GraphEdge{
		{From: source.analysis.Fingerprint, To: first.analysis.Fingerprint, ActionID: open.ID, DirectNavigation: true, fromSemantic: source.semantic, toSemantic: first.semantic},
		{From: source.analysis.Fingerprint, To: recent.analysis.Fingerprint, ActionID: open.ID, DirectNavigation: true, fromSemantic: source.semantic, toSemantic: recent.semantic},
		{From: source.analysis.Fingerprint, To: recent.analysis.Fingerprint, ActionID: open.ID, DirectNavigation: true, fromSemantic: source.semantic, toSemantic: recent.semantic},
	}

	got, ok := m.frontierHop(config, current, loop)
	if !ok || got.ID != current.analysis.Actions[0].ID || loop.plannedLanding == nil || loop.plannedLanding.ExpectedSemantic != first.semantic {
		t.Fatalf("frontier=%+v planned=%+v, want exhausted recent route to fall back", got, loop.plannedLanding)
	}
}

func TestFrontierSkipsIndirectBlockedUnsafeAndAmbiguousEdges(t *testing.T) {
	config := Config{Package: "com.example"}
	for _, tc := range []struct {
		name                         string
		action                       Action
		indirect, blocked, ambiguous bool
	}{
		{name: "indirect", action: Action{Type: "tap", Text: "Next"}, indirect: true},
		{name: "blocked", action: Action{Type: "tap", Text: "Next"}, blocked: true},
		{name: "ambiguous live matches", action: Action{Type: "tap", Text: "Next"}, ambiguous: true},
		{name: "purchase", action: Action{Type: "tap", ResourceID: "app:id/subscribe"}},
		{name: "external", action: Action{Type: "tap", Text: "Sign in"}},
		{name: "text injection", action: Action{Type: "input", Text: "Next"}},
		{name: "long press", action: Action{Type: "long_press", Text: "Next"}},
		{name: "disabled swipe", action: Action{Type: "swipe"}},
		{name: "language settings", action: Action{Type: "tap", Text: "Language"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(nil, nil, nil)
			activity := "com.example/.SettingsActivity"
			src := tc.action
			src.ID = "recorded"
			source := &graphNode{semantic: "root", activity: activity, analysis: Analysis{Actions: []Action{src}}}
			live := *source
			if tc.ambiguous {
				a, b := src, src
				a.ID, b.ID = "changed1", "changed2"
				live.analysis.Actions = []Action{a, b}
			}
			dest := &graphNode{semantic: "detail", activity: activity, analysis: Analysis{Actions: []Action{{ID: "unused", Type: "tap", Text: "Read"}}}}
			m.nodes["old"], m.nodes["dest"] = source, dest
			m.edges = []GraphEdge{{From: "old", To: "dest", ActionID: src.ID, DirectNavigation: !tc.indirect, fromSemantic: "root", toSemantic: "detail"}}
			if tc.blocked {
				m.blockEdgeLocked("root", semanticActionKey(src))
			}
			if action, ok := m.frontierHop(config, &live, &runLoop{}); ok {
				t.Fatalf("unexpected hop %+v", action)
			}
		})
	}
}

func TestMissedFrontierPrefersReachableAlternativeAndBoundsOnlyRoute(t *testing.T) {
	ctx := context.Background()
	device := &fakeDevice{foreground: "com.example"}
	m := New(device, device, device)
	config := Config{Package: "com.example", RequestID: "reliable-frontier"}
	activity, _ := device.ForegroundActivity(ctx)
	loop := &runLoop{pending: -1}
	tap := func(id string) Action { return Action{ID: id, Text: id, Type: "tap"} }
	page := func(id string, actions ...Action) *graphNode {
		return m.recordPageLocked(config, &Analysis{Fingerprint: id, Actions: actions}, activity, loop)
	}
	shortcut, detour, proceed, read := tap("shortcut"), tap("detour"), tap("proceed"), tap("read")
	source := page("source", shortcut, detour)
	middle := page("middle", proceed)
	end := page("end", read)
	addEdge := func(from, to *graphNode, a Action) {
		m.edges = append(m.edges, GraphEdge{From: from.analysis.Fingerprint, To: to.analysis.Fingerprint, ActionID: a.ID,
			DirectNavigation: true, fromSemantic: from.semantic, toSemantic: to.semantic})
		from.tried[a.ID] = true
	}
	addEdge(source, end, shortcut)
	addEdge(source, middle, detour)
	addEdge(middle, end, proceed)
	choose := func(want Action) {
		t.Helper()
		a, ok := m.frontierHop(config, source, loop)
		if !ok || a != want {
			t.Fatalf("frontier chose %+v, want %+v", a, want)
		}
	}
	execute := func() {
		t.Helper()
		m.mu.Lock()
		if m.executeChosen(ctx, config, loop, source, source.analysis, activity, shortcut) != loopContinue {
			t.Fatal("execution failed")
		}
	}
	choose(shortcut)
	execute()
	page("source", shortcut, detour)
	page("unrelated-1", tap("other"))
	choose(detour)
	if loop.plannedLanding.ExpectedSemantic != middle.semantic || loop.plannedLanding.TargetSemantic != end.semantic {
		t.Fatalf("safe detour did not reach planned work: %+v", loop.plannedLanding)
	}
	m.blockEdgeLocked(source.semantic, semanticActionKey(detour))
	choose(shortcut)
	if loop.plannedLanding.TargetActionID != read.ID {
		t.Fatalf("retry did not identify new work: %+v", loop.plannedLanding)
	}
	execute()
	unexpected := tap("unexpected landing")
	wrong := page("unexpected", unexpected)
	page("unrelated-2", tap("another"))
	choose(shortcut)
	if loop.plannedLanding.ExpectedSemantic != wrong.semantic {
		t.Fatalf("miss of one destination affected another observed destination: %+v", loop.plannedLanding)
	}
	wrong.tried[unexpected.ID] = true
	if a, ok := m.frontierHop(config, source, loop); ok {
		t.Fatalf("unrelated discoveries refilled failed edge: %+v", a)
	}
	// An independently observed direct transition by the same control is
	// fresh evidence. Reaching the same destination from elsewhere is not.
	m.steps = append(m.steps, Step{From: middle.analysis.Fingerprint, Action: proceed})
	loop.pending = len(m.steps) - 1
	page("end", read)
	if a, ok := m.frontierHop(config, source, loop); ok {
		t.Fatalf("unrelated arrival unblocked failed edge: %+v", a)
	}
	m.steps = append(m.steps, Step{From: source.analysis.Fingerprint, Action: shortcut})
	loop.pending = len(m.steps) - 1
	page("end", read)
	choose(shortcut)
}

func TestCooldownReplayOnlyToReachNewWork(t *testing.T) {
	for _, outcome := range []string{"new_action_executed", "other_page", "interrupted"} {
		t.Run(outcome, func(t *testing.T) {
			ctx := context.Background()
			device := &fakeDevice{foreground: "com.example"}
			m := New(device, device, device)
			config := Config{Package: "com.example", RequestID: "revisit"}
			activity, _ := device.ForegroundActivity(ctx)
			loop := &runLoop{pending: -1}
			page := func(fp string, actions ...Action) *graphNode {
				return m.recordPageLocked(config, &Analysis{Fingerprint: fp, Actions: actions}, activity, loop)
			}
			execute := func(node *graphNode, expected Action) {
				t.Helper()
				choice := m.chooseActionLocked(config, node, node.analysis, activity, loop)
				if choice.signal != loopNext || choice.action != expected {
					t.Fatalf("on %s chose %+v, want %+v", node.semantic, choice, expected)
				}
				m.mu.Lock()
				if m.executeChosen(ctx, config, loop, node, node.analysis, activity, choice.action) != loopContinue {
					t.Fatal("execution failed")
				}
			}
			card := Action{Type: "tap", ID: "card", Text: "Item 12", familyShape: "row"}
			alternative := Action{Type: "tap", ID: "tab", Text: "Tab"}
			menu := Action{Type: "long_press", ID: "menu", Text: "Options"}
			list := page("list", card, alternative)
			detail := page("detail", menu)
			for _, a := range list.analysis.Actions {
				list.tried[a.ID] = true
				m.edges = append(m.edges, GraphEdge{From: "list", To: "detail", ActionID: a.ID, DirectNavigation: true, fromSemantic: list.semantic, toSemantic: detail.semantic})
			}
			entry := familyVisit{source: list.semantic, key: [2]string{activity, card.familyShape}, exactControl: exactEntryKey(card),
				destination: detail.semantic, destinationActivity: activity}
			for i := 0; i < 2; i++ {
				m.navigationYield.finishFamilyVisit(&entry, true, 0)
			}
			if hop, ok := m.frontierHop(config, list, loop); !ok || hop != alternative || loop.plannedCooldownReplay != nil {
				t.Fatalf("ordinary path should win: %+v", hop)
			}
			missed := Step{Action: alternative, ReplayLanding: loop.plannedLanding}
			loop.observeReplayLanding(&missed, list.semantic, list.semantic, list.activity)
			if hop, ok := m.frontierHop(config, list, loop); !ok || hop != card || loop.plannedCooldownReplay == nil {
				t.Fatalf("usable cooldown route lost to a verified miss: %+v", hop)
			}
			if hop, ok := m.findFrontierHop(config, list, loop, false); !ok || hop != alternative || loop.plannedCooldownReplay != nil {
				t.Fatalf("policy forbidding a cooldown replay must still hold: %+v", hop)
			}
			m.blockEdgeLocked(list.semantic, semanticActionKey(alternative))
			config.ControlBlacklist = []string{"Options"}
			if hop, ok := m.frontierHop(config, list, loop); ok {
				t.Fatalf("ignored destination blacklist: %+v", hop)
			}
			config.ControlBlacklist = nil
			execute(list, card)
			revisit := m.steps[0].CooldownReplay
			if revisit == nil || revisit.TargetSemantic != detail.semantic || revisit.TargetActionID != menu.ID || revisit.Outcome != "unobserved" {
				t.Fatalf("missing planned target: %+v", revisit)
			}
			if outcome == "other_page" {
				other := Action{Type: "tap", ID: "other", Text: "Other"}
				execute(page("other", other), other)
			} else {
				if outcome == "interrupted" {
					m.noteExternalLandingLocked(config, loop, "external", "external/.Main", m.steps[0].At)
				}
				execute(page("detail", menu), menu)
			}
			got := m.steps[0].CooldownReplay
			landing := m.steps[0].ReplayLanding
			want := map[string]string{"other_page": "mismatched", "new_action_executed": "matched", "interrupted": "interrupted"}[outcome]
			if landing.Outcome != want || (landing.ActualSemantic == "") != (want == "interrupted") ||
				(landing.ActualSemantic == detail.semantic) != (want == "matched") {
				t.Fatalf("first-hop outcome=%+v, want %s", landing, want)
			}
			if got.Outcome != outcome || got.ResultStepID != m.steps[1].StepID || revisit.Outcome != "unobserved" {
				t.Fatalf("result=%+v prior snapshot=%+v", got, revisit)
			}
			if m.navigationYield.entryHistory(list, card).replaySpent != (outcome != "new_action_executed") {
				t.Fatal("only confirmed new work on the promised page should restore the exception")
			}
			if hop, ok := m.frontierHop(config, list, loop); ok {
				t.Fatalf("unexpected re-entry after %s: %+v", outcome, hop)
			}
		})
	}
}

func TestFrontierStopsAfterBoundedRootRecovery(t *testing.T) {
	m := New(nil, nil, nil)
	m.state.Running = true
	loop := &runLoop{pending: -1}
	activity := "com.example/.Main"
	config := Config{Package: "com.example"}
	var restarts int
	for i := 0; i < 10; i++ {
		// Passive changes and relaunches preserve the logical exhaustion budget.
		a := Analysis{Fingerprint: string(rune('A' + i)), Actions: []Action{{ID: "covered", Type: "tap", Text: "Done"}}}
		node := m.recordPageLocked(config, &a, activity, loop)
		m.markSemanticAction(activity, node.semantic, a.Actions[0])
		choice := m.chooseActionLocked(config, node, a, activity, loop)
		switch choice.signal {
		case loopRestart:
			restarts++
		case loopStop:
			if restarts != 2 || m.state.StopReason != "frontier_exhausted" {
				t.Fatalf("restarts=%d state=%+v", restarts, m.state)
			}
			return
		}
	}
	t.Fatal("repeatedly exhausted root did not stop")
}

func TestFrontierPrefersProductiveRouteAndRetainsOnlyReturn(t *testing.T) {
	m := New(nil, nil, nil)
	config := Config{Package: "com.example"}
	loop := &runLoop{pending: -1}
	add := func(name string, actions ...Action) *graphNode {
		n := &graphNode{semantic: name, activity: "com.example/." + name, tried: map[string]bool{},
			analysis: Analysis{Fingerprint: name, Actions: actions}}
		m.nodes[name] = n
		return n
	}
	edge := func(from, to *graphNode, a Action) {
		m.edges = append(m.edges, GraphEdge{From: from.semantic, To: to.semantic, ActionID: a.ID,
			DirectNavigation: true, fromSemantic: from.semantic, toSemantic: to.semantic})
		from.tried[a.ID] = true
	}
	tap := func(name string) Action { return Action{Type: "tap", ID: name, Text: name} }
	open, exit, forward, toField := tap("open"), tap("leave"), tap("forward"), tap("to field")
	field := Action{ID: "field", Type: "input", Text: "account"}
	origin := add("Origin", open, tap("local"))
	child := add("Child", exit, forward)
	middle := add("Middle", toField)
	goal := add("Goal", field)
	edge(origin, child, open)
	edge(child, origin, exit)
	edge(child, middle, forward)
	edge(middle, goal, toField)
	visit := familyVisit{source: origin.semantic, key: [2]string{origin.activity}, destination: child.semantic, destinationActivity: child.activity}
	for i := 0; i < 2; i++ {
		m.navigationYield.observeReturnControl(&visit, exit, true, true, 0)
	}
	if a, ok := m.frontierHop(config, child, loop); !ok || a.ID != forward.ID {
		t.Fatalf("an immediate return outranked a path to an untouched input: %+v", a)
	}
	m.inputTried[inputExecutionKey(goal.activity, field)] = true
	if a, ok := m.frontierHop(config, child, loop); !ok || a.ID != exit.ID {
		t.Fatalf("a verified return was the only route to a new control: %+v", a)
	}
	// Simulate an untried layout variant of the same exit. Neither this exit
	// alone nor the observed two-hop cycle leads to new work on the child.
	origin.tried["local"] = true
	child.tried[exit.ID] = false
	if a, ok := m.frontierHop(config, origin, loop); ok {
		t.Fatalf("projected immediate return supplied a fictitious frontier: %+v", a)
	}
}
