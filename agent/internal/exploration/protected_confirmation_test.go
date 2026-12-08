package exploration

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestVerificationCodeRequestRequiresVisibleCommand(t *testing.T) {
	for _, group := range []struct {
		block  bool
		labels []string
	}{
		{true, []string{"獲取驗證碼", "发送验证码", "重新發送簡訊驗證碼", "请求短信验证码", "重发动态码",
			"Send verification code", "Get an OTP", "REQUEST A NEW SMS CODE", "Resend code", "Send me a one-time password"}},
		{false, []string{"驗證碼", "查看获取验证码帮助", "如何獲取驗證碼", "重新发送验证码说明", "輸入驗證碼",
			"How to get a verification code", "Verification code help", "Get verification code examples", "Request code review",
			"Get source code", "Get code", "Send promo code", "Resend", "Details"}},
	} {
		for _, label := range group.labels {
			for _, a := range []Action{{Type: "tap", Text: label}, {Type: "tap", Description: label}} {
				a.Bounds = Bounds{0, 0, 100, 80}
				a.ResourceID = "sample:id/send_verification_code"
				risk, _ := actionPolicyRisk(a, nil)
				if allowed(a.Text, a.Description, a.ResourceID, Rules{}) == group.block || (risk == "dangerous") != group.block {
					t.Errorf("label %q, policy risk %q, expected block %v", label, risk, group.block)
				}
				if group.block && forwardBeforeBack(a, nil) {
					t.Errorf("promoted request %q over visible Back", label)
				}
			}
		}
	}
}

func TestVerificationCodeRequestOwnerAndFallback(t *testing.T) {
	const tree = `<hierarchy><node package="sample" class="android.widget.FrameLayout" bounds="[0,0][300,400]">
	<node package="sample" clickable="true" long-clickable="true" bounds="[0,50][300,110]">
	<node package="sample" text="獲取驗證碼" bounds="[20,60][90,100]"/></node>
	<node package="sample" clickable="true" text="查看驗證碼說明" bounds="[0,130][300,180]"/>
	<node package="sample" clickable="true" content-desc="Back" bounds="[0,220][300,260]"/>
	</node></hierarchy>`
	analysis, err := Analyze(tree, "sample", Rules{})
	if err != nil || len(analysis.Actions) != 2 || analysis.Actions[0].Text != "查看驗證碼說明" || analysis.Actions[1].Description != "Back" {
		t.Fatalf("ordinary candidates %+v, error %v", analysis.Actions, err)
	}
	page := pageExclusions{automatic: true}
	cfg := Config{Package: "sample"}
	if err := page.update(cfg, "sample/.Main", tree); err != nil {
		t.Fatal(err)
	}
	page.filter(&analysis)
	if !analysis.unsafeForBlindGestures || page.blocks(analysis.Actions[0]) || !forwardBeforeBack(analysis.Actions[0], &page) ||
		page.blocks(analysis.Actions[1]) || !page.blocks(Action{Type: "tap", X: 250, Y: 80}) {
		t.Fatalf("request bounds or sibling actions: %+v %+v", page.codeRequests, analysis.Actions)
	}
	if err := page.update(cfg, "sample/.Main", strings.Replace(tree, "獲取驗證碼", "Details", 1)); err != nil || page.blocks(Action{Type: "tap", X: 250, Y: 80}) {
		t.Fatal("request guard leaked across captures", err)
	}
}

func TestProtectPaymentOutcomeAnswers(t *testing.T) {
	const tree = `<hierarchy><node package="example" bounds="[0,0][300,400]">
	<node text="QUESTION" bounds="[0,0][260,50]"/>
	<node clickable="true" bounds="[0,60][260,110]"><node text="YES" bounds="[20,70][240,100]"/></node>
	<node clickable="true" text="NO" bounds="[0,130][260,180]"/>
	<node clickable="true" content-desc="Close" bounds="[270,0][300,40]"/>
	</node></hierarchy>`
	for _, tc := range []struct {
		prompt, yes, no string
		block           bool
	}{
		{"是否已付款？", "已付款", "未付款", true},
		{"Was the payment processed successfully?", "Payment successful", "Unpaid", true},
		{"Order history", "Payment successful", "Unpaid", false},
		{"Was your payment successful?", "Read more", "Close", false},
		{"Order completed", "Payment successful", "Continue", false},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			body := strings.NewReplacer("QUESTION", tc.prompt, "YES", tc.yes, "NO", tc.no).Replace(tree)
			page := pageExclusions{automatic: true}
			if err := page.update(Config{Package: "example"}, "example/.Checkout", body); err != nil {
				t.Fatal(err)
			}
			actions := Analysis{Actions: []Action{{Type: "tap", X: 10, Y: 90}, {Type: "tap", X: 10, Y: 150}, {Type: "tap", X: 280, Y: 20}}}
			for i, a := range actions.Actions {
				if got := page.blocks(a); got != (tc.block && i < 2) {
					t.Fatalf("blocked %d = %v", i, got)
				}
			}
			page.filter(&actions)
			if tc.block && (len(actions.Actions) != 1 || actions.Actions[0].X != 280 || actions.FilteredReasons["payment_submission"] != 2) {
				t.Fatalf("neutral dismissal and protected answers: %+v", actions)
			}
		})
	}
}

func TestPricedPurchaseSubmitWithoutOtherOfferControls(t *testing.T) {
	for _, tc := range []struct {
		label string
		block bool
	}{
		{"使用US$4.49购买", true}, {"Buy for $4.49", true}, {"Purchase now for 4,49 €", true},
		{"Pay ₹399", true}, {"以 HK$38 購買", true}, {"支付 ¥30", true},
		{"$4.49", false}, {"Compare prices from US$4.49", false}, {"How to buy for $4.49", false},
		{"Buy for $4.49 or compare other plans", false}, {"使用US$4.49购买的说明", false}, {"查看购买价格 ¥30", false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			xml := `<hierarchy><node package="example" clickable="true" bounds="[0,40][300,100]" text="` + tc.label + `"/></hierarchy>`
			page := &pageExclusions{automatic: true}
			if err := page.update(Config{Package: "example"}, "example/.Content", xml); err != nil {
				t.Fatal(err)
			}
			action := Action{Type: "tap", Text: tc.label, X: 150, Y: 70}
			if page.blocks(action) != tc.block || paymentSubmitControl(action) != tc.block {
				t.Fatalf("protected=%v direct audit=%v", page.blocks(action), paymentSubmitControl(action))
			}
		})
	}
}

func TestSubscriptionSubmissionRequiresOfferEvidenceAndAnActionableOwner(t *testing.T) {
	const start = `<hierarchy><node package="sample" bounds="[0,0][500,500]">`
	const controls = `<node package="sample" clickable="true" bounds="[0,100][500,200]">
	    <node text="订阅" package="sample" bounds="[1,101][60,130]"/></node>
	    <node package="sample" text="查看订阅方案" clickable="true" bounds="[0,210][500,260]"/>
	    <node package="sample" text="试用&amp;订阅" clickable="true" bounds="[0,300][500,400]"/></node></hierarchy>`
	for _, item := range []struct {
		offer string
		block bool
	}{
		{`<node package="sample" text="€4.99/month" bounds="[0,0][110,50]"/>`, true},
		{`<node package="sample" text="Newsletter" bounds="[0,0][110,50]"/>`, false},
		{`<node package="sample" text="€4.99/month" visible-to-user="false" bounds="[0,0][110,50]"/>`, false},
		{`<node package="other" text="€4.99/month" bounds="[0,0][110,50]"/>`, false},
	} {
		page := &pageExclusions{automatic: true}
		if err := page.update(Config{Package: "sample"}, "sample/.Home", start+item.offer+controls); err != nil {
			t.Fatal(err)
		}
		if page.blocks(Action{Type: "tap", X: 250, Y: 150}) != item.block || page.blocks(Action{Type: "tap", X: 250, Y: 350}) != item.block ||
			page.blocks(Action{Type: "tap", X: 250, Y: 235}) {
			t.Fatalf("unexpected protected areas for %s: %v", item.offer, page.payment)
		}
	}
}

func TestAutomaticRemovalGuardCoversUnlabelledRowAndPointerFallback(t *testing.T) {
	const pkg = "com.example"
	body := `<hierarchy><node package="com.example" class="android.view.SurfaceView" bounds="[0,0][500,500]">
	<node package="com.example" clickable="true" bounds="[0,0][500,80]">
	<node text="Supprimer le compte" package="com.example" bounds="[2,2][30,25]"/></node>
	<node package="com.example" clickable="true" class="android.widget.Button" text="Choose item" bounds="[0,90][500,150]"/></node></hierarchy>`
	device := &fakeDevice{foreground: pkg, hierarchy: body}
	m := New(device, device, device)
	ctx := context.Background()
	a, err := m.Preview(ctx, pkg, Rules{})
	if err != nil || len(a.Actions) != 1 || a.Actions[0].Text != "Choose item" || !a.unsafeForBlindGestures {
		t.Fatalf("unexpected preview: %+v, %v", a, err)
	}
	cfg := Config{Package: pkg, AdvancedGestures: true, RenderFallbackMode: "continuous"}
	page := pageExclusions{automatic: true}
	if err := page.update(cfg, pkg+"/.Main", body); err != nil || page.removal.reason != "" {
		t.Fatalf("mixed list became a protected confirmation: %+v %v", page.removal, err)
	}
	ctx = context.WithValue(ctx, regionContextKey{}, &page)
	for _, action := range []Action{
		{Type: "tap", X: 250, Y: 40}, {Type: "long_press", X: 250, Y: 40}, {Type: "input", X: 250, Y: 40},
		{Type: "swipe", X: 250, Y: 0, EndX: 250, EndY: 300}, {Type: "rotate"}, {Type: "pinch"},
		{Type: "tap", Description: "Remove my account", X: 10, Y: 450},
	} {
		if err := m.executeAction(ctx, pkg+"/.Main", action); err == nil {
			t.Fatalf("dispatched %+v", action)
		}
	}
	a.Actions = nil
	if got := m.coordinateWhenUnlabeled(ctx, cfg, &runLoop{}, pkg+"/.Main", body, &a); got != loopNext || len(device.commands) != 0 {
		t.Fatalf("coordinate fallback on protected row, signal=%v cmds=%v", got, device.commands)
	}
	// Hosted target replay must retain the automatic safety guard even when the
	// caller supplied no explicit blacklist or blocked region. The account row
	// is rejected while an ordinary row remains available.
	if err := m.CheckHostedInput(ctx, cfg, [][4]int{{250, 40, 250, 40}}, false); err == nil {
		t.Fatal("hosted input crossed the account-removal row")
	}
	if err := m.CheckHostedInput(ctx, cfg, [][4]int{{250, 120, 250, 120}}, false); err != nil {
		t.Fatalf("ordinary hosted input was filtered: %v", err)
	}
}

func TestHostedInputBlocksIrreversibleConfirmationWithoutExplicitRules(t *testing.T) {
	const pkg = "com.example"
	body := `<hierarchy><node package="com.example" bounds="[0,0][500,500]">
	<node package="com.example" text="I understand that this action is irreversible." bounds="[0,0][500,80]"/>
	<node package="com.example" text="Continue" clickable="true" bounds="[0,90][500,150]"/></node></hierarchy>`
	device := &fakeDevice{foreground: pkg, hierarchy: body}
	m := New(device, device, device)
	cfg := Config{Package: pkg}
	if err := m.CheckHostedInput(context.Background(), cfg, [][4]int{{250, 120, 250, 120}}, false); err == nil {
		t.Fatal("hosted input crossed an irreversible confirmation control")
	}
	if err := m.CheckHostedInput(context.Background(), cfg, nil, false); err == nil {
		t.Fatal("hosted key input bypassed an irreversible confirmation control")
	}
}

func TestAutomaticConfirmationDismissalPrecedesEveryExplorationMode(t *testing.T) {
	const pkg = "com.example"
	body := `<hierarchy><node package="com.example" bounds="[0,0][500,500]">
	<node package="com.example" text="Je comprends que cette action est irréversible." bounds="[0,0][300,60]"/>
	<node package="com.example" text="Continuer" clickable="true" bounds="[0,80][300,140]"/></node></hierarchy>`
	device := &fakeDevice{foreground: pkg, hierarchy: body}
	m := New(device, device, device)
	ctx := context.Background()
	activity, _ := device.ForegroundActivity(ctx)
	cfg := Config{Package: pkg, RequestID: "guard", SpecialHandling: SpecialHandling{Mode: specialModeDisabled}, FreshnessMode: freshnessStrict}
	page := pageExclusions{automatic: true}
	if err := page.update(cfg, activity, body); err != nil || page.removal.reason != "irreversible_confirmation" {
		t.Fatalf("protection=%+v, err=%v", page.removal, err)
	}
	loop := &runLoop{pending: -1, specialAttempts: map[string]int{}, specialWaitStarted: nil}
	ctx = context.WithValue(ctx, regionContextKey{}, &page)
	for i := 0; i < 3; i++ {
		loop.settleUntil = time.Time{} // the same confirmation persisted through the settling interval
		signal := m.handleSpecialScene(ctx, cfg, loop, pkg, activity, "", body)
		if (i < 2 && signal != loopContinue) || (i == 2 && signal != loopStop) {
			t.Fatalf("attempt %d returned %v", i+1, signal)
		}
	}
	if got := strings.Join(flattenCommands(device.commands), "\n"); got != "input keyevent BACK\ninput keyevent BACK" {
		t.Fatalf("unsafe or repeated input: %s", got)
	}
	if last := m.State().LastSpecial; last == nil || last.Kind != "protected_confirmation" || last.Reason != "irreversible_confirmation" {
		t.Fatalf("missing reason: %+v", last)
	}
}
