package evaluation

import (
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

func TestReturnChoiceWorkUsesRecordedObservationAndReceipt(t *testing.T) {
	start := time.Unix(100, 0)
	end := start.Add(time.Second)
	replay := false
	s := exploration.Step{Number: 1, StepID: "dispatch", ObservationID: "o1", From: "p", Destination: "q",
		Action: exploration.Action{ID: "button", Type: "tap"}, KnownPathReplay: &replay, WorkEvidence: exploration.WorkNewFrontier,
		ReturnCandidateReview: &exploration.ReturnCandidateReview{SelectedReason: "unobserved_entry"},
		FamilyReturnChoice:    &exploration.FamilyReturnChoice{Selection: "alternative", CooledCandidates: 2, RecoveryCandidates: 1}}
	r := execution.ActionReceipt{StepID: s.StepID, ObservationID: s.ObservationID, SourceFingerprint: "p", SettledFingerprint: "q",
		AcceptedAt: start, FinishedAt: &end, Status: execution.ReceiptExecuted}
	state := exploration.State{}
	calculate := func(rc ...execution.ActionReceipt) *ReturnCandidateMetrics {
		return CalculateGoMetrics(state, exploration.Graph{}, []exploration.Step{s}, rc).ReturnCandidateAudit
	}
	if got := calculate(r); got != nil {
		t.Fatalf("legacy archive yielded candidate counts: %+v", got)
	}
	state.ReturnCandidateAudit = &exploration.ReturnCandidateAudit{Observations: 2, Candidates: 5}
	if got := calculate(r); got.Observations != 2 || got.ReviewedSteps != 1 || got.UnverifiedReviewSteps != 0 ||
		got.Alternative != (ReturnChoiceWork{Dispatched: 1, NewFrontier: 1}) || got.SelectedReasons["unobserved_entry"] != 1 {
		t.Fatalf("executed alternative: %+v", got)
	}
	state.ReturnCandidateAudit.Reasons = map[string]int{"unresolved_recovery_entry": 1}
	s.ReturnCandidateReview.Reasons = state.ReturnCandidateAudit.Reasons
	s.FamilyReturnChoice.DisplacedActionID = "original-entry"
	if got := calculate(r); got.DisplacedUnresolved == nil || got.DisplacedUnresolved.Dispatched != 0 {
		t.Fatalf("unverified replacement risk: %+v", got)
	}
	r.PolicyRisk = "clean"
	if got := calculate(r); got.DisplacedUnresolved == nil || *got.DisplacedUnresolved != (ReturnChoiceWork{Dispatched: 1, NewFrontier: 1}) {
		t.Fatalf("confirmed replacement lost: %+v", got)
	}
	overlap := execution.ActionReceipt{StepID: "other", AcceptedAt: start, Status: execution.ReceiptFailed}
	if got := calculate(r, overlap); got.Alternative != (ReturnChoiceWork{Dispatched: 1, Unmeasured: 1}) {
		t.Fatalf("overlapping input received work credit: %+v", got)
	}
	s.FamilyReturnChoice.Selection = "fallback"
	replay = true
	if got := calculate(r); got.Fallback != (ReturnChoiceWork{Dispatched: 1, Replay: 1}) || got.Alternative.Dispatched != 0 {
		t.Fatalf("executed replay fallback: %+v", got)
	}
	r.InterruptedBy = "anr"
	if got := calculate(r); got.Fallback != (ReturnChoiceWork{Dispatched: 1, Unmeasured: 1}) {
		t.Fatalf("interrupted landing received work credit: %+v", got)
	}
	s.FamilyReturnChoice.RecoveryCandidates = 0
	if got := calculate(r); got.Fallback.Dispatched != 0 || got.ReviewedSteps != 1 {
		t.Fatalf("ordinary cooldown counted as recovery-backed: %+v", got)
	}
	if got := calculate(); got.UnverifiedReviewSteps != 1 || len(got.SelectedReasons) != 0 {
		t.Fatalf("missing receipt counted as executed: %+v", got)
	}
}
