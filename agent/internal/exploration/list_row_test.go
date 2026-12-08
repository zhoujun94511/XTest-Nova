package exploration

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func listRowTree(rows ...string) string {
	return `<hierarchy><node class="android.widget.ListView" resource-id="sample:id/collection" package="sample" visible-to-user="true" bounds="[0,0][200,500]">` + strings.Join(rows, "") + "</node></hierarchy>"
}

func listTestRow(title, subtitle, extra string, top int) string {
	bounds := fmt.Sprintf(` bounds="[0,%d][200,%d]"`, top, top+80)
	attr := bounds + ` package="sample" visible-to-user="true" enabled="true"`
	return "<node" + attr + ` class="Row" clickable="true">` + "<node" + attr + ` text="` + title + `"/><node` +
		attr + ` text="` + subtitle + `"/>` + extra + "</node>"
}

func TestListRowScopedPassiveHeading(t *testing.T) {
	title := "A long heading beyond the visible display prefix"
	good := listTestRow(title, "83 items", "", 0)
	for _, tc := range []struct {
		name, row string
		eligible  bool
	}{
		{"captions", good, true},
		{"dynamic heading", strings.Replace(good, title, "Lap 144", 1), false},
		{"short heading", strings.Replace(good, title, "OK", 1), false},
		{"secondary price", strings.Replace(good, "83 items", "$83", 1), false},
		{"secondary purchase", strings.Replace(good, "83 items", "Pay now", 1), false},
		{"secondary deletion", strings.Replace(good, "83 items", "Delete account", 1), false},
		{"toggle", strings.Replace(good, "clickable=", `checkable="true" clickable=`, 1), false},
		{"independent action", listTestRow(title, "Summary", `<node package="sample" visible-to-user="true" bounds="[0,0][80,20]" action-ids="16"/>`, 0), false},
		{"clipped", listTestRow(title, "Summary", `<node package="sample" visible-to-user="true" bounds="[0,0][201,80]"/>`, 0), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := Analyze(listRowTree(tc.row), "sample", Rules{})
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range a.Actions {
				if row.Class != "Row" {
					continue
				}
				if eligibleListRow(row, nil) != tc.eligible || (row.listRow != nil) != tc.eligible {
					t.Fatalf("unexpected row evidence %+v, policy %+v", row.listRow, row.auditLabel)
				}
				if tc.eligible {
					if row.listRow.name != title || row.Description == title || row.auditLabel.risk != "unknown" ||
						eligibleListRow(row, &pageExclusions{areas: []Bounds{row.Bounds}}) {
						t.Fatal("full heading, classifier or exclusion changed")
					}
				}
				return
			}
			if tc.eligible {
				t.Fatal("missing ordinary row")
			}
		})
	}
}

func TestListRowPriorityRequiresIndependentSettledLandingsAndSafePeer(t *testing.T) {
	cfg := Config{Package: "sample"}
	tree := listRowTree(listTestRow("First chapter", "Details", "", 0), listTestRow("Second chapter", "Details", "", 80))
	device := &fakeDevice{foreground: "sample", hierarchy: tree}
	m := New(device, device, device)
	ctx := context.Background()
	activity, _ := device.ForegroundActivity(ctx)
	a, err := Analyze(tree, cfg.Package, Rules{})
	if err != nil || len(a.Actions) != 2 {
		t.Fatalf("actions %+v, %v", a.Actions, err)
	}
	a.Fingerprint = scopedFingerprint(a.Fingerprint, activity)
	n := &graphNode{activity: activity, semantic: "variant", analysis: a, tried: map[string]bool{}, actionAttempts: map[string]int{}}
	m.nodes[a.Fingerprint] = n
	old, _ := m.selectActionBlocked(n, cfg, nil)
	peer := a.Actions[0]
	if peer.ID == old.ID {
		peer = a.Actions[1]
	}
	choose := func(step int) (Action, *ListRowChoice) {
		return m.freshListPeer(n, cfg, old, step, func(Action) bool { return false })
	}
	y := &m.navigationYield
	y.noteListRow(activity, "variant-a", "detail", old, 0)
	y.noteListRow(activity, "variant-a", "detail", old, 1)
	if _, e := choose(2); e != nil {
		t.Fatal("same observation credited twice")
	}
	y.noteListRow(activity, "variant-b", "detail", old, 2)
	if alt, e := choose(3); e == nil || alt.ID != peer.ID || e.ActionID != old.ID || e.Destination != "detail" {
		t.Fatalf("expected peer, got %+v, %+v", alt, e)
	}
	if _, e := choose(2 + childReturnCooldownSteps); e != nil {
		t.Fatal("missing periodic resampling")
	}
	n.analysis.Actions = append(n.analysis.Actions, peer)
	if _, e := choose(3); e != nil {
		t.Fatal("duplicate heading accepted")
	}
	n.analysis.Actions = n.analysis.Actions[:2]
	rebuilt, err := Analyze(tree, cfg.Package, Rules{})
	if err != nil || listRowCounts(rebuilt.Actions, old.listRow)[old.listRow.name] != 1 {
		t.Fatal("recaptured container lost its identity")
	}
	n.analysis.Actions = append(n.analysis.Actions, rebuilt.Actions...)
	if _, e := choose(3); e != nil {
		t.Fatal("two collections share a scope")
	}
	n.analysis.Actions = n.analysis.Actions[:2]
	m.steps = []Step{{Number: 1, Destination: a.Fingerprint, directLanding: true, ReplayLanding: &ReplayLanding{TargetActionID: old.ID, TargetSemantic: n.semantic, ActualSemantic: n.semantic}}}
	replayLoop := &runLoop{pending: -1, actionAttemptNumber: 1}
	if got := m.chooseActionLocked(cfg, n, a, activity, replayLoop); got.action.ID != old.ID || replayLoop.displacedListRow != nil {
		t.Fatal("existing replay target displaced")
	}
	m.releaseSemanticAction(activity, n.semantic, old)
	m.steps = nil
	loop := &runLoop{pending: -1}
	got := m.chooseActionLocked(cfg, n, a, activity, loop)
	if got.action.ID != peer.ID || loop.displacedListRow == nil || m.seenSemanticAction(activity, n.semantic, semanticActionKey(old)) {
		t.Fatalf("actual choice %+v, displaced %+v", got, loop.displacedListRow)
	}
	cfg.RequestID = "verify-list-row"
	m.mu.Lock()
	if s := m.executeChosen(ctx, cfg, loop, n, a, activity, got.action); s != loopContinue {
		t.Fatal(s)
	}
	if len(m.steps) != 1 || m.steps[0].DisplacedListRow == nil || m.steps[0].Action.ID != peer.ID || m.receipts.All()[0].PolicyRisk != "unknown" {
		t.Fatalf("missing actual receipt/choice %+v", m.steps)
	}
	device.hierarchy = strings.ReplaceAll(tree, peer.listRow.name, "Different chapter")
	inputCount := len(device.commands)
	loop.displacedListRow = &ListRowChoice{ActionID: old.ID, Destination: "detail"}
	m.mu.Lock()
	if s := m.executeChosen(ctx, cfg, loop, n, a, activity, peer); s != loopContinue {
		t.Fatal(s)
	}
	receipts := m.receipts.All()
	rejected, ok := m.receipts.Lookup(cfg.RequestID + ":step-000002")
	if len(m.steps) != 1 || len(device.commands) != inputCount || len(receipts) != 2 || !ok || rejected.Status != "rejected" || rejected.ErrorCode != "stale_observation" {
		t.Fatalf("stale alternative dispatched or recorded as a replacement: %+v", receipts)
	}
	y.noteListRow(activity, "variant-c", "different", old, 4)
	if _, e := choose(5); e != nil {
		t.Fatal("unstable destination still cooled")
	}
}
