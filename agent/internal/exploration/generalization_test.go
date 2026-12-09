package exploration

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"testing"
)

type animatedHierarchyDevice struct {
	calls int
}

func (d *animatedHierarchyDevice) Hierarchy(context.Context) (string, error) {
	d.calls++
	if d.calls == 1 {
		return `<hierarchy screen-width="1080" screen-height="2400">
			<node package="com.example" class="android.widget.TextView" text="00:10" bounds="[40,40][200,100]" visible-to-user="true" enabled="true"/>
			<node package="com.example" class="android.widget.Button" resource-id="com.example:id/play" text="Play" bounds="[100,400][500,520]" clickable="true" visible-to-user="true" enabled="true"/>
		</hierarchy>`, nil
	}
	// Passive countdown tick + tiny 6px layout jitter on the same button.
	return `<hierarchy screen-width="1080" screen-height="2400">
		<node package="com.example" class="android.widget.TextView" text="00:09" bounds="[40,42][202,102]" visible-to-user="true" enabled="true"/>
		<node package="com.example" class="android.widget.Button" resource-id="com.example:id/play" text="Play" bounds="[106,400][506,520]" clickable="true" visible-to-user="true" enabled="true"/>
	</hierarchy>`, nil
}
func (*animatedHierarchyDevice) ForegroundPackage(context.Context) (string, error) {
	return "com.example", nil
}
func (*animatedHierarchyDevice) ForegroundActivity(context.Context) (string, error) {
	return "com.example/.MainActivity", nil
}
func (*animatedHierarchyDevice) Run(context.Context, string, ...string) (string, error) {
	return "", nil
}
func (*animatedHierarchyDevice) RunBytes(context.Context, string, ...string) ([]byte, error) {
	return nil, nil
}

func TestFreshnessToleratesPassiveAnimationChurn(t *testing.T) {
	device := &animatedHierarchyDevice{}
	manager := New(device, device, device)
	cfg := Config{Package: "com.example", FreshnessMode: freshnessStrict}
	activity := "com.example/.MainActivity"

	firstXML, _ := device.Hierarchy(context.Background())
	firstAnalysis, err := Analyze(firstXML, cfg.Package, Rules{})
	if err != nil || len(firstAnalysis.Actions) != 1 {
		t.Fatalf("first analysis=%+v err=%v", firstAnalysis, err)
	}
	expectedFP := scopedFingerprint(firstAnalysis.Fingerprint, activity)
	expectedSem := semanticStateKey(firstAnalysis, activity)
	action := firstAnalysis.Actions[0]

	fp, err := manager.validateDispatchSemantic(context.Background(), cfg, activity, "", expectedFP, expectedSem, &action, childDispatchNone)
	if err != nil {
		t.Fatalf("expected passive animation churn to be tolerated, got err=%v", err)
	}
	if fp != expectedFP {
		t.Fatalf("expected fingerprint %s, got %s", expectedFP, fp)
	}
	if action.X != 306 {
		t.Fatalf("expected action X to update to drifted center 306, got %d", action.X)
	}
}

func TestOEMPermissionControllersRecognized(t *testing.T) {
	oems := []struct {
		pkg   string
		label string
	}{
		{"com.huawei.permissioncontroller", "始终允许"},
		{"com.hihonor.systemmanager", "仅在使用中允许"},
		{"com.oplus.securitypermission", "使用期间允许"},
		{"com.vivo.permissionmanager", "本次允许"},
		{"com.meizu.safe", "允许"},
	}
	policy := SpecialHandling{Mode: specialModeSafe, PermissionPolicy: policyAllow}
	for _, tc := range oems {
		xml := `<hierarchy>` +
			`<node package="` + tc.pkg + `" class="android.widget.Button" text="` + tc.label + `" bounds="[100,1200][500,1320]" clickable="true" enabled="true" visible-to-user="true"/>` +
			`<node package="` + tc.pkg + `" class="android.widget.Button" text="拒绝" bounds="[540,1200][940,1320]" clickable="true" enabled="true" visible-to-user="true"/>` +
			`</hierarchy>`
		ev, found, err := inspectSpecial(xml, "com.example", tc.pkg, policy)
		if err != nil || !found || ev.Kind != "permission" || ev.Action == nil {
			t.Fatalf("OEM %s (%s) not handled: found=%v ev=%+v err=%v", tc.pkg, tc.label, found, ev, err)
		}
	}
}

func TestImplicitLeafWidgetRecallAndOffsetTap(t *testing.T) {
	// Custom/Flutter-like page with no clickable=true flags, plus a full-screen background ImageView
	// and a plain static TextView heading that should not be falsely probed.
	xml := `<hierarchy screen-width="1080" screen-height="2400">
		<node package="com.example" class="android.widget.ImageView" resource-id="com.example:id/bg" bounds="[0,0][1080,2400]" enabled="true" visible-to-user="true"/>
		<node package="com.example" class="android.widget.TextView" text="Static Heading" bounds="[40,120][400,200]" enabled="true" visible-to-user="true"/>
		<node package="com.example" class="android.view.View" content-desc="Home" bounds="[20,2100][220,2220]" enabled="true" visible-to-user="true"/>
		<node package="com.example" class="android.view.View" content-desc="Explore" bounds="[260,2100][460,2220]" enabled="true" visible-to-user="true"/>
		<node package="com.example" class="android.view.View" content-desc="Profile" bounds="[500,2100][700,2220]" enabled="true" visible-to-user="true"/>
		<node package="com.example" class="android.widget.ImageView" resource-id="com.example:id/fab_icon" bounds="[880,1900][1020,2040]" enabled="true" visible-to-user="true"/>
	</hierarchy>`
	analysis, err := Analyze(xml, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.Actions) != 4 {
		t.Fatalf("expected 4 implicit leaf candidates (excluding full-screen bg), got %d: %+v", len(analysis.Actions), analysis.Actions)
	}
	bounds := Bounds{Left: 100, Top: 200, Right: 300, Bottom: 300}
	x0, y0 := offsetTapPoint(bounds, 0)
	x1, y1 := offsetTapPoint(bounds, 1)
	x2, y2 := offsetTapPoint(bounds, 2)
	if x0 != 200 || y0 != 250 {
		t.Fatalf("attempt 0 should be center (200,250), got (%d,%d)", x0, y0)
	}
	if x1 == x0 || x2 == x0 || x1 == x2 || y1 != 250 || y2 != 250 {
		t.Fatalf("expected distinct quartile offsets, got (%d,%d) and (%d,%d)", x1, y1, x2, y2)
	}
}

func TestStructuralStateCollapsesFeedChurnAndCooldownDecaysChrome(t *testing.T) {
	feed1 := `<hierarchy screen-width="1080" screen-height="2400">
		<node package="com.example" class="androidx.recyclerview.widget.RecyclerView" resource-id="com.example:id/feed" bounds="[0,200][1080,2000]" scrollable="true" enabled="true" visible-to-user="true">
			<node package="com.example" class="android.widget.TextView" resource-id="com.example:id/card" text="Episode One" bounds="[40,220][1040,520]" clickable="true" enabled="true" visible-to-user="true"/>
			<node package="com.example" class="android.widget.TextView" resource-id="com.example:id/card" text="Episode Two" bounds="[40,540][1040,840]" clickable="true" enabled="true" visible-to-user="true"/>
		</node>
		<node package="com.example" class="android.widget.Button" resource-id="com.example:id/tab_home" text="Home" bounds="[0,2200][360,2360]" clickable="true" enabled="true" visible-to-user="true"/>
	</hierarchy>`
	feed2 := `<hierarchy screen-width="1080" screen-height="2400">
		<node package="com.example" class="androidx.recyclerview.widget.RecyclerView" resource-id="com.example:id/feed" bounds="[0,200][1080,2000]" scrollable="true" enabled="true" visible-to-user="true">
			<node package="com.example" class="android.widget.TextView" resource-id="com.example:id/card" text="Completely Different Title A" bounds="[40,220][1040,520]" clickable="true" enabled="true" visible-to-user="true"/>
			<node package="com.example" class="android.widget.TextView" resource-id="com.example:id/card" text="Completely Different Title B" bounds="[40,540][1040,840]" clickable="true" enabled="true" visible-to-user="true"/>
		</node>
		<node package="com.example" class="android.widget.Button" resource-id="com.example:id/tab_home" text="Home" bounds="[0,2200][360,2360]" clickable="true" enabled="true" visible-to-user="true"/>
	</hierarchy>`
	a1, err := Analyze(feed1, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	a2, err := Analyze(feed2, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	activity := "com.example/.FeedActivity"
	if semanticStateKey(a1, activity) == semanticStateKey(a2, activity) {
		t.Fatalf("expected semanticStateKey to differ when feed card titles change")
	}
	if structuralStateKey(a1, activity) != structuralStateKey(a2, activity) {
		t.Fatalf("expected structuralStateKey to collapse feed text churn into one state")
	}

	tracker := &widgetCooldownTracker{}
	tab := Action{Type: "tap", ResourceID: "com.example:id/tab_home", Class: "android.widget.Button", Bounds: Bounds{Left: 0, Top: 2200, Right: 360, Bottom: 2360}}
	f0 := tracker.factor(activity, tab, 1080, 2400)
	tracker.observe(activity, tab, 1080, 2400, false)
	tracker.observe(activity, tab, 1080, 2400, false)
	f2 := tracker.factor(activity, tab, 1080, 2400)
	if !(f0 == 1.0 && f2 < 0.35 && f2 >= 0.10) {
		t.Fatalf("expected smooth decay from 1.0 to <0.35, got f0=%.3f f2=%.3f", f0, f2)
	}
}

func TestAdaptiveQTableRewardsProgressAndPenalizesIneffectiveAndEscape(t *testing.T) {
	q := newAdaptiveQTable()
	q.observeState("s1")
	q.observeTransition("s1", "btn_good", "s2", TransitionOutcome{NewActivity: true, NewStructuralState: true, LocalProgress: true})
	q.observeTransition("s1", "btn_dead", "s1", TransitionOutcome{})
	q.observeTransition("s1", "btn_dead", "s1", TransitionOutcome{})
	q.observeTransition("s1", "btn_escape", "", TransitionOutcome{ExternalEscape: true})

	mGood := q.multiplier("s1", "btn_good")
	mUntried := q.multiplier("s1", "btn_untried")
	mDead := q.multiplier("s1", "btn_dead")
	mEscape := q.multiplier("s1", "btn_escape")

	if !(mGood > mDead && mUntried > mDead && mGood > mEscape && mUntried > mEscape) {
		t.Fatalf("unexpected Q multipliers: good=%.3f untried=%.3f dead=%.3f escape=%.3f", mGood, mUntried, mDead, mEscape)
	}
}

func makeSolidPNG(t *testing.T, w, h int, body, statusBar color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	statusCut := (h * 5) / 100
	for y := 0; y < h; y++ {
		c := body
		if y < statusCut {
			c = statusBar
		}
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestVisualSignatureDiffDetectsBodyChangeAndIgnoresStatusBar(t *testing.T) {
	frameA := makeSolidPNG(t, 120, 240, color.RGBA{40, 40, 40, 255}, color.RGBA{0, 0, 0, 255})
	frameStatusOnly := makeSolidPNG(t, 120, 240, color.RGBA{40, 40, 40, 255}, color.RGBA{255, 255, 255, 255})
	frameBodyChanged := makeSolidPNG(t, 120, 240, color.RGBA{200, 200, 200, 255}, color.RGBA{0, 0, 0, 255})

	sigA, okA := computeVisualSignature(frameA)
	sigStatus, okS := computeVisualSignature(frameStatusOnly)
	sigBody, okB := computeVisualSignature(frameBodyChanged)
	if !okA || !okS || !okB {
		t.Fatalf("failed to decode test frames: %v %v %v", okA, okS, okB)
	}
	if visuallyChanged(sigA, sigStatus) {
		t.Fatalf("status bar change should be ignored, diff=%.3f", visualDiffRatio(sigA, sigStatus))
	}
	if !visuallyChanged(sigA, sigBody) {
		t.Fatalf("body color change should register as visual progress, diff=%.3f", visualDiffRatio(sigA, sigBody))
	}
}

func TestBlackboxGridExplorerCoversSafeAreaSwipesAndHotspots(t *testing.T) {
	explorer := &blackboxGridExplorer{}
	activity := "com.example/.OpaqueCanvasActivity"
	var sawGrid, sawSwipe, sawHotspot bool
	for i := 0; i < 12; i++ {
		action, ok := explorer.nextAction(activity, 1080, 2400, 42, nil)
		if !ok {
			t.Fatalf("step %d returned no fallback action", i)
		}
		switch action.Policy {
		case "blackbox_grid_fallback":
			if action.Type == "swipe" {
				sawSwipe = true
			} else {
				sawGrid = true
				if action.X < 80 || action.X > 1000 || action.Y < 240 || action.Y > 2112 {
					t.Fatalf("grid tap outside safe interior: (%d,%d)", action.X, action.Y)
				}
			}
		case "blackbox_hotspot_fallback":
			sawHotspot = true
		}
	}
	if !sawGrid || !sawSwipe || !sawHotspot {
		t.Fatalf("expected grid=%v swipe=%v hotspot=%v", sawGrid, sawSwipe, sawHotspot)
	}
}

func TestBlackboxFirstSwipeIsScrollForward(t *testing.T) {
	explorer := &blackboxGridExplorer{}
	activity := "com.example/.OpaqueCanvasActivity"
	var step4 Action
	for i := 0; i <= 4; i++ {
		a, ok := explorer.nextAction(activity, 1080, 2400, 7, nil)
		if !ok {
			t.Fatalf("step %d returned no action", i)
		}
		if i == 4 {
			step4 = a
		}
	}
	if step4.Type != "swipe" || step4.Direction != "forward" || step4.Y <= step4.EndY {
		t.Fatalf("expected step 4 to be forward swipe up, got %+v", step4)
	}
}

func TestWebViewLeafRecallAndIMEOcclusionFilter(t *testing.T) {
	// WebView with unlabelled H5 short-text leaf + active IME window covering bottom half.
	xml := `<hierarchy screen-width="1080" screen-height="2400">
		<node package="com.example" class="android.webkit.WebView" bounds="[0,0][1080,2400]" enabled="true" visible-to-user="true" window-type="1">
			<node package="com.example" class="android.view.View" text="Open Tab" bounds="[100,400][400,520]" enabled="true" visible-to-user="true"/>
			<node package="com.example" class="android.view.View" text="Hidden Behind IME" bounds="[100,1800][400,1920]" enabled="true" visible-to-user="true"/>
		</node>
		<node package="com.google.android.inputmethod.latin" class="android.widget.FrameLayout" bounds="[0,1500][1080,2400]" enabled="true" visible-to-user="true" window-type="2"/>
	</hierarchy>`
	a, err := Analyze(xml, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Actions) != 1 || a.Actions[0].Text != "Open Tab" {
		t.Fatalf("expected only unoccluded WebView leaf 'Open Tab', got %+v", a.Actions)
	}
}

func TestWidgetHardCooldownSuppressesRepeatedIneffectiveChrome(t *testing.T) {
	tracker := &widgetCooldownTracker{}
	tab := Action{Type: "tap", ResourceID: "com.example:id/tab", Class: "android.widget.Button", Bounds: Bounds{Left: 0, Top: 2200, Right: 360, Bottom: 2360}}
	activity := "com.example/.FeedActivity"
	tracker.observeAt(activity, tab, 1080, 2400, 10, false)
	if tracker.hardCooled(activity, tab, 1080, 2400, 11) {
		t.Fatal("single ineffective tap should not trigger hard cooldown")
	}
	tracker.observeAt(activity, tab, 1080, 2400, 11, false)
	if !tracker.hardCooled(activity, tab, 1080, 2400, 15) {
		t.Fatal("two consecutive ineffective taps should trigger hard cooldown")
	}
	if tracker.hardCooled(activity, tab, 1080, 2400, 20) {
		t.Fatal("hard cooldown should expire after 8 steps")
	}
}

func TestPureBlackboxLeavesAStuckScene(t *testing.T) {
	m := New(nil, nil, nil)
	m.blackbox = &blackboxGridExplorer{}
	activity := "com.example/.GameActivity"
	analysis := Analysis{Package: "com.example", Activity: activity, screenWidth: 1080, screenHeight: 2400}
	node := &graphNode{activity: activity, semantic: semanticStateKey(analysis, activity), analysis: analysis, tried: map[string]bool{}, actionAttempts: map[string]int{}}
	loop := &runLoop{stuckReady: true, stuckSemantic: node.semantic, stuckActivity: activity, noProgress: 3}
	cfg := Config{Package: "com.example", RenderFallbackMode: "bounded", Seed: 1, DurationSeconds: 3600}

	choice := m.chooseActionLocked(cfg, node, analysis, activity, loop)
	if choice.signal != loopNext || choice.action.Type != "back" {
		t.Fatalf("expected a stuck canvas scene to leave, got %+v", choice)
	}
	if !loop.stuckReady {
		t.Fatal("leaving a stuck scene must keep the stuck window")
	}
}

func TestOpaqueCanvasSamplesUntilTheSceneStopsChanging(t *testing.T) {
	m := New(nil, nil, nil)
	m.blackbox = &blackboxGridExplorer{}
	activity := "com.example/.PlayerActivity"
	analysis := Analysis{Package: "com.example", Activity: activity, screenWidth: 1080, screenHeight: 2400}
	node := &graphNode{activity: activity, semantic: semanticStateKey(analysis, activity), analysis: analysis, tried: map[string]bool{}, actionAttempts: map[string]int{}}
	loop := &runLoop{}
	cfg := Config{Package: "com.example", RenderFallbackMode: "bounded", Seed: 1, DurationSeconds: 3600}

	for attempt := 0; attempt < stuckNoProgressLimit; attempt++ {
		choice := m.chooseActionLocked(cfg, node, analysis, activity, loop)
		if choice.signal != loopNext || (choice.action.Policy != "blackbox_grid_fallback" && choice.action.Policy != "blackbox_hotspot_fallback") {
			t.Fatalf("attempt %d expected a canvas fallback before the scene is stuck, got %+v", attempt, choice)
		}
		noteSemanticProgress(loop, node.semantic, activity, false)
	}
	choice := m.chooseActionLocked(cfg, node, analysis, activity, loop)
	if choice.signal != loopNext || choice.action.Type != "back" {
		t.Fatalf("expected the unchanged scene to leave after %d fallbacks, got %+v", stuckNoProgressLimit, choice)
	}
}

func TestLowNodeOpaqueCanvasSamplesBeforeTheSceneIsStuck(t *testing.T) {
	m := New(nil, nil, nil)
	m.blackbox = &blackboxGridExplorer{}
	activity := "com.example/.UnityGameActivity"
	// Game engine exposing 6 wrapper nodes with 1 container action (like UnityPlayerActivity).
	wrapper := Action{ID: "wrap1", Type: "tap", X: 540, Y: 1200, Class: "android.widget.FrameLayout"}
	analysis := Analysis{
		Package:         "com.example",
		Activity:        activity,
		TargetNodeCount: 6,
		Actions:         []Action{wrapper},
		screenWidth:     1080,
		screenHeight:    2400,
	}
	node := &graphNode{activity: activity, semantic: semanticStateKey(analysis, activity), analysis: analysis, tried: map[string]bool{"wrap1": true}, actionAttempts: map[string]int{"wrap1": 2}}
	loop := &runLoop{}
	cfg := Config{Package: "com.example", RenderFallbackMode: "bounded", Seed: 1}

	choice := m.chooseActionLocked(cfg, node, analysis, activity, loop)
	if choice.signal != loopNext || choice.action.Policy != "blackbox_grid_fallback" {
		t.Fatalf("expected low-node opaque canvas to dispatch blackbox_grid_fallback, got %+v", choice)
	}
}

func TestDelayedAdCornerNodeFindsNonClickableWebViewSkipGlyph(t *testing.T) {
	xml := `<hierarchy screen-width="1264" screen-height="2728">
		<node package="com.example" class="android.widget.FrameLayout" bounds="[0,0][1264,2728]" enabled="true" visible-to-user="true">
			<node package="com.example" class="android.webkit.WebView" bounds="[0,0][1264,2728]" enabled="true" visible-to-user="true">
				<node package="com.example" class="android.widget.TextView" text="Install" bounds="[784,343][1127,434]" clickable="true" enabled="true" visible-to-user="true"/>
				<node package="com.example" class="android.widget.TextView" text="7" bounds="[42,175][126,266]" clickable="false" enabled="true" visible-to-user="true"/>
			</node>
		</node>
	</hierarchy>`
	action, ok := findDelayedAdCornerNode(xml, "com.example", adCandidateFilter{})
	if !ok {
		t.Fatal("expected delayed corner probe to locate compact non-clickable top-left skip glyph")
	}
	if action.X != 84 || action.Y != 220 || action.AdCandidateSource != "delayed_corner_icon" {
		t.Fatalf("unexpected delayed corner action: %+v", action)
	}
}
