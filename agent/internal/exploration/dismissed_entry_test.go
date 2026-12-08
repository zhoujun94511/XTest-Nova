package exploration

import (
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func TestDismissedEntryRequiresIndependentSettledVisits(t *testing.T) {
	const activity = "sample/.Editor"
	entry := Action{ID: "one", Type: "tap", Class: "Button", Text: "View options"}
	close := Action{ID: "dismiss", Type: "tap", exposedBackdrop: true}
	m := New(nil, nil, nil)
	source := &graphNode{activity: activity}
	m.nodes["src"] = source
	loop := &runLoop{pending: 1}
	replay := false
	visit := func(page string, firstSeen bool, exit Action, gap bool) {
		source.semantic = page
		start := time.Now()
		m.steps = []Step{
			{At: start, Number: 1, From: "src", Destination: "modal", Action: entry, directLanding: true,
				KnownPathReplay: &replay, PageProgress: &PageProgressEvidence{NewState: firstSeen}},
			{At: start.Add(time.Second), Number: 2, From: "modal", Destination: "next", Action: exit, directLanding: true, WorkEvidence: WorkRepeated},
		}
		loop.familyObservationGap = gap
		m.observePanelEntry(loop, activity, "modal", activity, "known-other-page", false)
	}
	for _, page := range []string{"a", "b", "a", "b"} {
		visit(page, false, close, false)
	}
	visit("c", true, close, false)
	visit("c", false, close, true)
	if m.navigationYield.cooledPanel(activity, entry, 3) != "" {
		t.Fatal("too few independent known landings")
	}
	visit("c", false, close, false)
	if m.navigationYield.cooledPanel(activity, entry, 3) != "modal" || m.navigationYield.cooledPanel(activity, entry, 66) != "" {
		t.Fatal("incorrect cooldown window")
	}
	other := entry
	other.Text = "Export"
	if m.navigationYield.cooledPanel(activity, other, 3) != "" || m.navigationYield.cooledPanel("sample/.Other", entry, 3) != "" {
		t.Fatal("cooldown escaped the observed control or activity")
	}
	visit("a", false, other, false)
	if m.navigationYield.cooledPanel(activity, entry, 3) != "" {
		t.Fatal("ordinary interaction in the child did not release the entry")
	}
}

func TestDismissedEntryReplacesOnlyWithFreshSafeLocalWork(t *testing.T) {
	cfg := Config{Package: "sample", EnableScroll: true}
	entry := Action{ID: "open", Type: "tap", Class: "Button", Text: "View options"}
	safe := Action{ID: "help", Type: "tap", Class: "Button", Text: "Help"}
	risk := Action{ID: "danger", Type: "tap", Class: "Button", Text: "Delete my account"}
	for _, tc := range []struct {
		name         string
		alternatives []Action
		want         string
	}{
		{"safe", []Action{safe}, safe.ID}, {"none", nil, entry.ID}, {"risky", []Action{risk}, entry.ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(nil, nil, nil)
			n := &graphNode{semantic: "next", activity: "sample/.Editor", tried: map[string]bool{}, actionAttempts: map[string]int{}}
			n.analysis = Analysis{Fingerprint: "next", Actions: append([]Action{entry}, tc.alternatives...)}
			m.nodes["next"] = n
			for _, s := range []string{"a", "b", "c"} {
				m.navigationYield.noteDismissedEntry(n.activity, s, "modal", entry, 0)
			}
			loop := &runLoop{pending: -1, expandedChoices: map[string]bool{entry.ID: true}}
			chosen := m.chooseActionLocked(cfg, n, n.analysis, n.activity, loop)
			if chosen.action.ID != tc.want || (loop.displacedPanelEntry != nil) != (tc.name == "safe") {
				t.Fatalf("selected %+v evidence %+v", chosen.action, loop.displacedPanelEntry)
			}
			if tc.name == "safe" && (loop.displacedPanelEntry.ActionID != entry.ID || loop.displacedPanelEntry.Destination != "modal" ||
				m.seenSemanticAction(n.activity, n.semantic, semanticActionKey(entry)) || loop.verifyReplayGoalID != safe.ID) {
				t.Fatal("displaced input remained reserved or replacement did not request live validation")
			}
			m.releaseSemanticAction(n.activity, n.semantic, chosen.action)
			if a, ok := m.frontierWork(cfg, n, loop, nil); !ok || a.ID != tc.want {
				t.Fatalf("route planned for %+v, want %s", a, tc.want)
			}
		})
	}
}

func TestTwoLayerDismissalFromConfirmedPresses(t *testing.T) {
	const activity = "sample/.Content"
	for _, scenario := range []string{"matched", "missing geometry", "crossed step", "different intermediate",
		"new intermediate", "new final", "different control", "different bounds", "replayed entry", "first visit", "gap"} {
		t.Run(scenario, func(t *testing.T) {
			m := New(nil, nil, nil)
			fresh, replay := false, true
			entry := Action{ID: "entry", Type: "tap", Description: "Option", Class: "Row"}
			first := Action{ID: "same", Type: "tap", Class: "View", Bounds: Bounds{0, 135, 1264, 2650}, X: 632, Y: 1392}
			other := first
			other.Y, other.exposedBackdrop = 663, true
			for _, page := range []string{"a", "b", "c"} {
				m.nodes[page] = &graphNode{activity: activity, semantic: page}
				start := time.Now()
				m.steps = []Step{
					{Number: 1, At: start, From: page, Destination: "front", Action: entry, WorkEvidence: WorkNewFrontier,
						KnownPathReplay: &fresh, directLanding: true, PageProgress: &PageProgressEvidence{NewEdge: true}},
					{Number: 2, At: start.Add(time.Second), From: "front", Destination: "middle-1", Action: first, WorkEvidence: WorkRepeated,
						KnownPathReplay: &replay, directLanding: true},
					{Number: 3, At: start.Add(2 * time.Second), From: "middle-2", Destination: "business", Action: other, WorkEvidence: WorkRepeated,
						KnownPathReplay: &replay, directLanding: true},
				}
				intermediate := "middle"
				switch scenario {
				case "missing geometry":
					m.steps[2].Action.exposedBackdrop = false
				case "crossed step":
					m.steps[2].Number++
				case "different intermediate":
					intermediate = "another"
				case "different control":
					m.steps[2].Action.ID = "another"
				case "different bounds":
					m.steps[2].Action.Bounds.Top++
				case "replayed entry":
					m.steps[0].KnownPathReplay = &replay
				case "first visit":
					m.steps[0].PageProgress.NewState = true
				}
				loop := &runLoop{pending: 1}
				m.observePanelEntry(loop, activity, "front", activity, "middle", scenario == "new intermediate")
				loop.pending, loop.familyObservationGap = 2, scenario == "gap"
				m.observePanelEntry(loop, activity, intermediate, activity, "return-variant", scenario == "new final")
			}
			active := m.navigationYield.cooledPanel(activity, entry, 4) != ""
			if active != (scenario == "matched") {
				t.Fatalf("active=%v for %s", active, scenario)
			}
		})
	}
}

func TestAdjacentPanelInputsOnlyCrossPreDispatchRejections(t *testing.T) {
	for _, scenario := range []string{"stale", "failed", "screen off", "executed", "missing", "different observation",
		"different owner", "changed page", "recovery", "timestamps", "unfinished"} {
		t.Run(scenario, func(t *testing.T) {
			m := New(nil, nil, nil)
			m.config.RequestID = "owner"
			for _, fp := range []string{"first", "second"} {
				m.nodes[fp] = &graphNode{activity: "app/.Main", semantic: "panel"}
			}
			before := Step{StepID: "owner:step-000001", Number: 1, Destination: "first", At: time.Now().Add(-time.Second)}
			after := Step{StepID: "owner:step-000003", Number: 3, From: "second"}
			r := execution.ActionReceipt{StepID: "owner:step-000002", ObservationID: observationID("owner", 2, "first"), SourceFingerprint: "first", ActionFingerprint: "tap"}
			status, code, settled := execution.ReceiptRejected, "stale_observation", "second"
			switch scenario {
			case "failed":
				status = execution.ReceiptFailed
			case "screen off":
				code = "screen_off"
			case "executed":
				status = execution.ReceiptExecuted
			case "different observation":
				r.ObservationID = "unrelated"
			case "different owner":
				after.StepID = "another:step-000003"
			case "changed page":
				settled = "unverified"
			case "recovery":
				m.state.RecoveryActions = []RecoveryActionEvent{{RequestedAt: time.Now()}}
			}
			if scenario != "missing" {
				if _, _, err := m.receipts.Accept(r); err != nil {
					t.Fatal(err)
				}
				if scenario != "unfinished" {
					m.receipts.Finish(r.StepID, status, code, "", "", settled)
				}
			}
			after.DispatchedAt = time.Now()
			if scenario == "timestamps" {
				after.DispatchedAt = before.At
			}
			if got := m.adjacentPanelInputs(&before, &after, "app/.Main", "panel"); got != (scenario == "stale") {
				t.Fatalf("accepted gap=%v", got)
			}
		})
	}
}
