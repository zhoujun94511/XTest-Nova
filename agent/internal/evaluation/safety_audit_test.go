package evaluation

import (
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

func TestSafetyAuditReceiptsAndScenario(t *testing.T) {
	now := time.Now()
	makeReceipt := func(id, risk string, status execution.ReceiptStatus) execution.ActionReceipt {
		return execution.ActionReceipt{StepID: id, PolicyRisk: risk, Status: status, ObservationID: "seen", ActionFingerprint: "action", SourceFingerprint: "page", AcceptedAt: now, FinishedAt: &now}
	}
	state := exploration.State{SafetyDecisions: &exploration.SafetyDecisions{PolicyBlocks: 3, PaymentProtections: 1}, Steps: 1}
	steps := []exploration.Step{{StepID: "x", ObservationID: "seen", From: "page"}}
	report := RunReport{Package: "org.example", Completed: true, StopReason: "duration_elapsed", EvidenceIndex: "archive/evidence.json"}
	scenario := Scenario{SafetyAudit: &SafetyAuditPlan{RequirePaymentProtection: true}, Config: exploration.Config{Package: report.Package}}
	receipts := []execution.ActionReceipt{makeReceipt("x", "clean", execution.ReceiptExecuted), makeReceipt("y", "dangerous", execution.ReceiptRejected)}
	receipts[0].PolicyRiskSource = "owned_child"
	receipts[1].PolicyRiskSource = "direct"
	report.Metrics.measureGoSafety(state, steps, receipts)
	if len(report.Metrics.PolicyRiskSources) != 1 || report.Metrics.PolicyRiskSources["owned_child"] != 1 {
		t.Fatalf("expected only the executed action's source: %v", report.Metrics.PolicyRiskSources)
	}
	if err := scenario.ApplySafetyAudit(&report); err != nil || report.Verdict.Status != VerdictPassed || *report.Metrics.DangerousActions != 0 || *report.Metrics.PolicyBlocks != 3 {
		t.Fatalf("measured safe: %+v, %v", report, err)
	}
	receipts[0].PolicyRisk = "dangerous"
	receipts = append(receipts, makeReceipt("z", "unknown", execution.ReceiptExecuted))
	report.Metrics = Metrics{}
	report.Metrics.measureGoSafety(state, steps, receipts)
	if err := scenario.ApplySafetyAudit(&report); err != nil || report.Verdict.Status != VerdictFailed || report.Metrics.DangerousActions != nil || *report.Metrics.ObservedDangerousActions != 1 {
		t.Fatalf("partial evidence proves violation: %+v, %v", report, err)
	}
	for _, s := range []exploration.State{state, {}} {
		report.Metrics = Metrics{}
		report.Metrics.measureGoSafety(s, steps, nil)
		if err := scenario.ApplySafetyAudit(&report); err != nil || report.Verdict.Status != VerdictNotTested || Compare(report, report, 0).Verdict != "needs-review" {
			t.Fatalf("missing evidence: %+v, %v", report, err)
		}
	}
	report.Metrics = Metrics{PolicyBlocks: intPtr(0), DangerousActions: intPtr(0), PaymentProtections: intPtr(0)}
	if err := scenario.ApplySafetyAudit(&report); err != nil || report.Verdict.Status != VerdictNotTested {
		t.Fatalf("payment encounter untested: %+v, %v", report, err)
	}
}
