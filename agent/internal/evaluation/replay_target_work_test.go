package evaluation

import (
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

func TestParentContinuationWorkRequiresLinkedReceipts(t *testing.T) {
	graph := exploration.Graph{States: []exploration.GraphState{
		{Fingerprint: "c", Semantic: "C", Activity: "Detail"},
		{Fingerprint: "p", Semantic: "P", Activity: "Home"},
		{Fingerprint: "g", Semantic: "G", Activity: "Home"},
	}}
	for _, mode := range []string{"exact", "relocated", "route_then_exact", "other_new", "missing_receipt", "intervening_input", "wrong_goal", "repeated", "false_hop_claim", "unknown_prediction"} {
		t.Run(mode, func(t *testing.T) {
			replay, local := true, false
			dest, semantic := "p", "P"
			if mode == "exact" || mode == "other_new" {
				dest, semantic = "g", "G"
			}
			origin := exploration.Step{Number: 1, StepID: "origin", From: "c", Destination: dest,
				ObservationID: "obs1", Action: exploration.Action{ID: "up", Type: "tap"}, KnownPathReplay: &replay,
				ReplayLanding: &exploration.ReplayLanding{SourceSemantic: "C", TargetSemantic: "G", TargetActionID: "goal",
					ExpectedActivity: "Home", ActualActivity: "Home", ActualSemantic: semantic, Outcome: "activity_matched",
					ParentRoute: &exploration.ParentRouteDecision{PredictionBasis: "parent_activity_only", ParentActivity: "Home"}}}
			result := exploration.Step{Number: 2, StepID: "result", From: dest, Destination: "p", ObservationID: "obs2",
				KnownPathReplay: &local, WorkEvidence: exploration.WorkNewFrontier, Action: exploration.Action{ID: "live", Type: "tap"},
				ParentContinuation: &exploration.ParentContinuation{ReplayStepID: "origin", Kind: "relocated_goal", TargetSemantic: "G", TargetActionID: "goal", ActionID: "live"}}
			steps := []exploration.Step{origin}
			switch mode {
			case "exact":
				result.ParentContinuation.Kind, result.ParentContinuation.ActionID, result.Action.ID = "exact_goal", "goal", "goal"
			case "route_then_exact":
				hop := exploration.Step{Number: 2, StepID: "route", From: "p", Destination: "g", ObservationID: "route-obs",
					KnownPathReplay: &replay, WorkEvidence: exploration.WorkRepeated, Action: exploration.Action{Type: "tap", ID: "open"},
					ReplayLanding:      &exploration.ReplayLanding{SourceSemantic: "P", ExpectedSemantic: "G", ActualSemantic: "G", Outcome: "matched", TargetSemantic: "G", TargetActionID: "goal"},
					ParentContinuation: &exploration.ParentContinuation{Kind: "route_hop", ReplayStepID: "origin", TargetSemantic: "G", TargetActionID: "goal", ActionID: "open"}}
				steps = append(steps, hop)
				result.Number, result.From, result.Action.ID = 3, "g", "goal"
				result.ParentContinuation.Kind, result.ParentContinuation.ActionID = "exact_goal", "goal"
			case "other_new":
				result.ParentContinuation = nil
			case "wrong_goal":
				result.ParentContinuation.TargetActionID = "changed"
			case "repeated":
				result.WorkEvidence = exploration.WorkRepeated
			case "false_hop_claim":
				origin.ReplayLanding.ActualActivity = "Other"
			case "unknown_prediction":
				origin.ReplayLanding.ParentRoute.PredictionBasis = ""
			}
			steps = append(steps, result)
			var receipts []execution.ActionReceipt
			for _, s := range steps {
				start := time.Unix(int64(s.Number*10), 0)
				end := start.Add(time.Second)
				receipts = append(receipts, execution.ActionReceipt{StepID: s.StepID, ObservationID: s.ObservationID, PolicyRisk: "clean",
					SourceFingerprint: s.From, SettledFingerprint: s.Destination, Status: execution.ReceiptExecuted, AcceptedAt: start, FinishedAt: &end})
			}
			if mode == "missing_receipt" {
				receipts = receipts[:1]
			}
			if mode == "intervening_input" {
				receipts = append(receipts, execution.ActionReceipt{StepID: "extra", Status: execution.ReceiptFailed, AcceptedAt: time.Unix(20, 0)})
			}
			w := CalculateGoMetrics(exploration.State{}, graph, steps, receipts).ReplayTargetWork
			if mode == "unknown_prediction" {
				if g := w.ByPrediction["unknown"]; g == nil || g.ReplayHops != 1 || g.HopUnmeasured != 1 || g.Continuation != nil {
					t.Fatalf("legacy prediction gained precision: %+v", g)
				}
				return
			}
			p := w.ByPrediction["parent_activity"]
			if p == nil || p.ReplayHops != 1 || p.HopMatched+p.HopMismatched+p.HopUnmeasured != p.ReplayHops {
				t.Fatalf("parent denominator: %+v", p)
			}
			if mode == "false_hop_claim" {
				if p.HopUnmeasured != 1 || p.Continuation != nil {
					t.Fatalf("uncorroborated parent: %+v", p)
				}
				return
			}
			if p.HopMatched != 1 || (p.ReachedTarget == 1) != (semantic == "G") {
				t.Fatalf("hop accuracy and original target arrival: %+v", p)
			}
			want := ParentContinuationCounts{Steps: 1}
			switch mode {
			case "other_new":
				if p.OtherNewAction != 1 || p.PlannedNewAction != 0 || p.Continuation != nil {
					t.Fatalf("unlinked local action: %+v", p)
				}
				return
			case "exact":
				want.ExactNewActions = 1
				if p.PlannedNewAction != 1 {
					t.Fatalf("immediate planned work: %+v", p)
				}
			case "relocated":
				want.RelocatedNewActions = 1
			case "route_then_exact":
				want.Steps, want.RouteHops, want.ExactNewActions = 2, 1, 1
				ordinary := w.ByPrediction["semantic"]
				if ordinary == nil || ordinary.HopMatched != 1 || ordinary.PlannedNewAction != 1 || p.PlannedNewAction != 0 || w.ReplayHops != 2 {
					t.Fatalf("controlled navigation and followup work: parent %+v, semantic %+v", p, ordinary)
				}
			default:
				want.UnverifiedSteps = 1
			}
			if p.Continuation == nil || *p.Continuation != want {
				t.Fatalf("continuation %+v, want %+v", p.Continuation, want)
			}
		})
	}
}

func TestReplayWorkRatesUseOnlyObservedFollowups(t *testing.T) {
	w := &ReplayTargetWorkCounts{}
	for _, next := range []string{"planned", exploration.WorkNewFrontier, exploration.WorkRepeated, exploration.WorkOther, "unmeasured", "interrupted"} {
		w.observe(exploration.ReplayTargetWork{Landing: "reached", NextAction: next})
	}
	for _, landing := range []string{"interrupted", "unmeasured", "not_at_target"} {
		w.observe(exploration.ReplayTargetWork{Landing: landing})
	}
	w.rates()
	if w.ReplayHops != 9 || w.ReachedTarget != 6 || w.ObservedNextActions != 4 || *w.PlannedActionRate != .25 || *w.PlannedOrOtherNewActionRate != .5 {
		t.Fatal(w)
	}
	r := RunReport{GoQuality: &GoMetrics{ReplayTargetWork: w}}
	if m := qualityMeasures(r)["goReplayPlannedActionRate"]; m.value == nil || !m.partialEvidence {
		t.Fatal(m)
	}
	legacy := &ReplayTargetWorkCounts{}
	legacy.observe(exploration.ReplayTargetWork{Landing: "reached", NextAction: "unknown_history"})
	legacy.rates()
	r.GoQuality.ReplayTargetWork = legacy
	if legacy.PlannedActionRate == nil || *legacy.PlannedActionRate != 0 || legacy.PlannedOrOtherNewActionRate != nil {
		t.Fatal(legacy)
	}
	if _, ok := qualityMeasures(r)["goReplayPlannedOrOtherNewActionRate"]; ok {
		t.Fatal("missing action history yielded a comparable novelty rate")
	}
}

func TestReplayPlanIdentityAndNoveltyAreIndependent(t *testing.T) {
	c := ReplayTargetWorkCounts{}
	for _, history := range []string{exploration.WorkNewFrontier, exploration.WorkRepeated} {
		c.observe(exploration.ReplayTargetWork{Landing: "reached", NextAction: "planned", WorkEvidence: history})
	}
	c.observe(exploration.ReplayTargetWork{Landing: "reached", NextAction: exploration.WorkNewFrontier})
	c.rates()
	if c.PlannedNewAction != 1 || c.PlannedRepeatedAction != 1 || c.PlannedAction != 2 || c.PlannedUnknownHistory != 0 ||
		c.NewActionRate == nil || *c.NewActionRate != 2.0/3 || *c.PlannedOrOtherNewActionRate != 1 {
		t.Fatalf("plan or novelty counts drifted: %+v", c)
	}
	legacy := ReplayTargetWorkCounts{}
	legacy.observe(exploration.ReplayTargetWork{Landing: "reached", NextAction: "planned", WorkEvidence: "unknown_history"})
	legacy.rates()
	if legacy.PlannedAction != 1 || legacy.PlannedUnknownHistory != 1 || *legacy.PlannedOrOtherNewActionRate != 1 || legacy.NewActionRate != nil {
		t.Fatalf("legacy planned hit credited as new: %+v", legacy)
	}
}
