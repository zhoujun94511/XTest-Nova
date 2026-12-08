package exploration

import (
	"context"
	"strconv"
	"testing"
	"time"
)

func TestFamilyCooldownUsesChildReturnsIndependentlyOfLaterParentWork(t *testing.T) {
	ctx := context.Background()
	device := &fakeDevice{foreground: "example"}
	m := New(device, device, device)
	activity, _ := device.ForegroundActivity(ctx)
	cfg := Config{Package: "example", RequestID: "family-return"}
	loop := &runLoop{pending: -1}
	a := Action{ID: "rowA", Type: "tap", Text: "Alpha", familyShape: "rows"}
	b, unseen := a, a
	b.ID, b.Text = "rowB", "Beta"
	unseen.ID, unseen.Text = "rowC", "Gamma"
	other := Action{ID: "other", Type: "tap", Text: "Separate option"}
	back := Action{ID: "arrow", Type: "tap", Text: "Up one level"}
	edit := Action{ID: "edit", Type: "input"}
	list := Analysis{Fingerprint: "list", Actions: []Action{a, b, other}}
	panel := Analysis{Fingerprint: "panel", Actions: []Action{back, edit}}
	parent := m.recordPageLocked(cfg, &list, activity, loop)
	tap := func(page *Analysis, action Action, replay bool, work string) {
		number := len(m.steps) + 1
		m.steps = append(m.steps, Step{Number: number, StepID: strconv.Itoa(number), From: page.Fingerprint, At: time.Now().UTC(),
			Action: action, KnownPathReplay: &replay, WorkEvidence: work})
		loop.pending = number - 1
	}
	visit := func(entry Action) {
		tap(&list, entry, false, WorkNewFrontier)
		m.recordPageLocked(cfg, &panel, "example/.Panel", loop)
		tap(&panel, back, true, WorkRepeated)
		m.recordPageLocked(cfg, &list, activity, loop)
		tap(&list, other, false, WorkNewFrontier)
		parent = m.recordPageLocked(cfg, &list, activity, loop)
	}
	visit(a) // first discovery of the child is exempt
	visit(a)
	visit(b)
	if m.navigationYield.familyReturnCooldown(parent, a, len(m.steps)) {
		t.Fatal("cooled before three qualified returns")
	}
	visit(a)
	step := len(m.steps)
	for _, row := range []Action{a, b} {
		if !m.navigationYield.familyReturnCooldown(parent, row, step) || m.navigationYield.familyReturnCooldown(parent, row, step+childReturnCooldownSteps) {
			t.Fatalf("missing or unbounded cooldown for %s", row.ID)
		}
	}
	if m.navigationYield.familyReturnCooldown(parent, unseen, step) {
		t.Fatal("inferred the landing of an unobserved sibling")
	}
	choose := func(actions ...Action) chosenAction {
		parent.analysis.Actions = actions
		// A new list layout offers the same entries and one untried safe option.
		// The earlier synthetic visits have deliberately identical parent content.
		parent.semantic = "another-list-layout"
		parent.tried = map[string]bool{}
		c := m.chooseActionLocked(cfg, parent, parent.analysis, activity, loop)
		m.releaseSemanticAction(activity, parent.semantic, c.action)
		return c
	}
	c := choose(a, b, other)
	if c.action.ID != other.ID || loop.familyReturnChoice == nil || loop.familyReturnChoice.CooledCandidates != 2 || loop.familyReturnChoice.Selection != "alternative" {
		t.Fatalf("ordinary alternative lost: %+v diagnostic=%+v", c, loop.familyReturnChoice)
	}
	m.mu.Lock()
	if m.executeChosen(ctx, cfg, loop, parent, parent.analysis, activity, c.action) != loopContinue ||
		m.steps[len(m.steps)-1].FamilyReturnChoice == nil || m.steps[len(m.steps)-1].FamilyReturnChoice.CooledCandidates != 2 {
		t.Fatal("executed choice omitted candidate evidence")
	}
	parent = m.recordPageLocked(cfg, &list, activity, loop)
	c = choose(a, Action{ID: "external", Type: "tap", Text: "Sign in"})
	if c.action.ID != a.ID || loop.familyReturnChoice == nil || loop.familyReturnChoice.Selection != "fallback" || loop.familyReturnChoice.CooledCandidates != 1 {
		t.Fatalf("only safe route lost: %+v diagnostic=%+v", c, loop.familyReturnChoice)
	}
	// New work inside the known child revokes the evidence for its siblings.
	tap(&list, b, false, WorkNewFrontier)
	m.recordPageLocked(cfg, &panel, "example/.Panel", loop)
	tap(&panel, edit, false, WorkNewFrontier)
	m.recordPageLocked(cfg, &panel, "example/.Panel", loop)
	if m.navigationYield.familyReturnCooldown(parent, a, len(m.steps)) || m.navigationYield.familyReturnCooldown(parent, b, len(m.steps)) {
		t.Fatal("new child work did not reopen the family")
	}
}

func TestLocalVisibleExitNeedsVerifiedWorkToDefer(t *testing.T) {
	for _, mode := range []string{"exact", "variant", "new_work", "new_page", "unknown", "input_gap", "recovery", "external", "replay_chain"} {
		t.Run(mode, func(t *testing.T) {
			m := New(nil, nil, nil)
			cfg := Config{Package: "example", Seed: 1}
			loop := &runLoop{pending: -1}
			entry := Action{ID: "a", Type: "tap", ResourceID: "entry", familyShape: "row"}
			exit := Action{ID: "b", Type: "tap", ResourceID: "glyph"}
			other := Action{ID: "c", Type: "tap", ResourceID: "alternate"}
			source := Analysis{Fingerprint: "source", Actions: []Action{entry, other}}
			panel := Analysis{Fingerprint: "panel", Actions: []Action{exit}}
			variant := Analysis{Fingerprint: "variant", Actions: []Action{other}}
			deeper := Analysis{Fingerprint: "next", Actions: []Action{other}}
			const mainActivity, panelActivity = "example/.Home", "example/.Secondary"
			page := func(a *Analysis, activity string) *graphNode {
				return m.recordPageLocked(cfg, a, activity, loop)
			}
			attempt := 0
			act := func(from *Analysis, a Action, replay bool, work string) {
				attempt++
				s := Step{Number: attempt, StepID: strconv.Itoa(attempt), At: time.Unix(int64(attempt), 0),
					From: from.Fingerprint, Action: a, KnownPathReplay: &replay, WorkEvidence: work}
				m.steps = append(m.steps, s)
				loop.pending = len(m.steps) - 1
			}
			land := &source
			if mode == "variant" || mode == "replay_chain" {
				land = &variant
			}
			page(&variant, mainActivity)
			for sample := 0; sample < 2; sample++ {
				page(&source, mainActivity)
				act(&source, entry, false, WorkNewFrontier)
				openIndex := loop.pending
				page(&panel, panelActivity)
				act(&panel, exit, true, WorkRepeated)
				page(land, mainActivity)
				if e := m.steps[openIndex].VisibleExit; e == nil || (e.ExactParent != (land == &source)) || e.Work != "" {
					t.Fatalf("immediate return evidence %+v", e)
				}
				snapshot := m.Steps()[openIndex].VisibleExit
				work := WorkRepeated
				switch mode {
				case "input_gap":
					attempt++
				case "recovery":
					m.state.RecoveryActions = append(m.state.RecoveryActions, RecoveryActionEvent{RequestedAt: time.Unix(int64(attempt), 1)})
				case "new_work":
					work = WorkNewFrontier
				case "unknown":
					work = WorkOther
				case "replay_chain":
					act(land, other, true, WorkRepeated)
					page(&source, mainActivity)
					land = &source
				}
				act(land, other, false, work)
				switch mode {
				case "new_page":
					deeper.Actions[0].ResourceID = "next" + strconv.Itoa(sample)
					page(&deeper, "example/.Deeper")
				case "external":
					m.noteExternalLandingLocked(cfg, loop, "system", "system/.Picker", time.Now())
					page(land, mainActivity)
				default:
					page(land, mainActivity)
				}
				if snapshot.Work != "" {
					t.Fatal("published evidence changed in place")
				}
				if mode == "replay_chain" {
					land = &variant
				}
				origin := page(&source, mainActivity)
				deferred, measured := m.navigationYield.localEntryPriority(origin, entry, len(m.steps))
				want := sample == 1 && (mode == "exact" || mode == "variant" || mode == "replay_chain")
				if !measured || deferred != want {
					t.Fatalf("sample %d: priority deferred=%v measured=%v exit=%+v", sample, deferred, measured, m.steps[openIndex].VisibleExit)
				}
				if !want {
					continue
				}
				if d, _ := m.navigationYield.localEntryPriority(origin, entry, len(m.steps)+64); d {
					t.Fatal("verified route did not reopen after its sampling interval")
				}
				if got := m.chooseActionLocked(cfg, origin, origin.analysis, mainActivity, loop); got.action.ID != other.ID {
					t.Fatalf("safe alternative was skipped: %+v", got)
				}
				origin.analysis.Actions[1] = Action{ID: "external", Type: "tap", Text: "Sign in"}
				if got := m.chooseActionLocked(cfg, origin, origin.analysis, mainActivity, loop); got.action.ID != entry.ID {
					t.Fatalf("only safe route did not remain eligible: %+v", got)
				}
			}
		})
	}
}

func TestUnlabelledRouteLearnsOnlyFromConsecutiveObservedReturns(t *testing.T) {
	m := New(nil, nil, nil)
	c := Config{Package: "example", Seed: 12}
	loop := &runLoop{pending: -1}
	open := Action{ID: "open", Type: "tap", ResourceID: "entry"}
	exit := Action{ID: "glyph", Type: "tap", Description: "◁"}
	field := Action{ID: "field", Type: "input"}
	origin := func() *graphNode {
		return m.recordPageLocked(c, &Analysis{Fingerprint: "list", Actions: []Action{open}}, "list", loop)
	}
	detail := func() *graphNode {
		return m.recordPageLocked(c, &Analysis{Fingerprint: "panel", Actions: []Action{exit, field}}, "panel", loop)
	}
	tap := func(from string, action Action) {
		m.steps = append(m.steps, Step{From: from, Action: action})
		loop.pending = len(m.steps) - 1
	}
	origin()
	for i := 0; i < 2; i++ {
		tap("list", open)
		detail()
		tap("panel", exit)
		origin()
	}
	source := origin()
	if !m.navigationYield.deferEntry(source, open, len(m.steps)) {
		t.Fatal("confirmed immediate returns did not reduce entry priority")
	}
	tap("list", open)
	child := detail()
	exitHistory := m.navigationYield.returnControls[loop.familyEntry.returnKey(exit)]
	if !exitHistory.deferred(len(m.steps)) || exitHistory.deferred(exitHistory.lastReturn+64) {
		t.Fatal("verified exits must release for later resampling")
	}
	if choice := m.chooseActionLocked(c, child, child.analysis, child.activity, loop); choice.action.ID != field.ID {
		t.Fatalf("verified return outranked untried input: %+v", choice)
	}
	child.tried[field.ID] = true
	if choice := m.chooseActionLocked(c, child, child.analysis, child.activity, loop); choice.action.ID != exit.ID {
		t.Fatalf("sole return became unavailable: %+v", choice)
	}

	// This same button now opens a previously unseen page in the source
	// Activity. The earlier return evidence must yield to the new branch.
	tap("panel", exit)
	m.recordPageLocked(c, &Analysis{Fingerprint: "editor", Actions: []Action{field}}, "list", loop)
	if m.navigationYield.deferEntry(source, open, len(m.steps)) {
		t.Fatal("an unseen destination in the source Activity was mistaken for a dead end")
	}
	tap("list", open)
	detail()
	tap("panel", exit)
	m.noteExternalLandingLocked(c, loop, "system", "dialog", time.Now())
	origin()
	if m.navigationYield.deferEntry(source, open, len(m.steps)) {
		t.Fatal("external recovery credited an ordinary return")
	}
}

func TestFamilyReturnsAcrossLabelsAndRecoverySources(t *testing.T) {
	m := New(nil, nil, nil)
	loop := &runLoop{pending: -1}
	c := Config{Package: "test", Seed: 1}
	page := func(id string, actions ...Action) *graphNode {
		return m.recordPageLocked(c, &Analysis{Fingerprint: id, Actions: actions}, id, loop)
	}
	card := func(label string) Action {
		return Action{ID: label, Type: "tap", Text: label, familyShape: "list/card"}
	}
	a, b, unseen, deep := card("Alpha"), card("Bravo"), card("Charlie"), card("Explore")
	open := Action{ID: "next", Type: "tap", Text: "Details"}
	x := Action{ID: "exit", Type: "tap", Text: "Close"}
	origin := func() *graphNode { return page("source", a, b, unseen, deep) }
	tap := func(from string, action Action) {
		m.steps = append(m.steps, Step{From: from, Action: action})
		loop.pending = len(m.steps) - 1
	}
	for i, button := range []Action{a, b, a} {
		origin()
		tap("source", button)
		page("gate", x)
		if i == 0 {
			tap("gate", x)
		} // The later two entries return through the recovery escape.
		origin()
	}
	source := origin()
	if !m.navigationYield.deferFamily(source, unseen, len(m.steps)) || m.navigationYield.deferFamily(source, b, len(m.steps)+12) {
		t.Fatal("immediate exits across labels did not defer and reopen sampling")
	}
	tap("source", deep)
	page("detail", open)
	tap("detail", open)
	page("editor")
	source = origin()
	if !m.navigationYield.deferFamily(source, b, len(m.steps)) || m.navigationYield.deferFamily(source, deep, len(m.steps)) ||
		m.navigationYield.deferFamily(source, unseen, len(m.steps)) {
		t.Fatal("a productive sibling must leave known closed routes deferred but open untried rows")
	}
	source.analysis.Actions = []Action{b}
	if choice := m.chooseActionLocked(c, source, source.analysis, source.activity, loop); choice.signal != loopNext || choice.action != b {
		t.Fatalf("last available route was lost: %+v", choice)
	}
}

func TestExternalDestinationSurvivesRecovery(t *testing.T) {
	for _, retainsPending := range []bool{true, false} {
		m := New(nil, nil, nil)
		c := Config{Package: "test", RequestID: "trace"}
		loop := &runLoop{pending: -1}
		m.recordPageLocked(c, &Analysis{Fingerprint: "origin"}, "test/.Main", loop)
		m.steps = append(m.steps, Step{StepID: "input", Number: 1, From: "origin", Action: Action{Type: "tap", Text: "Pick"}})
		loop.pending = 0
		at := time.Now().UTC()
		m.noteExternalLandingLocked(c, loop, "system", "system/.Picker", at)
		m.noteExternalLandingLocked(c, loop, "system", "system/.Picker", at.Add(time.Second))
		if !retainsPending {
			loop.pending = -1
		}
		m.recordPageLocked(c, &Analysis{Fingerprint: "restored"}, "test/.Editor", loop)
		got := m.steps[0]
		if got.Destination != "external:system" || got.Interruption == nil || !got.Interruption.At.Equal(at) || got.Interruption.Activity != "system/.Picker" ||
			got.Interruption.RecoveredDestination != "restored" || got.Interruption.RecoveredAt == nil || len(m.edges) != 0 || m.state.ExternalActions != 1 || m.state.EffectiveActions != 0 {
			t.Fatalf("retain=%v step=%+v interruption=%+v graph=%+v", retainsPending, got, got.Interruption, m.edges)
		}
	}
}

func TestExhaustedChildBackFeedsOnlyVerifiedReturns(t *testing.T) {
	for _, variant := range []string{"returned", "wrong_source", "stayed", "external", "intervening_step", "additional_recovery", "special_reason", "earlier_recovery", "focus_gap", "capture_gap", "interrupted", "replay"} {
		t.Run(variant, func(t *testing.T) {
			device := &fakeDevice{foreground: "example"}
			m := New(device, device, device)
			config := Config{Package: "example", Seed: 1}
			loop := &runLoop{pending: -1, launcherLookupDone: true}
			first := Action{ID: "a", Type: "tap", Text: "Alpha", Class: "Button", familyShape: "rows"}
			second := first
			second.ID, second.Text = "b", "Bravo"
			sourcePage := Analysis{Fingerprint: "source", Actions: []Action{first, second}}
			childPage := Analysis{Fingerprint: "child"}
			const sourceActivity, childActivity = "example/.Home", "example/.Details"
			for _, card := range []Action{first, second, first} {
				m.recordPageLocked(config, &sourcePage, sourceActivity, loop)
				loop.observeRecoveryFocus(config.Package, sourceActivity)
				number := len(m.steps) + 1
				replay := variant == "replay"
				m.steps = append(m.steps, Step{Number: number, StepID: strconv.Itoa(number), At: time.Now(), From: sourcePage.Fingerprint, Action: card, KnownPathReplay: &replay})
				loop.familyObservationGap = false
				loop.pending, loop.pendingNoteBlocked = len(m.steps)-1, false
				loop.observeRecoveryFocus(config.Package, childActivity)
				child := m.recordPageLocked(config, &childPage, childActivity, loop)
				if variant == "special_reason" {
					loop.recoverySource.Reason = "special_attempt_limit"
				}
				if variant == "earlier_recovery" {
					m.noteRecovery(recoverySource{}, "handoff_back", "", time.Now(), nil)
				}
				if err := m.runRestart(context.Background(), config, loop, childActivity, pageGeneration{}); err != nil {
					t.Fatal(err)
				}
				if last := m.state.RecoveryActions[len(m.state.RecoveryActions)-1]; last.Branch != "escape_back" || last.Semantic != child.semantic {
					t.Fatalf("expected exhausted child BACK, got %+v", last)
				}
				switch variant {
				case "wrong_source":
					m.recordPageLocked(config, &Analysis{Fingerprint: "editor", Actions: []Action{{ID: "edit", Type: "input"}}}, sourceActivity, loop)
				case "stayed":
					m.recordPageLocked(config, &childPage, childActivity, loop)
				case "external":
					loop.observeRecoveryFocus("other", "other/.Dialog")
				case "intervening_step":
					m.steps = append(m.steps, Step{Action: Action{Type: "tap", SpecialKind: "consent"}})
				case "additional_recovery":
					m.noteRecovery(recoverySource{}, "handoff_back", "", time.Now(), nil)
				case "focus_gap":
					loop.observeRecoveryFocus("", "")
				case "capture_gap":
					loop.familyObservationGap = true
				case "interrupted":
					m.steps[number-1].Interruption = &StepInterruption{Kind: "anr"}
				}
				loop.observeRecoveryFocus(config.Package, sourceActivity)
				m.recordPageLocked(config, &sourcePage, sourceActivity, loop)
				evidence := m.steps[number-1].ExhaustedChildReturn
				if want := variant == "returned" || variant == "wrong_source"; (evidence != nil) != want {
					t.Fatalf("verified return evidence %+v, want present %v", evidence, want)
				}
				if evidence != nil && (evidence.RecoveryNumber != len(m.state.RecoveryActions) ||
					(evidence.ParentSemantic == evidence.ActualSemantic) != (variant == "returned")) {
					t.Fatalf("wrong recovery or return landing: %+v", evidence)
				}
			}
			source := m.nodes[sourcePage.Fingerprint]
			oldReturn := variant == "returned" || variant == "replay"
			if m.navigationYield.deferEntry(source, first, len(m.steps)) != oldReturn ||
				m.navigationYield.deferFamily(source, second, len(m.steps)) != oldReturn {
				t.Fatalf("%s attributed the wrong return history", variant)
			}
			if m.navigationYield.deferFamily(source, second, len(m.steps)+12) || m.navigationYield.deferEntry(source, first, len(m.steps)+64) {
				t.Fatal("closed entries never reopened for sampling")
			}
			if got := m.navigationYield.exhaustedDestinations[m.nodes[childPage.Fingerprint].semantic]; (oldReturn && got != 3) || (!oldReturn && got != 0) {
				t.Fatalf("attributed %d verified exhausted returns for %s", got, variant)
			}
		})
	}
}

func TestRecoveryFamilyPrefersSafeObservedAlternatives(t *testing.T) {
	device := &fakeDevice{foreground: "example"}
	m := New(device, device, device)
	cfg := Config{Package: "example", RequestID: "recover-child"}
	loop := &runLoop{pending: -1, launcherLookupDone: true}
	activity, _ := device.ForegroundActivity(context.Background())
	const childActivity = "example/.Secondary"
	row := Action{ID: "a", Class: "View", Text: "Alpha", Type: "tap", familyShape: "cards"}
	sibling, unsampled := row, row
	sibling.ID, sibling.Text = "b", "Beta"
	unsampled.ID, unsampled.Text = "c", "Gamma"
	origin := Analysis{Fingerprint: "list", Actions: []Action{row, sibling}}
	child := Analysis{Fingerprint: "detail"}
	changed := Analysis{Fingerprint: "changed", Actions: []Action{unsampled}}
	// Three returns from an already sampled child. Its parent's layout
	// changes on every return, so the earlier exact-parent heuristic is idle.
	m.recordPageLocked(cfg, &child, childActivity, loop)
	for i, a := range []Action{row, sibling, row} {
		m.recordPageLocked(cfg, &origin, activity, loop)
		replay := false
		m.steps = append(m.steps, Step{Number: i + 1, StepID: strconv.Itoa(i + 1), At: time.Now(), From: origin.Fingerprint, Action: a, KnownPathReplay: &replay})
		loop.pending, loop.pendingNoteBlocked, loop.familyObservationGap = i, false, false
		m.recordPageLocked(cfg, &child, childActivity, loop)
		if err := m.runRestart(context.Background(), cfg, loop, childActivity, pageGeneration{}); err != nil {
			t.Fatal(err)
		}
		m.recordPageLocked(cfg, &changed, activity, loop)
		if e := m.steps[i].ExhaustedChildReturn; e == nil || e.ParentSemantic == e.ActualSemantic {
			t.Fatalf("variant return %d not attributed: %+v", i, e)
		}
	}
	parent := m.nodes[origin.Fingerprint]
	if m.navigationYield.deferEntry(parent, row, 3) || m.navigationYield.deferFamily(parent, row, 3) {
		t.Fatal("fixture has a legacy entry cooldown")
	}
	choose := func(actions ...Action) chosenAction {
		parent.analysis.Actions = actions
		parent.tried = map[string]bool{}
		c := m.chooseActionLocked(cfg, parent, parent.analysis, activity, loop)
		m.releaseSemanticAction(activity, parent.semantic, c.action)
		return c
	}
	if c := choose(row, sibling, unsampled); c.action.ID != unsampled.ID || loop.familyReturnChoice == nil ||
		loop.familyReturnChoice.Selection != "alternative" || loop.familyReturnChoice.RecoveryCandidates != 2 {
		t.Fatalf("expected an unsampled alternative: %+v %+v", c, loop.familyReturnChoice)
	}
	for _, risky := range []Action{{ID: "opaque", Type: "tap"}, {ID: "toggle", Type: "tap", Text: "Option", checkable: true}, {ID: "purchase", Type: "tap", Text: "Confirm purchase"}} {
		if c := choose(row, risky); c.action.ID != row.ID || loop.familyReturnChoice == nil || loop.familyReturnChoice.Selection != "fallback" {
			t.Fatalf("only safe entry was displaced by %s: %+v %+v", risky.ID, c, loop.familyReturnChoice)
		}
	}
	y := &m.navigationYield
	mixed := familyVisit{source: "different-layout", destination: "other-child", key: [2]string{activity, row.familyShape}, exactControl: exactEntryKey(row)}
	y.noteLocalLanding(&mixed, 4)
	if y.familyReturnCooldown(parent, row, 4) || !y.familyReturnCooldown(parent, sibling, 4) || y.familyReturnCooldown(parent, sibling, 3+childReturnCooldownSteps) {
		t.Fatal("mixed landing or retry window ignored")
	}
	mixed.exactControl = exactEntryKey(sibling)
	y.updateLocalRoute(&mixed, func(r *localLanding) { r.childWork = true })
	if y.familyReturnCooldown(parent, sibling, 4) {
		t.Fatal("cooled a control after productive work in another layout")
	}
}

func TestRecoveryCooldownCreditsOnlyWorkUnlockedOnParentVariant(t *testing.T) {
	for _, systemBack := range []bool{false, true} {
		for _, scenario := range []string{"exact_parent", "existing_control", "new_control", "replay", "interruption"} {
			t.Run("systemBack="+strconv.FormatBool(systemBack)+"/"+scenario, func(t *testing.T) {
				device := &fakeDevice{foreground: "example"}
				m := New(device, device, device)
				cfg := Config{Package: "example"}
				loop := &runLoop{pending: -1}
				const parentActivity, childActivity = "example/.Home", "example/.Detail"
				entry := Action{ID: "row", Type: "tap", Text: "Alpha", familyShape: "cards"}
				work := Action{ID: "extra", Type: "tap", Text: "Open editor"}
				back := Action{ID: "back", Type: "tap", Text: "Back"}
				parent := Analysis{Fingerprint: "p", Actions: []Action{entry}}
				if scenario == "existing_control" || scenario == "exact_parent" {
					parent.Actions = append(parent.Actions, work)
				}
				variant := Analysis{Fingerprint: "p2", Actions: []Action{work}}
				child := Analysis{Fingerprint: "c", Actions: []Action{back}}
				act := func(from *Analysis, action Action, replay bool, evidence string) {
					n := len(m.steps) + 1
					m.steps = append(m.steps, Step{Number: n, StepID: strconv.Itoa(n), At: time.Now(), From: from.Fingerprint, Action: action, WorkEvidence: evidence, KnownPathReplay: &replay})
					loop.pending = n - 1
					loop.pendingNoteBlocked = false
				}
				m.recordPageLocked(cfg, &variant, parentActivity, loop)
				dst := m.recordPageLocked(cfg, &child, childActivity, loop)
				src := m.recordPageLocked(cfg, &parent, parentActivity, loop)
				family := [3]string{parentActivity, entry.familyShape, dst.semantic}
				// The entry's ordinary-return cooldown is already active. A later
				// system return can contribute evidence without renewing its budget.
				m.navigationYield.childReturns = map[[3]string]childReturns{family: {count: 3, severalControls: true, retryAt: 64}}
				act(&parent, entry, false, WorkNewFrontier)
				m.recordPageLocked(cfg, &child, childActivity, loop)
				if systemBack {
					if err := m.runRestart(context.Background(), cfg, loop, childActivity, pageGeneration{}); err != nil {
						t.Fatal(err)
					}
				} else {
					act(&child, back, true, WorkRepeated)
				}
				landing := &variant
				if scenario == "exact_parent" {
					landing = &parent
				}
				m.recordPageLocked(cfg, landing, parentActivity, loop)
				if scenario == "interruption" {
					m.noteRecovery(recoverySource{}, "handoff_back", "", time.Now(), nil)
				}
				replay := scenario == "replay"
				act(landing, work, replay, WorkNewFrontier)
				m.recordPageLocked(cfg, landing, parentActivity, loop)
				h, reason := m.navigationYield.familyReturnStatus(src, entry, len(m.steps))
				want := "cooled_ordinary"
				if systemBack {
					want = "cooled_recovery"
				}
				if scenario == "new_control" {
					want = "parent_variant_work"
				}
				if reason != want || h.retryAt != 64 || h.count != 3 {
					t.Fatalf("reason=%s, want %s, history=%+v", reason, want, h)
				}
				otherLayout := &graphNode{activity: parentActivity, semantic: "other"}
				if _, reason := m.navigationYield.familyReturnStatus(otherLayout, entry, len(m.steps)); reason == "parent_variant_work" {
					t.Fatal("parent work protected an entry on an unrelated layout")
				}
			})
		}
	}
}

func TestLocalChoiceSharesOnlyObservedExhaustedLandings(t *testing.T) {
	m := New(nil, nil, nil)
	cfg := Config{Package: "example", Seed: 17}
	loop := &runLoop{pending: -1}
	row := Action{ID: "a", Class: "Button", Text: "First", Type: "tap", familyShape: "tiles"}
	newRow := row
	newRow.ID, newRow.Text = "b", "Second"
	origin := &graphNode{activity: "home", semantic: "layout", analysis: Analysis{Actions: []Action{row, newRow}}}
	y := &m.navigationYield
	visit := familyVisit{key: [2]string{"home", "tiles"}, source: "older-layout", destination: "exhausted", exactControl: exactEntryKey(row)}
	y.noteLocalLanding(&visit, 1)
	y.exhaustedDestinations = map[string]int{"exhausted": 2}
	m.steps = make([]Step, 8)
	selectFrom := func(node *graphNode) Action {
		t.Helper()
		choice := m.chooseActionLocked(cfg, node, node.analysis, node.activity, loop)
		if choice.signal != loopNext {
			t.Fatalf("no local choice on %s: %+v", node.semantic, choice)
		}
		m.releaseSemanticAction(node.activity, node.semantic, choice.action)
		return choice.action
	}
	for seed := int64(1); seed <= 12; seed++ {
		cfg.Seed = seed
		if got := selectFrom(origin); got.ID != newRow.ID {
			t.Fatalf("seed %d selected the repeatedly exhausted destination over an untried sibling", seed)
		}
	}
	origin.tried = map[string]bool{newRow.ID: true}
	if got := selectFrom(origin); got.ID != row.ID {
		t.Fatal("exhausted history stranded the only remaining eligible entry")
	}
	if deferred, measured := y.localEntryPriority(origin, row, 65); deferred || !measured {
		t.Fatal("a known route did not reopen for an independent sample")
	}
	other := row
	other.familyShape = "toolbar"
	if _, measured := y.localEntryPriority(origin, other, 8); measured {
		t.Fatal("the same label inherited an unrelated structure's evidence")
	}
	visit.source, visit.destination = "another-layout", "editor"
	y.noteLocalLanding(&visit, 9)
	if deferred, measured := y.localEntryPriority(origin, row, 10); deferred || !measured {
		t.Fatal("a mixed control lost its productive route on an unobserved layout")
	}
	origin.semantic = "older-layout"
	if deferred, _ := y.localEntryPriority(origin, row, 10); !deferred {
		t.Fatal("an exact source lost its observed destination")
	}
	child := &graphNode{activity: "detail", semantic: "exhausted", analysis: Analysis{Actions: []Action{{ID: "edit", Type: "input"}}}}
	selectFrom(child)
	if deferred, _ := y.localEntryPriority(origin, row, 11); deferred {
		t.Fatal("a destination with new eligible work left its incoming routes deferred")
	}
}

func TestNamedEntryBackoffAcrossSourceVariantsAndFallbacks(t *testing.T) {
	m := New(nil, nil, nil)
	cfg := Config{Package: "example", EnableScroll: true, Seed: 1}
	loop := &runLoop{pending: -1}
	card := Action{ID: "card", Type: "tap", Class: "View", Text: "Item 12", familyShape: "row"}
	other := card
	other.ID, other.Text = "other", "Item 13"
	page := func(activity, id string, actions ...Action) *graphNode {
		return m.recordPageLocked(cfg, &Analysis{Fingerprint: id, Actions: actions}, activity, loop)
	}
	tap := func(from string, a Action) {
		m.steps = append(m.steps, Step{From: from, Action: a})
		loop.pending = len(m.steps) - 1
	}
	open := Action{ID: "next", Type: "tap", Text: "Open"}
	back := Action{ID: "back", Type: "back", Backtrack: true}
	for i, id := range []string{"list1", "list2"} {
		page("source", id, card, Action{ID: id, Type: "tap", Text: id})
		tap(id, card)
		page("gate", "gate", back)
		if i == 0 {
			tap("gate", back)
		}
		page("source", "returned", other)
	}
	card.familyShape = "resized-row"
	list := page("source", "list3", card)
	observed := len(m.steps)
	if !m.navigationYield.deferEntry(list, card, observed+63) || m.navigationYield.deferEntry(list, card, observed+64) ||
		m.navigationYield.deferEntry(list, other, observed) {
		t.Fatal("named items did not keep individual cooldowns across list and geometry variants")
	}
	if m.safeFrontierAction(cfg, list, card, loop, false) {
		t.Fatal("a frontier hop bypassed the exact entry cooldown")
	}
	for i := 0; i < minimumExhaustedCapturesBeforeStop; i++ {
		if choice := m.chooseActionLocked(cfg, list, list.analysis, list.activity, loop); choice.action.ID == card.ID {
			t.Fatal("a fallback bypassed the exact entry cooldown")
		}
	}
	// A source-list mutation followed by another unrelated navigation is not
	// evidence that this card unlocked that next page.
	list = page("source", "list3", card)
	tap("list3", card)
	page("source", "list-edited", open)
	tap("list-edited", open)
	page("unrelated", "outside")
	if !m.navigationYield.deferEntry(list, card, len(m.steps)) {
		t.Fatal("source list churn marked a dead end productive")
	}

	// A later sample reaching a different destination and opening a new page
	// from there protects this item, even when it sometimes still dead-ends.
	page("source", "list3", card)
	tap("list3", card)
	page("editor", "detail", open)
	tap("detail", open)
	page("completed", "saved")
	if m.navigationYield.deferEntry(list, card, len(m.steps)) {
		t.Fatal("verified alternative route was hidden")
	}
}

func TestCoverageSchedulerPrefersNavigationBeforeInput(t *testing.T) {
	node := &graphNode{analysis: Analysis{Actions: []Action{
		{ID: "input", Type: "input", Description: "search"},
		{ID: "tap", Type: "tap", Description: "albums"},
	}}, tried: map[string]bool{}}
	if actionWeightForNode(node, node.analysis.Actions[0], true) >= actionWeightForNode(node, node.analysis.Actions[1], true) {
		t.Fatal("input should have a lower first-pass probability than a navigation tap")
	}
}

func TestCoverageSchedulerDefersExternalRisk(t *testing.T) {
	node := &graphNode{analysis: Analysis{Actions: []Action{
		{ID: "cloud", Type: "tap", Description: "云同步"},
		{ID: "local", Type: "tap", Description: "本地相册"},
	}}, tried: map[string]bool{}}
	if actionWeightForNode(node, node.analysis.Actions[0], true) >= actionWeightForNode(node, node.analysis.Actions[1], true) {
		t.Fatal("external-risk action should have lower probability, not a hard exclusion")
	}
}

func TestCoverageSchedulerForcesPeriodicScroll(t *testing.T) {
	node := &graphNode{analysis: Analysis{Actions: []Action{
		{ID: "tap", Type: "tap"},
		{ID: "scroll", Type: "swipe"},
	}}, tried: map[string]bool{}, nonScrollSelections: maxNonScrollSelectionsBeforeScroll}
	action, ok := selectAction(node, 1, true, true)
	if !ok || action.ID != "scroll" {
		t.Fatalf("selected %#v, want periodic scroll", action)
	}
}

func TestCoverageSchedulerDoesNotHardCodeBusinessEntryOrder(t *testing.T) {
	node := &graphNode{analysis: Analysis{Actions: []Action{
		{ID: "points", Type: "tap", ResourceID: "com.example:id/enter_pointswall_ic"},
		{ID: "search", Type: "tap", ResourceID: "com.example:id/search"},
	}}, tried: map[string]bool{}}
	pointsWeight := actionWeightForNode(node, node.analysis.Actions[0], true)
	searchWeight := actionWeightForNode(node, node.analysis.Actions[1], true)
	if pointsWeight != searchWeight {
		t.Fatalf("business labels created a fixed priority: points=%v search=%v", pointsWeight, searchWeight)
	}
}

func TestChooseLearnsFromExecutedNavigationAcrossPageVariants(t *testing.T) {
	ctx := context.Background()
	device := &fakeDevice{foreground: "com.example"}
	m := New(device, device, device)
	config := Config{Package: "com.example", RequestID: "rank", Seed: 1}
	activity, _ := device.ForegroundActivity(ctx)
	loop := &runLoop{pending: -1}
	repeat := Action{ID: "repeat", Type: "tap", Text: "Open"}
	fresh := Action{ID: "fresh", Type: "tap", Text: "Details"}
	observe := func(fp string, actions ...Action) *graphNode {
		return m.recordPageLocked(config, &Analysis{Fingerprint: fp, Actions: actions}, activity, loop)
	}
	choose := func(node *graphNode) chosenAction {
		return m.chooseActionLocked(config, node, node.analysis, activity, loop)
	}
	execute := func(node *graphNode, want Action) {
		t.Helper()
		choice := choose(node)
		if choice.signal != loopNext || choice.action != want {
			t.Fatalf("choose on %s = %+v, want %s", node.analysis.Fingerprint, choice, want.ID)
		}
		m.mu.Lock()
		if m.executeChosen(ctx, config, loop, node, node.analysis, activity, choice.action) != loopContinue {
			t.Fatal("execution did not continue")
		}
	}

	// Both taps execute normally and return to the same semantic page. A new
	// scrollable region creates a second page variant (scrolling is disabled).
	first := observe("first", repeat)
	execute(first, repeat)
	observe("first", repeat)
	scroll := Action{ID: "scroll", Type: "swipe", Direction: "forward"}
	second := observe("second", repeat, scroll)
	execute(second, repeat)
	observe("second", repeat, scroll)

	third := observe("third", repeat, fresh)
	if baseline, ok := selectAction(third, config.Seed, false, false); !ok || baseline != repeat {
		t.Fatalf("unweighted seed should select repeat, got %+v", baseline)
	}
	execute(third, fresh)
	observe("third", repeat, fresh)
	// The lower-weight control is the sole remaining action. It now opens a
	// detail page with an untried action, so the same control must remain
	// available as a frontier hop even after both local taps are exhausted.
	execute(third, repeat)
	observe("detail", Action{ID: "inspect", Type: "tap", Text: "Inspect"})
	third = observe("third", repeat, fresh)
	if hop := choose(third); hop.signal != loopNext || hop.action != repeat || loop.plannedLanding == nil {
		t.Fatalf("lost the only known route to untried action: %+v", hop)
	}
}

func TestNavigationYieldCreditsFirstPageAndDirectedEdgeAtObservation(t *testing.T) {
	m := New(nil, nil, nil)
	config := Config{Package: "com.example"}
	loop := &runLoop{pending: -1}
	activity := "com.example/.Main"
	a := Action{ID: "button", Type: "tap", Text: "Next"}
	page := func(fp string) *graphNode {
		actions := []Action{a, {ID: fp, Type: "tap", Text: fp}}
		return m.recordPageLocked(config, &Analysis{Fingerprint: fp, Actions: actions}, activity, loop)
	}
	from := page("origin")
	transition := func(to string, indirect bool) {
		page("origin")
		m.steps = append(m.steps, Step{From: "origin", Action: a})
		loop.pending = len(m.steps) - 1
		loop.pendingNoteBlocked = indirect
		page(to)
	}
	transition("new", false)      // first page and first edge
	page("existing")              // a passive change is not credited to the button
	transition("existing", false) // first edge into an already observed page
	transition("existing", false) // same edge, no incremental coverage
	transition("origin", false)   // same semantic page, no incremental coverage
	transition("indirect", true)  // observed graph edge, excluded from action attribution
	got := m.navigationYield.byPage[[2]string{from.semantic, semanticActionKey(a)}]
	if got != (navigationOutcomes{attempts: 4, newPages: 1, newEdges: 2}) || len(m.semanticEdges) != 3 {
		t.Fatalf("outcomes=%+v edges=%d", got, len(m.semanticEdges))
	}
}

func TestRepeatedEntriesIntoExhaustedPageLowerOnlyTheirOwnYield(t *testing.T) {
	m := New(nil, nil, nil)
	loop := &runLoop{pending: -1}
	config := Config{Package: "com.example", Seed: 1}
	activity := "com.example/.Catalog"
	entry := Action{ID: "entry", Type: "tap", Text: "Open details"}
	other := Action{ID: "other", Type: "tap", Text: "Explore"}
	source := Analysis{Fingerprint: "catalog", Actions: []Action{entry, other}}
	target := Analysis{Fingerprint: "detail"}
	m.recordPageLocked(config, &target, activity, loop)
	for i := 0; i < 2; i++ {
		from := m.recordPageLocked(config, &source, activity, loop)
		m.steps = append(m.steps, Step{From: source.Fingerprint, Action: entry})
		loop.pending = len(m.steps) - 1
		landed := m.recordPageLocked(config, &target, activity, loop)
		before := m.navigationYield.factor(from, entry)
		for capture := 0; capture < minimumExhaustedCapturesBeforeStop; capture++ {
			m.recordPageLocked(config, &target, activity, loop)
			m.chooseActionLocked(config, landed, target, activity, loop)
		}
		after := m.navigationYield.factor(from, entry)
		if after <= 0 || after >= before || m.navigationYield.factor(from, other) != 1 {
			t.Fatalf("visit %d factors: entry %v -> %v, other %v", i, before, after, m.navigationYield.factor(from, other))
		}
		if got := m.navigationYield.byPage[[2]string{from.semantic, semanticActionKey(entry)}].exhaustedEntries; got != i+1 {
			t.Fatalf("visit %d: counted %d exhausted entries", i, got)
		}
	}
	from := m.recordPageLocked(config, &source, activity, loop)
	from.tried[other.ID] = true
	if choice := m.chooseActionLocked(config, from, source, activity, loop); choice.signal != loopNext || choice.action != entry {
		t.Fatalf("only remaining entry was lost: %+v", choice)
	}
}
