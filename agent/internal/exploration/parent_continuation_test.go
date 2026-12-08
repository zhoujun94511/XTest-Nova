package exploration

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

const plannedButtonXML = `<node package="org.example" class="android.widget.Button" resource-id="org.example:id/primary" text="Inspect" bounds="[0,0][120,60]" clickable="true" visible-to-user="true"/>`
const localButtonXML = `<node package="org.example" class="android.widget.Button" resource-id="org.example:id/other" text="Diagram" bounds="[0,80][120,140]" clickable="true" visible-to-user="true"/>`

type parentScenario struct {
	m            *Manager
	loop         *runLoop
	device       *fakeDevice
	target, live *graphNode
	config       Config
}

func newParentScenario(t *testing.T, source, visible string) parentScenario {
	t.Helper()
	ctx := context.Background()
	device := &fakeDevice{foreground: "org.example", hierarchy: "<hierarchy>" + visible + "</hierarchy>"}
	m := New(device, device, device)
	cfg := Config{Package: device.foreground, FreshnessMode: freshnessFast, RequestID: "parent", EnableScroll: true}
	activity, _ := device.ForegroundActivity(ctx)
	loop := &runLoop{pending: -1}
	capture := func(xml string) *graphNode {
		a, err := Analyze("<hierarchy>"+xml+"</hierarchy>", cfg.Package, Rules{})
		if err != nil {
			t.Fatal(err)
		}
		a.Fingerprint = scopedFingerprint(a.Fingerprint, activity)
		return m.recordPageLocked(cfg, &a, activity, loop)
	}
	target, live := capture(source), capture(visible)
	goal := target.analysis.Actions[0]
	landing := &ReplayLanding{TargetSemantic: target.semantic, TargetActionID: goal.ID, targetFingerprint: target.analysis.Fingerprint,
		targetActionDigest: actionFingerprint(goal), ActualSemantic: live.semantic, ActualActivity: activity, ExpectedActivity: activity,
		Outcome: "activity_matched", ParentRoute: &ParentRouteDecision{PredictionBasis: "parent_activity_only"}}
	back := Step{Number: 1, StepID: "return", ObservationID: "child:1", From: "child", At: time.Now().UTC(), Action: Action{ID: "return-control", Type: "tap", Text: "Overview"},
		Destination: live.analysis.Fingerprint, directLanding: true, ReplayLanding: landing}
	m.steps = []Step{back}
	loop.actionAttemptNumber = back.Number
	if _, _, err := m.receipts.Accept(execution.ActionReceipt{StepID: back.StepID, SourceFingerprint: back.From, ObservationID: back.ObservationID, ActionFingerprint: actionFingerprint(back.Action)}); err != nil {
		t.Fatal(err)
	}
	loop.settledReceipt, _ = m.receipts.Finish(back.StepID, execution.ReceiptExecuted, "", "", "parent:2", back.Destination)
	return parentScenario{m, loop, device, target, live, cfg}
}

func TestParentContinuationUsesOnlyVerifiedLiveControl(t *testing.T) {
	moved := strings.Replace(plannedButtonXML, "[0,0][120,60]", "[20,0][140,60]", 1)
	for _, tc := range []struct{ name, source, visible, kind string }{
		{"exact goal before unrelated action", plannedButtonXML + localButtonXML, plannedButtonXML + localButtonXML, "exact_goal"},
		{"unique relocated button", plannedButtonXML, localButtonXML + moved, "relocated_goal"},
		{"duplicated resource in landing", plannedButtonXML, localButtonXML + moved + plannedButtonXML, ""},
		{"duplicated resource in planned layout", plannedButtonXML + moved, localButtonXML + moved, ""},
		{"recycled row", plannedButtonXML, localButtonXML + `<node class="androidx.recyclerview.widget.RecyclerView" package="org.example" bounds="[0,0][400,500]">` + moved + "</node>", ""},
		{"same resource different exact text", plannedButtonXML, localButtonXML + strings.Replace(moved, "Inspect", "Review", 1), ""},
		{"checkable", plannedButtonXML, localButtonXML + strings.Replace(moved, "/>", ` checkable="true"/>`, 1), ""},
		{"resource only", strings.Replace(plannedButtonXML, `text="Inspect"`, "", 1), localButtonXML + strings.Replace(moved, `text="Inspect"`, "", 1), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newParentScenario(t, tc.source, tc.visible)
			choice := s.m.chooseActionLocked(s.config, s.live, s.live.analysis, s.live.activity, s.loop)
			if tc.kind == "" {
				if s.loop.parentContinuation != nil {
					t.Fatalf("unsafe continuation: %+v", s.loop.parentContinuation)
				}
				return
			}
			if c := s.loop.parentContinuation; c == nil || c.Kind != tc.kind || c.ActionID != choice.action.ID || c.TargetActionID != s.target.analysis.Actions[0].ID {
				t.Fatalf("choice %v, evidence %+v", choice, s.loop.parentContinuation)
			}
			s.m.mu.Lock()
			s.m.executeChosen(context.Background(), s.config, s.loop, s.live, s.live.analysis, s.live.activity, choice.action)
			steps := s.m.Steps()
			if len(steps) != 2 || steps[1].ParentContinuation == nil || steps[1].ParentContinuation.ReplayStepID != "return" || steps[1].WorkEvidence != WorkNewFrontier || len(s.device.commands) != 1 {
				t.Fatalf("goal not dispatched and recorded: %+v, inputs %v", steps, s.device.commands)
			}
		})
	}
}

func TestParentContinuationRequiresSettledReceiptAndFreshSafeControl(t *testing.T) {
	moved := strings.Replace(plannedButtonXML, "[0,0][120,60]", "[20,0][140,60]", 1)
	s := newParentScenario(t, plannedButtonXML, localButtonXML+moved)
	r := s.loop.settledReceipt
	s.loop.settledReceipt.SettledFingerprint = "unrelated"
	if s.m.parentGoalOrigin(s.live, s.loop) != nil {
		t.Fatal("accepted stale receipt")
	}
	s.loop.settledReceipt = r
	s.loop.actionAttemptNumber++
	if s.m.parentGoalOrigin(s.live, s.loop) != nil {
		t.Fatal("accepted intervening input")
	}
	s.loop.actionAttemptNumber--
	s.loop.familyObservationGap = true
	if s.m.parentGoalOrigin(s.live, s.loop) != nil {
		t.Fatal("accepted observation gap")
	}
	s.loop.familyObservationGap = false
	choice := s.m.chooseActionLocked(s.config, s.live, s.live.analysis, s.live.activity, s.loop)
	if s.loop.parentContinuation == nil {
		t.Fatal("expected valid relocated choice")
	}
	s.device.hierarchy = strings.Replace(s.device.hierarchy, moved, strings.Replace(moved, "/>", ` checkable="true"/>`, 1), 1)
	s.m.mu.Lock()
	s.m.executeChosen(context.Background(), s.config, s.loop, s.live, s.live.analysis, s.live.activity, choice.action)
	if len(s.device.commands) != 0 || len(s.m.steps) != 1 || s.m.state.StaleActions != 1 {
		t.Fatalf("stale relocated candidate dispatched: steps=%+v commands=%+v", s.m.steps, s.device.commands)
	}
}

func TestParentContinuationAllowsOneObservedHopOnlyAfterLocalWork(t *testing.T) {
	s := newParentScenario(t, plannedButtonXML, localButtonXML)
	from, to := s.live, s.target
	a := from.analysis.Actions[0]
	e := GraphEdge{From: from.analysis.Fingerprint, To: to.analysis.Fingerprint, fromSemantic: from.semantic, toSemantic: to.semantic, ActionID: a.ID, DirectNavigation: true, cleanChildHop: true}
	s.m.edges = []GraphEdge{e}
	choice := s.m.chooseActionLocked(s.config, from, from.analysis, from.activity, s.loop)
	if choice.action.ID != a.ID || s.loop.parentContinuation != nil {
		t.Fatal("diverted eligible local action")
	}
	s.m.markSemanticAction(from.activity, from.semantic, a)
	from.tried[a.ID], from.actionAttempts[a.ID] = true, 1
	conflict := e
	conflict.toSemantic, conflict.To, conflict.DirectNavigation = from.semantic, from.analysis.Fingerprint, false
	s.m.edges = append(s.m.edges, conflict)
	if _, c := s.m.parentGoalChoice(s.config, from, s.loop, &s.m.steps[0]); c != nil {
		t.Fatal("accepted inconsistent route")
	}
	s.m.edges = s.m.edges[:1]
	choice = s.m.chooseActionLocked(s.config, from, from.analysis, from.activity, s.loop)
	if c := s.loop.parentContinuation; c == nil || c.Kind != "route_hop" || s.loop.plannedLanding == nil {
		t.Fatalf("missing bounded navigation: %+v", c)
	}
	s.m.mu.Lock()
	s.m.executeChosen(context.Background(), s.config, s.loop, from, from.analysis, from.activity, choice.action)
	if len(s.m.steps) != 2 || s.m.steps[1].ParentContinuation == nil || !*s.m.steps[1].KnownPathReplay {
		t.Fatalf("missing executed route: %+v", s.m.steps)
	}
	s.device.hierarchy = "<hierarchy>" + plannedButtonXML + "</hierarchy>"
	arrived := to.analysis
	s.m.recordPageLocked(s.config, &arrived, to.activity, s.loop)
	choice = s.m.chooseActionLocked(s.config, to, to.analysis, to.activity, s.loop)
	if c := s.loop.parentContinuation; c == nil || c.Kind != "exact_goal" || c.ReplayStepID != "return" || choice.action.ID != to.analysis.Actions[0].ID {
		t.Fatalf("lost goal after route: %+v, %+v", choice, c)
	}
	s.m.steps[1].ReplayLanding.Outcome = "mismatched"
	if s.m.parentGoalOrigin(to, s.loop) != nil {
		t.Fatal("continued after a failed relocation hop")
	}
}
