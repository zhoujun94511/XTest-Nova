package exploration

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestRepeatedRangeSampleYieldsToFreshControl(t *testing.T) {
	const pkg = "org.test"
	const tree = `<hierarchy><node package="org.test" class="android.view.View" resource-id="level" bounds="[0,0][150,300]" action-ids="4096" range-domain="domain" range-position="POSITION"/>
	<node package="org.test" class="android.widget.Button" text="Details" clickable="true" bounds="[10,340][110,390]"/></hierarchy>`
	ctx := context.Background()
	for _, scenario := range []string{"fresh peer", "tried peer", "unsafe peer", "new candidates", "unsettled swipe", "numeric picker", "disabled advance", "stale peer"} {
		t.Run(scenario, func(t *testing.T) {
			dev := &fakeDevice{foreground: pkg}
			activity, _ := dev.ForegroundActivity(ctx)
			m := New(dev, dev, dev)
			cfg := Config{Package: pkg, RequestID: "sample", FreshnessMode: freshnessFast, EnableScroll: true}
			loop := &runLoop{pending: -1}
			readPage := func(i int) *graphNode {
				dev.hierarchy = strings.Replace(tree, "POSITION", strconv.Itoa(i), 1)
				if scenario == "unsafe peer" {
					dev.hierarchy = strings.Replace(dev.hierarchy, "Details", "Confirm", 1)
				}
				a, err := Analyze(dev.hierarchy, pkg, Rules{})
				if err != nil || len(a.Actions) != 2 {
					t.Fatalf("range page: %+v, %v", a, err)
				}
				a.Activity, a.Fingerprint = activity, scopedFingerprint(a.Fingerprint, activity)
				return m.recordPageLocked(cfg, &a, activity, loop)
			}
			node := readPage(0)
			swipe, peer := node.analysis.Actions[0], node.analysis.Actions[1]
			for i := 1; i <= 3; i++ {
				node.nonScrollSelections = maxNonScrollSelectionsBeforeScroll
				choice := m.chooseActionLocked(cfg, node, node.analysis, activity, loop)
				if choice.action.ID != swipe.ID {
					t.Fatalf("sample %d unexpectedly displaced: %+v", i, choice)
				}
				m.mu.Lock()
				m.executeChosen(ctx, cfg, loop, node, node.analysis, activity, choice.action)
				node = readPage(i)
				wantWork := WorkRepeated
				if i == 1 {
					wantWork = WorkNewFrontier
				}
				step := m.steps[i-1]
				if step.WorkEvidence != wantWork || step.From != step.Destination || m.state.ScrollProgress != i ||
					node.actionAttempts[swipe.ID] != 0 || node.tried[swipe.ID] {
					t.Fatalf("range swipe %d: work=%q, progress=%d, attempts=%d, tried=%t, from=%q, to=%q",
						i, step.WorkEvidence, m.state.ScrollProgress, node.actionAttempts[swipe.ID], node.tried[swipe.ID], step.From, step.Destination)
				}
			}
			switch scenario {
			case "tried peer":
				node.tried[peer.ID] = true
			case "new candidates":
				*m.steps[1].ScrollEvidence.NewlyVisibleCandidates = 1
			case "unsettled swipe":
				m.receipts.InterruptLanding(m.steps[1].StepID, "incident")
			case "numeric picker":
				loop.numericPicker = true
			case "disabled advance":
				node.analysis.disabledBottomButton = "next"
			}
			node.nonScrollSelections = maxNonScrollSelectionsBeforeScroll
			choice := m.chooseActionLocked(cfg, node, node.analysis, activity, loop)
			if scenario != "fresh peer" && scenario != "stale peer" {
				if choice.action.ID != swipe.ID || loop.deferredRangeActionID != "" {
					t.Fatalf("unexpected displacement: %+v", choice)
				}
				return
			}
			if choice.action.ID != peer.ID || loop.deferredRangeActionID != swipe.ID {
				t.Fatalf("missing range displacement: %+v", choice)
			}
			if scenario == "stale peer" {
				dev.hierarchy = strings.Replace(dev.hierarchy, `text="Details"`, `text="Details" checkable="true"`, 1)
			}
			m.mu.Lock()
			m.executeChosen(ctx, cfg, loop, node, node.analysis, activity, choice.action)
			if scenario == "stale peer" {
				if len(m.steps) != 3 || len(dev.commands) != 3 {
					t.Fatal("changed peer was executed")
				}
			} else if len(m.steps) != 4 || m.steps[3].DeferredRangeActionID != swipe.ID || len(dev.commands) != 4 || dev.commands[3][1] != "tap" {
				t.Fatalf("fresh peer not dispatched: %+v", m.steps)
			}
		})
	}
}

func TestSwipeWorkTracksSuccessfulDispatchPerLayout(t *testing.T) {
	const pkg = "org.test"
	const slider = `<node package="org.test" class="android.view.View" resource-id="level" bounds="[0,0][150,300]" action-ids="4096"/>`
	const peer = `<node package="org.test" class="android.widget.Button" text="Details" clickable="true" bounds="[0,350][120,400]"/>`
	ctx := context.Background()
	dev := &failedInputDevice{fakeDevice: fakeDevice{foreground: pkg}}
	activity, _ := dev.ForegroundActivity(ctx)
	m := New(dev, dev, dev)
	cfg := Config{Package: pkg, RequestID: "swipes", FreshnessMode: freshnessStrict, EnableScroll: true}
	loop := &runLoop{pending: -1}
	observe := func(extra string) *graphNode {
		t.Helper()
		dev.hierarchy = "<hierarchy>" + slider + extra + "</hierarchy>"
		a, err := Analyze(dev.hierarchy, pkg, Rules{})
		if err != nil || len(a.Actions) == 0 || a.Actions[0].Type != "swipe" {
			t.Fatalf("missing swipe: %+v, %v", a.Actions, err)
		}
		a.Activity, a.Fingerprint = activity, scopedFingerprint(a.Fingerprint, activity)
		return m.recordPageLocked(cfg, &a, activity, loop)
	}
	dispatch := func(n *graphNode) {
		m.mu.Lock()
		m.executeChosen(ctx, cfg, loop, n, n.analysis, activity, n.analysis.Actions[0])
	}
	first := observe("")
	actionID := first.analysis.Actions[0].ID
	dev.foreground = "org.other"
	dispatch(first)
	dev.foreground, dev.fail = pkg, "swipe"
	dispatch(first)
	rejected, _ := m.receipts.Lookup("swipes:step-000001")
	failed, _ := m.receipts.Lookup("swipes:step-000002")
	if len(m.steps) != 0 || rejected.Status != "rejected" || failed.Status != "failed" || first.executedSwipes[actionID] {
		t.Fatalf("unexecuted swipe affected history: steps=%d, statuses=(%q,%q), history=%v", len(m.steps), rejected.Status, failed.Status, first.executedSwipes)
	}
	dev.fail = ""
	second := observe(peer)
	if first == second || second.analysis.Actions[0].ID != actionID {
		t.Fatal("fixture requires the same action on two different source layouts")
	}
	loop.plannedLanding = &ReplayLanding{SourceSemantic: first.semantic, actionID: actionID}
	dispatch(observe(""))
	dispatch(observe(""))
	dispatch(observe(peer))
	if len(m.steps) != 3 || !*m.steps[0].KnownPathReplay || m.steps[0].WorkEvidence != WorkOther ||
		m.steps[1].WorkEvidence != WorkRepeated || m.steps[2].WorkEvidence != WorkNewFrontier {
		t.Fatalf("swipe after replay and on a distinct layout: %+v", m.steps)
	}
}

func TestScrollEvidenceRangeIdentityAndCandidateExposure(t *testing.T) {
	const base = `<node package="org.test" class="android.view.View" resource-id="range" bounds="[0,0][150,300]" action-ids="4096" range-domain="domain" range-position="initial"/>`
	page := func(body string) Analysis {
		t.Helper()
		a, err := Analyze("<hierarchy>"+body+"</hierarchy>", "org.test", Rules{})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	before := page(base)
	swipe := before.Actions[0]
	changed := strings.ReplaceAll(base, "initial", "changed")
	const button = `<node package="org.test" class="android.widget.Button" text="Preview" clickable="true" bounds="[0,350][80,450]"/>`
	result := measureScroll(swipe, before, page(changed+button+button), true)
	if result.Role != ScrollRoleRange || result.ValueChanged == nil || !*result.ValueChanged || result.NewlyVisibleCandidates == nil || *result.NewlyVisibleCandidates != 1 {
		t.Fatalf("range or distinct candidate evidence = %+v", result)
	}
	if result = measureScroll(swipe, before, before, true); result.ValueChanged == nil || *result.ValueChanged || *result.NewlyVisibleCandidates != 0 {
		t.Fatalf("unchanged range evidence = %+v", result)
	}
	// Range position is deliberately outside the graph fingerprint. The source
	// node will be updated in place when the next observation is recorded.
	manager := New(nil, nil, nil)
	loop, config := &runLoop{pending: -1}, DefaultConfig()
	manager.recordPageLocked(config, &before, "org.test/.Pane", loop)
	manager.steps = []Step{{From: before.Fingerprint, Action: swipe}}
	loop.pending = 0
	after := page(changed)
	manager.recordPageLocked(config, &after, "org.test/.Pane", loop)
	landed := manager.Steps()[0]
	if landed.ScrollEvidence == nil || landed.ScrollEvidence.ValueChanged == nil || !*landed.ScrollEvidence.ValueChanged ||
		landed.Destination != before.Fingerprint || manager.state.ScrollProgress != 1 || manager.state.ScrollStalls != 0 {
		t.Fatalf("same raw fingerprint lost the range transition: %+v", landed)
	}
	if !scrollActionMadeProgress(landed, before.Fingerprint) {
		t.Fatal("range value change must count as scroll progress")
	}
	for _, after := range []string{base + changed, strings.ReplaceAll(changed, "range-domain=\"domain\"", "range-domain=\"another\""),
		strings.ReplaceAll(changed, `resource-id="range"`, `resource-id="another"`), strings.ReplaceAll(changed, `package="org.test"`, `package="another"`),
		strings.ReplaceAll(changed, `class=`, `password="true" class=`), strings.ReplaceAll(changed, `class=`, `editable="true" class=`)} {
		if v := measureScroll(swipe, before, page(after), true).ValueChanged; v != nil {
			t.Fatalf("incompatible/ambiguous peer supplied a measured value: %s", after)
		}
	}
	if measureScroll(swipe, before, page(changed), false).ValueChanged != nil || before.Fingerprint != page(changed).Fingerprint ||
		actionFingerprint(swipe) != actionFingerprint(page(changed).Actions[0]) {
		t.Fatal("measurement crossed Activity or altered dispatch identity")
	}
	encoded, err := json.Marshal(before)
	if err != nil || strings.Contains(string(encoded), "initial") || strings.Contains(string(encoded), "domain") {
		t.Fatalf("opaque range metadata escaped into archive: %s, %v", encoded, err)
	}
	legacy := strings.ReplaceAll(base, ` range-domain="domain" range-position="initial"`, "")
	for _, tc := range []struct{ node, role string }{
		{legacy, ScrollRoleUnknown},
		{strings.ReplaceAll(legacy, "4096", "4096,16908349"), ScrollRoleRange},
		{strings.Replace(legacy, "/>", ` scroll-collection="true"/>`, 1), ScrollRoleContainer},
		{strings.ReplaceAll(legacy, "android.view.View", "android.widget.NumberPicker"), ScrollRoleRange},
	} {
		a := page(tc.node)
		got := measureScroll(a.Actions[0], a, a, true)
		if got.Role != tc.role || got.ValueChanged != nil {
			t.Fatalf("role/evidence = %+v for %s", got, tc.node)
		}
	}
}

func TestScrollActionMadeProgressUsesLocalEvidence(t *testing.T) {
	newCandidate := 1
	step := Step{From: "same", ScrollEvidence: &ScrollEvidence{Role: ScrollRoleContainer, NewlyVisibleCandidates: &newCandidate}}
	if !scrollActionMadeProgress(step, "same") {
		t.Fatal("newly visible candidates must count as progress on a stable fingerprint")
	}
	changed := true
	step.ScrollEvidence = &ScrollEvidence{Role: ScrollRoleRange, ValueChanged: &changed}
	if !scrollActionMadeProgress(step, "same") {
		t.Fatal("range value changes must count as progress on a stable fingerprint")
	}
	unchanged := false
	step.ScrollEvidence = &ScrollEvidence{Role: ScrollRoleRange, ValueChanged: &unchanged}
	if scrollActionMadeProgress(step, "same") {
		t.Fatal("unchanged range values must remain stalls")
	}
	step.ScrollEvidence = nil
	if scrollActionMadeProgress(step, "same") {
		t.Fatal("missing local evidence must not be treated as progress")
	}
	step.From = "before"
	if !scrollActionMadeProgress(step, "after") {
		t.Fatal("a changed fingerprint must count as progress")
	}
}
