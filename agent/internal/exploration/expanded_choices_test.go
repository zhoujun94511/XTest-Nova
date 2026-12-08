package exploration

import "testing"

func TestExpandedChoicesPreferNewBranchesOnce(t *testing.T) {
	tap := func(label string, top int) Action {
		return Action{ID: label, Type: "tap", Description: label, Class: "View", X: 20, Y: top + 10, Bounds: Bounds{0, top, 40, top + 20}}
	}
	trigger, replacement := tap("Tools", 200), tap("Collapse", 200)
	background, second := tap("Feed", 0), tap("History", 30)
	first, other, external := tap("Capture", 90), tap("Import", 120), tap("Cloud sync", 150)
	before := Analysis{Fingerprint: "home", NodeCount: 12, Actions: []Action{trigger, background, second}}
	after := Analysis{Fingerprint: "open", NodeCount: 26, Actions: []Action{replacement, background, second, first, other, external}}
	for seed := int64(0); seed < 12; seed++ {
		m := New(nil, nil, nil)
		loop, config := &runLoop{pending: -1}, Config{Seed: seed, RecoverPopups: true}
		activity := "example/.Main"
		m.recordPageLocked(config, &before, activity, loop)
		m.steps = append(m.steps, Step{From: before.Fingerprint, Action: trigger})
		loop.pending = 0
		node := m.recordPageLocked(config, &after, activity, loop)
		m.navigationYield.note(activity, "another-variant", semanticActionKey(first), true, true)
		if chosen := m.chooseActionLocked(config, node, after, activity, loop); chosen.action.ID != other.ID {
			t.Fatalf("seed %d: got %s", seed, chosen.action.ID)
		}
		m.recordPageLocked(config, &after, activity, loop)
		if len(loop.expandedChoices) > 0 {
			t.Fatal("reused expansion signal without a new opening action")
		}
	}
	unchanged := after
	unchanged.Actions = append([]Action{trigger}, after.Actions[1:]...)
	if len(newlyExpandedChoices(before, unchanged, trigger)) != 0 {
		t.Fatal("list growth without a changed toggle gained priority")
	}
	unrelated := after
	unrelated.Actions = []Action{replacement, first, other, external}
	if len(newlyExpandedChoices(before, unrelated, trigger)) != 0 {
		t.Fatal("new page treated as in-place expansion")
	}
}
