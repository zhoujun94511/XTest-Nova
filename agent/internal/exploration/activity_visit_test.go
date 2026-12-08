package exploration

import (
	"fmt"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func TestActivityVisitPredictsReturnAfterChildActions(t *testing.T) {
	for _, scenario := range []string{"exact parent", "different layout", "ambiguous", "ordinary other entry", "ordinary one contextual return", "ordinary confirmed return", "missing receipt", "recovery", "focus gap", "rejected attempt", "re-entry"} {
		t.Run(scenario, func(t *testing.T) {
			m := New(nil, nil, nil)
			cfg := Config{Package: "example", RequestID: "visit", EnableScroll: true}
			const outer, inner = "example/.Contents", "example/.Details"
			open := Action{ID: "open", Type: "tap", Text: "Open"}
			work := Action{ID: "inspect", Type: "tap", Text: "Inspect"}
			back := Action{ID: "return", Type: "tap", Text: "Back"}
			switch scenario {
			case "ordinary other entry", "ordinary one contextual return", "ordinary confirmed return":
				back = Action{ID: "apply", Type: "tap", Text: "Apply"}
			}
			scroll := Action{ID: "scroll", Type: "swipe", Class: "android.widget.ScrollView", Direction: "forward"}
			parent := Analysis{Fingerprint: "parent", Actions: []Action{open, work}}
			other := Analysis{Fingerprint: "other", Actions: []Action{{ID: "details", Type: "tap", Text: "Details"}}}
			first := Analysis{Fingerprint: "first", Actions: []Action{scroll}}
			second := Analysis{Fingerprint: "second", Actions: []Action{scroll, work}}
			last := Analysis{Fingerprint: "last", Actions: []Action{back}}
			loop := &runLoop{pending: -1, familyDispatchEvents: 1}
			m.recordPageLocked(cfg, &other, outer, loop)
			p := m.recordPageLocked(cfg, &parent, outer, loop)
			move := func(src, dest Analysis, activity string, action Action, submit bool) *graphNode {
				loop.actionAttemptNumber++
				number := loop.actionAttemptNumber
				replayed := false
				step := Step{Number: number, StepID: fmt.Sprintf("s%d", number), ObservationID: fmt.Sprintf("o%d", number),
					From: src.Fingerprint, Action: action, KnownPathReplay: &replayed, At: time.Now().UTC()}
				if submit {
					_, _, err := m.receipts.Accept(execution.ActionReceipt{StepID: step.StepID, ObservationID: step.ObservationID,
						SourceFingerprint: step.From, ActionFingerprint: actionFingerprint(action)})
					if err != nil {
						t.Fatal(err)
					}
				}
				m.steps = append(m.steps, step)
				loop.pending = len(m.steps) - 1
				return m.recordPageLocked(cfg, &dest, activity, loop)
			}
			move(parent, first, inner, open, true)
			move(first, second, inner, scroll, true)
			if scenario == "focus gap" {
				loop.observeRecoveryFocus("other.package", "other.package/.Home")
				loop.observeRecoveryFocus("example", inner)
			}
			child := move(second, last, inner, scroll, scenario != "missing receipt")
			if scenario == "re-entry" {
				move(last, other, outer, back, true)
				move(other, first, inner, other.Actions[0], true)
				child = move(first, last, inner, scroll, true)
				v := loop.activityVisit
				if v == nil || v.parentSemantic != m.nodes[other.Fingerprint].semantic || v.entryStepID != "s5" {
					t.Fatalf("old parent survived re-entry: %+v", v)
				}
				return
			}
			stale := m.nodes[other.Fingerprint]
			edge := func(dest *graphNode, context string) GraphEdge {
				return GraphEdge{From: child.analysis.Fingerprint, To: dest.analysis.Fingerprint, ActionID: back.ID,
					DirectNavigation: true, fromSemantic: child.semantic, toSemantic: dest.semantic, entryParentSemantic: context}
			}
			m.edges = append(m.edges, edge(stale, ""))
			switch scenario {
			case "exact parent":
				m.edges = append(m.edges, edge(p, ""))
			case "ambiguous":
				m.edges = append(m.edges, edge(stale, p.semantic), edge(p, p.semantic))
			case "ordinary other entry":
				m.edges = append(m.edges, edge(p, stale.semantic))
			case "ordinary one contextual return":
				m.edges = append(m.edges, edge(p, p.semantic))
			case "ordinary confirmed return":
				m.edges = append(m.edges, edge(p, p.semantic), edge(p, p.semantic))
			case "recovery":
				m.state.RecoveryActions = append(m.state.RecoveryActions, RecoveryActionEvent{RequestedAt: time.Now().UTC()})
			case "rejected attempt":
				loop.actionAttemptNumber++
			}
			_, ok := m.frontierHop(cfg, child, loop)
			if !ok {
				t.Fatal("no route found")
			}
			l := loop.plannedLanding
			switch scenario {
			case "exact parent", "ordinary confirmed return":
				if l.ExpectedSemantic != p.semantic || l.ParentRoute.PredictionBasis != "visit_parent_edge" || l.ParentRoute.VisitEntryStepID != "s1" {
					t.Fatalf("lost actual entering page: %+v %+v", l, l.ParentRoute)
				}
				move(last, parent, outer, back, true)
				if m.edges[len(m.edges)-1].entryParentSemantic != p.semantic || loop.activityVisit != nil {
					t.Fatal("return attributed to wrong visit")
				}
			case "different layout", "ambiguous", "ordinary other entry", "ordinary one contextual return":
				if l.ExpectedSemantic != "" || l.ExpectedActivity != outer || l.ParentRoute.PredictionBasis != "parent_activity_only" {
					t.Fatalf("overstated prediction: %+v %+v", l, l.ParentRoute)
				}
			default:
				if l.ParentRoute.VisitEntryStepID != "" || l.ExpectedActivity != "" {
					t.Fatalf("broken visit reused: %+v", l.ParentRoute)
				}
			}
		})
	}
}
