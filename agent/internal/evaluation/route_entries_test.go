package evaluation

import (
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

func TestRouteEntryOutcomesRequireAttributableNextInput(t *testing.T) {
	const parent, child = "test/.Parent", "test/.Child"
	at := func(second int64) time.Time { return time.Unix(second, 0).UTC() }
	graph := exploration.Graph{States: []exploration.GraphState{
		{Fingerprint: "p", Semantic: "parent", Activity: parent},
		{Fingerprint: "v", Semantic: "parent-variant", Activity: parent},
		{Fingerprint: "c", Semantic: "child", Activity: child},
		{Fingerprint: "c2", Semantic: "child-other", Activity: child},
		{Fingerprint: "x", Semantic: "external", Activity: "other/.Screen"},
	}}
	for _, mode := range []string{
		"ordinary_return", "continued", "via_recovery", "missing_return",
		"other_source", "outside_source", "outside_destination", "different_semantic", "different_activity", "different_package",
		"unsettled", "wrong_observation", "failed_next", "no_entry_receipt", "rejected_next", "late_back", "failed_back", "other_recovery",
		"two_backs", "extra_input", "simultaneous_input", "relaunch", "incident", "interrupted_receipt", "interrupted_step",
		"special_action", "step_gap", "no_next_step", "skipped_relaunch", "legacy", "untimed_incident",
	} {
		t.Run(mode, func(t *testing.T) {
			entry := exploration.Step{Number: 1, StepID: "s1", ObservationID: "o1", At: at(11), From: "p", Destination: "c", Action: exploration.Action{Type: "tap"}}
			next := exploration.Step{Number: 2, StepID: "s2", ObservationID: "o2", At: at(21), From: "v", Destination: "p", Action: exploration.Action{Type: "swipe"}}
			back := exploration.RecoveryActionEvent{Branch: "escape_back", Status: "executed", RequestedAt: at(15), FinishedAt: at(16)}
			back.Activity, back.Foreground, back.Semantic = child, "test", "child"
			state := exploration.State{Package: "test", RecoveryActions: []exploration.RecoveryActionEvent{back}}
			wantOrdinary, wantRecovery, wantContinued := 0, 0, 0
			switch mode {
			case "ordinary_return", "continued":
				state.RecoveryActions = []exploration.RecoveryActionEvent{}
				next.From = "c"
				if mode == "continued" {
					next.Destination, wantContinued = "c2", 1
				} else {
					wantOrdinary = 1
				}
			case "via_recovery":
				wantRecovery = 1
			case "missing_return":
				state.RecoveryActions = []exploration.RecoveryActionEvent{}
			case "other_source":
				next.From = "c2"
			case "outside_source":
				next.From = "x"
			case "outside_destination":
				next.Destination = "x"
			case "different_semantic":
				state.RecoveryActions[0].Semantic = "other"
			case "different_activity":
				state.RecoveryActions[0].Activity = parent
			case "different_package":
				state.RecoveryActions[0].Foreground = "other"
			case "failed_back":
				state.RecoveryActions[0].Status = "command_failed"
			case "late_back":
				state.RecoveryActions[0].FinishedAt = at(20)
			case "other_recovery":
				state.RecoveryActions[0].Branch = "escape_swipe"
			case "two_backs":
				state.RecoveryActions = append(state.RecoveryActions, back)
			case "relaunch":
				state.Relaunches = []exploration.RelaunchEvent{{RequestedAt: at(18), Status: "executed"}}
			case "skipped_relaunch":
				state.Relaunches = []exploration.RelaunchEvent{{RequestedAt: at(18), Status: "skipped_budget"}}
				wantRecovery = 1
			case "incident":
				state.Incidents = &runner.IncidentSummary{NavigationInterruptions: []runner.NavigationIncident{{At: at(17), Kind: "java_crash"}}}
			case "untimed_incident":
				state.Incidents = &runner.IncidentSummary{CrashCount: 2, NavigationInterruptions: []runner.NavigationIncident{{At: at(1), Kind: "java_crash"}}}
			case "interrupted_step":
				next.Interruption = &exploration.StepInterruption{Kind: "anr"}
			case "special_action":
				next.Action.SpecialKind = "advertisement"
			case "step_gap":
				next.Number++
			case "legacy":
				state.RecoveryActions = nil
			}
			steps := []exploration.Step{entry, next}
			a, b := at(12), at(22)
			receipts := []execution.ActionReceipt{
				{StepID: "s1", ObservationID: "o1", SourceFingerprint: entry.From, SettledFingerprint: entry.Destination, Status: execution.ReceiptExecuted, AcceptedAt: at(10), FinishedAt: &a},
				{StepID: "s2", ObservationID: "o2", SourceFingerprint: next.From, SettledFingerprint: next.Destination, Status: execution.ReceiptExecuted, AcceptedAt: at(20), FinishedAt: &b},
			}
			switch mode {
			case "wrong_observation":
				receipts[0].ObservationID = "other"
			case "unsettled":
				receipts[0].SettledFingerprint = ""
			case "failed_next":
				receipts[1].Status = execution.ReceiptFailed
			case "no_entry_receipt":
				receipts = receipts[1:]
			case "rejected_next":
				receipts[1].Status = execution.ReceiptRejected
			case "interrupted_receipt":
				receipts[0].InterruptedBy = "native_crash"
			case "extra_input", "simultaneous_input":
				instant := at(14)
				if mode == "simultaneous_input" {
					instant = at(20)
				}
				receipts = append(receipts, execution.ActionReceipt{StepID: "other", Status: execution.ReceiptFailed, AcceptedAt: instant})
			case "no_next_step":
				steps, receipts = steps[:1], receipts[:1]
			}
			nav := CalculateGoMetrics(state, graph, steps, receipts).Navigation
			for _, r := range nav.Routes {
				if r.From != parent || r.To != child {
					continue
				}
				o := r.AllEntryOutcomes
				if mode == "legacy" || mode == "untimed_incident" {
					if o != nil {
						t.Fatalf("incomplete timeline: %+v", o)
					}
					return
				}
				measured := wantOrdinary + wantRecovery + wantContinued
				if r.Entries != 1 || o == nil || o.OrdinaryReturns != wantOrdinary || o.RecoveryReturns != wantRecovery ||
					o.Continued != wantContinued || o.Unmeasured != 1-measured ||
					(o.MeasuredReturnRate != nil) != (measured > 0) || (measured > 0 && *o.MeasuredReturnRate != float64(wantOrdinary+wantRecovery)) {
					t.Fatalf("route %+v, outcomes %+v", r, o)
				}
				if (mode == "ordinary_return" && (r.ObservedNextActions != 1 || r.ImmediateReturns != 1)) ||
					(mode == "via_recovery" && (r.ObservedNextActions != 0 || r.ImmediateReturns != 0)) {
					t.Fatalf("original next-action counts %+v", r)
				}
				return
			}
			t.Fatalf("entry missing: %+v", nav)
		})
	}
}
