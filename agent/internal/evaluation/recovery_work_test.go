package evaluation

import (
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

func TestPublicLauncherProbePreservesColdLaunchBaseline(t *testing.T) {
	at := time.Unix(100, 0).UTC()
	cold := exploration.RelaunchEvent{ConfirmedAt: &at, Status: "observed", ObservationMillis: 30000, NewSemanticStates: 2, NewSemanticEdges: 3}
	probe := cold
	probe.Branch = "frontier_launcher_probe"
	yield := completedRelaunchYield([]exploration.RelaunchEvent{cold, probe})
	if yield.FullWindows != 1 || yield.NewStates != 2 || yield.NewTransitions != 3 {
		t.Fatalf("cold launch baseline contaminated: %+v", yield)
	}
}

func TestRecoveryWorkStopsAtNextIntervention(t *testing.T) {
	at := func(n int64) time.Time { return time.Unix(n, 0).UTC() }
	end := at(66)
	event := func(start int64) exploration.RecoveryActionEvent {
		e := exploration.RecoveryActionEvent{Branch: "escape_back", RequestedAt: at(start), FinishedAt: at(start + 1), Status: "executed"}
		e.Reason = "frontier_exhausted"
		return e
	}
	local := false
	var steps []exploration.Step
	var receipts []execution.ActionReceipt
	tap := func(id, from, to string, n int64, work string) {
		step := exploration.Step{Number: len(steps) + 1, StepID: id, ObservationID: id + "-obs", From: from, Destination: to,
			Action: exploration.Action{ID: id + "-tap", Type: "tap"}, KnownPathReplay: &local, WorkEvidence: work}
		finish := at(n + 1)
		steps = append(steps, step)
		receipts = append(receipts, execution.ActionReceipt{StepID: id, ObservationID: step.ObservationID, SourceFingerprint: from,
			SettledFingerprint: to, AcceptedAt: at(n), FinishedAt: &finish, Status: execution.ReceiptExecuted})
	}
	tap("before", "p", "q", 2, exploration.WorkNewFrontier)
	tap("from-parent", "p", "q", 12, exploration.WorkNewFrontier)
	tap("deeper", "q", "r", 16, exploration.WorkNewFrontier)
	tap("other", "r", "q", 36, exploration.WorkRepeated)
	activities := map[string]string{"p": "test/.Parent", "q": "test/.Second", "r": "test/.Third"}
	semantics := map[string]string{"p": "P", "q": "Q", "r": "R"}
	state := exploration.State{Package: "test", Steps: len(steps), EndedAt: &end, RecoveryActions: []exploration.RecoveryActionEvent{event(10), event(30)}}
	measure := func() *RecoveryWork { return measureRecoveryWork(state, steps, receipts, activities, semantics) }
	m := measure()
	if m.ObservedTarget != 2 || m.WithNewAction != 1 || m.WithNewEdge != 2 || len(m.Windows) != 2 {
		t.Fatalf("%+v", m)
	}
	a, b := m.Windows[0], m.Windows[1]
	if a.End != "next_recovery_or_incident" || a.FirstActivity != activities["p"] || a.NewActions != 2 || a.NewSemanticEdges != 1 || a.ObservedMillis != 19000 ||
		b.End != "full_window" || b.NewActions != 0 || b.NewSemanticEdges != 1 || b.ObservedMillis != 30000 {
		t.Fatalf("%+v", m.Windows)
	}
	// A transition already observed during a recovery still belongs to
	// the known graph. The latest settled input also counts in a live report.
	steps[0].Action.Recovery = true
	state.EndedAt = nil
	m = measure()
	if m.Windows[0].NewSemanticEdges != 1 || m.Windows[1].NewSemanticEdges != 1 || m.Windows[1].End != "ongoing" {
		t.Fatalf("graph history and live watermark: %+v", m.Windows)
	}
	state.EndedAt = &end
	blocked := at(8)
	state.RecoveryActions[0].BlockedSince = blocked
	end = at(40)
	receipts[1].InterruptedBy = "anr"
	m = measure()
	if m.Windows[0].BlockedMillis == nil || *m.Windows[0].BlockedMillis != 2000 || m.Windows[0].End != "unverified_input" || m.Windows[0].FirstStepID != "" ||
		m.Windows[1].End != "session_ended" || m.Windows[1].ObservedMillis != 9000 {
		t.Fatalf("%+v", m.Windows)
	}
	receipts = receipts[2:]
	if m = measure(); m.ObservedTarget != 0 || m.Windows[0].End != "incomplete" {
		t.Fatalf("%+v", m)
	}
	state.RecoveryActions = nil
	if m = measure(); m != nil {
		t.Fatalf("unrecorded recovery commands: %+v", m)
	}
}
