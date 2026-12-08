package exploration

import (
	"context"
	"maps"
	"testing"
)

func TestReturnCandidateAuditCountsObservationsAndExecutedReviews(t *testing.T) {
	ctx := context.Background()
	device := &fakeDevice{foreground: "example"}
	m := New(device, device, device)
	cfg := Config{Package: "example", RequestID: "return-candidates"}
	loop := &runLoop{pending: -1}
	activity, _ := device.ForegroundActivity(ctx)
	page := Analysis{Fingerprint: "list"}
	node := m.recordPageLocked(cfg, &page, activity, loop)
	choose := func() chosenAction { return m.chooseActionLocked(cfg, node, node.analysis, activity, loop) }
	choose()
	if m.state.ReturnCandidateAudit != nil {
		t.Fatal("unrelated Activity contributed an observation")
	}
	// A confirmed BACK on an entry without identifiable list siblings still
	// opens the parent audit, and an empty page is a measured observation.
	m.navigationYield.noteImmediateChildReturn(&familyVisit{key: [2]string{activity, ""}, escapeBack: 1}, 1)
	choose()
	if m.state.ReturnCandidateAudit.Observations != 1 || m.state.ReturnCandidateAudit.Candidates != 0 || loop.returnCandidateReview != nil {
		t.Fatal("empty observations must be counted without an executed review")
	}
	row := Action{ID: "one", Type: "tap", Text: "One", familyShape: "rows"}
	tried := Action{ID: "two", Type: "tap", Text: "Two"}
	seen := Action{ID: "three", Type: "tap", Text: "Three"}
	blocked := Action{ID: "four", Type: "tap", Text: "Four"}
	other := Action{ID: "five", Type: "tap", Text: "Five"}
	node.analysis.Actions = []Action{row, row, tried, seen, blocked, other}
	node.tried[tried.ID] = true
	m.markSemanticAction(activity, node.semantic, seen)
	m.blockEdgeLocked(node.semantic, semanticActionKey(blocked))
	choice := choose()
	want := map[string]int{"unsampled_entry": 1, "already_tried": 1, "semantic_action_seen": 1, "selection_blocked": 1, "no_family": 1}
	review := loop.returnCandidateReview
	if choice.signal != loopNext || review == nil || review.Candidates != 5 || !maps.Equal(review.Reasons, want) || len(review.Examples) != 4 {
		t.Fatalf("candidate filters did not partition the snapshot: %+v %+v", choice, review)
	}
	if review.Reasons[review.SelectedReason] != 1 || loop.familyReturnChoice != nil {
		t.Fatalf("ordinary dispatch with zero cooled candidates: %+v", review)
	}
	m.mu.Lock()
	if m.executeChosen(ctx, cfg, loop, node, node.analysis, activity, choice.action) != loopContinue {
		t.Fatal("execution failed")
	}
	state, _, steps, _, _ := m.ReportSnapshot()
	if state.ReturnCandidateAudit.Observations != 2 || state.ReturnCandidateAudit.Candidates != 5 || len(steps) != 1 ||
		!maps.Equal(steps[0].ReturnCandidateReview.Reasons, want) || loop.returnCandidateReview != nil {
		t.Fatalf("dispatch and observation were conflated: %+v %+v", state.ReturnCandidateAudit, steps)
	}
	delete(state.ReturnCandidateAudit.Reasons, "no_family")
	delete(steps[0].ReturnCandidateReview.Reasons, "no_family")
	steps[0].ReturnCandidateReview.Examples[0].Reason = ""
	if !maps.Equal(m.State().ReturnCandidateAudit.Reasons, want) || !maps.Equal(m.Steps()[0].ReturnCandidateReview.Reasons, want) ||
		m.Steps()[0].ReturnCandidateReview.Examples[0].Reason == "" {
		t.Fatal("published evidence shares mutable diagnostic data with the manager")
	}
}

func TestUnresolvedReturnedEntryYieldsOnlyToNewSafeWork(t *testing.T) {
	const activity = "example/.List"
	entry := Action{ID: "entry", Type: "tap", Description: "Item", familyShape: "row", auditLabel: controlAuditLabel{source: "unresolved", risk: "unknown"}}
	safe := Action{ID: "work", Type: "tap", Text: "Inspect"}
	for _, tc := range []struct {
		name string
		want string
	}{
		{"new safe alternative", safe.ID}, {"ordinary choice already safe", safe.ID},
		{"only entry", entry.ID}, {"unresolved alternative", entry.ID}, {"dangerous owner", entry.ID},
		{"alternative previously executed", entry.ID}, {"resampling eligible", entry.ID},
		{"multiple landings", entry.ID}, {"productive child", entry.ID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := New(nil, nil, nil)
			cfg := Config{Package: "example", Seed: 1}
			loop := &runLoop{pending: -1}
			alt := safe
			node := &graphNode{activity: activity, semantic: "list", tried: map[string]bool{}, actionAttempts: map[string]int{}}
			family := familyVisit{source: node.semantic, destination: "detail", exactControl: exactEntryKey(entry), key: [2]string{activity, entry.familyShape}, escapeBack: 1}
			m.navigationYield.noteLocalLanding(&family, 0)
			m.navigationYield.noteImmediateChildReturn(&family, 0)
			sibling := family
			sibling.exactControl = "another row"
			m.navigationYield.noteImmediateChildReturn(&sibling, 0)
			m.navigationYield.noteImmediateChildReturn(&family, 0)
			switch tc.name {
			case "ordinary choice already safe":
				cfg.Seed = 0
			case "unresolved alternative":
				alt.auditLabel = controlAuditLabel{source: "unresolved", risk: "unknown"}
			case "dangerous owner":
				alt.auditLabel = controlAuditLabel{source: "owner_parent", risk: "dangerous"}
			case "alternative previously executed":
				node.actionAttempts[alt.ID] = 1
			case "resampling eligible":
				m.steps = make([]Step, childReturnCooldownSteps)
			case "multiple landings":
				family.destination = "other"
				m.navigationYield.noteLocalLanding(&family, 1)
			case "productive child":
				m.navigationYield.updateLocalRoute(&family, func(r *localLanding) { r.childWork = true })
			}
			node.analysis.Actions = []Action{entry, alt}
			if tc.name == "only entry" {
				node.analysis.Actions = []Action{entry}
			}
			chosen := m.chooseActionLocked(cfg, node, node.analysis, activity, loop)
			displaced := tc.name == "new safe alternative"
			if chosen.signal != loopNext || chosen.action.ID != tc.want || (loop.familyReturnChoice != nil) != displaced {
				t.Fatalf("chosen %s, choice evidence %+v", chosen.action.ID, loop.familyReturnChoice)
			}
			if displaced && (loop.familyReturnChoice.DisplacedActionID != entry.ID || loop.familyReturnChoice.RecoveryCandidates != 1 ||
				loop.returnCandidateReview.Reasons["unresolved_recovery_entry"] != 1) {
				t.Fatalf("unverified displacement %+v, review %+v", loop.familyReturnChoice, loop.returnCandidateReview)
			}
		})
	}
}
