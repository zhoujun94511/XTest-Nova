package evaluation

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

func TestGoSemanticPageReturnsRequireAdjacentSettledSteps(t *testing.T) {
	graph := exploration.Graph{States: []exploration.GraphState{
		{Fingerprint: "a", Semantic: "A", Activity: "Main"}, {Fingerprint: "b", Semantic: "B", Activity: "Main"},
	}}
	open := exploration.Step{StepID: "open", Number: 1, From: "a", Destination: "b"}
	back := exploration.Step{StepID: "back", Number: 2, From: "b"}
	settled := []execution.ActionReceipt{{StepID: "back", Status: execution.ReceiptExecuted, SettledFingerprint: "a"}}
	run := func() *execution.PageNavigationQuality {
		return CalculateGoMetrics(exploration.State{}, graph, []exploration.Step{open, back}, settled).Navigation.SameActivityPages
	}
	if p := run(); p.ImmediateReturns != 1 || p.ObservedNextActions != 1 || p.ImmediateUnknownReplayReturns != 1 {
		t.Fatalf("continuous legacy steps %+v", p)
	}
	back.Number = 3
	if p := run(); p.ObservedNextActions != 0 || p.ImmediateReturnRate != nil {
		t.Fatalf("missing attempt was bridged: %+v", p)
	}
	back.Number = 2
	back.Interruption = &exploration.StepInterruption{}
	if p := run(); p.ObservedNextActions != 0 {
		t.Fatalf("external interruption counted: %+v", p)
	}
	back.Interruption = nil
	settled[0].Status = execution.ReceiptFailed
	if p := run(); p.ObservedNextActions != 0 {
		t.Fatalf("failed action counted: %+v", p)
	}
}

func TestProgressStopsAtMissingSettledReceipt(t *testing.T) {
	start := time.Unix(100, 0)
	end := start.Add(time.Minute)
	started := exploration.State{StartedAt: &start, EndedAt: &end}
	graph := exploration.Graph{States: []exploration.GraphState{
		{Fingerprint: "a", Semantic: "A", Activity: "Main"}, {Fingerprint: "b", Semantic: "B", Activity: "Main"},
	}}
	var steps []exploration.Step
	var receipts []execution.ActionReceipt
	for i, id := range []string{"one", "two", "three", "four"} {
		at := start.Add(time.Duration(1+10*i) * time.Second)
		steps = append(steps, exploration.Step{Number: i + 1, StepID: id, From: "a", Destination: "b"})
		receipts = append(receipts, execution.ActionReceipt{StepID: id, SourceFingerprint: "a", SettledFingerprint: "b", Status: execution.ReceiptExecuted, FinishedAt: &at})
	}
	for _, tc := range []struct {
		reason string
		damage func(*execution.ActionReceipt)
	}{
		{"missing_settled_receipt", func(r *execution.ActionReceipt) { r.StepID = "absent" }},
		{"missing_settled_receipt", func(r *execution.ActionReceipt) { r.FinishedAt = nil }},
		{"receipt_endpoint_mismatch", func(r *execution.ActionReceipt) { r.SettledFingerprint = "" }},
	} {
		altered := append([]execution.ActionReceipt(nil), receipts...)
		tc.damage(&altered[2])
		got := CalculateGoMetrics(started, graph, steps, altered).Progress
		if got == nil || got.TruncatedReason != tc.reason || got.ThroughMillis != 11000 || len(got.Checkpoints) != 1 || got.Checkpoints[0].ObservedActions != 1 ||
			got.StepPrefix == nil || got.StepPrefix.ThroughSteps != 2 || len(got.StepPrefix.FirstTransitionSteps) != 1 || got.StepPrefix.FirstTransitionSteps[0] != 1 || got.InitialSemantic != "A" {
			t.Fatalf("%s yielded %+v", tc.reason, got)
		}
	}
	if p := CalculateGoMetrics(started, graph, steps, receipts[1:]).Progress; p != nil {
		t.Fatalf("claimed a prefix without evidence: %+v", p)
	}
}

func TestProgressAcrossSpecialScenesAndInterruptedInputs(t *testing.T) {
	start := time.Unix(100, 0)
	end := start.Add(time.Minute)
	state := exploration.State{StartedAt: &start, EndedAt: &end, RecoveryActions: []exploration.RecoveryActionEvent{{}}}
	source := &state.RecoveryActions[0]
	source.Activity, source.SceneFingerprint, source.Reason = "Intro", "scene-one", "special_consent"
	source.StepID, source.Status = "first", "executed"
	graph := exploration.Graph{States: []exploration.GraphState{{Fingerprint: "a", Semantic: "A", Activity: "Main"}, {Fingerprint: "b", Semantic: "B", Activity: "Details"}}}
	steps := []exploration.Step{
		{StepID: "first", From: "scene-one", Action: exploration.Action{SpecialKind: "consent"}}, // legacy command-only receipt
		{StepID: "second", From: "a", Destination: "b"},
		{StepID: "third", From: "b", Destination: "external:picker", Interruption: &exploration.StepInterruption{}},
		{StepID: "fourth", From: "scene-two", Destination: "scene-three", Action: exploration.Action{SpecialKind: "permission"}},
		{StepID: "fifth", From: "b", Destination: "a"},
	}
	var receipts []execution.ActionReceipt
	for i, step := range steps {
		at := start.Add(time.Duration(1+5*i) * time.Second)
		receipts = append(receipts, execution.ActionReceipt{StepID: step.StepID, SourceFingerprint: step.From,
			Status: execution.ReceiptExecuted, SettledFingerprint: step.Destination, FinishedAt: &at})
	}
	special := &execution.SpecialLanding{StepID: "fourth", Outcome: "changed", At: start.Add(20 * time.Second)}
	steps[3].SpecialLanding, receipts[3].SpecialLanding = special, special
	run := func() *execution.ProgressSeries { return CalculateGoMetrics(state, graph, steps, receipts).Progress }
	p := run()
	if p == nil || p.TruncatedReason != "" || p.InitialActivity != "Intro" || p.InitialSemantic != "" || p.StepPrefix.ThroughSteps != 5 ||
		len(p.StepPrefix.FirstTransitionSteps) != 2 || p.StepPrefix.FirstTransitionSteps[0] != 2 || p.StepPrefix.FirstTransitionSteps[1] != 5 ||
		p.Checkpoints[len(p.Checkpoints)-1].ObservedActions != 2 {
		t.Fatalf("mixed timeline = %+v", p)
	}
	specialOnly := CalculateGoMetrics(state, graph, steps[:1], receipts[:1]).Progress
	if specialOnly == nil || specialOnly.StepPrefix.ThroughSteps != 1 || specialOnly.ThroughMillis != 60000 || len(specialOnly.Checkpoints) != 0 {
		t.Fatalf("executed special-only timeline = %+v", specialOnly)
	}
	steps[4].Destination, receipts[4].SettledFingerprint = "", ""
	p = run()
	if p.TruncatedReason != "missing_observed_landing" || p.ThroughMillis != 20000 || p.StepPrefix.ThroughSteps != 4 {
		t.Fatalf("missing ordinary landing after special step = %+v", p)
	}
	steps[4].Destination, receipts[4].SettledFingerprint = "unmapped", "unmapped"
	if p = run(); p.TruncatedReason != "missing_semantic_endpoint" || p.StepPrefix.ThroughSteps != 4 {
		t.Fatalf("missing ordinary semantic endpoint = %+v", p)
	}
	source.SceneFingerprint = "unrelated"
	if p = run(); p.InitialActivity != "" || p.InitialSemantic != "" {
		t.Fatalf("unrelated recovery supplied start = %+v", p)
	}
	receipts[3].SourceFingerprint = "unrelated"
	if p = run(); p.TruncatedReason != "receipt_endpoint_mismatch" || p.StepPrefix.ThroughSteps != 3 {
		t.Fatalf("special action with mismatched receipt = %+v", p)
	}
}

func TestDirectReplayEndpointsUseSameEvidenceAcrossVersions(t *testing.T) {
	base := time.Unix(100, 0)
	known := true
	graph := exploration.Graph{States: []exploration.GraphState{
		{Fingerprint: "a1", Semantic: "A"}, {Fingerprint: "a2", Semantic: "A"}, {Fingerprint: "b", Semantic: "B"},
	}}
	var steps []exploration.Step
	var receipts []execution.ActionReceipt
	add := func(id, destination string) {
		start := base.Add(time.Duration(2*len(steps)) * time.Second)
		end := start.Add(time.Second)
		steps = append(steps, exploration.Step{StepID: id, From: "a1", Destination: destination, KnownPathReplay: &known})
		receipts = append(receipts, execution.ActionReceipt{StepID: id, AcceptedAt: start, FinishedAt: &end,
			SourceFingerprint: "a1", SettledFingerprint: destination, Status: execution.ReceiptExecuted})
	}
	add("same-fp", "a1")
	add("same-page", "a2")
	add("different-page", "b")
	steps[2].ReplayLanding = &exploration.ReplayLanding{SourceSemantic: "A", ExpectedSemantic: "B", ActualSemantic: "B", Outcome: "matched"}
	add("interrupted-explicitly", "a1")
	steps[3].ReplayLanding = &exploration.ReplayLanding{Outcome: "interrupted"}
	add("recovery-command", "a2")
	add("relaunch-command", "b")
	add("foreground-loss", "b")
	steps[6].Interruption = &exploration.StepInterruption{Package: "external"}
	add("unsettled", "")
	add("missing-receipt", "a1")
	receipts[8].StepID = "unrelated"
	add("conflicting-receipt", "a1")
	receipts[9].SettledFingerprint = "a2"
	add("missing-semantic", "unknown")
	state := exploration.State{RecoveryActions: []exploration.RecoveryActionEvent{{RequestedAt: receipts[4].AcceptedAt}},
		Relaunches: []exploration.RelaunchEvent{{RequestedAt: *receipts[5].FinishedAt}, {RequestedAt: receipts[1].AcceptedAt, Status: "skipped_budget"}}}
	got := CalculateGoMetrics(state, graph, steps, receipts)
	want := ReplayEndpointCounts{Observed: 3, SameSemantic: 2, SameFingerprint: 1, Interrupted: 4, Unobserved: 1, IncompleteEvidence: 3}
	if got.ReplayEndpoints == nil || *got.ReplayEndpoints != want || got.ReplayLandings.Matched != 1 || got.ReplayLandings.Unmeasured != 9 {
		t.Fatalf("endpoint counts=%+v planned landing counts=%+v", got.ReplayEndpoints, got.ReplayLandings)
	}
}

func TestSamePageHTTPResponseWindow(t *testing.T) {
	base := time.Unix(100, 0)
	graph := exploration.Graph{States: []exploration.GraphState{{Fingerprint: "a", Semantic: "A"}, {Fingerprint: "b", Semantic: "A"}}}
	steps := []exploration.Step{{StepID: "tap", From: "a", Destination: "b", Action: exploration.Action{Type: "tap"}}, {StepID: "next", From: "b", Destination: "b", Action: exploration.Action{Type: "back", Recovery: true}}}
	receipts := []execution.ActionReceipt{{StepID: "tap", Status: execution.ReceiptExecuted, AcceptedAt: base}, {StepID: "next", Status: execution.ReceiptExecuted, AcceptedAt: base.Add(500 * time.Millisecond)}}
	state := exploration.State{AppLogSignals: &runner.AppLogSignals{HTTP2xxMillis: []int64{base.UnixMilli() + 500}}}
	m := CalculateGoMetrics(state, graph, steps, receipts)
	if *m.EffectiveActions != 0 || *m.SamePageFingerprintChanges != 1 || *m.SamePageActionsNearHTTP2xx != 0 {
		t.Fatalf("next input or fingerprint counted as effective: %+v", m)
	}
	state.AppLogSignals.HTTP2xxMillis = []int64{base.UnixMilli() + 280, base.UnixMilli() + 484}
	m = CalculateGoMetrics(state, graph, steps, receipts)
	if *m.SamePageActionsNearHTTP2xx != 1 {
		t.Fatal("one action produced two response lines")
	}
	failed := execution.ActionReceipt{StepID: "failed", Status: execution.ReceiptFailed, AcceptedAt: base.Add(100 * time.Millisecond)}
	if n := CalculateGoMetrics(state, graph, steps, append(receipts, failed)).SamePageActionsNearHTTP2xx; n == nil || *n != 0 {
		t.Fatal("response after intervening failed input credited to earlier tap")
	}
	if n := CalculateGoMetrics(state, graph, steps, receipts[:1]).SamePageActionsNearHTTP2xx; n != nil {
		t.Fatal("partial receipt timing reported as known")
	}
	receipts[0].AcceptedAt = base.Add(600 * time.Microsecond)
	state.AppLogSignals.HTTP2xxMillis = []int64{base.UnixMilli()}
	if n := CalculateGoMetrics(state, graph, steps, receipts).SamePageActionsNearHTTP2xx; n == nil || *n != 0 {
		t.Fatal("response before accepted input credited after rounding")
	}
	state.AppLogSignals.HTTP2xxTruncated = true
	if CalculateGoMetrics(state, graph, steps, receipts).SamePageActionsNearHTTP2xx != nil {
		t.Fatal("incomplete evidence used for count")
	}
}

func TestGoMetricsObservedGraphAndRunWindow(t *testing.T) {
	start := time.Unix(0, 0)
	end := start.Add(2 * time.Minute)
	graph := exploration.Graph{States: []exploration.GraphState{
		{Fingerprint: "a1", Semantic: "A"}, {Fingerprint: "a2", Semantic: "A"},
		{Fingerprint: "b", Semantic: "B"}, {Fingerprint: "c", Semantic: "C"}, {Fingerprint: "d", Semantic: "D"},
		{Fingerprint: "x", Semantic: "X"}, {Fingerprint: "y", Semantic: "Y"},
	}, Edges: []exploration.GraphEdge{
		{From: "a1", To: "a2"}, {From: "a1", To: "b"}, {From: "a2", To: "b"},
		{From: "b", To: "c"}, {From: "a2", To: "c"}, {From: "c", To: "d"}, {From: "c", To: "a1"},
		{From: "x", To: "y"}, {From: "a1", To: "external:unknown"},
	}}
	steps := []exploration.Step{
		{From: "b", Destination: "c", Action: exploration.Action{Type: "swipe"}, At: start.Add(30 * time.Second)},
		{From: "a2", Destination: "a1", Action: exploration.Action{Type: "input", Text: "private input"}, At: start.Add(10 * time.Second)},
		{From: "c", StepID: "back", Action: exploration.Action{Type: "back", Backtrack: true}, At: start.Add(40 * time.Second)},
		{From: "c", Destination: "external:unknown", Action: exploration.Action{Type: "tap"}, At: start.Add(60 * time.Second)},
	}
	receipts := []execution.ActionReceipt{{StepID: "back", Status: execution.ReceiptExecuted, SettledFingerprint: "a1"}}
	m := CalculateGoMetrics(exploration.State{StartedAt: &start, EndedAt: &end}, graph, steps, receipts)
	if *m.SemanticStates != 6 || *m.UniqueSemanticTransitions != 6 || *m.ReachableStates != 4 || *m.MaxShortestPathDepth != 2 {
		t.Fatalf("incorrect graph metrics: %+v", m)
	}
	if *m.ObservedActions != 3 || *m.EffectiveActions != 2 || *m.EffectiveActionRate != 2.0/3 || *m.ExecutedActions != 4 {
		t.Fatalf("incorrect counts for settled actions: %+v", m)
	}
	if *m.Inputs != 1 || *m.Scrolls != 1 || *m.Backtracks != 1 ||
		*m.ActionsPerMinute != 2 || *m.NewStatesPerMinute != 3 || *m.LongestNoActionMillis != 60000 {
		t.Fatalf("incorrect action types or rates: %+v", m)
	}
	data, err := json.Marshal(m)
	if err != nil || strings.Contains(string(data), "private input") {
		t.Fatalf("unexpected output %s, %v", data, err)
	}
}

func TestGoMetricsMissingAndEmptyEvidence(t *testing.T) {
	none := CalculateGoMetrics(exploration.State{}, exploration.Graph{}, nil, nil)
	if none != (GoMetrics{}) {
		t.Fatalf("missing evidence produced metrics: %+v", none)
	}
	start := time.Unix(0, 0)
	end := start.Add(10 * time.Second)
	state := exploration.State{StartedAt: &start, EndedAt: &end}
	graph := exploration.Graph{States: []exploration.GraphState{{Fingerprint: "only", Semantic: "A"}}, Edges: []exploration.GraphEdge{}}
	empty := CalculateGoMetrics(state, graph, []exploration.Step{}, nil)
	if *empty.LongestNoActionMillis != 10000 || *empty.ActionsPerMinute != 0 || *empty.ObservedActions != 0 ||
		empty.EffectiveActionRate != nil || *empty.MaxShortestPathDepth != 0 || *empty.ReachableStates != 1 {
		t.Fatalf("idle run produced metrics: %+v", empty)
	}
	graph.States[0].Semantic = ""
	legacy := CalculateGoMetrics(state, graph, []exploration.Step{{From: "only", At: start.Add(-time.Second)}}, nil)
	if legacy.SemanticStates != nil || legacy.MaxShortestPathDepth != nil || legacy.LongestNoActionMillis != nil {
		t.Fatalf("invalid graph/timestamp accepted: %+v", legacy)
	}
}

func TestGoMetricsIdlePrefixAndUnobservedRoot(t *testing.T) {
	start := time.Unix(0, 0)
	end := start.Add(time.Minute)
	graph := exploration.Graph{States: []exploration.GraphState{{Fingerprint: "a", Semantic: "A"}, {Fingerprint: "b", Semantic: "B"}}, Edges: []exploration.GraphEdge{}}
	m := CalculateGoMetrics(exploration.State{StartedAt: &start, EndedAt: &end}, graph, []exploration.Step{{At: end.Add(-time.Second), From: "unmapped"}}, nil)
	if *m.LongestNoActionMillis != 59000 || m.MaxShortestPathDepth != nil || m.ReachableStates != nil || m.EffectiveActionRate != nil {
		t.Fatalf("incorrect leading idle window or inferred root: %+v", m)
	}
}
