package exploration

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestAdExternalLandingReselectsVisibleControl(t *testing.T) {
	const pkg = "fixture.example"
	const activity = pkg + "/" + pkg + ".MainActivity"
	const sdkActivity = pkg + "/com.google.android.gms.ads.AdActivity"
	const root = `<hierarchy><node package="fixture.example" text="Advertisement" bounds="[0,0][1080,2400]">`
	const left = `<node class="android.widget.Button" content-desc="Skip ad" clickable="true" enabled="true" bounds="[48,48][132,132]"/>`
	const right = `<node class="android.widget.Button" content-desc="Close ad" clickable="true" enabled="true" bounds="[900,48][984,132]"/>`
	const end = "</node></hierarchy>"
	for _, source := range []string{activity, sdkActivity} {
		t.Run(source, func(t *testing.T) {
			cfg := Config{RequestID: "ad-feedback", Package: pkg}
			if err := cfg.SpecialHandling.normalize(); err != nil {
				t.Fatal(err)
			}
			d := &fakeDevice{foreground: pkg, hierarchy: root + left + right + end}
			m := New(d, d, d)
			loop := &runLoop{pending: -1, specialAttempts: map[string]int{}}
			inspect := func(body, current string) Action {
				event, found, err := inspectSpecialWithWizard(body, pkg, pkg, current, cfg.SpecialHandling, &wizardObservation{}, loop.rejectedAdCandidates)
				if err != nil || !found || event.Action == nil {
					t.Fatalf("missing ad action: %+v %v", event, err)
				}
				return *event.Action
			}
			first := inspect(d.hierarchy, source)
			if first.Type != "tap" || first.Description != "Skip ad" {
				t.Fatalf("first action %+v", first)
			}
			if source == activity {
				m.handleSpecialScene(context.Background(), cfg, loop, pkg, source, "", d.hierarchy)
			} else {
				m.steps = []Step{{Action: first}}
				loop.pendingSpecial = &pendingSpecialLanding{foreground: pkg, generation: pageGeneration{activity: source}, adScene: adScene{adTypeInterstitial, adPhaseClose}}
			}
			m.settleSpecial(cfg, loop, "external", "external.market", "external.market/.Page", "", "external:external.market")
			if len(loop.rejectedAdCandidates) != 1 || inspect(d.hierarchy, source).Description != "Close ad" ||
				inspect(root+left+end, source).Type != "back" {
				t.Fatalf("failed to reselect an alternative or fall back to Back: %+v", loop.rejectedAdCandidates)
			}
			if got := inspect(strings.Replace(d.hierarchy, "Skip ad", "Close ad", 1), source); got.X != first.X {
				t.Fatalf("different label inherited rejection: %+v", got)
			}
			if got := inspect(d.hierarchy, pkg+"/OtherAdHost"); got.Description != first.Description {
				t.Fatalf("another activity inherited rejection: %+v", got)
			}
			if got := inspect(strings.Replace(d.hierarchy, "Advertisement", "Advertisement Install now", 1), source); got.Description != first.Description {
				t.Fatalf("another ad phase inherited rejection: %+v", got)
			}
			loop.rejectedAdCandidates[0].until = time.Now()
			if got := inspect(d.hierarchy, source); got.ID != first.ID {
				t.Fatalf("expired candidate not retried: %+v", got)
			}
		})
	}
}

func TestAdCandidateFeedbackRequiresDirectTapLanding(t *testing.T) {
	cfg := Config{Package: "fixture.example"}
	for _, tc := range []struct{ kind, action, outcome, foreground string }{
		{"ad", "tap", "changed", cfg.Package},
		{"ad", "tap", "interrupted", ""},
		{"ad", "back", "external", "external.market"},
		{"paywall", "tap", "external", "external.market"},
	} {
		d := &fakeDevice{}
		m := New(d, d, d)
		m.steps = []Step{{Action: Action{SpecialKind: tc.kind, Type: tc.action}}}
		loop := &runLoop{pendingSpecial: &pendingSpecialLanding{foreground: cfg.Package, adScene: adScene{adTypeInterstitial, adPhaseClose}}}
		m.settleSpecial(cfg, loop, tc.outcome, tc.foreground, "", "", "")
		if len(loop.rejectedAdCandidates) != 0 {
			t.Errorf("%+v rejected an unrelated candidate", tc)
		}
	}
}

func TestAdDismissDispatchSourcesAndLinks(t *testing.T) {
	const root = `<hierarchy><node package="fixture.example" bounds="[0,0][1080,2400]">`
	const corner = `<node package="fixture.example" class="android.widget.ImageView" enabled="true" clickable="true" bounds="[48,48][132,132]" `
	const activity = "fixture.example/com.google.android.gms.ads.AdActivity"
	policy := SpecialHandling{}
	if err := policy.normalize(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ attrs, wantSource string }{
		{`resource-id="https://fixture.invalid/close" text="Close"`, ""},
		{`text="payload%23Intent%3Bscheme%3Dhttps%3Bpackage%3Dfixture%3Bend"`, ""},
		{`content-desc="https%3A%2F%2Ffixture.invalid/close" resource-id="fixture:id/close_button"`, ""},
		{`resource-id="fixture-42" text="Play now"`, ""},
		{`resource-id="fixture-42"`, "corner_control"},
		{`text="Close"`, "explicit_dismiss"},
	} {
		xml := root + corner + tc.attrs + "/></node></hierarchy>"
		event, found, err := inspectSpecialActivity(xml, "fixture.example", "fixture.example", activity, policy)
		if err != nil || !found || event.Action == nil || event.Action.AdCandidateSource != tc.wantSource || (event.Action.Type == "tap") != (tc.wantSource != "") {
			t.Fatalf("%s: got %+v, err=%v", tc.attrs, event.Action, err)
		}
	}
}

func TestAdCornerActionRejectsGenericCreativeSurface(t *testing.T) {
	viewport := specialNode{
		Package: "com.example",
		Class:   "android.widget.FrameLayout",
		Bounds:  "[0,0][1080,2400]",
		Enabled: "true",
		Visible: "true",
	}
	generic := specialNode{
		Package:   "com.example",
		Class:     "android.view.View",
		Bounds:    "[48,48][132,132]",
		Clickable: "true",
		Enabled:   "true",
		Visible:   "true",
	}
	if _, ok := findAdCornerAction([]specialNode{viewport, generic}, "com.example", adCandidateFilter{}); ok {
		t.Fatal("generic creative surface was treated as a dismiss control")
	}
	generic.ResourceID = "fixture-42"
	if _, ok := findAdCornerAction([]specialNode{viewport, generic}, "com.example", adCandidateFilter{}); ok {
		t.Fatal("arbitrary resource creative surface was treated as a dismiss control")
	}
}

func TestAdCornerActionKeepsImageControlFallback(t *testing.T) {
	viewport := specialNode{
		Package: "com.example",
		Class:   "android.widget.FrameLayout",
		Bounds:  "[0,0][1080,2400]",
		Enabled: "true",
		Visible: "true",
	}
	image := specialNode{
		Package:   "com.example",
		Class:     "android.widget.ImageView",
		Bounds:    "[972,48][1056,132]",
		Clickable: "true",
		Enabled:   "true",
		Visible:   "true",
	}
	action, ok := findAdCornerAction([]specialNode{viewport, image}, "com.example", adCandidateFilter{})
	if !ok || action.Class != image.Class {
		t.Fatalf("image close candidate was rejected: %#v %v", action, ok)
	}
}

func TestAdCornerActionKeepsExplicitResourceEvidence(t *testing.T) {
	viewport := specialNode{
		Package: "com.example",
		Class:   "android.widget.FrameLayout",
		Bounds:  "[0,0][1080,2400]",
		Enabled: "true",
		Visible: "true",
	}
	close := specialNode{
		Package:     "com.example",
		Class:       "android.view.View",
		ResourceID:  "fixture:id/close_button",
		Description: "creative",
		Bounds:      "[972,48][1056,132]",
		Clickable:   "true",
		Enabled:     "true",
		Visible:     "true",
	}
	if _, ok := findAdCornerAction([]specialNode{viewport, close}, "com.example", adCandidateFilter{}); !ok {
		t.Fatal("explicit close resource was rejected")
	}
}
