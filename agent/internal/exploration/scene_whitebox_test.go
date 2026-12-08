package exploration

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFirstRunLanguageUsesVisibleDefault(t *testing.T) {
	const pkg, main = "example", "example/.LanguageActivity"
	node := func(label, class string, y int, attrs string) string {
		return fmt.Sprintf(`<node package="example" class="android.widget.%s" text="%s" bounds="[0,%d][180,%d]" visible-to-user="true" enabled="true" %s/>`, class, label, y, y+35, attrs)
	}
	tree := func(heading, checked string, extra string) string {
		forward := "Continue"
		if heading == "Langue de l’application" {
			forward = "Continuer"
		}
		return "<hierarchy>" + node(heading, "TextView", 0, "") + node("Deutsch", "RadioButton", 100, `clickable="true" checkable="true" `+checked) + node("Français", "RadioButton", 50, `clickable="true" checkable="true"`) + node(forward, "Button", 200, `clickable="true"`) + extra + "</hierarchy>"
	}
	cfg := Config{Package: pkg, EnableScroll: true, DurationSeconds: 180}
	for _, tc := range []struct{ heading, activity, checked, extra, want string }{
		{"Select app language", main, "", "", "Français"},
		{"Select app language", main, `checked="true"`, "", "Continue"},
		{"Select app language", main, `selected="true"`, "", "Continue"},
		{"Langue de l’application", main, "", "", "Français"},
		{"Langue de l’application", main, `checked="true"`, "", "Continuer"},
		{"Choose language", "example/.Welcome", "", "", "Français"},
		{"Select app language", "example/.Settings", "", "", ""},
		{"Select app language", "com.android.settings/.Welcome", "", "", ""},
		{"Languages to learn", "example/.Welcome", "", "", ""},
		{"", "example/.Main", "", "", ""},
		{"Select app language", main, "", node("Open course", "Button", 300, `clickable="true"`), ""},
	} {
		a, err := Analyze(tree(tc.heading, tc.checked, tc.extra), pkg, Rules{})
		if err != nil {
			t.Fatal(err)
		}
		opt, confirm, recognized := startupPicker(&a, tc.activity)
		if !recognized {
			if tc.want != "" {
				t.Fatalf("missing picker %s: %+v", tc.heading, a.Actions)
			}
			continue
		}
		m := New(nil, nil, nil)
		l := &runLoop{pending: -1}
		n := &graphNode{activity: tc.activity, semantic: "picker", analysis: a, tried: map[string]bool{}, actionAttempts: map[string]int{}}
		c := m.chooseActionLocked(cfg, n, a, tc.activity, l)
		if c.action.Text != tc.want {
			t.Fatalf("selected %q on %s, want %q", c.action.Text, tc.activity, tc.want)
		}
		if !opt.selected {
			l.startupLanguageAccepted = map[string]string{tc.activity: semanticActionKey(opt)}
			c = m.chooseActionLocked(cfg, n, a, tc.activity, l)
			if c.action.ID != confirm.ID {
				t.Fatal("successful option did not release confirmation")
			}
		}
	}
	t.Run("confirmed only after option input executes", func(t *testing.T) {
		ctx := context.Background()
		raw := tree("Langue de l’application", "", "")
		device := &fakeDevice{foreground: pkg, hierarchy: raw}
		m := New(device, device, device)
		activity, _ := device.ForegroundActivity(ctx)
		a, err := Analyze(raw, pkg, Rules{})
		if err != nil {
			t.Fatal(err)
		}
		a.Fingerprint = scopedFingerprint(a.Fingerprint, activity)
		n := &graphNode{activity: activity, semantic: "picker", analysis: a, tried: map[string]bool{}, actionAttempts: map[string]int{}}
		l := &runLoop{pending: -1}
		cfg.RequestID, cfg.FreshnessMode = "language", freshnessStrict
		for index, attempt := range []struct{ hierarchy, wantAction, receipt string }{
			{"<hierarchy/>", "Français", "rejected"},
			{raw, "Français", "executed"},
			{raw, "Continuer", "executed"},
		} {
			device.hierarchy = attempt.hierarchy
			m.mu.Lock()
			choice := m.chooseActionLocked(cfg, n, a, activity, l)
			if choice.action.Text != attempt.wantAction {
				t.Fatalf("selected %q, want %q", choice.action.Text, attempt.wantAction)
			}
			m.executeChosen(ctx, cfg, l, n, a, activity, choice.action)
			receipt, exists := m.receipts.Lookup(fmt.Sprintf("language:step-%06d", index+1))
			if !exists || string(receipt.Status) != attempt.receipt {
				t.Fatalf("expected %s, got %+v", attempt.receipt, receipt)
			}
		}
		if len(device.commands) != 2 || l.startupLanguageAccepted[activity] != "confirmed" {
			t.Fatalf("inputs=%v, state=%v", device.commands, l.startupLanguageAccepted)
		}
	})
}

// TestSceneWhitebox is the pre-build gate for dialogs that previously stuck a session.
const shareSheetHierarchy = `<hierarchy><node package="com.example" visible-to-user="true" text="Share with"/></hierarchy>`

func TestInteractiveWindowInputAndSceneEvidence(t *testing.T) {
	const pkg = "example.target"
	const close = `<node package="example.target" class="android.widget.Button" text="Close" clickable="true" visible-to-user="true" enabled="true" bounds="[100,100][150,150]"/>`
	const edit = `<node package="example.target" class="android.widget.Button" text="Edit" clickable="true" visible-to-user="true" enabled="true" bounds="[100,100][150,150]"/>`
	const purchase = `<node package="example.target" text="Pay now" visible-to-user="true" bounds="[0,0][50,50]"/>`
	const top = `<node package="example.target" window-active="true" window-focused="true" bounds="[0,0][200,200]">` + close + `</node>`
	const bottom = `<node package="example.target" window-active="false" window-focused="false" bounds="[0,0][200,200]">` + edit + purchase + `</node>`
	panel := strings.Replace(top, `window-active="true" window-focused="true"`, `window-type="1" window-layer="3" window-active="false" window-focused="false"`, 1)
	activity := strings.Replace(bottom, `window-active="false" window-focused="false"`, `window-type="1" window-layer="0" window-active="true" window-focused="true"`, 1)
	for _, test := range []struct {
		name, roots  string
		wantActions  int
		wantPurchase bool
	}{
		{"hidden", close + strings.Replace(purchase, `visible-to-user="true"`, `visible-to-user="false"`, 1), 1, false},
		{"visible", close + purchase, 1, true},
		{"covered", bottom + top, 1, false},
		{"covered order independent", top + bottom, 1, false},
		{"focus stays on activity under panel", panel + activity, 1, false},
		{"layers independent of XML order", activity + panel, 1, false},
		{"panel in adjacent split", strings.NewReplacer("[0,0][200,200]", "[200,0][400,200]", "[100,100][150,150]", "[220,100][250,150]").Replace(panel) + activity, 2, true},
		{"split", strings.NewReplacer("[0,0][200,200]", "[200,0][400,200]", "[100,100][150,150]", "[220,100][250,150]", "[0,0][50,50]", "[220,0][250,50]").Replace(bottom) + top, 2, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			tree := "<hierarchy>" + test.roots + "</hierarchy>"
			a, err := Analyze(tree, pkg, Rules{})
			if err != nil || len(a.Actions) != test.wantActions {
				t.Fatalf("actions=%+v err=%v", a.Actions, err)
			}
			event, found, err := inspectSpecialActivity(tree, pkg, pkg, pkg+"/.Feed", DefaultConfig().SpecialHandling)
			if err != nil || found != test.wantPurchase || (found && (event.Kind != "purchase_confirmation" || event.Action == nil || event.Action.Text != "Close")) {
				t.Fatalf("found=%v event=%+v err=%v", found, event, err)
			}
		})
	}
}

func TestSceneWhitebox(t *testing.T) {
	t.Run("payment failure taps close and not feedback", func(t *testing.T) {
		event := mustPurchaseFailure(t, purchaseFailureHierarchy("90001"))
		if event.Action.ResourceID != "live.shorttv.apps:id/close_iv" || event.Action.Y > 1200 {
			t.Fatalf("action=%+v", event.Action)
		}
	})

	t.Run("changing failure text keeps one budget then leaves", func(t *testing.T) {
		device := &stableActivityDevice{activity: purchaseActivity}
		manager := New(device, device, device)
		now := time.Now().UTC()
		manager.state.Running = true
		manager.state.StartedAt = &now
		loop := &runLoop{pending: -1, specialAttempts: map[string]int{}}
		config := Config{Package: "live.shorttv.apps", DurationSeconds: 1800, IntervalMillis: 100, SpecialHandling: SpecialHandling{MaxAttempts: 2}}
		for _, code := range []string{"90001", "90002"} {
			loop.settleUntil = time.Time{} // changing digits keep the same failure scene
			signal := manager.handleSpecialScene(context.Background(), config, loop, "live.shorttv.apps", purchaseActivity, "", purchaseFailureHierarchy(code))
			if signal != loopContinue || !loop.purchaseBlocked || loop.allowColdStart {
				t.Fatalf("code=%s signal=%v blocked=%v cold=%v", code, signal, loop.purchaseBlocked, loop.allowColdStart)
			}
		}
		loop.settleUntil = time.Time{}
		signal := manager.handleSpecialScene(context.Background(), config, loop, "live.shorttv.apps", purchaseActivity, "", purchaseFailureHierarchy("90003"))
		if signal != loopRestart || loop.allowColdStart {
			t.Fatalf("signal=%v cold=%v", signal, loop.allowColdStart)
		}
		joined := strings.Join(flattenCommands(device.commands), "\n")
		if strings.Count(joined, "input tap 940 933") != 2 || strings.Contains(joined, "input swipe") {
			t.Fatalf("commands=\n%s", joined)
		}
		cold, err := manager.restartExhaustedTarget(context.Background(), config, loop, purchaseActivity)
		if err != nil || cold {
			t.Fatalf("cold=%v err=%v", cold, err)
		}
		joined = strings.Join(flattenCommands(device.commands), "\n")
		if strings.Count(joined, "input keyevent BACK") != 1 || strings.Contains(joined, "input swipe") {
			t.Fatalf("commands=\n%s", joined)
		}
	})

	t.Run("dismissed payment failure does not tap the next purchase control", func(t *testing.T) {
		manager := New(nil, nil, nil)
		now := time.Now().UTC()
		manager.state.Running = true
		manager.state.StartedAt = &now
		analysis := Analysis{Fingerprint: "cashier", Actions: []Action{
			{ID: "weekly", Type: "tap", Description: "Weekly", ResourceID: "live.shorttv.apps:id/sku_view", Class: "android.view.ViewGroup", X: 300, Y: 1300},
			{ID: "inbox", Type: "tap", Description: "Inbox", ResourceID: "app:id/inbox", Class: "android.view.ViewGroup", X: 100, Y: 200},
		}}
		node := &graphNode{semantic: "cashier", analysis: analysis, tried: map[string]bool{}, actionAttempts: map[string]int{}}
		choice := manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, node, analysis, purchaseActivity, &runLoop{purchaseBlocked: true})
		if choice.signal != loopNext || choice.action.ID != "inbox" {
			t.Fatalf("choice=%+v signal=%v", choice.action, choice.signal)
		}
	})

	t.Run("purchase-only page leaves without another buy", func(t *testing.T) {
		manager := New(nil, nil, nil)
		now := time.Now().UTC()
		manager.state.Running = true
		manager.state.StartedAt = &now
		analysis := Analysis{Fingerprint: "cashier", Actions: []Action{
			{ID: "weekly", Type: "tap", Description: "Weekly", ResourceID: "live.shorttv.apps:id/sku_view"},
			{ID: "coins", Type: "tap", Description: "5000", ResourceID: "live.shorttv.apps:id/coin_sku_view"},
		}}
		node := &graphNode{semantic: "cashier", analysis: analysis, tried: map[string]bool{}, actionAttempts: map[string]int{}}
		loop := &runLoop{purchaseBlocked: true, exhaustedSemantic: "cashier", exhaustedCaptures: minimumExhaustedCapturesBeforeStop}
		manager.mu.Lock()
		choice := manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true, MaxBacktracks: 20}, node, analysis, purchaseActivity, loop)
		manager.mu.Unlock()
		if choice.signal != loopRestart || loop.allowColdStart || choice.action.ResourceID != "" {
			t.Fatalf("signal=%v cold=%v action=%+v", choice.signal, loop.allowColdStart, choice.action)
		}
	})

	t.Run("executed tap is scoped to the observed page", func(t *testing.T) {
		manager := New(nil, nil, nil)
		now := time.Now().UTC()
		manager.state.Running = true
		manager.state.StartedAt = &now
		refresh := Action{ID: "refresh", Type: "tap", ResourceID: "com.example:id/refresh", Class: "android.widget.ImageView", X: 1000, Y: 400}
		back := Action{ID: "back", Type: "tap", ResourceID: "com.example:id/back", Class: "android.widget.ImageView", Description: "Back", X: 72, Y: 216}
		activity := "com.example/.ListActivity"
		first := Analysis{Fingerprint: "suggestions-a", Actions: []Action{refresh}}
		choice := manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true, MaxBacktracks: 20}, &graphNode{semantic: "a", analysis: first, tried: map[string]bool{}, actionAttempts: map[string]int{}}, first, activity, &runLoop{})
		if choice.signal != loopNext || choice.action.ID != "refresh" {
			t.Fatalf("first=%+v", choice.action)
		}
		manager.markSemanticAction(activity, "a", refresh)
		second := Analysis{Fingerprint: "suggestions-b", Actions: []Action{refresh}}
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true, MaxBacktracks: 20}, &graphNode{semantic: "b", analysis: second, tried: map[string]bool{}, actionAttempts: map[string]int{}}, second, activity, &runLoop{})
		if choice.signal != loopNext || choice.action.ID != "refresh" {
			t.Fatalf("page-local refresh was not selected: %+v signal=%v", choice.action, choice.signal)
		}
		manager.markSemanticAction(activity, "b", refresh)
		third := Analysis{Fingerprint: "suggestions-b", Actions: []Action{refresh, back}}
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true, MaxBacktracks: 20}, &graphNode{semantic: "b", analysis: third, tried: map[string]bool{}, actionAttempts: map[string]int{}}, third, activity, &runLoop{})
		if choice.signal != loopNext || choice.action.ID != "back" {
			t.Fatalf("same-page refresh was reopened: %+v signal=%v", choice.action, choice.signal)
		}
	})

	t.Run("language switching stays out of the candidates", func(t *testing.T) {
		manager := New(nil, nil, nil)
		now := time.Now().UTC()
		manager.state.Running = true
		manager.state.StartedAt = &now
		activity := "com.example/.SettingsActivity"
		language := Action{ID: "language", Type: "tap", Text: "Language", ResourceID: "com.example:id/item"}
		notify := Action{ID: "notify", Type: "tap", Text: "Notifications", ResourceID: "com.example:id/notify"}
		analysis := Analysis{Fingerprint: "settings", Actions: []Action{language, notify}}
		choice := manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "settings", analysis: analysis, tried: map[string]bool{}, actionAttempts: map[string]int{}}, analysis, activity, &runLoop{})
		if choice.signal != loopNext || choice.action.ID != "notify" {
			t.Fatalf("language=%+v signal=%v", choice.action, choice.signal)
		}
		only := Analysis{Fingerprint: "settings", Actions: []Action{language}}
		loop := &runLoop{exhaustedSemantic: "settings", exhaustedCaptures: minimumExhaustedCapturesBeforeStop}
		manager.mu.Lock()
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true, MaxBacktracks: 20}, &graphNode{semantic: "settings", analysis: only, tried: map[string]bool{}, actionAttempts: map[string]int{}}, only, activity, loop)
		manager.mu.Unlock()
		if choice.action.ID == "language" {
			t.Fatalf("language was selected with nothing else left: %+v", choice.action)
		}
		title := Action{ID: "title", Type: "tap", Text: "中文短剧", ResourceID: "com.example:id/title"}
		lesson := Action{ID: "lesson", Type: "tap", Text: "语言学习", ResourceID: "com.example:id/course"}
		idiom := Action{ID: "idiom", Type: "tap", Text: "body language", ResourceID: "com.example:id/idiom"}
		chip := Action{ID: "chip", Type: "tap", Text: "中文", ResourceID: "com.example.language:id/play"}
		show := Analysis{Fingerprint: "feed", Actions: []Action{title, lesson, idiom, chip}}
		for _, action := range show.Actions {
			if isLanguageSwitch(action) || isLanguageChoice("com.example.language/.MainActivity", action) {
				t.Fatalf("ordinary control blocked: %+v", action)
			}
		}
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "feed", analysis: show, tried: map[string]bool{}, actionAttempts: map[string]int{}}, show, "com.example.language/.MainActivity", &runLoop{})
		if choice.signal != loopNext || choice.action.ID == "" {
			t.Fatalf("ordinary page had no candidate: %+v signal=%v", choice.action, choice.signal)
		}
		settingChip := Action{ID: "setting-chip", Type: "tap", Text: "中文", ResourceID: "com.example:id/value"}
		privacy := Action{ID: "privacy", Type: "tap", Text: "Privacy", ResourceID: "com.example:id/privacy"}
		settingPage := Analysis{Fingerprint: "settings-value", Actions: []Action{settingChip, privacy}}
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "settings-value", analysis: settingPage, tried: map[string]bool{}, actionAttempts: map[string]int{}}, settingPage, "com.example/.SettingsActivity", &runLoop{})
		if choice.signal != loopNext || choice.action.ID != "privacy" {
			t.Fatalf("settings language value stayed explorable: %+v signal=%v", choice.action, choice.signal)
		}
		named := Action{ID: "named", Type: "tap", Text: "Open", ResourceID: "com.example:id/app_language"}
		if !isLanguageSwitch(named) || isLanguageSettingsActivity("com.example.language/.MainActivity") || !isLanguageSettingsActivity("com.example/.LanguageActivity") {
			t.Fatalf("scope named=%v package=%v class=%v", isLanguageSwitch(named), isLanguageSettingsActivity("com.example.language/.MainActivity"), isLanguageSettingsActivity("com.example/.LanguageActivity"))
		}
		hierarchy := `<hierarchy><node package="example" resource-id="example:id/languageCollectionTile" clickable="true" bounds="[0,0][400,120]">
			<node package="example" class="android.widget.TextView" text="Introductory reading" bounds="[20,20][380,100]"/></node>
			<node package="example" resource-id="example:id/displayLanguagePicker" text="Change" clickable="true" bounds="[0,150][400,220]"/>
			<node package="example" resource-id="example:id/languageCollectionTile" clickable="true" bounds="[0,250][400,350]"/></hierarchy>`
		collection, err := Analyze(hierarchy, "example", Rules{})
		if err != nil || len(collection.Actions) != 1 || collection.Actions[0].Description != "Introductory reading" ||
			isLanguageSwitch(collection.Actions[0]) || collection.FilteredReasons["control_policy"] != 2 {
			t.Fatalf("named content and guarded language controls: %+v err=%v", collection, err)
		}
		option := Action{ID: "japanese", Type: "tap", Text: "日本語", ResourceID: "com.example:id/label"}
		picker := Analysis{Fingerprint: "picker", Actions: []Action{option, notify}}
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "picker", analysis: picker, tried: map[string]bool{}, actionAttempts: map[string]int{}}, picker, "com.example/.LanguageActivity", &runLoop{})
		if choice.action.ID == "japanese" || choice.action.ID == "notify" {
			t.Fatalf("language page remained explorable: %+v", choice.action)
		}
		launchActivity := "com.example/.MainActivity"
		chinese := Action{ID: "zh", Type: "tap", Text: "中文", ResourceID: "com.example:id/zh"}
		english := Action{ID: "en", Type: "tap", Text: "English", ResourceID: "com.example:id/en"}
		confirm := Action{ID: "go", Type: "tap", Text: "继续", ResourceID: "com.example:id/next"}
		launch := Analysis{Fingerprint: "launch-language", appLanguagePrompt: true, Actions: []Action{english, chinese, confirm}}
		launchLoop := &runLoop{}
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "launch-language", analysis: launch, tried: map[string]bool{}, actionAttempts: map[string]int{}}, launch, launchActivity, launchLoop)
		if choice.signal != loopNext || choice.action.ID != "en" {
			t.Fatalf("first-launch language page did not select English: %+v signal=%v", choice.action, choice.signal)
		}
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "launch-language", analysis: launch, tried: map[string]bool{}, actionAttempts: map[string]int{}}, launch, launchActivity, launchLoop)
		if choice.action.ID == "go" {
			t.Fatalf("failed language tap was confirmed: %+v", choice.action)
		}
		launchLoop.startupLanguageAccepted = map[string]string{launchActivity: semanticActionKey(english)}
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "launch-language", analysis: launch, tried: map[string]bool{}, actionAttempts: map[string]int{}}, launch, launchActivity, launchLoop)
		if choice.signal != loopNext || choice.action.ID != "go" {
			t.Fatalf("first-launch language page did not confirm the selected language: %+v signal=%v", choice.action, choice.signal)
		}
		logo := Action{ID: "logo", Type: "tap", ResourceID: "com.example:id/logo"}
		heading := Action{ID: "heading", Type: "tap", Text: "选择语言", ResourceID: "com.example:id/heading"}
		decorated := Analysis{Fingerprint: "launch-decorated", Actions: []Action{logo, heading, english, chinese, confirm}}
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "launch-decorated", analysis: decorated, tried: map[string]bool{}, actionAttempts: map[string]int{}}, decorated, "com.example/.WelcomeActivity", &runLoop{})
		if choice.signal != loopNext || choice.action.ID != "en" {
			t.Fatalf("language page with a blank control did not select English: %+v signal=%v", choice.action, choice.signal)
		}
		simplified := Action{ID: "hans", Type: "tap", Text: "简体中文", ResourceID: "com.example:id/hans"}
		spanish := Action{ID: "es", Type: "tap", Text: "español", ResourceID: "com.example:id/es"}
		chineseOnly := Analysis{Fingerprint: "launch-chinese", appLanguagePrompt: true, Actions: []Action{simplified, spanish, confirm}}
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "launch-chinese", analysis: chineseOnly, tried: map[string]bool{}, actionAttempts: map[string]int{}}, chineseOnly, launchActivity, &runLoop{})
		if choice.signal != loopNext || choice.action.ID != "hans" {
			t.Fatalf("first-launch language page did not select 中文: %+v signal=%v", choice.action, choice.signal)
		}
		settingsLaunch := Analysis{Fingerprint: "settings-language", Actions: []Action{chinese, english, confirm}}
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "settings-language", analysis: settingsLaunch, tried: map[string]bool{}, actionAttempts: map[string]int{}}, settingsLaunch, "com.example/.SettingsActivity", &runLoop{})
		if choice.action.ID == "zh" || choice.action.ID == "en" || choice.action.ID == "go" {
			t.Fatalf("settings language page selected a language: %+v", choice.action)
		}
		play := Action{ID: "play", Type: "tap", Text: "Play", ResourceID: "com.example:id/play"}
		mixed := Analysis{Fingerprint: "filters", Actions: []Action{chinese, english, play}}
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "filters", analysis: mixed, tried: map[string]bool{}, actionAttempts: map[string]int{}}, mixed, launchActivity, &runLoop{})
		if choice.signal != loopNext || choice.action.ID != "play" {
			t.Fatalf("content page blocked an ordinary control: %+v signal=%v", choice.action, choice.signal)
		}
		single := Analysis{Fingerprint: "one-name", Actions: []Action{chip, play}}
		if blocksLanguagePickerTap(launchActivity, single.Actions, chip) {
			t.Fatal("one language name blocked an ordinary page")
		}
		namedValue := Action{ID: "named-value", Type: "tap", Text: "中文", ResourceID: "com.example:id/app_language"}
		resourcePage := Analysis{Fingerprint: "resource-language", Actions: []Action{namedValue, play}}
		if !blocksNamedLanguageResource(launchActivity, resourcePage.Actions, namedValue) {
			t.Fatal("language resource stayed tappable outside a startup language page")
		}
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "resource-language", analysis: resourcePage, tried: map[string]bool{}, actionAttempts: map[string]int{}}, resourcePage, "com.example/.FeedActivity", &runLoop{})
		if choice.signal != loopNext || choice.action.ID != "play" {
			t.Fatalf("language resource was selected: %+v signal=%v", choice.action, choice.signal)
		}
	})

	t.Run("semantic page scope reopens a control on a different page", func(t *testing.T) {
		manager := New(nil, nil, nil)
		now := time.Now().UTC()
		manager.state.Running = true
		manager.state.StartedAt = &now
		activity := "com.example/.MainActivity"
		ordinary := Action{ID: "alpha", Type: "tap", Description: "Alpha", Class: "android.view.ViewGroup"}
		login := Action{ID: "login", Type: "tap", Text: "Sign in", Class: "android.widget.Button"}
		first := Analysis{Fingerprint: "page-a", Actions: []Action{ordinary}}
		choice := manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "a", analysis: first, tried: map[string]bool{}, actionAttempts: map[string]int{}}, first, activity, &runLoop{})
		if choice.action.ID != "alpha" {
			t.Fatalf("first=%+v", choice.action)
		}
		second := Analysis{Fingerprint: "page-b", Actions: []Action{ordinary, login}}
		choice = manager.chooseActionLocked(Config{DurationSeconds: 1800, Seed: 1, EnableScroll: true}, &graphNode{semantic: "b", analysis: second, tried: map[string]bool{}, actionAttempts: map[string]int{}}, second, activity, &runLoop{})
		if choice.signal != loopNext || choice.action.ID != "alpha" {
			t.Fatalf("page-local action was not reopened: %+v signal=%v", choice.action, choice.signal)
		}
	})

	t.Run("a page that was just left is not backed into a loop", func(t *testing.T) {
		now := time.Unix(1_000, 0)
		action, until := nextSurfaceRecovery(now, time.Time{})
		if action != "back" || !until.Equal(now.Add(surfaceCooldown)) {
			t.Fatalf("first=%s until=%s", action, until)
		}
		action, until = nextSurfaceRecovery(now.Add(5*time.Second), until)
		if action != "wait" || !until.Equal(now.Add(surfaceCooldown)) {
			t.Fatalf("reentry=%s until=%s", action, until)
		}
		action, _ = nextSurfaceRecovery(now.Add(surfaceCooldown+time.Second), until)
		if action != "back" {
			t.Fatalf("after cooldown=%s", action)
		}
	})

	t.Run("handoff surfaces leave without exploring them", func(t *testing.T) {
		if !isHandoffSurface("com.android.intentresolver", "com.android.intentresolver/.ChooserActivity", "") || !isHandoffSurface("com.example", "com.example/.ShareSheetActivity", shareSheetHierarchy) {
			t.Fatal("share and chooser surfaces were not recognized")
		}
		if isHandoffSurface("com.example", "com.example/.MainActivity", "") || isHandoffSurface("com.example", "com.example/.SharedPreferencesEditorActivity", shareSheetHierarchy) || isHandoffSurface("com.example.share", "com.example.share/.MainActivity", "") ||
			isHandoffSurface("com.example", "com.example/.ShareActivity", strings.Replace(shareSheetHierarchy, "true", "false", 1)) {
			t.Fatal("ordinary pages were treated as handoff surfaces")
		}
	})

	t.Run("shell dialog backs once then force-stops once", func(t *testing.T) {
		device := &scriptedDevice{}
		manager := New(device, device, device)
		loop := &runLoop{launcherLookupDone: true, launcherComponent: purchaseActivity}
		cold, err := manager.restartExhaustedTarget(context.Background(), Config{Package: "live.shorttv.apps"}, loop, purchaseActivity)
		if err != nil || cold || loop.escapeAttempts != 1 {
			t.Fatalf("cold=%v err=%v attempts=%d", cold, err, loop.escapeAttempts)
		}
		cold, err = manager.restartExhaustedTarget(context.Background(), Config{Package: "live.shorttv.apps"}, loop, purchaseActivity)
		if err != nil || !cold {
			t.Fatalf("second cold=%v err=%v", cold, err)
		}
		cold, err = manager.restartExhaustedTarget(context.Background(), Config{Package: "live.shorttv.apps"}, loop, purchaseActivity)
		if err != nil || cold {
			t.Fatalf("third cold=%v err=%v", cold, err)
		}
		joined := strings.Join(flattenCommands(device.commands), "\n")
		if strings.Count(joined, "input keyevent BACK") != 1 || strings.Count(joined, "am force-stop live.shorttv.apps") != 1 || strings.Contains(joined, "input swipe") {
			t.Fatalf("commands=\n%s", joined)
		}
	})
}

func TestStallSceneCatalog(t *testing.T) {
	now := time.Now()
	until := now.Add(initialAsyncSettleDuration)
	var baseline pageGeneration
	released := false
	routing := pageGeneration{activity: "com.example/.RoutingActivity", windowVersion: "1"}
	if !observeStartup(now, until, routing.activity, &baseline, &released, routing) || released {
		t.Fatal("empty routing page was not held")
	}
	if isAsyncStartupActivity("com.android.launcher/.Launcher") || isAsyncStartupActivity("com.example/.MainActivity") || isAsyncStartupActivity("com.example/.LauncherActivity") || isAsyncStartupActivity("com.example.launch/.MainActivity") || isAsyncStartupActivity("com.example/.startup.ui.VipPaywallActivity") {
		t.Fatal("launcher, ordinary page, or inner class path was held as startup")
	}
	if !isAsyncStartupActivity("com.example/.SplashActivity") || !isAsyncStartupActivity("com.example/.LaunchActivity") {
		t.Fatal("splash or launch page was not a startup page")
	}
	for _, pkg := range []string{
		"com.android.launcher", "com.android.launcher3", "com.google.android.apps.nexuslauncher",
		"com.sec.android.app.launcher", "com.miui.home", "com.mi.android.globallauncher",
		"com.huawei.android.launcher", "com.hihonor.android.launcher", "com.oppo.launcher",
		"net.oneplus.launcher", "com.bbk.launcher2", "com.vivo.launcher",
		"com.transsion.hilauncher", "com.transsion.xoslauncher", "com.transsion.itel.launcher",
		"com.motorola.launcher3", "com.nothing.launcher", "com.lge.launcher2",
		"com.lge.launcher3", "com.asus.launcher", "com.sonymobile.home",
		"com.sonyericsson.home", "com.htc.launcher", "com.meizu.flyme.launcher",
		"cn.nubia.launcher", "com.zte.mifavor.launcher", "com.zui.launcher",
		"com.lenovo.launcher", "com.smartisanos.launcher", "com.blackshark.launcher",
	} {
		if !isHomePackage(pkg) {
			t.Fatalf("system launcher %s was not treated as home", pkg)
		}
	}
	for _, surface := range []string{
		"com.android.launcher3/com.android.launcher3.uioverrides.QuickstepLauncher",
		"com.sec.android.app.launcher/com.sec.android.app.launcher.activities.LauncherActivity",
		"com.miui.home/com.miui.home.launcher.Launcher",
		"com.huawei.android.launcher/com.huawei.android.launcher.unihome.UniHomeLauncher",
		"com.bbk.launcher2/com.bbk.launcher2.Launcher",
		"com.transsion.XOSLauncher/com.android.launcher3.Launcher",
		"com.sonymobile.home/com.sonymobile.home.HomeActivity",
		"com.example/.LauncherActivity",
		"com.example/.QuickstepLauncher",
		"com.example/.HomeActivity",
	} {
		pkg, _, _ := strings.Cut(surface, "/")
		if !isHomeSurface(pkg, surface) {
			t.Fatalf("system launcher %s was not treated as home", surface)
		}
	}
	if isHomePackage("com.example") || isHomePackage("com.example.launcher.settings") || isHomePackage("com.example.launcherhelper") || isHomePackage("com.example.share") {
		t.Fatal("ordinary package was treated as home")
	}
	if isHomeSurface("com.example", "com.example/.MainActivity") || isHomeSurface("com.example", "com.example/.MyLauncherActivity") || isHomeSurface("com.example", "com.example/.ChooserActivityLauncher") {
		t.Fatal("launcher class name was classified from a package or a longer class name")
	}
	ad := "com.example/com.google.android.gms.ads.AdActivity"
	if isHandoffSurface("com.example", ad, "") || !isKnownAdActivity(ad) || isAsyncStartupActivity(ad) {
		t.Fatal("ad playback was classified as a stall surface")
	}
	if !isHandoffSurface("com.example", "com.example/.ShareActivity", shareSheetHierarchy) || isAsyncStartupActivity("com.example/.ShareActivity") {
		t.Fatal("share handoff was not recognized")
	}
	action, quietUntil := nextSurfaceRecovery(now, time.Time{})
	if action != "back" {
		t.Fatalf("first handoff recovery=%s", action)
	}
	if action, _ = nextSurfaceRecovery(now.Add(time.Second), quietUntil); action != "wait" {
		t.Fatalf("handoff reentry=%s", action)
	}
	guard := &cycleGuard{}
	period := 0
	for iteration := 0; iteration < 3; iteration++ {
		period = guard.observe("page-a", "open", "page-b", "page-a")
		period = guard.observe("page-b", "back", "page-a", "page-b")
	}
	if period != 2 {
		t.Fatalf("two-page ping-pong period=%d", period)
	}
}

const purchaseActivity = "live.shorttv.apps/com.startshorts.androidplayer.ui.activity.MainActivity"

type stableActivityDevice struct {
	scriptedDevice
	activity string
}

func (d *stableActivityDevice) ForegroundActivity(context.Context) (string, error) {
	return d.activity, nil
}

func purchaseFailureHierarchy(code string) string {
	return `<hierarchy><node package="live.shorttv.apps" class="android.widget.FrameLayout" bounds="[144,861][1012,1745]" enabled="true" visible-to-user="true"><node package="live.shorttv.apps" class="android.widget.ImageView" resource-id="live.shorttv.apps:id/close_iv" content-desc="Close" bounds="[868,861][1012,1005]" clickable="true" enabled="true" visible-to-user="true"/><node package="live.shorttv.apps" class="android.widget.TextView" text="支付失败 ` + code + `" bounds="[216,1278][940,1357]" enabled="true" visible-to-user="true"/><node package="live.shorttv.apps" class="android.widget.TextView" text="反馈" resource-id="live.shorttv.apps:id/feedback_button" bounds="[216,1565][940,1673]" clickable="true" enabled="true" visible-to-user="true"/></node></hierarchy>`
}

func mustPurchaseFailure(t *testing.T, hierarchy string) SpecialEvent {
	t.Helper()
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecialActivity(hierarchy, "live.shorttv.apps", "live.shorttv.apps", purchaseActivity, policy)
	if err != nil || !found || event.Kind != "purchase_failure" || event.Outcome != "action" || event.Action == nil {
		t.Fatalf("event=%#v found=%v err=%v", event, found, err)
	}
	return event
}
