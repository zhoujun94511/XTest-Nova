package evaluation

import (
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

func TestScrollYieldRequiresAnAttributedLanding(t *testing.T) {
	start := time.Unix(10, 0)
	end := start.Add(time.Second)
	semantic := map[string]string{"raw-a": "one", "raw-b": "one", "raw-c": "two"}
	step := exploration.Step{Number: 1, StepID: "s", ObservationID: "obs", From: "raw-a", Destination: "raw-b", Action: exploration.Action{Type: "swipe", Class: "android.widget.ScrollView"}}
	r := execution.ActionReceipt{StepID: "s", ObservationID: "obs", SourceFingerprint: "raw-a", SettledFingerprint: "raw-b", Status: execution.ReceiptExecuted, AcceptedAt: start, FinishedAt: &end}

	var y ScrollYield
	y.observe(step, r, semantic, nil) // old archive
	container := y.ByRole[exploration.ScrollRoleContainer]
	if container.RawChanged != 1 || container.SemanticMeasured != 1 || container.SemanticChanged != 0 || container.CandidatesMeasured != 0 {
		t.Fatal(container)
	}
	exposed := 2
	changed := false
	step.Action.Class = "android.view.View"
	step.ScrollEvidence = &exploration.ScrollEvidence{Role: exploration.ScrollRoleRange, NewlyVisibleCandidates: &exposed, ValueChanged: &changed}
	step.Destination, r.SettledFingerprint = "raw-c", "raw-c"
	y.observe(step, r, semantic, nil)
	y.observe(step, r, semantic, []time.Time{start}) // recovery boundary
	r.InterruptedBy = "java_crash"
	y.observe(step, r, semantic, nil)
	r.InterruptedBy = ""
	r.SettledFingerprint = "stale"
	y.observe(step, r, semantic, nil)
	actual := *y.ByRole[exploration.ScrollRoleRange]
	want := ScrollOutcomes{Attempts: 4, Interrupted: 2, RawMeasured: 1, RawChanged: 1, SemanticMeasured: 1, SemanticChanged: 1,
		CandidatesMeasured: 1, ExposedCandidates: 2, SwipesExposingCandidates: 1, RangeValueMeasured: 1}
	if actual != want || y.Recorded != 5 {
		t.Fatalf("measured %+v, want %+v, recorded %d", actual, want, y.Recorded)
	}
	step.ScrollEvidence = nil
	metrics := CalculateGoMetrics(exploration.State{}, exploration.Graph{}, []exploration.Step{step}, nil)
	if got := metrics.ScrollYield.ByRole[exploration.ScrollRoleUnknown]; got == nil || got.Attempts != 1 || got.RawMeasured != 0 {
		t.Fatalf("legacy opaque swipe classified without evidence: %+v", metrics.ScrollYield)
	}
}
