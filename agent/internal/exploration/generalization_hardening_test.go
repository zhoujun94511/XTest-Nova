package exploration

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeFastTextInjector struct {
	mu           sync.Mutex
	taps         [][2]int
	clickNodes   [][2]int
	setTexts     []string
	keys         []int
	setTextErr   error
	clickNodeErr error
}

func (f *fakeFastTextInjector) InjectTap(_ context.Context, x, y int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.taps = append(f.taps, [2]int{x, y})
	return nil
}

func (f *fakeFastTextInjector) InjectSwipe(_ context.Context, _, _, _, _, _ int) error {
	return nil
}

func (f *fakeFastTextInjector) InjectBack(_ context.Context) error {
	return nil
}

func (f *fakeFastTextInjector) InjectClickNode(_ context.Context, x, y int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clickNodes = append(f.clickNodes, [2]int{x, y})
	return f.clickNodeErr
}

func (f *fakeFastTextInjector) InjectSetText(_ context.Context, _, _ int, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setTextErr != nil {
		return f.setTextErr
	}
	f.setTexts = append(f.setTexts, text)
	return nil
}

func (f *fakeFastTextInjector) InjectKey(_ context.Context, keyCode int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, keyCode)
	return nil
}

type opaqueEmptyDevice struct {
	mu        sync.Mutex
	hierarchy string
	commands  [][]string
}

func (d *opaqueEmptyDevice) Hierarchy(context.Context) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.hierarchy, nil
}

func (*opaqueEmptyDevice) ForegroundPackage(context.Context) (string, error) {
	return "com.example", nil
}

func (*opaqueEmptyDevice) ForegroundActivity(context.Context) (string, error) {
	return "com.example/.RenderActivity", nil
}

func (d *opaqueEmptyDevice) Run(_ context.Context, name string, args ...string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	cmd := append([]string{name}, args...)
	d.commands = append(d.commands, cmd)
	if name == "wm" && len(args) > 0 && args[0] == "size" {
		return "Physical size: 1080x2400\n", nil
	}
	return "", nil
}

func (*opaqueEmptyDevice) RunBytes(context.Context, string, ...string) ([]byte, error) {
	return nil, nil
}

func TestOpaqueEmptyHierarchyEntersBlackboxFallback(t *testing.T) {
	dev := &opaqueEmptyDevice{hierarchy: `<hierarchy/>`}
	manager := New(dev, dev, dev)
	if _, err := manager.Start(Config{
		RequestID:      "opaque-empty",
		Package:        "com.example",
		MaxSteps:       2,
		IntervalMillis: 100,
		Execute:        true,
	}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for manager.State().Running && manager.State().BlackboxFallbacks < 2 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, _ = manager.Stop(stopCtx)

	state := manager.State()
	if state.StopReason == "safety_stop" || state.StopReason == "target_window_unavailable" {
		t.Fatalf("opaque empty hierarchy should route into blackbox fallback, got stopReason=%q err=%q", state.StopReason, state.Error)
	}
	if state.BlackboxFallbacks == 0 || state.Steps == 0 {
		t.Fatalf("expected blackbox fallback steps on opaque empty hierarchy, got steps=%d blackbox=%d", state.Steps, state.BlackboxFallbacks)
	}
}

func TestExecuteInputPrefersFastSetTextAndSubmitsSearch(t *testing.T) {
	device := &fakeDevice{foreground: "com.example", hierarchy: sampleHierarchy}
	injector := &fakeTextInjector{}
	fast := &fakeFastTextInjector{}
	manager := New(device, device, device, injector)
	manager.SetFastActionInjector(fast)

	action := Action{
		Type:         "input",
		X:            200,
		Y:            150,
		Text:         "generic query",
		inputPurpose: "search",
	}
	if err := manager.executeAction(context.Background(), "com.example/.SearchActivity", action); err != nil {
		t.Fatalf("executeAction failed: %v", err)
	}
	if len(fast.setTexts) != 1 || fast.setTexts[0] != "generic query" {
		t.Fatalf("expected fast InjectSetText, got %#v", fast.setTexts)
	}
	if len(fast.keys) != 1 || fast.keys[0] != 66 {
		t.Fatalf("expected KEYCODE_ENTER (66) after search input, got %#v", fast.keys)
	}
	device.mu.Lock()
	shellCmds := len(device.commands)
	device.mu.Unlock()
	if shellCmds != 0 {
		t.Fatalf("expected zero shell commands when fast InjectSetText succeeded, got %d", shellCmds)
	}
}

type legacyAndroidInputDevice struct {
	mu       sync.Mutex
	commands [][]string
}

func (*legacyAndroidInputDevice) Hierarchy(context.Context) (string, error) {
	return sampleHierarchy, nil
}
func (*legacyAndroidInputDevice) ForegroundPackage(context.Context) (string, error) {
	return "com.example", nil
}
func (*legacyAndroidInputDevice) ForegroundActivity(context.Context) (string, error) {
	return "com.example/.SearchActivity", nil
}
func (d *legacyAndroidInputDevice) Run(_ context.Context, name string, args ...string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	cmd := append([]string{name}, args...)
	d.commands = append(d.commands, cmd)
	if name == "input" && len(args) > 0 && args[0] == "keycombination" {
		return "Error: Unknown command 'keycombination'", errors.New("exit status 1")
	}
	return "", nil
}
func (*legacyAndroidInputDevice) RunBytes(context.Context, string, ...string) ([]byte, error) {
	return nil, nil
}

func TestExecuteInputDegradesWhenKeycombinationUnsupported(t *testing.T) {
	dev := &legacyAndroidInputDevice{}
	injector := &fakeTextInjector{}
	manager := New(dev, dev, dev, injector)

	action := Action{
		Type:         "input",
		X:            150,
		Y:            220,
		Text:         "测试检索",
		inputPurpose: "search",
	}
	if err := manager.executeAction(context.Background(), "com.example/.SearchActivity", action); err != nil {
		t.Fatalf("legacy Android input should degrade gracefully, got err=%v", err)
	}
	injector.mu.Lock()
	values := append([]string(nil), injector.values...)
	injector.mu.Unlock()
	if len(values) != 1 || values[0] != "测试检索" {
		t.Fatalf("expected UTF-8 text injection after fallback clear, got %#v", values)
	}
	sawMoveEnd, sawDel, sawEnter := false, false, false
	for _, cmd := range dev.commands {
		joined := strings.Join(cmd, " ")
		if joined == "input keyevent 123" {
			sawMoveEnd = true
		}
		if strings.HasPrefix(joined, "input keyevent 67") {
			sawDel = true
		}
		if joined == "input keyevent 66" {
			sawEnter = true
		}
	}
	if !sawMoveEnd || !sawDel || !sawEnter {
		t.Fatalf("expected MOVE_END + DEL + ENTER fallback sequence, got commands=%#v", dev.commands)
	}
}

func TestRegionAwareProbeRecallsWebViewLeavesBesideNativeBar(t *testing.T) {
	markup := `<hierarchy screen-width="1080" screen-height="2400">
		<node package="com.example" class="android.widget.LinearLayout" visible-to-user="true" enabled="true" bounds="[0,0][1080,2400]">
			<node package="com.example" class="android.widget.ImageButton" content-desc="Navigate up" clickable="true" visible-to-user="true" enabled="true" bounds="[0,0][120,120]"/>
			<node package="com.example" class="android.webkit.WebView" clickable="true" visible-to-user="true" enabled="true" bounds="[0,120][1080,2400]">
				<node package="com.example" class="android.view.View" text="Featured" visible-to-user="true" enabled="true" bounds="[40,200][340,300]"/>
				<node package="com.example" class="android.view.View" text="Categories" visible-to-user="true" enabled="true" bounds="[400,200][700,300]"/>
			</node>
			<node package="com.example" class="android.widget.CheckBox" text="Notify" checkable="true" visible-to-user="true" enabled="true" bounds="[40,2200][400,2320]"/>
		</node>
	</hierarchy>`
	analysis, err := Analyze(markup, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	probes := 0
	foundCheckable := false
	for _, a := range analysis.Actions {
		if a.Policy == "visible_leaf_probe" {
			probes++
		}
		if a.Text == "Notify" && a.checkable {
			foundCheckable = true
		}
	}
	if probes < 2 {
		t.Fatalf("expected WebView leaf probes beside native toolbar, got probes=%d actions=%+v", probes, analysis.Actions)
	}
	if !foundCheckable {
		t.Fatalf("expected checkable control without explicit clickable=true to be recalled, got actions=%+v", analysis.Actions)
	}
}

func TestDualChannelRetryReleasesUnresponsiveTapOnce(t *testing.T) {
	markup := `<hierarchy screen-width="1080" screen-height="2400">
		<node package="com.example" class="android.widget.Button" resource-id="com.example:id/item_details" text="Item Details" clickable="true" visible-to-user="true" enabled="true" bounds="[100,400][500,520]"/>
		<node package="com.example" class="android.widget.Button" resource-id="com.example:id/browse_catalog" text="Catalog" clickable="true" visible-to-user="true" enabled="true" bounds="[100,600][500,720]"/>
	</hierarchy>`
	dev := &fakeDevice{foreground: "com.example", hierarchy: markup}
	fast := &fakeFastTextInjector{}
	manager := New(dev, dev, dev)
	manager.SetFastActionInjector(fast)

	if _, err := manager.Start(Config{
		RequestID:      "dual-channel-retry",
		Package:        "com.example",
		MaxSteps:       4,
		IntervalMillis: 100,
		Execute:        true,
	}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for manager.State().Running && manager.State().Steps < 4 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, _ = manager.Stop(stopCtx)

	fast.mu.Lock()
	taps := len(fast.taps)
	clicks := len(fast.clickNodes)
	fast.mu.Unlock()
	if taps == 0 || clicks == 0 {
		t.Fatalf("expected attempt 1 tap and attempt 2 InjectClickNode retry, got taps=%d clickNodes=%d", taps, clicks)
	}
	if clicks > 2 {
		t.Fatalf("dual-channel retry must fire at most once per unresponsive control, got clickNodes=%d", clicks)
	}
}

func TestVisualLocatorCellCooldownExpiresAndClearsOnVisualChange(t *testing.T) {
	m := New(nil, nil, nil)
	direct := &fakeDirectVisual{
		locateResp: []byte(`{"targets":[{"x":540,"y":1200,"width":160,"height":80,"confidence":0.91,"label":"START","kind":"ocr_cta"}]}`),
	}
	m.SetDirectVisualLocator(direct)

	loop := &runLoop{actionAttemptNumber: 1}
	act, ok := m.locateVisualAction(context.Background(), loop, "com.example/.SingleActivity", IntentPrimaryCTA, nil)
	if !ok || act.X != 540 {
		t.Fatalf("expected initial visual match, got ok=%v act=%+v", ok, act)
	}
	// Immediately re-querying within cooldown window should suppress duplicate tap.
	loop.actionAttemptNumber = 4
	if _, ok := m.locateVisualAction(context.Background(), loop, "com.example/.SingleActivity", IntentPrimaryCTA, nil); ok {
		t.Fatal("expected visual cell to remain cooled down within 8 steps")
	}
	// Once 8 steps pass on the same Activity, cell unlocks instead of staying permanently locked.
	loop.actionAttemptNumber = 9
	if _, ok := m.locateVisualAction(context.Background(), loop, "com.example/.SingleActivity", IntentPrimaryCTA, nil); !ok {
		t.Fatal("expected visual cell to unlock after cooldown window expires")
	}
}

func TestWidgetCooldownExponentialBackoffAndFeedChurnSuppression(t *testing.T) {
	tracker := &widgetCooldownTracker{}
	tab := Action{
		ID:         "tab-home",
		Type:       "tap",
		ResourceID: "com.example:id/tab_home",
		Bounds:     Bounds{Left: 0, Top: 2200, Right: 270, Bottom: 2400},
	}
	// 2nd consecutive ineffective -> 8-step cooldown (step 10 -> cooled until 18).
	tracker.observeTransition("com.example/.Main", tab, 1080, 2400, 9, false, false)
	tracker.observeTransition("com.example/.Main", tab, 1080, 2400, 10, false, false)
	if !tracker.hardCooled("com.example/.Main", tab, 1080, 2400, 17) || tracker.hardCooled("com.example/.Main", tab, 1080, 2400, 18) {
		t.Fatal("expected 8-step hard cooldown after 2nd ineffective click")
	}
	// 3rd consecutive ineffective -> 16-step exponential backoff (step 18 -> cooled until 34).
	tracker.observeTransition("com.example/.Main", tab, 1080, 2400, 18, false, false)
	if !tracker.hardCooled("com.example/.Main", tab, 1080, 2400, 33) || tracker.hardCooled("com.example/.Main", tab, 1080, 2400, 34) {
		t.Fatal("expected 16-step exponential backoff after 3rd ineffective click")
	}
	// Dynamic feed churn (effective=true, structuralProgress=false) must NOT clear consecutiveIneff.
	tracker.observeTransition("com.example/.Main", tab, 1080, 2400, 35, true, false)
	if !tracker.hardCooled("com.example/.Main", tab, 1080, 2400, 66) {
		t.Fatal("expected non-structural feed churn on repeated chrome tab to escalate cooldown instead of resetting")
	}
}

func TestPreprocessUpdateDialogAndSkippableAuthWall(t *testing.T) {
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	updateXML := `<hierarchy>
		<node package="com.example" class="android.widget.TextView" text="发现新版本 v2.0" visible-to-user="true" enabled="true" bounds="[100,500][980,620]"/>
		<node package="com.example" class="android.widget.Button" text="立即更新" clickable="true" visible-to-user="true" enabled="true" bounds="[560,900][940,1020]"/>
		<node package="com.example" class="android.widget.Button" text="暂不更新" clickable="true" visible-to-user="true" enabled="true" bounds="[140,900][520,1020]"/>
	</hierarchy>`
	ev, matched, err := inspectSpecialActivity(updateXML, "com.example", "com.example", "com.example/.MainActivity", policy)
	if err != nil || !matched || ev.Kind != "update_dialog" || ev.Action == nil || ev.Action.Text != "暂不更新" {
		t.Fatalf("expected update_dialog dismiss action, got matched=%v ev=%+v err=%v", matched, ev, err)
	}

	authXML := `<hierarchy>
		<node package="com.example" class="android.widget.TextView" text="手机号登录" visible-to-user="true" enabled="true" bounds="[100,200][980,320]"/>
		<node package="com.example" class="android.widget.EditText" text="" content-desc="手机号" clickable="true" visible-to-user="true" enabled="true" bounds="[100,400][980,520]"/>
		<node package="com.example" class="android.widget.Button" text="一键登录" clickable="true" visible-to-user="true" enabled="true" bounds="[100,600][980,720]"/>
		<node package="com.example" class="android.widget.TextView" text="先逛逛" clickable="true" visible-to-user="true" enabled="true" bounds="[780,80][1020,160]"/>
	</hierarchy>`
	ev, matched, err = inspectSpecialActivity(authXML, "com.example", "com.example", "com.example/.LoginActivity", policy)
	if err != nil || !matched || ev.Kind != "auth_wall" || ev.Action == nil || ev.Action.Text != "先逛逛" {
		t.Fatalf("expected auth_wall skip action, got matched=%v ev=%+v err=%v", matched, ev, err)
	}
}

func TestSystemCrashDialogDismissRecognition(t *testing.T) {
	crashXML := `<hierarchy>
		<node package="android" class="android.widget.TextView" text="Other App keeps stopping" visible-to-user="true" enabled="true" bounds="[100,900][980,1020]"/>
		<node package="android" class="android.widget.Button" resource-id="android:id/aerr_close" text="Close app" clickable="true" visible-to-user="true" enabled="true" bounds="[100,1100][980,1220]"/>
	</hierarchy>`
	act, ok := systemANRClose(crashXML)
	if !ok || act.ResourceID != "android:id/aerr_close" {
		t.Fatalf("expected system crash dialog close button, got ok=%v act=%+v", ok, act)
	}
	dump := "  mCurrentFocus=Window{1a2b3c4 u0 Application Error: com.other.app}\n"
	match := anrWindow.FindStringSubmatch(dump)
	if match == nil || match[2] != "com.other.app" {
		t.Fatalf("expected anrWindow to match Application Error focus line, got %#v", match)
	}
}

func TestSoftEpochResetRejuvenatesExhaustedFullDurationRun(t *testing.T) {
	m := New(nil, nil, nil)
	started := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	m.state.StartedAt = &started
	m.nodes = map[string]*graphNode{
		"page-1": {
			activity:       "com.example/.Main",
			semantic:       "sem-1",
			tried:          map[string]bool{"btn-1": true},
			actionAttempts: map[string]int{"btn-1": 1},
		},
	}
	m.blockedEdges = map[string]bool{"sem-1\x00external-btn": true}
	m.semanticActionSeen = map[string]map[string]bool{"com.example/.Main\x00sem-1": {"btn-1": true}}

	cfg := Config{Package: "com.example", DurationSeconds: 300, RequireFullDuration: true}
	loop := &runLoop{}
	now := started.Add(30 * time.Second)
	for i := 0; i < softEpochWaitThreshold-1; i++ {
		if m.maybeSoftEpochResetLocked(cfg, loop, now) {
			t.Fatalf("soft reset should wait for %d consecutive waits, fired at %d", softEpochWaitThreshold, i+1)
		}
	}
	if !m.maybeSoftEpochResetLocked(cfg, loop, now) {
		t.Fatal("expected soft epoch reset on threshold wait with ample remaining budget")
	}
	if m.state.SoftEpochResets != 1 || len(m.nodes["page-1"].tried) != 0 || len(m.semanticActionSeen) != 0 {
		t.Fatalf("expected tried and semanticActionSeen cleared and SoftEpochResets=1, got resets=%d tried=%v", m.state.SoftEpochResets, m.nodes["page-1"].tried)
	}
	if !m.blockedEdges["sem-1\x00external-btn"] {
		t.Fatal("soft epoch reset must preserve blockedEdges safety constraints")
	}
	// Reset must not immediately re-fire within 60s cooldown.
	m.nodes["page-1"].tried["btn-1"] = true
	loop.consecutiveFrontierWaits = softEpochWaitThreshold
	if m.maybeSoftEpochResetLocked(cfg, loop, now.Add(10*time.Second)) {
		t.Fatal("soft epoch reset must respect cooldown window")
	}
}
