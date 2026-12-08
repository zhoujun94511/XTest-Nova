package exploration

import (
	"context"
	"strings"
	"testing"
)

func TestFloatingWindowTouchOwnership(t *testing.T) {
	const pkg = "example.target"
	// The upper, non-focused app window covers (579,1137) while the lower
	// Activity remains foreground. The provider returns one exposed rectangle per node.
	const raw = `<hierarchy><node package="other.owner" window-type="1" window-layer="1" window-focused="false" bounds="[517,1056][1208,1445]" visible-bounds="[517,1056][1208,1445]"/>
	<node package="example.target" window-type="1" window-layer="0" window-focused="true" window-touch-guard="true" bounds="[0,0][1264,2700]" visible-bounds="[0,1445][1264,2700]">
	<node package="example.target" class="Button" text="Open" clickable="true" bounds="[91,1032][1067,1242]" visible-bounds="[91,1056][517,1242]" visible-to-user="true"/>
	<node package="example.target" class="Button" text="Covered" clickable="true" bounds="[600,1100][900,1200]" visible-bounds="[0,0][0,0]" visible-to-user="false"/>
	<node package="example.target" class="Button" text="Other" clickable="true" bounds="[140,1700][700,1800]" visible-bounds="[140,1700][700,1800]" visible-to-user="true"/>
	</node></hierarchy>`
	device := &fakeDevice{foreground: pkg, hierarchy: raw}
	m := New(device, device, device)
	ctx := context.Background()
	activity, _ := device.ForegroundActivity(ctx)
	cfg := Config{Package: pkg, RequestID: "floating", FreshnessMode: freshnessFast}
	a, err := Analyze(raw, pkg, Rules{})
	if err != nil {
		t.Fatal(err)
	}
	p := &pageExclusions{automatic: true}
	if err := p.update(cfg, activity, raw); err != nil {
		t.Fatal(err)
	}
	ctx = context.WithValue(ctx, regionContextKey{}, p)
	p.filter(&a)
	if !a.unsafeForBlindGestures || len(a.Actions) != 2 || a.Actions[0].Text != "Open" || a.Actions[1].Text != "Other" {
		t.Fatalf("guard=%v candidates=%+v", a.unsafeForBlindGestures, a.Actions)
	}
	action := a.Actions[0]
	if action.X != 304 || action.Y != 1149 || p.blocks(action) || !p.blocks(Action{Type: "tap", X: 579, Y: 1137}) ||
		!p.blocks(Action{Type: "swipe", X: 304, Y: 1149, EndX: 579, EndY: 1137}) {
		t.Fatalf("unexpected exposed point or hosted input protection: %+v", action)
	}
	a.Fingerprint = scopedFingerprint(a.Fingerprint, activity)
	n := &graphNode{activity: activity, semantic: "business", analysis: a, tried: map[string]bool{}, actionAttempts: map[string]int{}}
	l := &runLoop{}
	m.mu.Lock()
	m.executeChosen(ctx, cfg, l, n, a, activity, action)
	if len(device.commands) != 1 || strings.Join(device.commands[0], " ") != "input tap 304 1149" {
		t.Fatal(device.commands)
	}
	// Moving the upper window after selection does not change foreground focus.
	device.hierarchy = strings.Replace(raw, `visible-bounds="[91,1056][517,1242]" visible-to-user="true"`,
		`visible-bounds="[0,0][0,0]" visible-to-user="false"`, 1)
	m.mu.Lock()
	m.executeChosen(ctx, cfg, l, n, a, activity, action)
	receipt, ok := m.receipts.Lookup("floating:step-000002")
	if !ok || receipt.Status != "rejected" || receipt.ErrorCode != "stale_observation" || len(device.commands) != 1 {
		t.Fatalf("stale point reached input: %+v %v", receipt, device.commands)
	}
	later, err := Analyze(device.hierarchy, pkg, Rules{})
	if err != nil || len(later.Actions) != 1 || later.Actions[0].Text != "Other" {
		t.Fatalf("remaining alternative=%v err=%v", later.Actions, err)
	}
	device.hierarchy = raw
	if err := m.CheckHostedInput(ctx, cfg, [][4]int{{579, 1137, 579, 1137}}, false); err == nil {
		t.Fatal("hosted replay accepted a touch inside the upper window")
	}
	if err := m.CheckHostedInput(ctx, cfg, [][4]int{{304, 1149, 304, 1149}}, false); err != nil {
		t.Fatal(err)
	}
	cfg.SpecialHandling = DefaultConfig().SpecialHandling
	payment := strings.NewReplacer(`text="Other"`, `text="Pay now"`, `text="Open"`, `text="Close"`).Replace(raw)
	special, found, err := inspectSpecialActivity(payment, pkg, pkg, activity, cfg.SpecialHandling)
	if err != nil || !found || special.Kind != "purchase_confirmation" || special.Action == nil || special.Action.X != 304 {
		t.Fatalf("special dispatch did not locate the exposed close control: %+v, %v", special, err)
	}
	device.hierarchy = strings.Replace(payment, `visible-bounds="[91,1056][517,1242]"`, `visible-bounds="[91,1056][460,1242]"`, 1)
	if _, err := m.validateSpecialObservation(ctx, cfg, special, activity, "", false, nil); err == nil {
		t.Fatal("special dispatch accepted a changed point with the same scene text")
	}
}

func TestRootlessWindowAndDeclaredScrollDirections(t *testing.T) {
	a, err := Analyze(`<hierarchy><window window-id="7" window-has-root="false"/></hierarchy>`, "example.target", Rules{})
	if err != nil || len(a.Windows) != 1 || a.Windows[0].ID != "7" || a.TargetNodeCount != 0 || len(a.Actions) != 0 {
		t.Fatalf("rootless result=%+v err=%v", a, err)
	}
	for _, tc := range []struct {
		ids               string
		forward, backward bool
	}{
		{"4096,16908346", true, false}, {"8192,16908344", false, true}, {"4096,8192", true, true}, {"", true, false},
	} {
		doc := `<hierarchy><node package="example.target" action-ids="` + tc.ids + `" scrollable="true" enabled="true" bounds="[0,0][400,400]"/></hierarchy>`
		result, err := Analyze(doc, "example.target", Rules{})
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		keys := map[string]bool{}
		for _, action := range result.Actions {
			seen[action.Direction] = true
			keys[semanticActionKey(action)] = true
			if (action.Direction == "backward") != (action.Y < action.EndY) {
				t.Fatalf("gesture direction: %+v", action)
			}
		}
		if seen["forward"] != tc.forward || seen["backward"] != tc.backward || len(keys) != len(result.Actions) {
			t.Fatalf("ids=%s actions=%+v", tc.ids, result.Actions)
		}
	}
}

func TestDeclaredActionsUseVisibleRegionAndWindowOwnership(t *testing.T) {
	xml := `<hierarchy><window window-id="8" window-active="true" window-has-root="false"/><node package="system.ui" window-id="3" bounds="[0,0][100,100]" clickable="true"/>
	<node package="example.target" class="android.view.View" action-ids="32" bounds="[0,0][400,400]" visible-bounds="[10,20][30,40]" visible-to-user="true" enabled="true"/></hierarchy>`
	a, err := Analyze(xml, "example.target", Rules{})
	if err != nil || a.NodeCount != 2 || a.TargetNodeCount != 1 || a.ForeignNodeCount != 1 || len(a.Windows) != 3 || a.Windows[0].ID != "3" || a.Windows[2].ID != "8" || a.Windows[2].HasRoot != "false" || len(a.Actions) != 1 {
		t.Fatalf("analysis=%+v error=%v", a, err)
	}
	action := a.Actions[0]
	if action.Type != "long_press" || action.X != 20 || action.Y != 30 {
		t.Fatalf("wrong long press %+v", action)
	}
	device := &fakeDevice{}
	manager := New(device, device, device)
	if err := manager.executeAction(context.Background(), "example.target/.Main", action); err != nil {
		t.Fatal(err)
	}
	if len(device.commands) != 1 || strings.Join(device.commands[0], " ") != "input swipe 20 30 20 30 800" {
		t.Fatalf("commands=%v", device.commands)
	}
}

func TestPassiveProbeRequiresVisibleTargetAndNoSemanticAlternative(t *testing.T) {
	leaf := `<node package="example.target" class="android.widget.Button" text="Details" visible-to-user="true" enabled="true" bounds="[0,0][100,100]"/>`
	for _, tc := range []struct {
		markup string
		probes int
	}{
		{leaf, 1},
		{strings.ReplaceAll(leaf, "example.target", "system.ui"), 0},
		{strings.ReplaceAll(leaf, `visible-to-user="true"`, `visible-to-user="false"`), 0},
		{leaf + strings.Replace(leaf, `text="Details"`, `text="Next" action-ids="16"`, 1), 0},
		{strings.ReplaceAll(leaf, "Details", "Delete"), 0},
	} {
		result, err := Analyze("<hierarchy>"+tc.markup+"</hierarchy>", "example.target", Rules{})
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, a := range result.Actions {
			if a.Policy == "visible_leaf_probe" {
				count++
			}
		}
		if count != tc.probes {
			t.Fatalf("%s yielded %+v", tc.markup, result.Actions)
		}
	}
}

func TestAdvancedGestureRequiresTargetAndCanvasCoverage(t *testing.T) {
	source := `<hierarchy screen-width="1000" screen-height="2000"><node package="app.target" class="android.widget.ImageView" bounds="[0,0][1000,2000]" visible-bounds="[200,600][800,1400]" visible-to-user="true" enabled="true"/></hierarchy>`
	a, err := Analyze(source, "app.target", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	a.Activity = "app.target/.Photo"
	config := Config{AdvancedGestures: true, Package: "app.target"}
	loop := &runLoop{}
	if nextAdvancedGesture(config, a, loop, 2) != "" || nextAdvancedGesture(config, a, loop, 3) != "pinch" {
		t.Fatal("pinch budget or viewport detection failed")
	}
	partial, err := Analyze(strings.Replace(source, "[200,600][800,1400]", "[400,600][600,1400]", 1), "app.target", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	partial.Activity = a.Activity
	if nextAdvancedGesture(config, partial, loop, 3) != "rotate" {
		t.Fatal("selected a pinch outside clipped content")
	}
	config.ControlBlacklist = []string{"restricted"}
	if nextAdvancedGesture(config, a, loop, 3) != "" {
		t.Fatal("advanced gesture bypassed user exclusions")
	}
}
