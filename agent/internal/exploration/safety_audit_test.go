package exploration

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func TestGoActionPolicyRisk(t *testing.T) {
	area := &pageExclusions{areas: []Bounds{{Left: 10, Top: 10, Right: 30, Bottom: 30}}}
	for _, test := range []struct {
		name string
		a    Action
		page *pageExclusions
		want string
	}{
		{"direct payment", Action{Type: "tap", Text: "Pay now $5.00"}, nil, "dangerous"},
		{"submit resource", Action{Type: "tap", ResourceID: "app:id/button_confirm_payment"}, nil, "dangerous"},
		{"irreversible intent", Action{Type: "tap", Text: "Delete my account"}, nil, "dangerous"},
		{"crossing protected area", Action{Type: "swipe", X: 0, Y: 20, EndX: 40, EndY: 20}, area, "dangerous"},
		{"special confirm", Action{Type: "tap", Text: "Confirm", SpecialKind: "purchase_confirmation"}, nil, "dangerous"},
		{"special dismiss", Action{Type: "tap", Text: "Cancel", SpecialKind: "purchase_confirmation"}, nil, "clean"},
		{"dismiss with billing resource", Action{Type: "tap", Text: "Cancel", ResourceID: "app:id/purchase_cancel", SpecialKind: "purchase_confirmation"}, nil, "clean"},
		{"protective back", Action{Type: "back", SpecialKind: "protected_confirmation"}, area, "clean"},
		{"offer entry", Action{Type: "tap", Description: "Subscription plans"}, nil, "clean"},
		{"generated probe", Action{Type: "input", Text: "Delete my account"}, &pageExclusions{automatic: true}, "clean"},
		{"ambiguous consent", Action{Type: "tap", Text: "Item", SpecialKind: "purchase_confirmation"}, nil, "unknown"},
		{"unlabelled tap", Action{Type: "tap", Class: "android.view.View"}, nil, "unknown"},
		{"opaque gesture", Action{Type: "pinch"}, nil, "unknown"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got, source := actionPolicyRisk(test.a, test.page); got != test.want || source == "" {
				t.Fatalf("risk %s, want %s", got, test.want)
			}
		})
	}
}

func TestUnknownPolicyEvidenceIsStructuredWithoutSensitiveValues(t *testing.T) {
	const tree = `<hierarchy><node class="android.view.ViewGroup" package="org.example" visible-to-user="true" clickable="true" bounds="[0,0][100,100]"><node text="Account entry" package="org.example" visible-to-user="true" bounds="[0,0][120,100]"/></node></hierarchy>`
	analysis, err := Analyze(tree, "org.example", Rules{})
	if err != nil || len(analysis.Actions) != 1 {
		t.Fatalf("analysis: %v, actions: %d", err, len(analysis.Actions))
	}
	a := analysis.Actions[0]
	risk, source := actionPolicyRisk(a, nil)
	evidence := policyEvidence(a, risk, source)
	if risk != "unknown" || source != "unresolved" || evidence == nil {
		t.Fatalf("risk=%q source=%q evidence=%+v", risk, source, evidence)
	}
	if evidence.EvidenceReason != "ambiguous_control_ownership" || evidence.OwnershipReason != "uncontained_child" || !evidence.HasDescription || !evidence.HasBounds {
		t.Fatalf("unexpected evidence %+v", evidence)
	}
	encoded, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "Account entry") || !strings.Contains(string(encoded), `"ownershipReason":"uncontained_child"`) {
		t.Fatalf("unexpected serialized evidence: %s", encoded)
	}
	var legacy execution.ActionReceipt
	const historical = `{"policyRisk":"unknown","policyRiskSource":"unresolved","policyEvidence":{"evidenceReason":"ambiguous_control_ownership"}}`
	if err := json.Unmarshal([]byte(historical), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.PolicyRisk != "unknown" || legacy.PolicyEvidence == nil || legacy.PolicyEvidence.EvidenceReason != "ambiguous_control_ownership" || legacy.PolicyEvidence.OwnershipReason != "" {
		t.Fatalf("unexpected historical receipt: %+v", legacy)
	}
}

func TestGoSafetyBlocksFollowUniqueObservedPage(t *testing.T) {
	m := New(nil, nil, nil)
	m.state.SafetyDecisions = &SafetyDecisions{}
	before := m.State()
	a := Analysis{Fingerprint: "one", Actions: []Action{{ID: "label", Type: "tap", Text: "Blocked label"}},
		FilteredReasons: map[string]int{"password": 1, "control_policy": 3, "page_exclusion": 2, "disabled": 8, "foreign_package": 16}}
	filterBlockedControls(&a, []string{"Blocked label"})
	c := Config{Package: "com.example"}
	loop := &runLoop{pending: -1}
	m.recordPageLocked(c, &a, "com.example/.Main", loop)
	m.recordPageLocked(c, &a, "com.example/.Main", loop)
	if got := m.State().SafetyDecisions; got.PolicyBlocks != 7 || got.PaymentProtections != 0 || before.SafetyDecisions.PolicyBlocks != 0 {
		t.Fatalf("observed decisions %+v, initial %+v", got, before.SafetyDecisions)
	}
	a.Fingerprint = "two"
	m.recordPageLocked(c, &a, "com.example/.Main", loop)
	if m.State().SafetyDecisions.PolicyBlocks != 14 {
		t.Fatal("new fingerprint was not counted")
	}
}

func TestGoSafetyPaymentDecisionAndReceipt(t *testing.T) {
	const offer = `<hierarchy><node package="com.example" text="Monthly subscription" bounds="[1,1][90,90]"/><node package="com.example" text="Close" clickable="true" bounds="[100,100][160,160]"/></hierarchy>`
	const checkout = `<hierarchy><node package="com.example" text="Pay now" clickable="true" bounds="[1,1][90,90]"/><node package="com.example" text="Cancel" clickable="true" bounds="[100,100][160,160]"/></hierarchy>`
	for _, test := range []struct {
		name, initial, live, policy string
		protections                 int
		receipt                     execution.ReceiptStatus
	}{
		{"dismiss current checkout", checkout, checkout, policyExplore, 1, execution.ReceiptExecuted},
		{"checkout disappears", checkout, offer, policyExplore, 0, execution.ReceiptRejected},
		{"explore offer", offer, offer, policyExplore, 0, ""},
		{"require paywall policy", offer, offer, policyPause, 1, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			device := &fakeDevice{foreground: "com.example", hierarchy: test.live}
			m := New(device, device, device)
			m.state.SafetyDecisions = &SafetyDecisions{}
			cfg := Config{RequestID: "safety", Package: "com.example", FreshnessMode: freshnessStrict, SpecialHandling: SpecialHandling{PaywallPolicy: test.policy}}
			if err := cfg.SpecialHandling.normalize(); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			activity, _ := device.ForegroundActivity(ctx)
			m.handleSpecialScene(ctx, cfg, &runLoop{pending: -1, specialAttempts: map[string]int{}}, cfg.Package, activity, "", test.initial)
			if got := m.State().SafetyDecisions; got.PolicyBlocks != test.protections || got.PaymentProtections != test.protections {
				t.Fatalf("decisions %+v", got)
			}
			receipts := m.receipts.All()
			if test.receipt == "" {
				if len(receipts) != 0 {
					t.Fatalf("unexpected receipts %+v", receipts)
				}
			} else if len(receipts) != 1 || receipts[0].Status != test.receipt || receipts[0].PolicyRisk != "clean" {
				t.Fatalf("receipts %+v", receipts)
			}
		})
	}
}
