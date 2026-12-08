package evaluation

import (
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

func TestParentReplayRequiresContinuousSettledPair(t *testing.T) {
	at := func(n int64) time.Time { return time.Unix(n, 0).UTC() }
	entered, replayed := at(11), at(21)
	steps := []exploration.Step{
		{Number: 1, StepID: "entry", From: "a1", Destination: "b", At: at(10), Action: exploration.Action{Type: "tap"}},
		{Number: 2, StepID: "hop", From: "b", Destination: "a2", At: at(20), Action: exploration.Action{Type: "tap"},
			ReplayLanding: &exploration.ReplayLanding{SourceSemantic: "B", ExpectedSemantic: "A", ActualSemantic: "A", Outcome: "matched"}},
	}
	graph := exploration.Graph{States: []exploration.GraphState{
		{Fingerprint: "a1", Semantic: "A", Activity: "test/.Activity"}, {Fingerprint: "a2", Semantic: "A", Activity: "test/.Activity"},
		{Fingerprint: "b", Semantic: "B", Activity: "test/.Activity"},
	}}
	receipts := []execution.ActionReceipt{
		{StepID: "entry", SourceFingerprint: "a1", SettledFingerprint: "b", Status: execution.ReceiptExecuted, AcceptedAt: at(10), FinishedAt: &entered},
		{StepID: "hop", SourceFingerprint: "b", SettledFingerprint: "a2", Status: execution.ReceiptExecuted, AcceptedAt: at(20), FinishedAt: &replayed},
	}
	state := exploration.State{Package: "test"}
	check := func(want *ParentReplayCounts) {
		t.Helper()
		got := CalculateGoMetrics(state, graph, steps, receipts).ParentReplay
		if (want == nil) != (got == nil) || (got != nil && *got != *want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
	check(&ParentReplayCounts{ObservedPairs: 1, ActualParentReturns: 1, CorrectParentPredictions: 1})
	steps[1].ReplayLanding.Outcome, steps[1].ReplayLanding.ExpectedSemantic = "mismatched", "C"
	check(&ParentReplayCounts{ObservedPairs: 1, ActualParentReturns: 1})
	steps[1].ReplayLanding.ActualSemantic = "B"
	check(nil) // Recorded graph and planner endpoints disagree.
	steps[1].ReplayLanding.ActualSemantic = "A"
	state.RecoveryActions = []exploration.RecoveryActionEvent{{RequestedAt: at(15)}}
	check(nil)
	state.RecoveryActions = nil
	receipts = append(receipts, execution.ActionReceipt{StepID: "extra", Status: execution.ReceiptFailed, AcceptedAt: at(15)})
	check(nil)
}

func TestRetainedParentRouteSeparatesActivityPageAndTarget(t *testing.T) {
	base := time.Unix(100, 0)
	direct := func(id, raw, dest string, number int, action string) (exploration.Step, execution.ActionReceipt) {
		start := base.Add(time.Duration(number) * time.Second)
		end := start.Add(time.Millisecond)
		s := exploration.Step{Number: number, StepID: id, From: raw, Destination: dest, At: end, Action: exploration.Action{ID: action, Type: "tap"}}
		r := execution.ActionReceipt{StepID: id, SourceFingerprint: raw, SettledFingerprint: dest, Status: execution.ReceiptExecuted, AcceptedAt: start, FinishedAt: &end}
		return s, r
	}
	entry, re := direct("entry", "p1", "c", 1, "open")
	hop, rh := direct("return", "c", "p2", 2, "up")
	goal, rg := direct("work", "p2", "p1", 3, "target")
	hop.ReplayLanding = &exploration.ReplayLanding{SourceSemantic: "C", ActualSemantic: "P2", ExpectedActivity: "test/.Home", ActualActivity: "test/.Home",
		Outcome: "activity_matched", TargetSemantic: "P2", TargetActionID: "target",
		ParentRoute: &exploration.ParentRouteDecision{Entry: "continuous", EntryStepID: "entry", ParentSemantic: "P1", ChildActivitySearch: "parent_retained"}}
	graph := exploration.Graph{States: []exploration.GraphState{
		{Fingerprint: "p1", Semantic: "P1", Activity: "test/.Home"}, {Fingerprint: "p2", Semantic: "P2", Activity: "test/.Home"}, {Fingerprint: "c", Semantic: "C", Activity: "test/.Detail"},
	}}
	calc := func() GoMetrics {
		return CalculateGoMetrics(exploration.State{Package: "test"}, graph, []exploration.Step{entry, hop, goal}, []execution.ActionReceipt{re, rh, rg})
	}
	q := calc()
	if p := q.RetainedParentRoutes; p == nil || p.Observed != 1 || p.ReturnedToActivity != 1 || p.ReturnedToEntryPage != 0 ||
		p.ActivityMatches != 1 || p.SemanticPredictions != 0 || p.ReachedTargetPage != 1 || p.ExecutedPlannedActions != 1 ||
		q.ReplayLandings.ActivityMatched != 1 || q.ReplayLandings.Matched != 0 || q.ReplayEndpoints.Observed != 1 {
		t.Fatalf("activity-only route: %+v (endpoints %+v)", p, q.ReplayEndpoints)
	}
	hop.ReplayLanding.Outcome = "mismatched"
	hop.ReplayLanding.ExpectedSemantic = "P1"
	if p := calc().RetainedParentRoutes; p.SemanticPredictions != 1 || p.SemanticMatches != 0 || p.ActivityPredictions != 0 || p.ExecutedPlannedActions != 1 {
		t.Fatalf("exact prediction missed but the planned action was executed: %+v", p)
	}
	hop.Number++ // A missing step breaks attribution to the entry.
	if p := calc().RetainedParentRoutes; p.Decisions != 1 || p.Observed != 0 {
		t.Fatalf("incomplete entry pair: %+v", p)
	}
}

func TestLocalEntryYieldUsesObservedExhaustionAndDirectReturn(t *testing.T) {
	for _, mode := range []string{"exact", "first_visit", "different_parent", "replay", "interrupted", "extra_recovery", "extra_input", "missing_marker", "legacy"} {
		t.Run(mode, func(t *testing.T) {
			at := func(n int64) time.Time { return time.Unix(n, 0).UTC() }
			exit := func(n int64) exploration.RecoveryActionEvent {
				e := exploration.RecoveryActionEvent{Branch: "escape_back", Status: "executed", RequestedAt: at(n), FinishedAt: at(n + 1)}
				e.Semantic, e.Activity, e.Foreground, e.Reason = "child", "test/.Child", "test", "frontier_exhausted"
				return e
			}
			local := false
			steps := []exploration.Step{
				{Number: 1, StepID: "entry", From: "p", Destination: "c", At: at(10), Action: exploration.Action{Type: "tap"}, KnownPathReplay: &local},
				{Number: 2, StepID: "next", From: "p2", Destination: "p", At: at(20), Action: exploration.Action{Type: "swipe"}, KnownPathReplay: &local},
			}
			graph := exploration.Graph{States: []exploration.GraphState{
				{Fingerprint: "p", Semantic: "parent", Activity: "test/.Pages"},
				{Fingerprint: "p2", Semantic: "parent", Activity: "test/.Pages"},
				{Fingerprint: "c", Semantic: "child", Activity: "test/.Child"},
			}}
			a, b := at(11), at(21)
			receipts := []execution.ActionReceipt{
				{StepID: "entry", SourceFingerprint: "p", SettledFingerprint: "c", Status: execution.ReceiptExecuted, AcceptedAt: at(10), FinishedAt: &a},
				{StepID: "next", SourceFingerprint: "p2", SettledFingerprint: "p", Status: execution.ReceiptExecuted, AcceptedAt: at(20), FinishedAt: &b},
			}
			state := exploration.State{Package: "test", RecoveryActions: []exploration.RecoveryActionEvent{exit(2), exit(13)}}
			reentries, returns := 1, 1
			switch mode {
			case "first_visit":
				state.RecoveryActions = state.RecoveryActions[1:]
				reentries = 0
			case "different_parent":
				graph.States[1].Semantic = "different_parent"
				returns = 0
			case "replay":
				replay := true
				steps[0].KnownPathReplay = &replay
				reentries, returns = 0, 0
			case "interrupted":
				steps[0].Interruption = &exploration.StepInterruption{Package: "outside"}
				reentries, returns = 0, 0
			case "extra_recovery":
				state.RecoveryActions = append(state.RecoveryActions, exit(16))
				returns = 0
			case "extra_input":
				receipts = append(receipts, execution.ActionReceipt{StepID: "other", AcceptedAt: at(12), Status: execution.ReceiptFailed})
				returns = 0
			case "missing_marker":
				steps[0].KnownPathReplay = nil
				reentries, returns = 0, 0
			case "legacy":
				steps[0].KnownPathReplay, steps[1].KnownPathReplay = nil, nil
			}
			m := CalculateGoMetrics(state, graph, steps, receipts).LocalEntryYield
			if mode == "legacy" {
				if m != nil {
					t.Fatal(m)
				}
				return
			}
			if m == nil || m.RecordedSteps != 2 || m.PreviouslyExhaustedReentries != reentries || m.ConfirmedExhaustedReturns != returns ||
				m.ReentriesPer1000Steps != 500*float64(reentries) || m.ReturnsPer1000Steps != 500*float64(returns) ||
				(m.UnmeasuredTaps > 0) != (mode == "missing_marker") {
				t.Fatalf("%+v", m)
			}
		})
	}
}

func TestVisibleExitMetricsRequireSettledDirectTaps(t *testing.T) {
	at := func(n int64) time.Time { return time.Unix(n, 0).UTC() }
	parent, child := "example/.Source", "example/.Child"
	graph := exploration.Graph{States: []exploration.GraphState{
		{Fingerprint: "v", Semantic: "variant", Activity: parent}, {Fingerprint: "p", Semantic: "parent", Activity: parent},
		{Fingerprint: "c", Semantic: "child", Activity: child},
	}}
	local, replay := false, true
	for _, mode := range []string{"exact", "variant", "new", "new_after_variant", "unknown", "interrupted_exit", "interrupted_work", "legacy", "new_source_variant"} {
		t.Run(mode, func(t *testing.T) {
			result := exploration.WorkRepeated
			if mode == "new" || mode == "new_after_variant" {
				result = exploration.WorkNewFrontier
			}
			land := "p"
			if mode == "variant" || mode == "new_source_variant" || mode == "new_after_variant" {
				land = "v"
			}
			e := &exploration.VisibleExit{StepID: "glyph", ExactParent: land == "p", Work: result, ResultStepID: "result"}
			steps := []exploration.Step{
				{Number: 1, StepID: "seen", From: "v", Destination: "p", Action: exploration.Action{Type: "swipe"}, KnownPathReplay: &local},
				{Number: 2, StepID: "entry", From: "p", Destination: "c", Action: exploration.Action{Type: "tap"}, KnownPathReplay: &local,
					VisibleExit: e, WorkEvidence: exploration.WorkNewFrontier},
				{Number: 3, StepID: "glyph", From: "c", Destination: land, Action: exploration.Action{Type: "tap"}, KnownPathReplay: &replay},
				{Number: 4, StepID: "result", From: land, Destination: land, Action: exploration.Action{Type: "input"}, KnownPathReplay: &local, WorkEvidence: result},
			}
			if mode == "unknown" {
				e.Work, e.ResultStepID = "", ""
			}
			if mode == "legacy" {
				steps[1].VisibleExit, steps[1].WorkEvidence = nil, ""
			}
			if mode == "new_source_variant" {
				steps[0].From = "p"
			}
			var receipts []execution.ActionReceipt
			for i, s := range steps {
				start := int64(i+1) * 2
				end := at(start + 1)
				receipts = append(receipts, execution.ActionReceipt{StepID: s.StepID, SourceFingerprint: s.From,
					SettledFingerprint: s.Destination, Status: execution.ReceiptExecuted, AcceptedAt: at(start), FinishedAt: &end})
			}
			state := exploration.State{Package: "example", RecoveryActions: []exploration.RecoveryActionEvent{}}
			if mode == "interrupted_exit" || mode == "interrupted_work" {
				n := int64(5)
				if mode == "interrupted_work" {
					n = 7
				}
				state.RecoveryActions = append(state.RecoveryActions, exploration.RecoveryActionEvent{RequestedAt: at(n).Add(time.Millisecond)})
			}
			counts := CalculateGoMetrics(state, graph, steps, receipts).LocalEntryYield
			exact, variant, unknown, newWork, repeated := 0, 0, 0, 0, 0
			switch mode {
			case "exact":
				exact, repeated = 1, 1
			case "variant":
				variant, repeated = 1, 1
			case "new":
				exact, newWork = 1, 1
			case "new_after_variant":
				variant, newWork = 1, 1
			case "unknown", "legacy", "interrupted_work":
				exact, unknown = 1, 1
			}
			if counts == nil || counts.VisibleExactParentReturns != exact || counts.VisibleSourceVariantReturns != variant ||
				counts.VisibleExactParentWithNewWork != exact*newWork || counts.VisibleSourceVariantWithNewWork != variant*newWork ||
				counts.VisibleReturnWorkUnmeasured != unknown || counts.VisibleReturnsWithNewWork != newWork || counts.VisibleReturnsWithRepeat != repeated ||
				counts.ConfirmedExhaustedReturns != 0 {
				t.Fatalf("metrics %+v", counts)
			}
		})
	}
}
