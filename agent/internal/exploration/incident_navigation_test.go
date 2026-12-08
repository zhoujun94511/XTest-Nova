package exploration

import (
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

func TestLateIncidentReconcilesOnlyInterruptedOccurrence(t *testing.T) {
	base := time.Now().UTC()
	var steps []Step
	var receipts []execution.ActionReceipt
	graph := Graph{States: []GraphState{{Fingerprint: "pay", Semantic: "a"}, {Fingerprint: "home", Semantic: "b", Parent: "pay"}}}
	for i, id := range []string{"before", "crashed", "after"} {
		dispatch := base.Add(time.Duration(i) * time.Second)
		landed := dispatch.Add(900 * time.Millisecond)
		steps = append(steps, Step{StepID: id, From: "pay", At: dispatch.Add(300 * time.Millisecond), Destination: "home", Action: Action{ID: "reminder", Type: "tap"}, WorkEvidence: WorkNewFrontier})
		receipts = append(receipts, execution.ActionReceipt{Status: execution.ReceiptExecuted, StepID: id, SourceFingerprint: "pay", SettledFingerprint: "home", SettledObservation: "home-obs", AcceptedAt: dispatch.Add(-time.Millisecond), FinishedAt: &landed})
		// Old archives have no graph edge IDs. Preserve the order of the
		// neighbouring identical routes, including their distinct flags.
		graph.Edges = append(graph.Edges, GraphEdge{From: "pay", ActionID: "reminder", To: "home", DirectNavigation: i != 1})
	}
	at := base.Add(time.Second + 50*time.Millisecond)
	state := State{Package: "test.app", DiscoveredEdges: 3, EffectiveActions: 3, Incidents: &runner.IncidentSummary{NavigationInterruptions: []runner.NavigationIncident{{Kind: "java_crash", At: at, StepID: "crashed", DispatchedAt: base.Add(time.Second)}}}}
	for range 2 {
		ReconcileIncidentNavigation(&state, &graph, steps, receipts)
	}
	s, r := steps[1], receipts[1]
	if s.Destination != "" || s.WorkEvidence != "" || s.Interruption == nil || s.Interruption.Kind != "java_crash" ||
		s.Interruption.RecoveredDestination != "home" || !s.Interruption.At.Equal(at) || !s.Interruption.RecoveredAt.Equal(*r.FinishedAt) ||
		r.InterruptedBy != "java_crash" || r.Status != execution.ReceiptExecuted || r.SettledObservation != "" || r.SettledFingerprint != "" {
		t.Fatalf("inconsistent attribution: step=%+v receipt=%+v", s, r)
	}
	if state.DiscoveredEdges != 2 || state.EffectiveActions != 2 || len(graph.Edges) != 2 || !graph.Edges[0].DirectNavigation || !graph.Edges[1].DirectNavigation || graph.States[1].Parent != "pay" || steps[0].Interruption != nil || steps[2].Interruption != nil {
		t.Fatalf("unrelated edge/steps changed: graph=%+v steps=%+v", graph, steps)
	}
}

func TestIncidentWithoutActionWindowDoesNotRewriteNavigation(t *testing.T) {
	start := time.Now().UTC()
	finished := start.Add(time.Second)
	r := execution.ActionReceipt{StepID: "tap", SourceFingerprint: "page", Status: execution.ReceiptExecuted, AcceptedAt: start, FinishedAt: &finished}
	s := Step{StepID: "tap", From: "page", DispatchedAt: start.Add(time.Millisecond)}
	for _, tc := range []struct {
		name    string
		event   runner.NavigationIncident
		other   []execution.ActionReceipt
		pending int
	}{
		{"before_dispatch", runner.NavigationIncident{Kind: "java_crash", At: start}, nil, -1},
		{"after_landing", runner.NavigationIncident{Kind: "native_crash", At: finished.Add(time.Millisecond), StepID: "tap", DispatchedAt: s.DispatchedAt}, nil, -1},
		{"another_input", runner.NavigationIncident{Kind: "anr", At: finished.Add(-time.Millisecond)}, []execution.ActionReceipt{{StepID: "failed", Status: execution.ReceiptFailed, AcceptedAt: start.Add(10 * time.Millisecond)}}, 0},
		{"nonincident", runner.NavigationIncident{Kind: "slow_frame", At: finished}, nil, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if i, _ := interruptedStep(tc.event, []Step{s}, append([]execution.ActionReceipt{r}, tc.other...), tc.pending); i != -1 {
				t.Fatal("unexpected incident attributed to input")
			}
		})
	}
}

func TestLiveCrashDuringInputSeparatesRecoveryFromNormalLanding(t *testing.T) {
	m := New(nil, nil, nil)
	m.state.Package = "app"
	loop := &runLoop{pending: 0}
	source := &graphNode{semantic: "pay", activity: "app/.Pay", analysis: Analysis{Fingerprint: "pay"}, tried: map[string]bool{}, actionAttempts: map[string]int{}}
	m.nodes["pay"] = source
	m.seenSemantic["pay"] = true
	a := Action{ID: "remind", Type: "tap", Description: "set reminder"}
	r, _, err := m.receipts.Accept(execution.ActionReceipt{StepID: "e-5", ObservationID: "obs", SourceFingerprint: "pay", ActionFingerprint: "remind"})
	if err != nil {
		t.Fatal(err)
	}
	m.receipts.Finish("e-5", execution.ReceiptExecuted, "", "", "", "")
	m.steps = []Step{{Number: 5, StepID: r.StepID, DispatchedAt: r.AcceptedAt, At: r.AcceptedAt.Add(time.Millisecond), From: "pay", Action: a, WorkEvidence: WorkNewFrontier}}
	session := &incidentSession{stream: &fakeIncidentLog{pictures: []runner.IncidentScreenshot{{IncidentAt: r.AcceptedAt, Kind: "java_crash", Status: "disabled"}}}}
	session.observeNavigation(m, loop)
	m.recordPageLocked(Config{RequestID: "e", Package: "app"}, &Analysis{Fingerprint: "main"}, "app/.Main", loop)
	steps, receipts := m.Steps(), m.Receipts()
	if len(m.edges) != 0 || m.state.EffectiveActions != 0 || len(steps) != 1 || steps[0].Destination != "" || steps[0].WorkEvidence != "" ||
		steps[0].Interruption == nil || steps[0].Interruption.RecoveredDestination != "main" || receipts[0].InterruptedBy != "java_crash" || receipts[0].SettledFingerprint != "" {
		t.Fatalf("live crash became navigation: step=%+v receipt=%+v edges=%+v", steps[0], receipts[0], m.edges)
	}
}
