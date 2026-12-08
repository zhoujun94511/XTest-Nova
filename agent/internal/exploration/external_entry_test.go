package exploration

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func TestExternalLandingArchivesCheckoutControlIdentity(t *testing.T) {
	const store = "com.android.vending"
	const checkout = store + "/.billing.acquire.Checkout"
	const details = store + "/.StoreDetails"
	advance := Action{ID: "first", Type: "tap", Class: "Button", Text: "Next"}
	restore := Action{ID: "restore", Type: "tap", Text: "Restore purchases"}
	seen := make(map[string]string)
	for _, tc := range []struct {
		name, source, dest, id, res, price, basis string
		blocked                                   bool
	}{
		{"first", "sample/.Shop", checkout, "a", "", "€3.49", "offer_context", false},
		{"moved", "sample/.Shop", checkout, "b", "", "€3.49", "offer_context", false},
		{"other price", "sample/.Shop", checkout, "a", "", "€7.49", "offer_context", false},
		{"other source", "sample/.Details", checkout, "a", "", "€3.49", "offer_context", false},
		{"id", "sample/.Shop", checkout, "a", "sample:id/open", "", "resource_id", false},
		{"missing evidence", "sample/.Shop", checkout, "a", "", "", "unavailable", false},
		{"interrupted", "sample/.Shop", checkout, "a", "", "€3.49", "unavailable", true},
		{"listing", "sample/.Shop", details, "a", "", "€3.49", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(nil, nil, nil)
			action := advance
			action.ID, action.ResourceID = tc.id, tc.res
			source := &graphNode{activity: tc.source, semantic: "source", analysis: Analysis{Actions: []Action{action, restore}}}
			if tc.price != "" {
				source.analysis.Actions = append(source.analysis.Actions, Action{ID: "plan", Type: "tap", Text: tc.price})
			}
			m.nodes["source"] = source
			m.steps = []Step{{Number: 1, StepID: "tap", From: "source", Action: action}}
			m.noteExternalLandingLocked(Config{Package: "sample"}, &runLoop{pending: 0, pendingNoteBlocked: tc.blocked}, store, tc.dest, time.Now())
			encoded, err := json.Marshal(m.Steps()[0].Interruption)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]any
			if err := json.Unmarshal(encoded, &fields); err != nil {
				t.Fatal(err)
			}
			basis, present := fields["checkoutControlBasis"]
			if present != (tc.basis != "") || present && basis != tc.basis {
				t.Fatalf("basis %v, want %q", basis, tc.basis)
			}
			digest, present := fields["checkoutControlSha256"]
			if tc.basis == "" || tc.basis == "unavailable" {
				if present {
					t.Fatal("unverified landing has a control digest")
				}
				return
			}
			hash, ok := digest.(string)
			if !ok || len(hash) != 64 {
				t.Fatalf("invalid digest %v", digest)
			}
			seen[tc.name] = hash
		})
	}
	if seen["first"] != seen["moved"] || seen["first"] == seen["other price"] || seen["first"] == seen["other source"] {
		t.Fatalf("control identity across layouts, prices and activities: %v", seen)
	}
}

func TestOnlyVerifiedBillingHandoffBlocksMovedControl(t *testing.T) {
	const activity = "sample/.Catalog"
	const store = "com.android.vending"
	var loop runLoop
	a := Action{ID: "before", Type: "tap", Class: "Button", ResourceID: "sample:id/offer", Text: "Get offer"}
	m := New(nil, nil, nil)
	node := &graphNode{activity: activity, semantic: "catalog"}
	m.noteExternalEntryLocked(&loop, node, a, store, store+"/.StoreDetailsActivity", 1)
	if m.selectionBlocked(node, activity, a, &loop) {
		t.Fatal("a store detail page must remain eligible")
	}
	m.noteExternalEntryLocked(&loop, node, a, store, store+"/com.android.finsky.billing.acquire.Checkout", 2)
	a.ID = "new-position"
	if !m.selectionBlocked(node, activity, a, &loop) || m.selectionBlocked(node, "sample/.Other", a, &loop) {
		t.Fatal("checkout evidence was lost on a layout change or extended to another activity")
	}
	node.analysis.Actions = []Action{a}
	if usable, _ := m.candidateCountsLocked(node, activity); usable != 0 {
		t.Fatal("state and graph count a known checkout as usable")
	}
	if usable, _ := m.candidateCountsLocked(node, "sample/.Other"); usable != 1 {
		t.Fatal("a control on another activity lost its eligibility")
	}
	a.Text = "Compare plans"
	if m.selectionBlocked(node, activity, a, &loop) {
		t.Fatal("a distinct price comparison control was blocked")
	}
}

func TestExternalEntryCooldownTracksObservedDestination(t *testing.T) {
	var loop runLoop
	m := New(nil, nil, nil)
	a := Action{ID: "content", Type: "tap"}
	note := func(destination string, step int) {
		m.noteExternalEntryLocked(&loop, &graphNode{activity: "sample/.Feed"}, a, "viewer", destination, step)
	}
	note("viewer/.First", 1)
	note("viewer/.Second", 2)
	if loop.externalEntryCooling("sample/.Feed", a, 3) {
		t.Fatal("different destinations were counted together")
	}
	note("viewer/.Second", 3)
	if !loop.externalEntryCooling("sample/.Feed", a, 4) || loop.externalEntryCooling("sample/.Detail", a, 4) {
		t.Fatal("cooldown must apply only to the observed entry")
	}
	if loop.externalEntryCooling("sample/.Feed", a, 3+entryResampleInterval(2)) {
		t.Fatal("expired entry was not released")
	}
}

func TestCheckoutWithoutResourceIDRequiresSameOfferAndUniqueControl(t *testing.T) {
	const source = "sample/.Store"
	const store = "com.android.vending"
	const checkout = store + "/com.android.finsky.billing.acquire.Checkout"
	advance := Action{ID: "first", Type: "tap", Class: "Button", Description: "Next"}
	restore := Action{ID: "restore", Type: "tap", Text: "Restore purchases"}
	price := Action{ID: "price", Type: "tap", Text: "€3.49"}
	node := &graphNode{activity: source, semantic: "offer", analysis: Analysis{Actions: []Action{advance, restore, price}}}
	m := New(nil, nil, nil)
	loop := &runLoop{}
	m.noteExternalEntryLocked(loop, node, advance, store, store+"/.Details", 1)
	if m.selectionBlocked(node, source, advance, loop) {
		t.Fatal("ordinary store listing established checkout history")
	}
	m.noteExternalEntryLocked(loop, node, advance, store, checkout, 2)
	advance.ID, advance.Y = "moved", 100
	otherPrice := price
	otherPrice.Text = "€7.49"
	compare := Action{ID: "compare", Type: "tap", Text: "Compare plans"}
	for _, tc := range []struct {
		name                string
		choices             []Action
		onboarding, blocked bool
	}{
		{"same offer", []Action{compare, advance, restore, price}, false, true},
		{"different offer", []Action{advance, restore, otherPrice}, false, false},
		{"ambiguous price", []Action{advance, restore, price, otherPrice}, false, false},
		{"two matching buttons", []Action{advance, advance, restore, price}, false, false},
		{"ordinary details", []Action{advance, price}, false, false},
		{"ordinary wizard", []Action{advance, restore, price}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node.analysis.Actions, node.onboarding = tc.choices, tc.onboarding
			if got := m.selectionBlocked(node, source, advance, loop); got != tc.blocked {
				t.Fatalf("blocked=%v want %v", got, tc.blocked)
			}
			if m.selectionBlocked(node, source, compare, loop) || m.selectionBlocked(node, "sample/.AnotherStore", advance, loop) {
				t.Fatal("checkout evidence escaped its control or activity")
			}
			want := len(tc.choices)
			if tc.blocked {
				want--
			}
			if usable, _ := m.candidateCountsLocked(node, source); usable != want {
				t.Fatalf("usable=%d want %d", usable, want)
			}
		})
	}
}

func TestChangingProgressAdEntryRequiresAttributedIndependentAds(t *testing.T) {
	const act = "sample/.Library"
	m := New(nil, nil, nil)
	m.receipts = execution.NewReceiptStore()
	loop := &runLoop{}
	row := func(value int) Action {
		return Action{ID: fmt.Sprintf("row-%d", value), Type: "tap", Class: "ViewGroup", ResourceID: "sample:id/item", Description: fmt.Sprintf("Continue session (%d/10)", value)}
	}
	replay := false
	observe := func(number, value int, status execution.ReceiptStatus) Step {
		s := Step{StepID: fmt.Sprint(number), Number: number, From: "source", ObservationID: "obs", Action: row(value), KnownPathReplay: &replay}
		_, _, err := m.receipts.Accept(execution.ActionReceipt{StepID: s.StepID, SourceFingerprint: s.From, ObservationID: s.ObservationID, ActionFingerprint: actionFingerprint(s.Action), PolicyRisk: "clean"})
		if err != nil {
			t.Fatal(err)
		}
		m.receipts.Finish(s.StepID, status, "", "", "", "")
		m.noteProgressAd(loop, act, s, number)
		return s
	}
	first := observe(21, 5, execution.ReceiptExecuted)
	m.noteProgressAd(loop, act, first, 22)
	observe(25, 6, execution.ReceiptRejected)
	if got := loop.cooledProgressAd(act, row(6), 30); got != "" {
		t.Fatal("duplicate or rejected input earned a cooldown")
	}
	second := observe(37, 6, execution.ReceiptExecuted)
	loop.clearProgressAd(act, second)
	entry := row(7)
	if loop.cooledProgressAd(act, entry, 147) != second.StepID {
		t.Fatal("two independently observed ads did not cover the next moved row")
	}
	for _, label := range []string{"Continue session（７／１０）", "Continue session ( ٧ / ١٠ )", "Continue session (७/१०)"} {
		localized := entry
		localized.Description = label
		if loop.cooledProgressAd(act, localized, 147) != second.StepID {
			t.Fatalf("localized next increment %q did not match attributed receipts", label)
		}
	}
	if loop.cooledProgressAd(act, entry, 37+2*entryResampleInterval(2)) != "" || loop.cooledProgressAd("sample/.Other", entry, 147) != "" {
		t.Fatal("cooldown escaped its time or activity")
	}
	for _, label := range []string{"Open another session (7/10)", "Continue session (7/11)", "Continue session (7/10) today", "(7/10)", "Continue session 7/10", "Continue session (７／１０）", "Continue session (7//10)", "Continue session (7/1 0)", "Continue session (7/00000010)"} {
		a := entry
		a.Description = label
		if loop.cooledProgressAd(act, a, 147) != "" {
			t.Fatalf("unrelated progress entry %q was deferred", label)
		}
	}
	for _, mutate := range []func(*Action){func(a *Action) { a.Type = "swipe" }, func(a *Action) { a.ResourceID = "" }, func(a *Action) { a.Text = "different role" }, func(a *Action) { a.Recovery = true }, func(a *Action) { a.Class = "Button" }} {
		a := entry
		mutate(&a)
		if loop.cooledProgressAd(act, a, 147) != "" {
			t.Fatalf("unrelated control was deferred: %+v", a)
		}
	}
	safe := Action{ID: "search", Type: "tap", Class: "Button", Text: "Search"}
	danger := Action{ID: "danger", Type: "tap", Class: "Button", Text: "Delete my account"}
	cfg := Config{Package: "sample", EnableScroll: true}
	for _, tc := range []struct {
		peer Action
		want string
	}{{safe, safe.ID}, {danger, entry.ID}, {Action{}, entry.ID}} {
		n := &graphNode{semantic: "library", activity: act, tried: map[string]bool{}, actionAttempts: map[string]int{}}
		n.analysis = Analysis{Fingerprint: "library", Actions: []Action{entry}}
		if tc.peer.ID != "" {
			n.analysis.Actions = append(n.analysis.Actions, tc.peer)
		}
		loop.expandedChoices = map[string]bool{entry.ID: true}
		m.steps = make([]Step, 147)
		c := m.chooseActionLocked(cfg, n, n.analysis, act, loop)
		if c.action.ID != tc.want {
			t.Fatalf("selected %s, want %s", c.action.ID, tc.want)
		}
		if tc.want == safe.ID && (loop.progressAdAlternative.AdSourceStepID != second.StepID || loop.progressAdAlternative.DisplacedActionID != entry.ID || loop.verifyReplayGoalID != safe.ID) {
			t.Fatal("missing actual displacement or live validation")
		}
		m.releaseSemanticAction(act, n.semantic, c.action)
		loop.progressAdAlternative = ExternalAlternative{}
		loop.verifyReplayGoalID = ""
	}
	loop.clearProgressAd(act, Step{StepID: "ordinary", Action: entry})
	if loop.cooledProgressAd(act, entry, 150) != "" {
		t.Fatal("business landing failed to release progress entry")
	}
	observe(151, 7, execution.ReceiptExecuted)
	observe(152, 8, execution.ReceiptExecuted)
	if loop.cooledProgressAd(act, row(9), 153) != "" {
		t.Fatal("last increment lost its completion opportunity")
	}
}
