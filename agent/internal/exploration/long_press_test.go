package exploration

import (
	"context"
	"testing"
)

func TestLongPressVariantResampleDoesNotRefillRecovery(t *testing.T) {
	d := &fakeDevice{foreground: "com.example"}
	m := New(d, d, d)
	activity, _ := d.ForegroundActivity(context.Background())
	cfg := Config{Package: "com.example", RequestID: "long-press"}
	loop := &runLoop{pending: -1}
	press := Action{ID: "unique-observed-position", Type: "long_press", Class: "View"}
	page := func(fp string) *graphNode {
		a := Analysis{Fingerprint: fp, Actions: []Action{press}}
		return m.recordPageLocked(cfg, &a, activity, loop)
	}
	execute := func(n *graphNode) Step {
		t.Helper()
		choice := m.chooseActionLocked(cfg, n, n.analysis, activity, loop)
		if choice.signal != loopNext || choice.action.ID != press.ID {
			t.Fatalf("expected long press, got %+v", choice)
		}
		m.mu.Lock()
		if m.executeChosen(context.Background(), cfg, loop, n, n.analysis, activity, choice.action) != loopContinue {
			t.Fatal("failed to execute long press")
		}
		return m.steps[len(m.steps)-1]
	}
	first := execute(page("initial"))
	if first.WorkEvidence != WorkNewFrontier || first.LongPressAttempt != LongPressFirst {
		t.Fatalf("unexpected first long press: %+v", first)
	}
	second := page("second-layout")
	if !m.longPressCooling(second, press) || m.hasFrontier(cfg, second, loop) {
		t.Fatal("ordinary or replay scheduler reopened the same control immediately")
	}
	m.steps = append(m.steps, make([]Step, longPressRetryGap)...)
	if m.hasFrontier(cfg, second, loop) {
		t.Fatal("a local resample was advertised as new work")
	}
	loop.frontierAttempts = map[string]bool{"other route": true}
	loop.exhaustionRecoveries = map[string]int{"other page": 2}
	retest := execute(second)
	if retest.LongPressAttempt != LongPressResample || retest.WorkEvidence != WorkRepeated ||
		!loop.frontierAttempts["other route"] || loop.exhaustionRecoveries["other page"] != 2 {
		t.Fatalf("resample changed novelty or recovery budget: %+v", retest)
	}
	third := page("third-layout")
	m.steps = append(m.steps, make([]Step, longPressRetryGap)...)
	if !m.longPressCooling(third, press) {
		t.Fatal("two stays reopened the same long press")
	}
}

func TestLongPressHistoryPreservesControlAndContextIdentity(t *testing.T) {
	m := New(nil, nil, nil)
	original := Action{Type: "long_press", ID: "old-position", Text: "Item 12"}
	n := &graphNode{semantic: "list", activity: "main", analysis: Analysis{Actions: []Action{original}}}
	m.recordLongPress(n, original, false)
	shifted := original
	shifted.ID = "new-position"
	n.analysis.Actions = []Action{shifted}
	if !m.alreadyExecuted(n, shifted) {
		t.Fatal("a uniquely named control moved but lost its history")
	}
	other := shifted
	other.Text = "Item 13"
	if actionID("long_press", &xmlNode{}, shifted.Text) == actionID("long_press", &xmlNode{}, other.Text) {
		t.Fatal("local attempt history would mask a recycled row's new item")
	}
	n.analysis.Actions = []Action{other}
	if m.alreadyExecuted(n, other) {
		t.Fatal("item label changes must reopen the control")
	}
	n.analysis.Actions = []Action{original, shifted}
	if m.alreadyExecuted(n, shifted) || m.recordLongPress(n, shifted, false) != LongPressFingerprint {
		t.Fatal("ambiguous controls shared a history")
	}
	n.analysis.Actions = []Action{shifted}
	m.noteLongPressPageChange(n, shifted)
	m.steps = make([]Step, longPressRetryGap+1)
	if m.longPressCooling(n, shifted) {
		t.Fatal("a productive control lost its later resample")
	}
	n.semantic = "details"
	if m.alreadyExecuted(n, shifted) {
		t.Fatal("long press history escaped its semantic page")
	}
}
