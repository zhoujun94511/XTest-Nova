package exploration

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"
)

func TestPackageNamespaceDoesNotChangeExplorationDecisions(t *testing.T) {
	const tree = `<hierarchy><node package="PKG" class="PKG.Panel" bounds="[0,0][500,900]">
		<node package="PKG" class="PKG.Row" resource-id="PKG:id/details" text="Details" clickable="true" bounds="[20,30][180,100]"/>
		<node package="PKG" class="android.widget.EditText" resource-id="PKG:id/note" bounds="[20,150][180,220]"/>
		</node></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	for _, pkg := range []string{"org.example", "org.install.catalog", "org.download.viewer", "org.pin.notes", "org.search.notes", "org.cloud.billing", "org.premium.catalog", "org.adview.catalog", "org.edittext.catalog"} {
		t.Run(pkg, func(t *testing.T) {
			xml := strings.ReplaceAll(tree, "PKG", pkg)
			event, found, err := inspectSpecialActivity(xml, pkg, pkg, pkg+"/.Main", policy)
			if err != nil || found {
				t.Errorf("ordinary page produced scene %q, err=%v", event.Kind, err)
			}
			a, err := Analyze(xml, pkg, Rules{})
			if err != nil || len(a.Actions) != 2 {
				t.Fatalf("actions=%+v, filtered=%v, err=%v", a.Actions, a.FilteredReasons, err)
			}
			if !navigationControl(a.Actions[0]) || a.Actions[0].ResourceID != pkg+":id/details" ||
				a.Actions[1].Type != "input" || a.Actions[1].InputKind != "ascii_short" {
				t.Errorf("actions=%+v", a.Actions)
			}
		})
	}
	const id = "org.example:id/icon"
	if allowed("", "", id, Rules{DenyText: []string{id}}) || !allowed("", "", id, Rules{AllowText: []string{id}}) {
		t.Fatal("explicit resource rules must still match qualified names")
	}
}

func TestNumericPickerSamplesEachColumnAcrossVisibleRows(t *testing.T) {
	const pkg, activity = "test.app", "test.app/.Editor"
	column := func(class string, left int, values ...string) string {
		var rows strings.Builder
		for i, value := range values {
			fmt.Fprintf(&rows, `<node class="android.view.View" clickable="true" bounds="[%d,%d][%d,%d]"><node text="%s"/></node>`,
				left, i*20, left+100, (i+1)*20, value)
		}
		return `<node class="` + class + `">` + rows.String() + `</node>`
	}
	page := func(body string) Analysis {
		t.Helper()
		a, err := Analyze(`<hierarchy><node package="test.app">`+body+`</node></hierarchy>`, pkg, Rules{})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	const wheel = "android.widget.SeekBar"
	first := page(column(wheel, 0, "1", "2", "3") + column(wheel, 150, "1", "2"))
	last := page(column(wheel, 0, "٨", "٩") + column(wheel, 150, "１", "２", "３"))
	scene := semanticStateKey(first, activity)
	if scene != semanticStateKey(last, activity) {
		t.Fatal("changing visible values or row count created a fresh sampling budget")
	}
	manager, config := New(nil, nil, nil), DefaultConfig()
	loop := &runLoop{pending: -1}
	selected := map[int]bool{}
	for _, a := range []Analysis{first, last} {
		node := &graphNode{analysis: a, semantic: scene, activity: activity}
		choice := manager.chooseActionLocked(config, node, a, activity, loop)
		action := choice.action
		if !numericPickerValue(action.Description) || action.PickerColumn == 0 || selected[action.PickerColumn] {
			t.Fatalf("expected a fresh numeric column, got %+v", action)
		}
		selected[action.PickerColumn] = true
		manager.markSemanticAction(activity, scene, action)
	}
	node := &graphNode{analysis: last, activity: activity, semantic: scene}
	if usable, blocked := manager.candidateCountsLocked(node, activity); usable != 0 || blocked != len(last.Actions) {
		t.Fatalf("both columns were sampled: usable=%d blocked=%d", usable, blocked)
	}
	for _, ctrl := range []string{"android.widget.LinearLayout", "androidx.recyclerview.widget.RecyclerView", "android.widget.NumberPicker"} {
		a := page(column(ctrl, 0, "1", "2", "unit"))
		for _, action := range a.Actions {
			want := ctrl == "android.widget.NumberPicker" && numericPickerValue(action.Description)
			if (action.PickerColumn != 0) != want {
				t.Fatalf("wrong column scope for %s: %+v", ctrl, action)
			}
		}
	}
}

const sampleHierarchy = `<hierarchy rotation="0"><node package="com.example" class="android.widget.FrameLayout" bounds="[0,0][1080,1920]" clickable="false" enabled="true"><node package="com.example" class="android.widget.Button" resource-id="com.example:id/safe" text="继续" bounds="[10,20][210,120]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" resource-id="com.example:id/delete" text="删除账户" bounds="[10,140][210,240]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.android.systemui" class="android.widget.Button" text="允许" bounds="[10,260][210,360]" clickable="true" enabled="true" visible-to-user="true"/></node></hierarchy>`

func TestAnalyzeFiltersDangerousAndForeignNodes(t *testing.T) {
	analysis, err := Analyze(sampleHierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if analysis.NodeCount != 4 || analysis.Filtered != 2 || len(analysis.Actions) != 1 {
		t.Fatalf("analysis = %#v", analysis)
	}
	if action := analysis.Actions[0]; action.Text != "继续" || action.X != 110 || action.Y != 70 {
		t.Fatalf("action = %#v", action)
	}
}

func TestAnalyzeFindsActiveSystemOverlayUnderTargetFocus(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.android.systemui" window-id="NotificationShade" window-active="true" window-focused="true" bounds="[0,0][1080,2400]"/></hierarchy>`
	analysis, err := Analyze(hierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if analysis.TargetNodeCount != 0 {
		t.Fatalf("target nodes=%d", analysis.TargetNodeCount)
	}
	if packageName, activity, found := analysis.activeSystemOverlay("com.example"); !found || packageName != "com.android.systemui" || activity != "NotificationShade" {
		t.Fatalf("overlay=%q activity=%q found=%v windows=%+v", packageName, activity, found, analysis.Windows)
	}
}

func TestAnalyzeRootlessActiveSystemOverlayUnderTargetFocus(t *testing.T) {
	hierarchy := `<hierarchy><window package="NotificationShade" window-id="NotificationShade" window-active="true" window-focused="true"/><node package="com.example" window-id="target" bounds="[0,0][1080,2400]"/></hierarchy>`
	analysis, err := Analyze(hierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if packageName, _, found := analysis.activeSystemOverlay("com.example"); !found || packageName != "NotificationShade" {
		t.Fatalf("overlay=%q found=%v windows=%+v", packageName, found, analysis.Windows)
	}
}

func TestAnalyzeFindsActiveSettingsSurfaceUnderTargetFocus(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.android.settings" window-id="com.android.settings/.Settings" window-active="true" window-focused="true" bounds="[0,0][1080,2400]"/></hierarchy>`
	analysis, err := Analyze(hierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if packageName, activity, found := analysis.activeSystemOverlay("com.example"); !found || packageName != "com.android.settings" || activity != "com.android.settings/.Settings" {
		t.Fatalf("overlay=%q activity=%q found=%v windows=%+v", packageName, activity, found, analysis.Windows)
	}
}

func TestFilteredReasonsFollowObservationAndArchive(t *testing.T) {
	const pkg = "com.example"
	const activity = pkg + "/.Main"
	const hierarchy = `<hierarchy><node package="com.example" class="Layout" bounds="[0,0][500,500]">
	<node package="other.app" clickable="true" bounds="[0,0][100,50]"/>
	<node package="com.example" clickable="true" enabled="false" visible-to-user="false" bounds="[0,0][100,50]"/>
	<node package="com.example" clickable="true" visible-to-user="false" bounds="[0,0][100,50]"/>
	<node package="com.example" clickable="true" password="true" bounds="[0,0][100,50]"/>
	<node package="com.example" clickable="true" bounds="[0,0][0,0]"/>
	<node package="com.example" clickable="true" resource-id="com.example:id/native_ad" bounds="[0,0][100,50]"/>
	<node package="com.example" clickable="true" text="Install" bounds="[0,0][100,50]"/>
	<node package="com.example" clickable="true" text="Edit" bounds="[0,50][100,100]"/>
	<node package="com.example" clickable="true" text="Read" bounds="[0,100][100,150]"/>
	</node></hierarchy>`
	a, err := Analyze(hierarchy, pkg, Rules{})
	if err != nil {
		t.Fatal(err)
	}
	page := pageExclusions{areas: []Bounds{{Left: 0, Top: 50, Right: 100, Bottom: 100}}}
	page.filter(&a)
	want := map[string]int{"foreign_package": 1, "disabled": 1, "not_visible": 1, "password": 1,
		"invalid_bounds": 1, "embedded_ad": 1, "control_policy": 1, "page_exclusion": 1}
	if a.Filtered != 8 || !maps.Equal(a.FilteredReasons, want) || len(a.Actions) != 1 || a.Actions[0].Text != "Read" {
		t.Fatalf("filtered=%d reasons=%v actions=%v", a.Filtered, a.FilteredReasons, a.Actions)
	}
	m := New(nil, nil, nil)
	loop := &runLoop{pending: -1}
	m.recordPageLocked(Config{Package: pkg}, &a, activity, loop)
	state, graph := m.State(), m.Graph().States[0]
	if !maps.Equal(state.CurrentFilteredReasons, want) || !maps.Equal(graph.FilteredReasons, want) ||
		state.CurrentFilteredCount != a.Filtered || graph.FilteredCount != a.Filtered {
		t.Fatalf("snapshots lost reasons: state=%v graph=%v", state.CurrentFilteredReasons, graph.FilteredReasons)
	}
	clear(state.CurrentFilteredReasons)
	clear(graph.FilteredReasons)
	if !maps.Equal(m.State().CurrentFilteredReasons, want) || !maps.Equal(m.Graph().States[0].FilteredReasons, want) {
		t.Fatal("mutating returned snapshots changed the archived counts")
	}
	missing, err := Analyze(`<hierarchy><node package="other.app" clickable="true" bounds="[0,0][10,10]"/></hierarchy>`, pkg, Rules{})
	if err != nil {
		t.Fatal(err)
	}
	m.observeTargetWindow(loop, true, missing, time.Now())
	if got := m.State(); got.CurrentFilteredCount != 1 || !maps.Equal(got.CurrentFilteredReasons, map[string]int{"foreign_package": 1}) {
		t.Fatalf("missing target window retained a previous page's filters: %v", got.CurrentFilteredReasons)
	}
	var legacy GraphState
	if err := json.Unmarshal([]byte(`{"filteredCount":8}`), &legacy); err != nil || legacy.FilteredCount != 8 || legacy.FilteredReasons != nil {
		t.Fatalf("old graph snapshot: %+v, error=%v", legacy, err)
	}
}

func TestAnalyzeKeepsRechargeAndPaymentProviderEntrypointsExplorable(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.Button" resource-id="com.example:id/top_up" text="Top Up" bounds="[0,0][200,100]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.view.ViewGroup" resource-id="com.example:id/cl_stripe" bounds="[0,120][200,220]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" text="继续浏览" bounds="[0,240][200,340]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	analysis, err := Analyze(hierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.Actions) != 3 || analysis.Filtered != 0 {
		t.Fatalf("analysis=%#v", analysis)
	}
}

func TestAnalyzeBlocksInstallAndDownloadCallsToAction(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.Button" text="安装" bounds="[0,0][200,100]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" resource-id="com.example:id/download_app" text="Continue" bounds="[0,120][200,220]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" text="开始游戏" bounds="[0,240][200,340]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	analysis, err := Analyze(hierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.Actions) != 1 || analysis.Actions[0].Text != "开始游戏" || analysis.Filtered != 2 {
		t.Fatalf("analysis=%#v", analysis)
	}
}

func TestFingerprintScrubsDynamicDigits(t *testing.T) {
	first, err := Analyze(sampleHierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := Analyze(stringReplace(sampleHierarchy, "继续", "继续 12345"), "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	third, err := Analyze(stringReplace(sampleHierarchy, "继续", "继续 67890"), "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if second.Fingerprint != third.Fingerprint || first.Fingerprint == "" {
		t.Fatalf("unstable fingerprints: %s %s %s", first.Fingerprint, second.Fingerprint, third.Fingerprint)
	}
}

func TestAllowList(t *testing.T) {
	analysis, err := Analyze(sampleHierarchy, "com.example", Rules{AllowResourcePrefixes: []string{"com.example:id/other"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.Actions) != 0 {
		t.Fatalf("actions = %#v", analysis.Actions)
	}
}

func TestScrollableNodeCreatesBoundedForwardSwipe(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.ScrollView" resource-id="com.example:id/list" bounds="[0,100][1080,1800]" scrollable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	analysis, err := Analyze(hierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.Actions) != 1 {
		t.Fatalf("actions = %#v", analysis.Actions)
	}
	action := analysis.Actions[0]
	if action.Type != "swipe" || action.Direction != "forward" || action.Y <= action.EndY || action.X != action.EndX {
		t.Fatalf("swipe = %#v", action)
	}
}

func TestWebViewContainerIsNotClickedButAccessibleChildrenRemain(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.webkit.WebView" bounds="[0,0][1080,1800]" clickable="true" enabled="true" visible-to-user="true"><node package="com.example" class="android.widget.Button" text="Learn more" bounds="[20,100][300,200]" clickable="true" enabled="true" visible-to-user="true"/></node></hierarchy>`
	analysis, err := Analyze(hierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.Actions) != 1 || analysis.Actions[0].Text != "Learn more" {
		t.Fatalf("actions = %#v", analysis.Actions)
	}
}

func TestSafePopupActionIsMarkedForRecovery(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.Button" text="稍后" bounds="[0,0][200,100]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	analysis, err := Analyze(hierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.Actions) != 1 || !analysis.Actions[0].Recovery {
		t.Fatalf("recovery action = %#v", analysis.Actions)
	}
}

func TestEditableFieldCreatesBoundedInputCorpusAndNormalizesProbeFingerprint(t *testing.T) {
	empty := `<hierarchy><node package="com.example" class="android.widget.EditText" resource-id="com.example:id/search" text="" bounds="[20,100][900,220]" clickable="true" focusable="true" enabled="true" visible-to-user="true" password="false"/></hierarchy>`
	strategy := InputStrategy{CasesPerField: maxInputCasesPerField, MaxLength: defaultInputMaxLength}
	analysis, err := AnalyzeWithInputStrategy(empty, "com.example", Rules{}, 0, strategy)
	if err != nil {
		t.Fatal(err)
	}
	if analysis.InputFields != 1 || len(analysis.Actions) != maxInputCasesPerField {
		t.Fatalf("analysis = %#v", analysis)
	}
	expectedKinds := map[string]bool{"empty": true, "ascii_min": true, "ascii_boundary_minus_1": true, "ascii_boundary": true, "ascii_boundary_plus_1": true, "cjk": true, "symbols": true, "emoji": true, "mixed": true, "numeric_decimal": true, "email_valid": true, "email_invalid": true}
	seen := map[string]bool{}
	for index, action := range analysis.Actions {
		if action.Type != "input" || action.InputKind == "" || seen[action.InputKind] {
			t.Fatalf("input action %d = %#v", index, action)
		}
		seen[action.InputKind] = true
	}
	for kind := range expectedKinds {
		if !seen[kind] {
			t.Fatalf("missing equivalence class %s", kind)
		}
	}
	firstProbe := stringReplace(empty, `text=""`, `text="Nova123"`)
	secondProbe := stringReplace(empty, `text=""`, `text="测试"`)
	first, _ := AnalyzeWithInputStrategy(firstProbe, "com.example", Rules{}, 0, strategy)
	second, _ := AnalyzeWithInputStrategy(secondProbe, "com.example", Rules{}, 0, strategy)
	if first.Fingerprint != second.Fingerprint {
		t.Fatalf("probe values created distinct fingerprints: %s != %s", first.Fingerprint, second.Fingerprint)
	}
	if len(first.Actions) != len(second.Actions) {
		t.Fatalf("probe value changed corpus size: %d != %d", len(first.Actions), len(second.Actions))
	}
	for index := range first.Actions {
		if first.Actions[index].ID != second.Actions[index].ID || first.Actions[index].Text != second.Actions[index].Text {
			t.Fatalf("probe value changed generated corpus at %d", index)
		}
	}
	shrunk, _ := AnalyzeWithInputStrategy(stringReplace(firstProbe, `[20,100][900,220]`, `[20,100][805,220]`), "com.example", Rules{}, 0, strategy)
	ids := func(value Analysis) map[string]bool {
		result := map[string]bool{}
		for _, action := range value.Actions {
			result[action.ID] = true
		}
		return result
	}
	if len(shrunk.Actions) != len(first.Actions) || len(ids(shrunk)) != len(ids(first)) {
		t.Fatalf("field resize changed input corpus: %#v %#v", first.Actions, shrunk.Actions)
	}
	for id := range ids(first) {
		if !ids(shrunk)[id] {
			t.Fatalf("field resize changed input action id %s", id)
		}
	}
	shifted, _ := AnalyzeWithInputStrategy(stringReplace(firstProbe, `[20,100][900,220]`, `[20,500][900,620]`), "com.example", Rules{}, 0, strategy)
	for id := range ids(first) {
		if !ids(shifted)[id] {
			t.Fatalf("viewport movement changed anchored input action id %s", id)
		}
	}
}

func TestGeneratedInputCorpusIsSeededBoundedAndReproducible(t *testing.T) {
	strategy := InputStrategy{CasesPerField: maxInputCasesPerField, MaxLength: 64}
	first := generateInputProbes(42, strategy, "search-field")
	repeated := generateInputProbes(42, strategy, "search-field")
	otherSeed := generateInputProbes(43, strategy, "search-field")
	if len(first) != maxInputCasesPerField || len(repeated) != len(first) || len(otherSeed) != len(first) {
		t.Fatalf("unexpected corpus sizes: %d %d %d", len(first), len(repeated), len(otherSeed))
	}
	different := false
	lengths := map[string]int{}
	for index := range first {
		if first[index] != repeated[index] {
			t.Fatalf("same seed was not reproducible at %d", index)
		}
		if first[index].Text != otherSeed[index].Text {
			different = true
		}
		if len([]rune(first[index].Text)) > strategy.MaxLength {
			t.Fatalf("probe exceeded max length: %#v", first[index])
		}
		lengths[first[index].Kind] = len([]rune(first[index].Text))
	}
	if !different {
		t.Fatal("different seeds generated the same corpus")
	}
	if lengths["empty"] != 0 || lengths["ascii_min"] != 1 || lengths["ascii_boundary_minus_1"] != 31 || lengths["ascii_boundary"] != 32 || lengths["ascii_boundary_plus_1"] != 33 || lengths["ascii_max"] != 64 {
		t.Fatalf("boundary lengths = %#v", lengths)
	}
	for _, probe := range generateInputProbes(42, InputStrategy{CasesPerField: maxInputCasesPerField, MaxLength: 4}, "small-field") {
		if len([]rune(probe.Text)) > 4 {
			t.Fatalf("small max length was ignored: %#v", probe)
		}
	}
}

func TestSensitiveEditableFieldsAreExcluded(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.EditText" resource-id="com.example:id/password" bounds="[0,0][500,100]" clickable="true" enabled="true" visible-to-user="true" password="true"/><node package="com.example" class="android.widget.EditText" resource-id="com.example:id/otp_code" bounds="[0,120][500,220]" clickable="true" enabled="true" visible-to-user="true" password="false"/></hierarchy>`
	analysis, err := Analyze(hierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if analysis.InputFields != 0 || len(analysis.Actions) != 0 {
		t.Fatalf("sensitive inputs escaped filtering: %#v", analysis)
	}
}

func TestDefaultInputUsesAccessibleFieldPurpose(t *testing.T) {
	for _, tc := range []struct{ attributes, sibling, kind string }{
		{`input-type="8194"`, "", "decimal_positive"},
		{`input-type="2"`, "", "numeric_positive"},
		{`input-type="33"`, "", "email_valid"},
		{`hint="Search by keyword"`, "", "search_prefix"},
		{"", "Quantity", "numeric_positive"},
		{`hint="Serving instructions"`, "", "ascii_short"},
		{`hint="份量说明"`, "", "ascii_short"},
		{`input-type="2" hint="Serving"`, "", "numeric_positive"},
		{`text="100"`, "", "numeric_positive"},
		{`input-type="129"`, "", ""},
		{`hint="Password"`, "", ""},
		{"", "Verification code", ""},
		{`resource-id="test:id/smsCodeInput"`, "", ""},
		{`resource-id="test:id/verification_code"`, "", ""},
		{`hint="One-time code"`, "", ""},
		{`resource-id="one.smscode:id/postalCode" hint="Postal code"`, "", "ascii_short"},
		{`hint="Notes"`, "", "ascii_short"},
	} {
		body := `<node package="test" class="android.widget.EditText" bounds="[0,10][200,30]" editable="true" visible-to-user="true" ` + tc.attributes + `/>`
		if tc.sibling != "" {
			body += `<node package="test" text="` + tc.sibling + `" bounds="[0,0][200,10]" visible-to-user="true"/>`
		}
		page, err := Analyze(`<hierarchy><node package="test">`+body+`</node></hierarchy>`, "test", Rules{})
		if err != nil {
			t.Fatal(err)
		}
		if tc.kind == "" && len(page.Actions) == 0 {
			continue
		}
		if len(page.Actions) != 1 || page.Actions[0].InputKind != tc.kind {
			t.Errorf("%+v: got %+v", tc, page.Actions)
		}
	}
}

func TestMinorScrollableRegionIsFiltered(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.ScrollView" bounds="[0,0][1080,2000]" scrollable="true" enabled="true" visible-to-user="true"><node package="com.example" class="android.view.View" bounds="[0,1700][1080,2000]" scrollable="true" enabled="true" visible-to-user="true"/></node></hierarchy>`
	analysis, err := Analyze(hierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.Actions) != 1 || analysis.Actions[0].Bounds.Top != 0 {
		t.Fatalf("scroll targets = %#v", analysis.Actions)
	}
}

func TestBottomTabsInheritChildLabels(t *testing.T) {
	hierarchy := `<hierarchy>` +
		`<node package="com.example" class="android.view.ViewGroup" bounds="[0,2200][231,2462]" clickable="true" enabled="true" visible-to-user="true"><node package="com.example" class="android.widget.TextView" text="Inbox" bounds="[40,2320][190,2400]" clickable="false" enabled="true" visible-to-user="true"/></node>` +
		`<node package="com.example" class="android.view.ViewGroup" bounds="[462,2200][693,2462]" clickable="true" enabled="true" visible-to-user="true"><node package="com.example" class="android.widget.TextView" text="Profile" bounds="[500,2320][650,2400]" clickable="false" enabled="true" visible-to-user="true"/></node>` +
		`</hierarchy>`
	analysis, err := Analyze(hierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, action := range analysis.Actions {
		keys[semanticActionKey(action)] = true
		if action.Description != "Inbox" && action.Description != "Profile" {
			t.Fatalf("action = %#v", action)
		}
	}
	if len(keys) != 2 {
		t.Fatalf("keys = %#v", keys)
	}
}

func stringReplace(value, old, replacement string) string {
	for i := 0; i+len(old) <= len(value); i++ {
		if value[i:i+len(old)] == old {
			return value[:i] + replacement + value[i+len(old):]
		}
	}
	return value
}
