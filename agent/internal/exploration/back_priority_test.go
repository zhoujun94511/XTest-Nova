package exploration

import (
	"context"
	"strings"
	"testing"
)

func TestLocalBackDefersToVerifiedFreshTapOnce(t *testing.T) {
	const pkg = "org.example"
	const tree = `<hierarchy><node package="org.example" class="ImageView" content-desc="Back" clickable="true" bounds="[5,10][125,90]"/>
	<node package="org.example" class="Button" text="Details" clickable="true" bounds="[10,210][200,270]"/>
	<node package="org.example" class="Button" text="Contents" clickable="true" bounds="[10,300][200,370]"/></hierarchy>`
	device := &fakeDevice{foreground: pkg, hierarchy: tree}
	m := New(device, device, device)
	ctx := context.Background()
	activity, _ := device.ForegroundActivity(ctx)
	cfg := Config{Package: pkg, FreshnessMode: freshnessFast, RequestID: "local-back"}
	a, err := Analyze(tree, pkg, Rules{})
	if err != nil || len(a.Actions) != 3 {
		t.Fatalf("parse: %v %+v", err, a.Actions)
	}
	a.Fingerprint = scopedFingerprint(a.Fingerprint, activity)
	n := &graphNode{activity: activity, semantic: "reader", analysis: a, tried: map[string]bool{}, actionAttempts: map[string]int{}}
	back := a.Actions[0]
	pickBackSeed := func() {
		t.Helper()
		for cfg.Seed = 0; cfg.Seed < 100; cfg.Seed++ {
			if choice, _ := m.selectActionBlocked(n, cfg, nil); choice.ID == back.ID {
				return
			}
		}
		t.Fatal("did not exercise an initially selected Back")
	}
	pickBackSeed()
	l := &runLoop{pending: -1}
	choose := func() Action { return m.chooseActionLocked(cfg, n, n.analysis, activity, l).action }
	requireBack := func() {
		t.Helper()
		if next := choose(); next.ID != back.ID || l.deferredBackActionID != "" {
			t.Fatalf("expected original return, got %+v displaced %q", next, l.deferredBackActionID)
		}
		m.releaseSemanticAction(activity, n.semantic, back)
	}
	l.currentSpecialScene = true
	requireBack()
	l.currentSpecialScene = false
	l.stuckReady, l.stuckSemantic = true, n.semantic
	requireBack()
	l.stuckReady = false
	m.steps = []Step{{Number: 1, Destination: a.Fingerprint, directLanding: true, ReplayLanding: &ReplayLanding{TargetActionID: back.ID, TargetSemantic: n.semantic, ActualSemantic: n.semantic}}}
	l.actionAttemptNumber = 1
	requireBack()
	m.steps = nil
	l.actionAttemptNumber = 0
	// A new semantic variant can still contain only previously tried work.
	for _, peer := range a.Actions[1:] {
		m.markSemanticAction(activity, n.semantic, peer)
	}
	requireBack()
	clear(m.semanticActionSeen)
	next := choose()
	if next.ID == back.ID || next.ID == "" || l.deferredBackActionID != back.ID {
		t.Fatalf("missing alternative: %+v", next)
	}
	// Checkable does not alter the raw page signature. Fresh dispatch still
	// has to reject this state change before recording or spending the deferral.
	device.hierarchy = strings.Replace(tree, `text="`+next.Text+`"`, `text="`+next.Text+`" checkable="true"`, 1)
	m.mu.Lock()
	m.executeChosen(ctx, cfg, l, n, a, activity, next)
	if len(m.steps) != 0 || len(device.commands) != 0 || len(l.deferredBackPages) != 0 {
		t.Fatal("stale replacement was counted or executed")
	}
	device.hierarchy = tree
	next = choose()
	m.mu.Lock()
	m.executeChosen(ctx, cfg, l, n, a, activity, next)
	receipt, ok := m.receipts.Lookup("local-back:step-000002")
	if !ok || receipt.Status != "executed" || len(m.steps) != 1 || m.steps[0].DeferredBackActionID != back.ID ||
		m.steps[0].Action.ID != next.ID || len(device.commands) != 1 {
		t.Fatalf("missing executed choice: %+v %+v", receipt, m.steps)
	}
	pickBackSeed()
	requireBack() // A second fresh peer cannot postpone Back again.
}

func TestForwardBeforeBackRequiresIdentifiedSafeTap(t *testing.T) {
	for _, tc := range []struct{ label, resource string }{
		{"", "pkg:id/unknown"}, {"123", ""}, {"Icon", ""}, {"Close", ""}, {"Back", ""},
		{"Confirm", ""}, {"Pay now", ""}, {"$19.99", ""}, {"Delete account", ""},
		{"Sign in", ""}, {"Watch video", ""}, {"Offers", "pkg:id/billing"},
	} {
		a := Action{ID: "test", Type: "tap", Text: tc.label, ResourceID: tc.resource, Bounds: Bounds{0, 0, 100, 100}}
		if forwardBeforeBack(a, nil) {
			t.Errorf("promoted %+v", a)
		}
	}
}
