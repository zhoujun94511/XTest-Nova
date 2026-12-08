package exploration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultLexiconLoadsAllFourteenLocales(t *testing.T) {
	t.Cleanup(func() { _ = ResetDefaultLexicon() })
	if err := ResetDefaultLexicon(); err != nil {
		t.Fatal(err)
	}

	got := LoadedLexiconLocales()
	expected := []string{
		"ar", "de", "en", "es", "fr", "id", "ja",
		"ko", "pt", "ru", "th", "vi", "zh-Hans", "zh-Hant",
	}
	if len(got) != len(expected) {
		t.Fatalf("loaded locales = %v (len %d), want %v (len %d)", got, len(got), expected, len(expected))
	}
	for i, want := range expected {
		if got[i] != want {
			t.Fatalf("locale[%d] = %q, want %q (all=%v)", i, got[i], want, got)
		}
	}
	lex := activeLexicon()
	if len(lex.consentMarkers) == 0 || len(lex.paywallMarkers) == 0 || len(lex.updateDialogMarkers) == 0 || len(lex.authWallMarkers) == 0 {
		t.Fatalf("expected populated scene marker tables")
	}
	if len(lex.accountRemovalMarkers) == 0 || len(lex.purchaseMarkers) == 0 || len(lex.irreversibleWarningMarkers) == 0 ||
		len(lex.sensitiveInputs) == 0 || len(lex.defaultDeniedText) == 0 || len(lex.defaultRecoveryText) == 0 {
		t.Fatalf("expected populated safety tables")
	}
}

func TestLexiconThreeEndCopiesStayByteIdentical(t *testing.T) {
	repoRoot := filepath.Join("..", "..", "..")
	canonicalPath := filepath.Join(repoRoot, "configs", "lexicon", "exploration-lexicon.json")
	canonical, err := os.ReadFile(canonicalPath)
	if err != nil {
		t.Fatalf("read canonical lexicon %s: %v", canonicalPath, err)
	}
	if !bytes.Equal(canonical, defaultLexiconJSON) {
		t.Fatalf("go:embed lexicon_default.json diverged from %s; run scripts/sync-lexicon.ps1", canonicalPath)
	}
	targets := []string{
		filepath.Join(repoRoot, "agent", "internal", "exploration", "lexicon_default.json"),
		filepath.Join(repoRoot, "runner", "src", "main", "resources", "lexicon", "exploration-lexicon.json"),
		filepath.Join(repoRoot, "uiautomator", "test", "src", "main", "assets", "exploration-lexicon.json"),
	}
	for _, target := range targets {
		data, err := os.ReadFile(target)
		if err != nil {
			t.Fatalf("read synced lexicon %s: %v", target, err)
		}
		if !bytes.Equal(canonical, data) {
			t.Fatalf("synced lexicon %s diverged from %s; run scripts/sync-lexicon.ps1", target, canonicalPath)
		}
	}
}

func TestLexiconSubstringMarkersRejectShortASCIITokens(t *testing.T) {
	var doc LexiconDocument
	if err := json.Unmarshal(defaultLexiconJSON, &doc); err != nil {
		t.Fatalf("unmarshal default lexicon: %v", err)
	}
	isShortPureASCII := func(s string) bool {
		trimmed := strings.TrimSpace(s)
		if len(trimmed) == 0 || len(trimmed) > 3 {
			return false
		}
		for i := 0; i < len(trimmed); i++ {
			if trimmed[i] >= 0x80 {
				return false
			}
		}
		return true
	}
	for loc, entry := range doc.Locales {
		substringGroups := map[string][]string{
			"consentMarkers":         entry.ConsentMarkers,
			"consentIntentMarkers":   entry.ConsentIntentMarkers,
			"paywallMarkers":         entry.PaywallMarkers,
			"updateDialogMarkers":    entry.UpdateDialogMarkers,
			"authWallMarkers":        entry.AuthWallMarkers,
			"reviewMarkers":          entry.ReviewMarkers,
			"purchaseFailureMarkers": entry.PurchaseFailureMarkers,
			"billingErrorMarkers":    entry.BillingErrorMarkers,
			"resolverMarkers":        entry.ResolverMarkers,
			"loadFailureMarkers":     entry.LoadFailureMarkers,
		}
		for group, items := range substringGroups {
			for _, item := range items {
				if isShortPureASCII(item) {
					t.Errorf("locale %q group %q contains <=3-byte ASCII substring marker %q (high cross-locale false-positive risk)", loc, group, item)
				}
			}
		}
	}
}

func TestMultilingualPreprocessingAcrossLocales(t *testing.T) {
	t.Cleanup(func() { _ = ResetDefaultLexicon() })
	if err := ResetDefaultLexicon(); err != nil {
		t.Fatal(err)
	}

	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}

	makeDialog := func(pkg, body, btn string) string {
		return fmt.Sprintf(
			`<hierarchy><node package="%s" class="android.widget.FrameLayout" bounds="[0,0][1080,1920]" enabled="true" visible-to-user="true">`+
				`<node package="%s" class="android.widget.TextView" text="%s" bounds="[80,600][1000,820]" enabled="true" visible-to-user="true"/>`+
				`<node package="%s" class="android.widget.Button" text="%s" clickable="true" enabled="true" visible-to-user="true" bounds="[200,1200][880,1340]"/>`+
				`</node></hierarchy>`,
			pkg, pkg, body, pkg, btn,
		)
	}

	cases := []struct {
		name     string
		pkg      string
		body     string
		btn      string
		wantKind string
		wantBtn  string
	}{
		{
			name:     "ja-consent",
			pkg:      "com.example",
			body:     "続行すると利用規約とプライバシーポリシーに同意したことになります",
			btn:      "同意して続行",
			wantKind: "consent",
			wantBtn:  "同意して続行",
		},
		{
			name:     "zh-Hant-consent",
			pkg:      "com.example",
			body:     "點擊繼續即表示同意服務條款與隱私權政策",
			btn:      "同意並繼續",
			wantKind: "consent",
			wantBtn:  "同意並繼續",
		},
		{
			name:     "ko-update-dialog",
			pkg:      "com.example",
			body:     "새로운 버전이 있습니다. 지금 업데이트하시겠습니까?",
			btn:      "나중에",
			wantKind: "update_dialog",
			wantBtn:  "나중에",
		},
		{
			name:     "ar-update-dialog",
			pkg:      "com.example",
			body:     "يتوفر تحديث جديد للتطبيق",
			btn:      "لاحقاً",
			wantKind: "update_dialog",
			wantBtn:  "لاحقاً",
		},
		{
			name:     "es-permission",
			pkg:      "com.google.android.permissioncontroller",
			body:     "¿Permitir que la app acceda a tu ubicación?",
			btn:      "Mientras se usa la app",
			wantKind: "permission",
			wantBtn:  "Mientras se usa la app",
		},
		{
			name:     "ru-permission",
			pkg:      "com.android.permissioncontroller",
			body:     "Разрешить приложению доступ к камере?",
			btn:      "При использовании приложения",
			wantKind: "permission",
			wantBtn:  "При использовании приложения",
		},
		{
			name:     "de-login-wall",
			pkg:      "com.example",
			body:     "Anmelden mit Passwort oder Telefonnummer",
			btn:      "Später",
			wantKind: "auth_wall",
			wantBtn:  "Später",
		},
		{
			name:     "fr-login-wall",
			pkg:      "com.example",
			body:     "Se connecter avec Google ou continuer",
			btn:      "Plus tard",
			wantKind: "auth_wall",
			wantBtn:  "Plus tard",
		},
		{
			name:     "id-load-failure",
			pkg:      "com.example",
			body:     "Tidak ada koneksi internet",
			btn:      "Coba lagi",
			wantKind: "load_failure",
			wantBtn:  "Coba lagi",
		},
		{
			name:     "vi-load-failure",
			pkg:      "com.example",
			body:     "Không có kết nối mạng",
			btn:      "Thử lại",
			wantKind: "load_failure",
			wantBtn:  "Thử lại",
		},
		{
			name:     "th-update-dialog",
			pkg:      "com.example",
			body:     "มีเวอร์ชันใหม่พร้อมอัปเดต",
			btn:      "ไว้ทีหลัง",
			wantKind: "update_dialog",
			wantBtn:  "ไว้ทีหลัง",
		},
		{
			name:     "pt-load-failure",
			pkg:      "com.example",
			body:     "Sem conexão com a internet",
			btn:      "Tentar novamente",
			wantKind: "load_failure",
			wantBtn:  "Tentar novamente",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			xml := makeDialog(tc.pkg, tc.body, tc.btn)
			event, found, err := inspectSpecial(xml, "com.example", tc.pkg, policy)
			if err != nil {
				t.Fatalf("inspectSpecial error: %v", err)
			}
			if !found || event.Kind != tc.wantKind {
				t.Fatalf("got found=%v kind=%q event=%+v, want kind=%q", found, event.Kind, event, tc.wantKind)
			}
			if event.Action == nil || firstNonEmpty(event.Action.Text, event.Action.Description) != tc.wantBtn {
				t.Fatalf("got action=%+v, want button=%q", event.Action, tc.wantBtn)
			}
		})
	}
}

func TestLexiconOverrideAppendsLocaleAndProtectsSafetyFloor(t *testing.T) {
	t.Cleanup(func() { _ = ResetDefaultLexicon() })
	if err := ResetDefaultLexicon(); err != nil {
		t.Fatal(err)
	}

	// 1. Missing override path must be treated as optional no-op.
	missingPath := filepath.Join(t.TempDir(), "does-not-exist.json")
	if err := LoadLexiconFile(missingPath); err != nil {
		t.Fatalf("missing optional lexicon file returned error: %v", err)
	}

	// 2. Malformed override JSON must return an error without corrupting active lexicon.
	if err := ApplyLexiconOverrideJSON([]byte(`{"schemaVersion": "xtest-nova-lexicon/v1", broken`)); err == nil {
		t.Fatalf("expected error on malformed JSON")
	}
	if len(LoadedLexiconLocales()) != 14 {
		t.Fatalf("malformed override corrupted loaded locales: %v", LoadedLexiconLocales())
	}

	// 3. Valid UTF-8 BOM-prefixed override file with replaceLocales=true replaces
	//    scene locales, appends custom safety terms, and NEVER wipes built-in safety floor.
	overrideJSON := "\xef\xbb\xbf" + `{
  "schemaVersion": "xtest-nova-lexicon/v1",
  "replaceLocales": true,
  "safety": {
    "accountRemoval": ["custom purge profile"],
    "purchaseMarkers": ["custom checkout now"],
    "sensitiveInputs": ["custom_secret_code"]
  },
  "locales": {
    "sw": {
      "consentMarkers": ["masharti ya huduma"],
      "consentIntentMarkers": ["kubali masharti"],
      "consentAcceptLabels": ["kubali na endelea"]
    }
  }
}`
	overridePath := filepath.Join(t.TempDir(), "custom-lexicon.json")
	if err := os.WriteFile(overridePath, []byte(overrideJSON), 0o600); err != nil {
		t.Fatalf("write temp override: %v", err)
	}
	if err := LoadLexiconFile(overridePath); err != nil {
		t.Fatalf("LoadLexiconFile failed: %v", err)
	}

	// Verify replaceLocales replaced scene locales with "sw".
	locales := LoadedLexiconLocales()
	if len(locales) != 1 || locales[0] != "sw" {
		t.Fatalf("after replaceLocales, locales = %v, want [sw]", locales)
	}
	policy := SpecialHandling{}
	_ = policy.normalize()
	swXML := `<hierarchy><node package="com.example" class="android.widget.FrameLayout" bounds="[0,0][1080,1920]" enabled="true" visible-to-user="true">` +
		`<node package="com.example" class="android.widget.TextView" text="Kubali masharti ya huduma" bounds="[80,600][1000,820]" enabled="true" visible-to-user="true"/>` +
		`<node package="com.example" class="android.widget.Button" text="Kubali na endelea" clickable="true" enabled="true" visible-to-user="true" bounds="[200,1200][880,1340]"/>` +
		`</node></hierarchy>`
	event, found, err := inspectSpecial(swXML, "com.example", "com.example", policy)
	if err != nil || !found || event.Kind != "consent" || event.Action == nil {
		t.Fatalf("custom locale consent failed: found=%v event=%+v err=%v", found, event, err)
	}

	// Verify built-in safety floor was NOT wiped AND custom safety terms were appended.
	lex := activeLexicon()
	if !containsAny("deleteaccount", lex.accountRemovalMarkers) {
		t.Fatalf("built-in safety floor 'deleteaccount' was wiped by override")
	}
	if !containsAny("custom purge profile", lex.accountRemovalMarkers) {
		t.Fatalf("custom safety term 'custom purge profile' was not merged")
	}
	if !containsAny("confirm purchase", lex.purchaseMarkers) || !containsAny("custom checkout now", lex.purchaseMarkers) {
		t.Fatalf("purchaseMarkers safety merge-append broken")
	}
	if !containsAny("password", lex.sensitiveInputs) || !containsAny("custom_secret_code", lex.sensitiveInputs) {
		t.Fatalf("sensitiveInputs safety merge-append broken")
	}
}

func TestLexiconConcurrentReadsAndReloadAreRaceFree(t *testing.T) {
	t.Cleanup(func() { _ = ResetDefaultLexicon() })
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 20; i++ {
			_ = ResetDefaultLexicon()
		}
	}()
	policy := SpecialHandling{}
	_ = policy.normalize()
	for i := 0; i < 40; i++ {
		_, _, _ = inspectSpecial(termsHierarchy, "com.example", "com.example", policy)
	}
	<-done
}

func TestSecondPassLexiconRegressionGuards(t *testing.T) {
	t.Cleanup(func() { _ = ResetDefaultLexicon() })
	if err := ResetDefaultLexicon(); err != nil {
		t.Fatal(err)
	}

	// 1. paymentSubmitControl must block actual submit labels (including
	//    "Confirm Purchase" / "确认购买" / localized verbs) without flagging
	//    non-submit confirmation context headers like "Order info" / "订单信息".
	for _, label := range []string{"Confirm Purchase", "确认购买", "Pay now", "立即支付", "今すぐ支払う", "Pagar ahora"} {
		if !paymentSubmitControl(Action{Type: "tap", Text: label}) {
			t.Errorf("paymentSubmitControl missed submit label %q", label)
		}
	}
	for _, benign := range []string{"Order info", "订单信息", "注文情報", "주문 정보"} {
		if paymentSubmitControl(Action{Type: "tap", Text: benign}) {
			t.Errorf("paymentSubmitControl falsely flagged non-submit header %q", benign)
		}
	}

	// 2. Vietnamese "Cài đặt" (Settings) must not be blocked by defaultDeniedText.
	if containsAny("cài đặt", activeLexicon().defaultDeniedText) {
		t.Errorf("defaultDeniedText must not block bare Vietnamese Settings label 'cài đặt'")
	}

	// 3. English visionAvoid must retain word-boundary-matched "ad" and "ads".
	var doc LexiconDocument
	if err := json.Unmarshal(defaultLexiconJSON, &doc); err != nil {
		t.Fatal(err)
	}
	enAvoid := doc.Locales["en"].VisionAvoid
	if !oneOf("ad", enAvoid...) || !oneOf("ads", enAvoid...) {
		t.Errorf("en.visionAvoid missing 'ad'/'ads': %v", enAvoid)
	}

	// 4. Third-pass guards: subscriptionSubmitLabel punctuation normalization
	//    (including French "S'abonner"), non-ambiguous feedback terms in
	//    defaultDeniedText, zh-Hant orthography, and 14-locale ad content detection.
	for _, sub := range []string{"S'abonner", "Trial & Subscribe", "试用&订阅", "One-Time Purchase!"} {
		if !subscriptionSubmitLabel(sub) {
			t.Errorf("subscriptionSubmitLabel missed %q", sub)
		}
	}
	for _, benign := range []string{"comentarios", "phản hồi", "ملاحظات"} {
		if containsAny(benign, activeLexicon().defaultDeniedText) {
			t.Errorf("defaultDeniedText falsely blocked ordinary label %q", benign)
		}
	}
	for _, feedback := range []string{"enviar comentarios", "gửi phản hồi", "إرسال ملاحظات"} {
		if !containsAny(feedback, activeLexicon().defaultDeniedText) {
			t.Errorf("defaultDeniedText missed feedback label %q", feedback)
		}
	}
	if !oneOf("簡體中文", doc.Locales["zh-Hant"].LanguageOptionLabels...) {
		t.Errorf("zh-Hant.languageOptionLabels missing proper traditional '簡體中文'")
	}
	if !hasAdContentEvidence("広告") || !hasAdContentEvidence("Publicité") || !hasAdContentEvidence("Реклама") || !hasAdContentEvidence("โฆษณา") {
		t.Errorf("hasAdContentEvidence missed localized ad marker")
	}
	if hasAdContentEvidence("close add menu") {
		t.Errorf("hasAdContentEvidence falsely matched 'close add menu'")
	}
}

func buildLexiconBenchHierarchy(n int) string {
	var b strings.Builder
	b.WriteString(`<hierarchy rotation="0"><node index="0" text="" resource-id="" class="android.widget.FrameLayout" package="com.example" content-desc="" checkable="false" checked="false" clickable="false" enabled="true" focusable="false" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" visible-to-user="true" bounds="[0,0][1080,2400]">`)
	for i := 0; i < n; i++ {
		y0 := (i%20)*100 + 100
		y1 := y0 + 80
		fmt.Fprintf(&b, `<node index="%d" text="Episode Item Title %d" resource-id="com.example:id/card_item_%d" class="android.widget.TextView" package="com.example" content-desc="Episode Card %d" checkable="false" checked="false" clickable="true" enabled="true" focusable="true" focused="false" scrollable="false" long-clickable="false" password="false" selected="false" visible-to-user="true" bounds="[20,%d][1060,%d]"/>`, i, i, i, i, y0, y1)
	}
	b.WriteString(`</node></hierarchy>`)
	return b.String()
}

func BenchmarkAnalyze250Nodes(b *testing.B) {
	xml := buildLexiconBenchHierarchy(250)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Analyze(xml, "com.example", Rules{}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkInspectSpecial250Nodes(b *testing.B) {
	xml := buildLexiconBenchHierarchy(250)
	policy := SpecialHandling{}
	_ = policy.normalize()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := inspectSpecialActivity(xml, "com.example", "com.example", "com.example/.MainActivity", policy); err != nil {
			b.Fatal(err)
		}
	}
}
