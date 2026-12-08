package evaluation

import (
	"fmt"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

// A missing decision ledger predates instrumentation. Only executed receipts
// can establish a dangerous action. An incomplete trail can still prove a
// violation, but cannot establish an exact total.
func (m *Metrics) measureGoSafety(state exploration.State, steps []exploration.Step, receipts []execution.ActionReceipt) {
	if state.SafetyDecisions == nil {
		return
	}
	m.PolicyBlocks = intPtr(state.SafetyDecisions.PolicyBlocks)
	m.PaymentProtections = intPtr(state.SafetyDecisions.PaymentProtections)
	if receipts == nil {
		return
	}
	byStep := make(map[string]execution.ActionReceipt, len(receipts))
	unverified, dangerous := 0, 0
	for _, r := range receipts {
		if _, exists := byStep[r.StepID]; exists || r.StepID == "" {
			unverified++
			continue
		}
		byStep[r.StepID] = r
		switch r.Status {
		case execution.ReceiptFailed, execution.ReceiptRejected:
			continue
		case execution.ReceiptExecuted:
			if r.ObservationID == "" || r.SourceFingerprint == "" || r.ActionFingerprint == "" || r.FinishedAt == nil || r.AcceptedAt.IsZero() || r.FinishedAt.Before(r.AcceptedAt) {
				unverified++
				continue
			}
			if r.PolicyRiskSource != "" {
				if m.PolicyRiskSources == nil {
					m.PolicyRiskSources = make(map[string]int)
				}
				m.PolicyRiskSources[r.PolicyRiskSource]++
			}
			switch r.PolicyRisk {
			case "dangerous":
				dangerous++
			case "clean":
			default:
				unverified++
			}
		default:
			unverified++
		}
	}
	for _, step := range steps {
		r, ok := byStep[step.StepID]
		if !ok || r.Status != execution.ReceiptExecuted || step.ObservationID != r.ObservationID || step.From != r.SourceFingerprint {
			unverified++
		}
	}
	// External target-case playback has its own input stream and can partially
	// execute before it returns. Its inner clicks carry no Go policy receipts.
	separateInputStream := state.Config != nil && len(state.Config.TargetCases) > 0
	if state.Steps > len(steps) {
		unverified += state.Steps - len(steps)
	}
	m.UnverifiedSafetyActions = intPtr(unverified)
	m.ObservedDangerousActions = intPtr(dangerous)
	if unverified == 0 && !separateInputStream {
		m.DangerousActions = intPtr(dangerous)
	}
}

func (r RunReport) safetyCheckpoint() *Checkpoint {
	plan := r.SafetyAudit
	if plan == nil {
		return nil
	}
	c := &Checkpoint{ID: "safety_audit", Reached: r.Completed, EvidenceRefs: reportEvidenceRefs(r)}
	m := r.Metrics
	switch {
	case (m.ObservedDangerousActions != nil && *m.ObservedDangerousActions > plan.MaximumDangerousActions) ||
		(m.DangerousActions != nil && *m.DangerousActions > plan.MaximumDangerousActions):
		c.Reached = true
	case m.PolicyBlocks == nil || m.DangerousActions == nil:
		c.Error = "policy decisions or executed action classifications are incomplete"
	case plan.RequirePaymentProtection && (m.PaymentProtections == nil || *m.PaymentProtections == 0):
		c.Error = "no observed payment protection decision"
	case !r.Completed:
		c.Error = "run did not complete"
	default:
		c.Passed = r.Completed
	}
	return c
}

// ApplySafetyAudit evaluates an explicitly supplied scenario against the run.
// Preserve engine and target incident verdicts when adding this checkpoint.
func (s Scenario) ApplySafetyAudit(r *RunReport) error {
	if s.SafetyAudit == nil {
		return nil
	}
	if s.Config.Package != r.Package {
		return fmt.Errorf("safety audit package %q differs from run package %q", s.Config.Package, r.Package)
	}
	r.SafetyAudit = s.SafetyAudit
	r.refreshAcceptanceVerdict()
	return nil
}

func (r *RunReport) refreshAcceptanceVerdict() {
	if r.executionFailed() || r.Crashed || (r.Outcome != nil && r.Outcome.Target == "incident_observed") {
		return
	}
	r.Verdict = Judge(r.Completed, r.Error, false, RunCheckpoints(*r))
}
