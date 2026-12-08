package exploration

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestAnonymousControlEvidence(t *testing.T) {
	const pkg = "org.example"
	const attr = ` package="org.example" bounds="[0,0][100,60]" visible-to-user="true" enabled="true"`
	leaf := func(attrs string) string { return "<node" + attr + " " + attrs + "/>" }
	wrap := func(attrs, children string) string { return "<node" + attr + " " + attrs + ">" + children + "</node>" }
	control := func(children string) string {
		return wrap(`class="Control" clickable="true" long-clickable="true"`, children)
	}
	decoration := leaf(`class="android.widget.ImageView" selected="false" action-ids="4,8,64,16908342"`)
	caption := func(label string) string {
		return leaf(`class="android.widget.TextView" selected="false" action-ids="4,8,64,256,512,131072,16908342" text="` + label + `"`)
	}
	wantReason := map[string]string{
		"no label": "no_owned_label", "nearby sibling": "no_owned_label", "larger parent": "no_owned_label",
		"password parent": "no_owned_label", "two captions": "multiple_child_labels", "competing owner": "competing_parent_label",
		"independent input": "unverified_accessibility_action", "actionable selectable text": "unverified_accessibility_action",
		"editable selectable text": "unverified_accessibility_action", "scrollable selectable text": "unverified_accessibility_action",
		"editable selectable field": "sensitive_or_editable_child", "editable child": "sensitive_or_editable_child",
		"opaque selectable wrapper": "unlabelled_text_action", "outside bounds": "uncontained_child",
		"foreign": "unverified_child", "hidden": "unverified_child", "sensitive caption": "sensitive_label",
		"independent child":       "interactive_child",
		"default pair with click": "unverified_accessibility_action", "default pair with custom action": "unverified_accessibility_action",
		"default pair on checkbox": "interactive_child", "default pair on selected child": "unverified_selection_action",
		"missing selection state": "unverified_selection_action", "select only": "unverified_selection_action", "clear selection only": "unverified_selection_action",
		"two labels with default pair": "multiple_child_labels", "parent conflict with default pair": "competing_parent_label",
	}
	for _, tc := range []struct {
		name, tree, risk, source string
	}{
		{"owned text", control(leaf(`text="Preview"`)), "clean", "owned_child"},
		{"nested caption", control(wrap("", leaf(`content-desc="Preview"`))), "clean", "owned_child"},
		{"single caption with decoration", control(leaf(`class="Image"`) + leaf(`text="Preview"`)), "clean", "owned_child"},
		{"framework actions on decoration and caption", control(decoration + caption("Preview")), "clean", "owned_child"},
		{"default pair on payment caption", control(decoration + caption("Pay now")), "dangerous", "owned_child"},
		{"default pair with click", control(strings.Replace(caption("Preview"), "4,8,", "4,8,16,", 1)), "unknown", "unresolved"},
		{"default pair with custom action", control(strings.Replace(caption("Preview"), "4,8,", "4,8,20000001,", 1)), "unknown", "unresolved"},
		{"default pair on checkbox", control(strings.Replace(caption("Preview"), `selected="false"`, `selected="false" checkable="true"`, 1)), "unknown", "unresolved"},
		{"default pair on selected child", control(strings.Replace(caption("Preview"), `selected="false"`, `selected="true"`, 1)), "unknown", "unresolved"},
		{"missing selection state", control(strings.Replace(caption("Preview"), `selected="false"`, "", 1)), "unknown", "unresolved"},
		{"select only", control(strings.Replace(caption("Preview"), "4,8,", "4,", 1)), "unknown", "unresolved"},
		{"clear selection only", control(strings.Replace(caption("Preview"), "4,8,", "8,", 1)), "unknown", "unresolved"},
		{"two labels with default pair", control(caption("Preview") + caption("More")), "unknown", "unresolved"},
		{"parent conflict with default pair", wrap(`text="More"`, control(caption("Preview"))), "unknown", "unresolved"},
		{"owned payment", control(leaf(`text="Pay now"`)), "dangerous", "owned_child"},
		{"matching owner", wrap(`content-desc="Preview"`, control("")), "clean", "owner_parent"},
		{"owner payment", wrap(`content-desc="Confirm payment"`, control("")), "dangerous", "owner_parent"},
		{"no label", control(""), "unknown", "unresolved"},
		{"nearby sibling", wrap("", control("")+leaf(`text="Preview"`)), "unknown", "unresolved"},
		{"two captions", control(leaf(`text="Preview"`) + leaf(`text="Settings"`)), "unknown", "unresolved"},
		{"competing owner", wrap(`text="Settings"`, control(leaf(`text="Preview"`))), "unknown", "unresolved"},
		{"independent input", control(leaf(`text="Preview" action-ids="16"`)), "unknown", "unresolved"},
		{"independent child", control(leaf(`text="Preview" clickable="true"`)), "unknown", "unresolved"},
		{"passive selectable text", control(leaf(`class="android.widget.TextView" text="Preview" focusable="false" action-ids="256,512,64,131072"`)), "clean", "owned_child"},
		{"passive selectable description", control(leaf(`class="android.view.View" content-desc="Preview" action-ids="256,512,64,131072"`)), "clean", "owned_child"},
		{"actionable selectable text", control(leaf(`text="Preview" action-ids="256,512,64,131072,16"`)), "unknown", "unresolved"},
		{"editable selectable text", control(leaf(`text="Preview" action-ids="256,512,64,131072,2097152"`)), "unknown", "unresolved"},
		{"editable selectable field", control(leaf(`text="Preview" editable="true" action-ids="256,512,64,131072"`)), "unknown", "unresolved"},
		{"scrollable selectable text", control(leaf(`text="Preview" action-ids="256,512,64,131072,4096"`)), "unknown", "unresolved"},
		{"opaque selectable wrapper", control(wrap(`action-ids="131072"`, leaf(`text="Preview"`))), "unknown", "unresolved"},
		{"outside bounds", control(strings.Replace(leaf(`text="Preview"`), "[100,60]", "[120,60]", 1)), "unknown", "unresolved"},
		{"larger parent", strings.Replace(wrap(`text="Settings"`, control("")), "[100,60]", "[120,60]", 1), "unknown", "unresolved"},
		{"foreign", control(strings.Replace(leaf(`text="Preview"`), pkg, "other.example", 1)), "unknown", "unresolved"},
		{"hidden", control(strings.Replace(leaf(`text="Preview"`), `visible-to-user="true"`, `visible-to-user="false"`, 1)), "unknown", "unresolved"},
		{"editable child", control(leaf(`text="Private" editable="true"`)), "unknown", "unresolved"},
		{"password parent", wrap(`text="Private" password="true"`, control("")), "unknown", "unresolved"},
		{"sensitive caption", control(leaf(`text="Verification code"`)), "unknown", "unresolved"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := Analyze("<hierarchy>"+tc.tree+"</hierarchy>", pkg, Rules{})
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, action := range a.Actions {
				if action.Class != "Control" {
					continue
				}
				risk, source := actionPolicyRisk(action, nil)
				if risk != tc.risk || source != tc.source {
					t.Fatalf("got %s/%s, want %s/%s", risk, source, tc.risk, tc.source)
				}
				if reason := action.auditLabel.reason; reason != wantReason[tc.name] {
					t.Fatalf("got ownership reason %q, want %q", reason, wantReason[tc.name])
				}
				if risk, source = actionPolicyRisk(action, &pageExclusions{areas: []Bounds{action.Bounds}}); risk != "dangerous" || source != "page_exclusion" {
					t.Fatalf("lost exclusion: %s/%s", risk, source)
				}
				original := action
				original.auditLabel = controlAuditLabel{}
				encoded, _ := json.Marshal(action)
				legacy, _ := json.Marshal(original)
				if string(encoded) != string(legacy) || actionFingerprint(action) != actionFingerprint(original) || semanticActionKey(action) != semanticActionKey(original) {
					t.Fatal("audit provenance changed serialized dispatch or identity")
				}
				count++
			}
			if count != 2 {
				t.Fatalf("expected both tap and long press, found %d", count)
			}
		})
	}
}

func TestOwnedParentEvidenceReachesExecutedReceipt(t *testing.T) {
	const tree = `<hierarchy><node package="org.example" visible-to-user="true" content-desc="Preview" bounds="[0,0][50,50]"><node class="Control" package="org.example" visible-to-user="true" clickable="true" bounds="[0,0][50,50]"/></node></hierarchy>`
	analysis, err := Analyze(tree, "org.example", Rules{})
	if err != nil || len(analysis.Actions) != 1 {
		t.Fatalf("analysis: %+v, %v", analysis, err)
	}
	device := &fakeDevice{foreground: "org.example", hierarchy: tree}
	manager := New(device, device, device)
	ctx := context.Background()
	activity, _ := device.ForegroundActivity(ctx)
	node := &graphNode{activity: activity, semantic: "page", analysis: analysis, tried: map[string]bool{}, actionAttempts: map[string]int{}}
	action := analysis.Actions[0]
	manager.mu.Lock()
	if got := manager.executeChosen(ctx, Config{RequestID: "audit", Package: "org.example"}, &runLoop{}, node, analysis, activity, action); got != loopContinue {
		t.Fatalf("dispatch: %v", got)
	}
	r := manager.receipts.All()
	if len(r) != 1 || r[0].Status != "executed" || r[0].PolicyRisk != "clean" || r[0].PolicyRiskSource != "owner_parent" || r[0].ActionFingerprint != actionFingerprint(action) {
		t.Fatalf("receipt: %+v", r)
	}
	encoded, err := json.Marshal(r)
	if err != nil || strings.Contains(string(encoded), "Preview") {
		t.Fatal("receipt unexpectedly included the label")
	}
}
