package evaluation

import (
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

// The candidate counters use scheduling observations. The two work
// distributions use executed choices with recovery-backed candidates.
type ReturnCandidateMetrics struct {
	exploration.ReturnCandidateAudit
	ReviewedSteps         int               `json:"reviewedSteps"`
	UnverifiedReviewSteps int               `json:"unverifiedReviewSteps"`
	SelectedReasons       map[string]int    `json:"selectedReasons,omitempty"`
	Alternative           ReturnChoiceWork  `json:"alternative"`
	DisplacedUnresolved   *ReturnChoiceWork `json:"displacedUnresolved,omitempty"`
	Fallback              ReturnChoiceWork  `json:"fallback"`
}

type ReturnChoiceWork struct {
	Dispatched  int `json:"dispatched"`
	NewFrontier int `json:"newFrontier"`
	Repeated    int `json:"repeated"`
	Replay      int `json:"replay"`
	Other       int `json:"other"`
	Unmeasured  int `json:"unmeasured"`
}

func measureReturnChoices(state exploration.State, steps []exploration.Step, timeline exploration.ActionTimeline) *ReturnCandidateMetrics {
	if state.ReturnCandidateAudit == nil {
		return nil
	}
	m := &ReturnCandidateMetrics{ReturnCandidateAudit: *state.ReturnCandidateAudit}
	if m.Reasons["unresolved_recovery_entry"] > 0 {
		m.DisplacedUnresolved = &ReturnChoiceWork{}
	}
	for _, s := range steps {
		review := s.ReturnCandidateReview
		if review == nil {
			continue
		}
		m.ReviewedSteps++
		r := timeline.Receipts[s.StepID]
		if r.Status != execution.ReceiptExecuted || r.AcceptedAt.IsZero() || r.StepID == "" ||
			s.ObservationID == "" || s.ObservationID != r.ObservationID || s.From == "" || s.From != r.SourceFingerprint {
			m.UnverifiedReviewSteps++
			continue
		}
		if review.SelectedReason != "" {
			if m.SelectedReasons == nil {
				m.SelectedReasons = make(map[string]int)
			}
			m.SelectedReasons[review.SelectedReason]++
		}
		choice := s.FamilyReturnChoice
		if choice == nil || choice.RecoveryCandidates <= 0 || choice.CooledCandidates < choice.RecoveryCandidates {
			continue
		}
		switch choice.Selection {
		case "alternative":
			m.Alternative.observe(s, r, timeline)
			if choice.DisplacedActionID != "" && choice.DisplacedActionID != s.Action.ID && r.PolicyRisk == "clean" &&
				review.Reasons["unresolved_recovery_entry"] > 0 {
				if m.DisplacedUnresolved == nil {
					m.DisplacedUnresolved = &ReturnChoiceWork{}
				}
				m.DisplacedUnresolved.observe(s, r, timeline)
			}
		case "fallback":
			m.Fallback.observe(s, r, timeline)
		}
	}
	return m
}

func (w *ReturnChoiceWork) observe(s exploration.Step, r execution.ActionReceipt, t exploration.ActionTimeline) {
	w.Dispatched++
	// A command can have executed even though the landing is missing or
	// another input, recovery or incident broke its link to this step.
	if !ordinaryRouteReceipt(s, r) || s.KnownPathReplay == nil ||
		crossedBreak(t.Breaks, r.AcceptedAt.Add(-time.Nanosecond), *r.FinishedAt) ||
		len(routeTimeWindow(t.InputStarts, r.AcceptedAt, *r.FinishedAt)) != 1 {
		w.Unmeasured++
		return
	}
	if *s.KnownPathReplay {
		w.Replay++
		return
	}
	switch s.WorkEvidence {
	case exploration.WorkNewFrontier:
		w.NewFrontier++
	case exploration.WorkRepeated:
		w.Repeated++
	case exploration.WorkOther:
		w.Other++
	default:
		w.Unmeasured++
	}
}
