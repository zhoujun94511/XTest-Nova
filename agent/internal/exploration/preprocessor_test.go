package exploration

import (
	"fmt"
	"testing"
)

const termsHierarchy = `<hierarchy><node package="com.example" class="android.widget.FrameLayout" bounds="[0,0][1080,1920]" enabled="true" visible-to-user="true"><node package="com.example" class="android.widget.TextView" text="By tapping Continue, you agree to our Terms of Service and Privacy Policy" bounds="[0,0][800,100]" enabled="true" visible-to-user="true"/><node package="com.example" class="android.view.View" bounds="[100,1600][980,1740]" clickable="true" enabled="true" visible-to-user="true"><node package="com.example" class="android.widget.TextView" text="Continue" bounds="[400,1630][680,1710]" clickable="false" enabled="true" visible-to-user="true"/></node></node></hierarchy>`

func TestConsentDefaultsToRecordedAcceptAction(t *testing.T) {
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecial(termsHierarchy, "com.example", "com.example", policy)
	if err != nil || !found || event.Kind != "consent" || event.Policy != "accept" || event.Outcome != "action" || event.Action == nil || event.Action.SpecialKind != "consent" {
		t.Fatalf("event = %#v, found=%v, err=%v", event, found, err)
	}
}

func TestConsentPauseReturnsPolicyRequired(t *testing.T) {
	policy := SpecialHandling{ConsentPolicy: "pause"}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecial(termsHierarchy, "com.example", "com.example", policy)
	if err != nil || !found || event.Outcome != "policy_required" || event.Action != nil {
		t.Fatalf("event = %#v, found=%v, err=%v", event, found, err)
	}
}

func TestConsentControlsRespectRequestedDecision(t *testing.T) {
	const intro = `<hierarchy><node package="example.catalog" text="By tapping below, you agree to our Terms of Service"/>`
	for _, tc := range []struct{ policy, first, description, second, want string }{
		{"accept", "Disagree", "", "Agree and continue", "Agree and continue"},
		{"accept", "不同意", "", "同意并继续", "同意并继续"},
		{"accept", "Continue without accepting", "", "Continue", "Continue"},
		{"decline", "I agree", "", "I don't agree", "I don't agree"},
		{"accept", "I do not agree", "", "", ""},
		{"accept", "不同意并退出", "", "", ""},
		{"decline", "Accept all", "", "", ""},
		{"accept", "Accept", "Decline", "", ""},
		{"accept", "", "I agree", "", "I agree"},
	} {
		t.Run(tc.policy+"-"+tc.first+"-"+tc.description, func(t *testing.T) {
			hierarchy := intro + fmt.Sprintf(`<node package="example.catalog" text="%s" content-desc="%s" clickable="true" bounds="[10,10][60,50]"/>`, tc.first, tc.description)
			if tc.second != "" {
				hierarchy += fmt.Sprintf(`<node package="example.catalog" text="%s" clickable="true" bounds="[10,70][60,100]"/>`, tc.second)
			}
			event, found, err := inspectSpecial(hierarchy+"</hierarchy>", "example.catalog", "example.catalog", SpecialHandling{ConsentPolicy: tc.policy})
			if err != nil || !found || event.Kind != "consent" {
				t.Fatalf("found=%t event=%+v err=%v", found, event, err)
			}
			if tc.want == "" {
				if event.Outcome != "policy_required" || event.Action != nil {
					t.Fatalf("opposite or conflicting control must not send input: %+v", event)
				}
			} else if event.Action == nil || firstNonEmpty(event.Action.Text, event.Action.Description) != tc.want {
				t.Fatalf("action=%+v want=%q", event.Action, tc.want)
			}
		})
	}
}

func TestPermissionDefaultsToAllow(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.android.permissioncontroller" class="android.widget.Button" text="While using the app" resource-id="com.android.permissioncontroller:id/permission_allow_foreground_only_button" bounds="[100,1200][980,1340]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecial(hierarchy, "com.example", "com.android.permissioncontroller", policy)
	if err != nil || !found || event.Kind != "permission" || event.Policy != "allow" || event.Action == nil {
		t.Fatalf("event = %#v, found=%v, err=%v", event, found, err)
	}
}

func TestSharedControllerRequiresPermissionDialogEvidence(t *testing.T) {
	const controller = "com.miui.securitycenter"
	const target = "com.example"
	const details = controller + "/com.miui.appmanager.ApplicationsDetailsActivity"
	const management = `<hierarchy><node package="com.miui.securitycenter" class="android.widget.Button" text="Allow" bounds="[0,0][200,100]" clickable="true"/></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecialActivity(management, target, controller, details, policy)
	if err != nil || found {
		t.Fatalf("app management should proceed to external recovery: event=%+v, err=%v", event, err)
	}
	const controls = `<hierarchy><node package="com.miui.securitycenter" class="android.widget.Button" resource-id="com.miui.securitycenter:id/permission_deny_button" text="Don't allow" bounds="[0,0][200,100]" clickable="true"/><node package="com.miui.securitycenter" class="android.widget.Button" resource-id="com.miui.securitycenter:id/permission_allow_one_time_button" text="今回は許可" bounds="[0,100][200,200]" clickable="true"/></hierarchy>`
	event, found, err = inspectSpecialActivity(controls, target, controller, controller+"/.Prompt", policy)
	if err != nil || !found || event.Kind != "permission" || event.Action == nil || resourceEntry(event.Action.ResourceID) != "permission_allow_one_time_button" {
		t.Fatalf("grant controls: event=%+v, err=%v", event, err)
	}
	event, found, err = inspectSpecialActivity(controls, controller, controller, details, policy)
	if err != nil || found {
		t.Fatalf("exploration of the controller itself: event=%+v, err=%v", event, err)
	}
}

func TestPaywallDefaultsToSafeExploration(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.TextView" text="Start your free trial subscription" bounds="[0,0][800,100]" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" text="Start trial" bounds="[0,1200][800,1320]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecial(hierarchy, "com.example", "com.example", policy)
	if err != nil || !found || event.Kind != "paywall" || event.Outcome != "explore" {
		t.Fatalf("event = %#v, found=%v, err=%v", event, found, err)
	}
	analysis, err := Analyze(hierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.Actions) != 1 || analysis.Actions[0].Text != "Start trial" {
		t.Fatalf("financial entry should remain explorable: %#v", analysis.Actions)
	}
}

func TestConflictingSpecialSceneEvidence(t *testing.T) {
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, activity, context, extra, kind, action string
	}{
		{"ordinary wizard", ".Wizard", "Welcome", "Option", "onboarding", "Continue"},
		{"wizard promoting premium features", ".Wizard", "Welcome to Premium features", "Option", "onboarding", "Continue"},
		{"price without a plan", ".Wizard", "Set your budget $5", "Option", "onboarding", "Continue"},
		{"subscription copy", ".Main", "Free trial", "Restore", "paywall", ""},
		{"recurring price", ".Main", "First month US$0.99", "Restore", "paywall", ""},
		{"paywall component", ".OfferPaywallActivity", "", "Option", "paywall", ""},
		{"known ad", "com.google.android.gms.ads.AdActivity", "Welcome", "Close", "ad", "Close"},
		{"ad over subscription", ".Main", "Subscription", "Close ad", "ad", "Close ad"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The Skip/Continue pair makes every fixture eligible for the wizard rule.
			hierarchy := fmt.Sprintf(`<hierarchy><node package="com.example" class="android.view.View" bounds="[0,0][800,800]">
				<node package="com.example" text="%s" bounds="[0,0][400,100]"/>
				<node package="com.example" text="%s" bounds="[520,20][600,80]" clickable="true"/>
				<node package="com.example" text="Skip" bounds="[30,650][210,750]" clickable="true"/>
				<node package="com.example" text="Continue" bounds="[300,650][600,750]" clickable="true"/>
			</node></hierarchy>`, tc.context, tc.extra)
			event, found, err := inspectSpecialActivity(hierarchy, "com.example", "com.example", "com.example/"+tc.activity, policy)
			if err != nil || !found || event.Kind != tc.kind {
				t.Fatalf("event=%+v found=%v err=%v", event, found, err)
			}
			if tc.kind == "paywall" {
				if event.Outcome != "explore" || event.Action != nil || event.FallbackAction != nil {
					t.Fatalf("paywall did not defer to exploration: %+v", event)
				}
			} else if event.Action == nil || event.Action.Text != tc.action {
				t.Fatalf("action=%+v want %s", event.Action, tc.action)
			}
		})
	}
}

func TestTargetOwnedPurchaseConfirmationIsDismissed(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.TextView" text="Order Info One-Time Purchase" bounds="[0,0][800,100]" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" text="Close" bounds="[0,120][200,220]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" text="Pay Now" bounds="[0,300][800,420]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecial(hierarchy, "com.example", "com.example", policy)
	if err != nil || !found || event.Kind != "purchase_confirmation" || event.Action == nil || event.Action.Text != "Close" {
		t.Fatalf("event=%#v found=%v err=%v", event, found, err)
	}
}

func TestPaywallTermsLinksAreNotMisclassifiedAsConsent(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.TextView" text="Unlock Ultimate Experience Free Trial Terms of Use Privacy Policy Subscription Terms" bounds="[0,0][900,300]" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" text="Continue" bounds="[0,1200][800,1320]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecial(hierarchy, "com.example", "com.example", policy)
	if err != nil || !found || event.Kind != "paywall" || event.Outcome != "explore" {
		t.Fatalf("event = %#v, found=%v, err=%v", event, found, err)
	}
	analysis, err := Analyze(hierarchy, "com.example", Rules{DenyText: activeLexicon().paywallContextDeniedText})
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.Actions) != 0 {
		t.Fatalf("paywall continuation was not filtered: %#v", analysis.Actions)
	}
}

func TestDocumentMentioningAdvertisementIsNotAnAdWithoutDismissControl(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.webkit.WebView" text="Terms of Service and advertising disclosures" bounds="[0,0][1080,2200]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecial(hierarchy, "com.example", "com.example", policy)
	if err != nil || found {
		t.Fatalf("document was classified as actionable special scene: %#v, found=%v, err=%v", event, found, err)
	}
}

func TestInAppAdRequiresAnExplicitDismissControl(t *testing.T) {
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		label, resource, context string
		wantAd                   bool
	}{
		{"Close add menu", "", "", false},
		{"Skip address entry", "", "", false},
		{"Close add menu", "com.example:id/close_add_menu", "Sponsored", false},
		{"Disclose ad preferences", "", "", false},
		{"Tap to close ad!", "", "", true},
		{"Skip ads", "", "", true},
		{"Close advertisement", "", "", true},
		{"关闭广告并继续", "", "", true},
		{"", "com.example:id/sdk_ad_close_button", "Sponsored", true},
	} {
		t.Run(tc.label+tc.resource, func(t *testing.T) {
			hierarchy := fmt.Sprintf(`<hierarchy><node package="com.example" text="%s" bounds="[0,0][100,100]"/><node package="com.example" class="android.view.View" content-desc="%s" resource-id="%s" bounds="[10,10][50,50]" enabled="true" clickable="true" visible-to-user="true"/></hierarchy>`, tc.context, tc.label, tc.resource)
			event, found, err := inspectSpecial(hierarchy, "com.example", "com.example", policy)
			if err != nil || found != tc.wantAd || (found && (event.Kind != "ad" || event.Action == nil || event.Action.Description != tc.label)) {
				t.Fatalf("event=%#v, found=%v, err=%v", event, found, err)
			}
		})
	}
}

func TestFacebookAudienceNetworkActivityIsAKnownAd(t *testing.T) {
	if !isKnownAdActivity("com.shorts.wave.drama/com.facebook.ads.AudienceNetworkActivity") {
		t.Fatal("Facebook audience network activity was not recognized")
	}
	if isKnownAdActivity("com.example/com.facebook.katana.LoginActivity") {
		t.Fatal("Facebook app activity was classified as an ad")
	}
}

func TestKnownAdActivityUsesSmallTopCornerControlWithoutLabel(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.FrameLayout" bounds="[0,0][1080,2400]" enabled="true" visible-to-user="true"><node package="com.example" class="android.widget.ImageView" bounds="[972,48][1056,132]" clickable="true" enabled="true" visible-to-user="true"/></node></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecialActivity(hierarchy, "com.example", "com.example", "com.example/com.google.android.gms.ads.AdActivity", policy)
	if err != nil || !found || event.Kind != "ad" || event.Outcome != "action" || event.Action == nil || event.Action.Type != "tap" {
		t.Fatalf("event = %#v, found=%v, err=%v", event, found, err)
	}
	if event.Action.X < 900 || event.Action.Y > 200 {
		t.Fatalf("unexpected corner action: %#v", event.Action)
	}
}

func TestRewardedAdWithoutCloseNodeUsesBack(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.ad.sdk" class="android.widget.FrameLayout" bounds="[0,0][1080,2400]" enabled="true" visible-to-user="true"><node package="com.ad.sdk" class="android.widget.TextView" text="5" bounds="[990,60][1040,110]" enabled="true" visible-to-user="true"/></node></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	const owner = "com.ad.sdk"
	const rewarded = owner + "/com.mbridge.msdk.reward.player.MBRewardVideoActivity"
	event, found, err := inspectSpecialActivity(hierarchy, owner, owner, rewarded, policy)
	if err != nil || !found || event.Kind != "ad" || event.AdType != adTypeRewarded || event.Outcome != "action" || event.Action == nil || event.Action.Type != "back" {
		t.Fatalf("event = %#v, found=%v, err=%v", event, found, err)
	}
	if event, found, err := inspectSpecialActivity(hierarchy, "example.other", owner, rewarded, policy); err != nil || found {
		t.Fatalf("foreign rewarded activity was handled as a target scene: event=%+v err=%v", event, err)
	}
}

func TestVisibleLoadFailureRetriesInsteadOfUsingOffscreenControls(t *testing.T) {
	hierarchy := `<hierarchy><node package="live.shorttv.apps" class="android.widget.FrameLayout" bounds="[0,0][1080,2400]" enabled="true" visible-to-user="true"><node package="live.shorttv.apps" class="android.widget.TextView" text="รหัสข้อผิดพลาด: 90002" bounds="[180,1134][900,1210]" enabled="true" visible-to-user="true"/><node package="live.shorttv.apps" class="android.widget.TextView" text="ลองอีกครั้ง" bounds="[72,1360][1008,1504]" clickable="true" enabled="true" visible-to-user="true"/><node package="live.shorttv.apps" class="android.widget.TextView" text="สมัครสมาชิก" bounds="[2000,100][2600,180]" clickable="true" enabled="true" visible-to-user="true"/></node></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecialActivity(hierarchy, "live.shorttv.apps", "live.shorttv.apps", "live.shorttv.apps/.MainActivity", policy)
	if err != nil || !found || event.Kind != "load_failure" || event.Outcome != "action" || event.Action == nil || event.Action.Text != "ลองอีกครั้ง" {
		t.Fatalf("event=%#v found=%v err=%v", event, found, err)
	}
	if event.Action.X > 1080 {
		t.Fatalf("retry action left the visible page: %#v", event.Action)
	}
	if event.FallbackAction == nil || event.FallbackAction.Type != "back" {
		t.Fatalf("load failure has no safe fallback: %#v", event.FallbackAction)
	}
}

func TestRewardTaskListWithCloseIconIsNotAFullScreenAd(t *testing.T) {
	hierarchy := `<hierarchy><node package="live.shorttv.apps" class="android.widget.FrameLayout" bounds="[0,0][1156,2510]" enabled="true" visible-to-user="true"><node package="live.shorttv.apps" class="android.widget.TextView" text="看广告领奖励" bounds="[40,200][700,280]" enabled="true" visible-to-user="true"/><node package="live.shorttv.apps" class="android.widget.ImageView" resource-id="live.shorttv.apps:id/close_iv" bounds="[1081,468][1132,519]" clickable="true" enabled="true" visible-to-user="true"/><node package="live.shorttv.apps" class="android.widget.TextView" text="发现" bounds="[0,2300][200,2400]" clickable="true" enabled="true" visible-to-user="true"/></node></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecialActivity(hierarchy, "live.shorttv.apps", "live.shorttv.apps", "live.shorttv.apps/.MainActivity", policy)
	if err != nil || found {
		t.Fatalf("reward task list was handled as a special scene: %#v found=%v err=%v", event, found, err)
	}
}

func TestPurchaseFailureDialogTapsCloseNotFeedback(t *testing.T) {
	hierarchy := `<hierarchy><node package="live.shorttv.apps" class="android.widget.FrameLayout" bounds="[144,861][1012,1745]" enabled="true" visible-to-user="true"><node package="live.shorttv.apps" class="android.widget.ImageView" resource-id="live.shorttv.apps:id/close_iv" content-desc="Close" bounds="[868,861][1012,1005]" clickable="true" enabled="true" visible-to-user="true"/><node package="live.shorttv.apps" class="android.widget.TextView" text="充值失败" bounds="[216,1278][940,1357]" enabled="true" visible-to-user="true"/><node package="live.shorttv.apps" class="android.widget.TextView" text="反馈" resource-id="live.shorttv.apps:id/feedback_button" bounds="[216,1565][940,1673]" clickable="true" enabled="true" visible-to-user="true"/></node></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecialActivity(hierarchy, "live.shorttv.apps", "live.shorttv.apps", "live.shorttv.apps/.ImmersionActivity", policy)
	if err != nil || !found || event.Kind != "purchase_failure" || event.Outcome != "action" || event.Action == nil || event.Action.ResourceID != "live.shorttv.apps:id/close_iv" {
		t.Fatalf("event=%#v found=%v err=%v", event, found, err)
	}
}

func TestOrdinaryPageDoesNotUseUnlabelledCornerControl(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.FrameLayout" bounds="[0,0][1080,2400]" enabled="true" visible-to-user="true"><node package="com.example" class="android.widget.ImageButton" bounds="[972,48][1056,132]" clickable="true" enabled="true" visible-to-user="true"/></node></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecialActivity(hierarchy, "com.example", "com.example", "com.example/.MainActivity", policy)
	if err != nil || found {
		t.Fatalf("ordinary corner control was classified as an ad close: %#v, found=%v, err=%v", event, found, err)
	}
}

func TestAdWithoutDismissTargetWaitsDespiteResourceName(t *testing.T) {
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	tree := `<hierarchy><node package="example.app" class="android.webkit.WebView" bounds="[0,0][1080,2400]"><node package="example.app" class="android.view.View" resource-id="example.app:id/text_container" bounds="[0,0][1080,2400]" clickable="false"/></node></hierarchy>`
	event, found, err := inspectSpecialActivity(tree, "example.app", "example.app", "example.app/com.google.android.gms.ads.AdActivity", policy)
	if err != nil || !found || event.AdPhase != adPhaseWaiting || event.Action == nil || event.Action.Type != "back" {
		t.Fatalf("expected an ad waiting for a usable exit, got %+v, err=%v", event, err)
	}
}

func TestAdWaitValidation(t *testing.T) {
	policy := SpecialHandling{AdMaxWaitSeconds: 181}
	if err := policy.normalize(); err == nil {
		t.Fatal("expected ad wait range validation")
	}
}

func TestPermissionControllerWaitsForDelayedControls(t *testing.T) {
	policy := SpecialHandling{Mode: specialModeSafe, PermissionPolicy: policyAllow}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecialActivity(`<hierarchy><node package="com.google.android.permissioncontroller" class="android.widget.FrameLayout" bounds="[0,0][1080,2400]"/></hierarchy>`, "com.example", "com.google.android.permissioncontroller", "com.google.android.permissioncontroller/.GrantPermissionsActivity", policy)
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if event.Kind != "permission" || event.Outcome != "wait" || event.WaitLimitSeconds != 5 {
		t.Fatalf("event=%+v", event)
	}
}

func TestShortsWaveWebAdUsesExplicitNonClickableCloseBar(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.shorts.wave.drama" class="android.widget.FrameLayout" bounds="[0,0][1080,2340]" enabled="true" visible-to-user="true"><node package="com.shorts.wave.drama" class="android.webkit.WebView" bounds="[0,0][1080,2340]" enabled="true" visible-to-user="true"><node package="com.shorts.wave.drama" class="android.view.View" resource-id="close-button" bounds="[188,95][1080,196]" enabled="true" visible-to-user="true"><node package="com.shorts.wave.drama" class="android.widget.TextView" text="关闭广告并继续打开应用" bounds="[585,126][956,165]" enabled="true" visible-to-user="true"/></node><node package="com.shorts.wave.drama" class="android.view.View" resource-id="advertisement-card-wrapper" bounds="[0,81][1080,2306]" enabled="true" visible-to-user="true"><node package="com.shorts.wave.drama" class="android.widget.TextView" text="立即游玩" bounds="[820,1900][1020,1990]" enabled="true" visible-to-user="true"/></node></node></node></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecialActivity(hierarchy, "com.shorts.wave.drama", "com.shorts.wave.drama", "com.shorts.wave.drama/com.google.android.gms.ads.AdActivity", policy)
	if err != nil || !found || event.AdType != adTypeAppOpen || event.AdPhase != adPhaseClose || event.Action == nil || event.Action.Type != "tap" {
		t.Fatalf("event = %#v, found=%v, err=%v", event, found, err)
	}
	if event.Action.X < 950 || event.Action.Y > 220 {
		t.Fatalf("close bar did not target its right-side X: %#v", event.Action)
	}
}

func TestInterstitialCloseButtonBeatsInnerClose(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.shorts.wave.drama" class="android.widget.FrameLayout" bounds="[0,0][1156,2510]" enabled="true" visible-to-user="true"><node package="com.shorts.wave.drama" class="android.widget.Button" content-desc="Close" bounds="[1047,180][1122,252]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.shorts.wave.drama" class="android.widget.ImageButton" content-desc="Interstitial close button" bounds="[946,0][1156,210]" clickable="true" enabled="true" visible-to-user="true"/></node></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecialActivity(hierarchy, "com.shorts.wave.drama", "com.shorts.wave.drama", "com.shorts.wave.drama/com.google.android.gms.ads.AdActivity", policy)
	if err != nil || !found || event.Action == nil || event.Action.Description != "Interstitial close button" {
		t.Fatalf("event=%#v found=%v err=%v", event, found, err)
	}
	if event.Action.X != 1051 || event.Action.Y != 105 {
		t.Fatalf("tap=%d,%d", event.Action.X, event.Action.Y)
	}
}

func TestRewardExitConfirmationSelectsGiveUpNotContinueWatching(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.FrameLayout" bounds="[0,0][1080,2400]" enabled="true" visible-to-user="true"><node package="com.example" class="android.widget.TextView" text="关闭将失去奖励，是否继续观看？" bounds="[100,800][980,1000]" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" text="继续观看" bounds="[100,1100][500,1250]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" text="放弃奖励" bounds="[580,1100][980,1250]" clickable="true" enabled="true" visible-to-user="true"/></node></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecialActivity(hierarchy, "com.example", "com.example", "com.example/com.mbridge.msdk.reward.player.MBRewardVideoActivity", policy)
	if err != nil || !found || event.AdType != adTypeRewarded || event.AdPhase != adPhaseConfirm || event.Action == nil || event.Action.Text != "放弃奖励" {
		t.Fatalf("event = %#v, found=%v, err=%v", event, found, err)
	}
}

func TestEmbeddedBannerActionsAreMaskedWithoutBlockingPage(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.FrameLayout" bounds="[0,0][1080,2400]" enabled="true" visible-to-user="true"><node package="com.example" class="android.widget.Button" text="打开详情" resource-id="com.example:id/content" bounds="[40,200][500,340]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.FrameLayout" resource-id="com.example:id/banner_ad_container" bounds="[0,2100][1080,2400]" enabled="true" visible-to-user="true"><node package="com.example" class="android.widget.Button" text="立即安装" bounds="[700,2180][1040,2320]" clickable="true" enabled="true" visible-to-user="true"/></node></node></hierarchy>`
	analysis, err := Analyze(hierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.Actions) != 1 || analysis.Actions[0].Text != "打开详情" {
		t.Fatalf("embedded ad action was not masked independently: %#v", analysis.Actions)
	}
}

func TestGooglePlayPurchaseConfirmationUsesBack(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.android.vending" class="android.widget.TextView" text="Premium subscription $29.99" bounds="[0,0][900,300]" enabled="true" visible-to-user="true"/><node package="com.android.vending" class="android.widget.Button" text="Subscribe" bounds="[0,1200][800,1320]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecial(hierarchy, "com.example", "com.android.vending", policy)
	if err != nil || !found || event.Kind != "purchase_confirmation" || event.Action == nil || event.Action.Type != "back" {
		t.Fatalf("event = %#v, found=%v, err=%v", event, found, err)
	}
}

func TestSystemPhotoPickerUsesBackWithoutSelectingUserMedia(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.google.android.photopicker" class="android.widget.TextView" text="Select photos" bounds="[0,0][900,300]" enabled="true" visible-to-user="true"/><node package="com.google.android.photopicker" class="android.widget.ImageView" text="Vacation" bounds="[0,300][300,600]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecial(hierarchy, "com.example", "com.google.android.photopicker", policy)
	if err != nil || !found || event.Kind != "system_picker" || event.Policy != "dismiss" || event.Action == nil || event.Action.Type != "back" {
		t.Fatalf("event = %#v, found=%v, err=%v", event, found, err)
	}
}

func TestExternalSystemSettingsUsesBackButRemainsExplorableAsTarget(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.android.settings" class="android.widget.TextView" text="App notifications" bounds="[0,0][900,300]" enabled="true" visible-to-user="true"/><node package="com.android.settings" class="android.widget.Switch" text="Allow notifications" bounds="[0,300][900,500]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecial(hierarchy, "com.example", "com.android.settings", policy)
	if err != nil || !found || event.Kind != "system_settings" || event.Action == nil || event.Action.Type != "back" {
		t.Fatalf("external event = %#v, found=%v, err=%v", event, found, err)
	}
	if event, found, err = inspectSpecial(hierarchy, "com.android.settings", "com.android.settings", policy); err != nil || found {
		t.Fatalf("target settings was treated as an external special scene: %#v, found=%v, err=%v", event, found, err)
	}
}

func TestAndroidResolverUsesBackOnlyWithResolverEvidence(t *testing.T) {
	hierarchy := `<hierarchy><node package="android" class="android.widget.TextView" text="打开方式" bounds="[0,0][900,300]" enabled="true" visible-to-user="true"/><node package="android" class="android.widget.Button" text="仅此一次" bounds="[0,800][400,1000]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecial(hierarchy, "com.example", "android", policy)
	if err != nil || !found || event.Kind != "system_resolver" || event.Action == nil || event.Action.Type != "back" {
		t.Fatalf("resolver event = %#v, found=%v, err=%v", event, found, err)
	}
	ordinary := `<hierarchy><node package="android" class="android.widget.TextView" text="System information" bounds="[0,0][900,300]" enabled="true" visible-to-user="true"/></hierarchy>`
	if event, found, err = inspectSpecial(ordinary, "com.example", "android", policy); err != nil || found {
		t.Fatalf("ordinary android page was trusted: %#v, found=%v, err=%v", event, found, err)
	}
}

func TestGooglePlayBillingErrorIsDismissed(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.android.vending" class="android.widget.TextView" text="此版本的应用未配置为通过 Google Play 结算" bounds="[0,0][900,300]" enabled="true" visible-to-user="true"/><node package="com.android.vending" class="android.widget.Button" text="知道了" bounds="[0,1200][800,1320]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecial(hierarchy, "com.example", "com.android.vending", policy)
	if err != nil || !found || event.Kind != "billing_error" || event.Action == nil || event.Action.Type != "tap" {
		t.Fatalf("event = %#v, found=%v, err=%v", event, found, err)
	}
}

func TestGooglePlayReviewDialogIsDismissedButOtherStorePagesAreNotTrusted(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.android.vending" class="android.widget.TextView" text="Reviews are only visible to developers" bounds="[0,0][800,100]" enabled="true" visible-to-user="true"/><node package="com.android.vending" class="android.widget.Button" text="Not now" bounds="[10,200][210,300]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecial(hierarchy, "com.example", "com.android.vending", policy)
	if err != nil || !found || event.Kind != "review" || event.Policy != "dismiss" || event.Action == nil {
		t.Fatalf("event = %#v, found=%v, err=%v", event, found, err)
	}
	storePage := `<hierarchy><node package="com.android.vending" class="android.widget.TextView" text="Google Play" bounds="[0,0][800,100]" enabled="true" visible-to-user="true"/></hierarchy>`
	if event, found, err = inspectSpecial(storePage, "com.example", "com.android.vending", policy); err != nil || found {
		t.Fatalf("ordinary store page was trusted: %#v, found=%v, err=%v", event, found, err)
	}
	unmarked := `<hierarchy><node package="com.android.vending" class="android.widget.TextView" text="评价此应用" bounds="[0,0][800,100]" enabled="true" visible-to-user="true"/><node package="com.android.vending" class="android.widget.Button" text="提交" bounds="[10,200][210,300]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	event, found, err = inspectSpecial(unmarked, "com.example", "com.android.vending", policy)
	if err != nil || !found || event.Kind != "review" || event.Action == nil || event.Action.Type != "back" {
		t.Fatalf("review without a dismiss control = %#v, found=%v, err=%v", event, found, err)
	}
}

func TestOnboardingFallsBackToHorizontalSwipe(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.view.View" bounds="[0,0][1080,2400]" enabled="true" visible-to-user="true"><node package="com.example" class="android.widget.TextView" text="Skip" bounds="[900,40][1040,140]" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.TextView" text="Welcome to the app" bounds="[100,500][900,700]" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.TextView" text="Continue" bounds="[400,2100][680,2200]" enabled="true" visible-to-user="true"/></node></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecial(hierarchy, "com.example", "com.example", policy)
	if err != nil || !found || event.Kind != "onboarding" || event.Action == nil || event.Action.Type != "swipe" || event.Action.Direction != "left" || event.Action.X <= event.Action.EndX {
		t.Fatalf("event = %#v, found=%v, err=%v", event, found, err)
	}
	event, found, err = inspectSpecialActivity(hierarchy, "com.example", "com.example", "com.example/.LanguageActivity", policy)
	if err != nil || found {
		t.Fatalf("language page was advanced as onboarding: %#v found=%v err=%v", event, found, err)
	}
	launch := `<hierarchy><node package="com.example" class="android.widget.TextView" text="Skip" bounds="[900,40][1040,140]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.TextView" text="中文" bounds="[100,500][400,700]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.TextView" text="English" bounds="[500,500][900,700]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" text="Continue" bounds="[400,2100][680,2200]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	event, found, err = inspectSpecialActivity(launch, "com.example", "com.example", "com.example/.MainActivity", policy)
	if err != nil || found {
		t.Fatalf("first-launch language page was advanced as onboarding: %#v found=%v err=%v", event, found, err)
	}
	withTitle := `<hierarchy><node package="com.example" class="android.widget.ImageView" bounds="[40,40][140,140]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.TextView" text="Welcome" bounds="[100,180][400,280]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.TextView" text="Skip" bounds="[900,40][1040,140]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.TextView" text="中文" bounds="[100,500][400,700]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.TextView" text="English" bounds="[500,500][900,700]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" text="Continue" bounds="[400,2100][680,2200]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	event, found, err = inspectSpecialActivity(withTitle, "com.example", "com.example", "com.example/.MainActivity", policy)
	if err != nil || found {
		t.Fatalf("language list beside another control was advanced as onboarding: %#v found=%v err=%v", event, found, err)
	}
}

func TestOnboardingWizardWithGetStartedAndChoicesIsRecognized(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.TextView" text="Get Started" bounds="[400,1800][680,1920]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.TextView" text="Male" bounds="[100,700][450,850]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.TextView" text="Female" bounds="[500,700][900,850]" clickable="true" enabled="true" visible-to-user="true"/></hierarchy>`
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	event, found, err := inspectSpecialActivity(hierarchy, "com.example", "com.example", "com.example/.MainActivity", policy)
	if err != nil || !found || event.Kind != "onboarding" || event.Action == nil || event.Action.Text != "Get Started" {
		t.Fatalf("event=%+v found=%v err=%v", event, found, err)
	}
	if event.FallbackAction != nil {
		t.Fatalf("button-only page offered a swipe: %+v", event.FallbackAction)
	}
	pager := `<node package="com.example" class="androidx.viewpager.widget.ViewPager" bounds="[50,200][950,1600]" scrollable="true" enabled="true" visible-to-user="true"/>`
	withPager := stringReplace(hierarchy, "</hierarchy>", pager+"</hierarchy>")
	event, found, err = inspectSpecialActivity(withPager, "com.example", "com.example", "com.example/.MainActivity", policy)
	if err != nil || !found || event.Action == nil || event.Action.Text != "Get Started" || event.FallbackAction == nil ||
		event.FallbackAction.Direction != "left" || event.FallbackAction.Bounds != (Bounds{Left: 50, Top: 200, Right: 950, Bottom: 1600}) {
		t.Fatalf("expected a fallback inside the pager: event=%+v found=%v err=%v", event, found, err)
	}
}

func TestForeignTransientWindowDoesNotChangeTargetFingerprint(t *testing.T) {
	withSystemUI := stringReplace(sampleHierarchy, `</hierarchy>`, `<node package="com.android.systemui" class="android.widget.TextView" text="Temporary notification 123" bounds="[0,0][200,50]" enabled="true" visible-to-user="true"/></hierarchy>`)
	withoutSystemUI := stringReplace(sampleHierarchy, `<node package="com.android.systemui" class="android.widget.Button" text="允许" bounds="[10,260][210,360]" clickable="true" enabled="true" visible-to-user="true"/>`, ``)
	withSystemUI = stringReplace(withSystemUI, `<node package="com.android.systemui" class="android.widget.Button" text="允许" bounds="[10,260][210,360]" clickable="true" enabled="true" visible-to-user="true"/>`, ``)
	a, err := Analyze(withSystemUI, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := Analyze(withoutSystemUI, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if a.Fingerprint != b.Fingerprint {
		t.Fatalf("transient foreign window changed target fingerprint: %s != %s", a.Fingerprint, b.Fingerprint)
	}
}

func TestCustomerServiceIsNotAnOrdinaryAction(t *testing.T) {
	hierarchy := `<hierarchy><node package="com.example" class="android.widget.FrameLayout" bounds="[0,0][1080,1920]" enabled="true" visible-to-user="true"><node package="com.example" class="android.widget.Button" text="Customer Service" bounds="[100,1600][500,1740]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" text="反馈" bounds="[600,1600][900,1740]" clickable="true" enabled="true" visible-to-user="true"/><node package="com.example" class="android.widget.Button" text="Play" bounds="[100,400][400,540]" clickable="true" enabled="true" visible-to-user="true"/></node></hierarchy>`
	analysis, err := Analyze(hierarchy, "com.example", Rules{})
	if err != nil {
		t.Fatal(err)
	}
	if len(analysis.Actions) != 1 || analysis.Actions[0].Text != "Play" {
		t.Fatalf("actions = %#v", analysis.Actions)
	}
}
