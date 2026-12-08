package exploration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func TestReplayTargetWorkPersistedAndReturnedBySteps(t *testing.T) {
	m := New(nil, nil, nil)
	m.SetArtifactRoot(t.TempDir())
	replay := true
	m.steps = []Step{{Number: 1, KnownPathReplay: &replay}}
	m.persistArtifacts(Config{Package: "com.example"}, nil)
	archive, err := os.ReadFile(filepath.Join(m.State().ArtifactDir, "steps.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved []Step
	if err := json.Unmarshal(archive, &saved); err != nil {
		t.Fatal(err)
	}
	api := m.Steps()
	for _, steps := range [][]Step{api, saved} {
		if len(steps) != 1 || steps[0].ReplayTargetWork == nil || *steps[0].ReplayTargetWork != (ReplayTargetWork{Landing: "unmeasured"}) {
			t.Fatalf("missing per-hop result: %+v", steps)
		}
	}
	if m.steps[0].ReplayTargetWork != nil {
		t.Fatal("publishing a snapshot mutated the live step")
	}
}

func TestReplayTargetWorkUsesExecutedTimeline(t *testing.T) {
	start := time.Unix(40, 0)
	semantics := map[string]string{"a": "A", "b": "B", "b2": "B"}
	for _, tc := range []struct {
		name, landing, next string
		edit                func(*State, *[]Step, *[]execution.ActionReceipt)
	}{
		{"verified action even if it later crashes", "reached", "planned", func(_ *State, s *[]Step, _ *[]execution.ActionReceipt) { (*s)[2].Interruption = &StepInterruption{} }},
		{"plan can repeat a verified prior action", "reached", "planned", func(_ *State, s *[]Step, _ *[]execution.ActionReceipt) { (*s)[0].Action.ID = "goal" }},
		{"plan follows a new frontier", "reached", "planned", func(_ *State, s *[]Step, _ *[]execution.ActionReceipt) { (*s)[2].WorkEvidence = WorkNewFrontier }},
		{"matched intermediate hop", "not_at_target", "", func(_ *State, s *[]Step, _ *[]execution.ActionReceipt) { (*s)[1].ReplayLanding.TargetSemantic = "C" }},
		{"unexpected hop reaches final goal", "reached", "planned", func(_ *State, s *[]Step, _ *[]execution.ActionReceipt) {
			l := (*s)[1].ReplayLanding
			l.Outcome, l.ExpectedSemantic = "mismatched", "C"
		}},
		{"receipted new frontier", "reached", WorkNewFrontier, func(_ *State, s *[]Step, _ *[]execution.ActionReceipt) {
			(*s)[2].Action.ID, (*s)[2].WorkEvidence = "another", WorkNewFrontier
		}},
		{"proven legacy repeat", "reached", WorkRepeated, func(_ *State, s *[]Step, _ *[]execution.ActionReceipt) { (*s)[2].Action.ID = "old" }},
		{"different old action with no history", "reached", "unknown_history", func(_ *State, s *[]Step, _ *[]execution.ActionReceipt) { (*s)[2].Action.ID = "unrecorded" }},
		{"legacy cooldown confirms first work", "reached", WorkNewFrontier, func(_ *State, s *[]Step, _ *[]execution.ActionReceipt) {
			(*s)[2].Action.ID = "another"
			(*s)[1].CooldownReplay = &CooldownReplay{TargetSemantic: "B", TargetActionID: "goal", ResultStepID: "next", Outcome: "new_action_executed"}
		}},
		{"recovery between inputs", "reached", "interrupted", func(st *State, _ *[]Step, _ *[]execution.ActionReceipt) {
			st.RecoveryActions = []RecoveryActionEvent{{RequestedAt: start.Add(3500 * time.Millisecond)}}
		}},
		{"unrecorded failed input", "reached", "interrupted", func(_ *State, _ *[]Step, r *[]execution.ActionReceipt) {
			*r = append(*r, execution.ActionReceipt{StepID: "failed", AcceptedAt: start.Add(3500 * time.Millisecond), Status: execution.ReceiptFailed})
		}},
		{"interrupted hop", "interrupted", "", func(_ *State, s *[]Step, _ *[]execution.ActionReceipt) { (*s)[1].Interruption = &StepInterruption{} }},
		{"no terminal followup", "reached", "unmeasured", func(_ *State, s *[]Step, r *[]execution.ActionReceipt) { *s, *r = (*s)[:2], (*r)[:2] }},
		{"missing selection plan", "unmeasured", "", func(_ *State, s *[]Step, _ *[]execution.ActionReceipt) { (*s)[1].ReplayLanding = nil }},
		{"same semantic with unverified raw continuity", "reached", "unmeasured", func(_ *State, s *[]Step, r *[]execution.ActionReceipt) {
			(*s)[2].From, (*r)[2].SourceFingerprint = "b2", "b2"
		}},
		{"different receipt observation", "reached", "unmeasured", func(_ *State, _ *[]Step, r *[]execution.ActionReceipt) { (*r)[2].ObservationID = "different" }},
		{"hop receipt endpoint disagrees", "unmeasured", "", func(_ *State, _ *[]Step, r *[]execution.ActionReceipt) { (*r)[1].SettledFingerprint = "a" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replay := true
			steps := []Step{
				{StepID: "earlier", Number: 1, From: "b", Destination: "a", Action: Action{ID: "old", Type: "tap"}},
				{StepID: "hop", Number: 2, From: "a", Destination: "b", Action: Action{ID: "hop-action", Type: "tap"}, KnownPathReplay: &replay,
					ReplayLanding:    &ReplayLanding{SourceSemantic: "A", ActualSemantic: "B", ExpectedSemantic: "B", TargetSemantic: "B", TargetActionID: "goal", Outcome: "matched"},
					ReplayTargetWork: &ReplayTargetWork{Landing: "stale derived value"}},
				{StepID: "next", Number: 3, From: "b", Action: Action{ID: "goal", Type: "tap"}},
			}
			var receipts []execution.ActionReceipt
			for i, s := range steps {
				at := start.Add(time.Duration(i*2) * time.Second)
				finished := at.Add(time.Second)
				receipts = append(receipts, execution.ActionReceipt{StepID: s.StepID, SourceFingerprint: s.From, SettledFingerprint: s.Destination,
					Status: execution.ReceiptExecuted, AcceptedAt: at, FinishedAt: &finished})
			}
			var state State
			tc.edit(&state, &steps, &receipts)
			visits := 0
			IndexActionTimeline(state, receipts).VisitReplayTargetWork(steps, semantics, func(i int, got ReplayTargetWork) {
				visits++
				recorded := got.NextAction != "" && got.NextAction != "interrupted" && got.NextAction != "unmeasured"
				if i != 1 || got.Landing != tc.landing || got.NextAction != tc.next || (got.ResultStepID == "next") != recorded {
					t.Fatalf("unexpected replay attribution for step %d: %+v", i, got)
				}
				if got.NextAction == "planned" {
					history := "unknown_history"
					if steps[0].Action.ID == steps[2].Action.ID {
						history = WorkRepeated
					} else if steps[2].WorkEvidence != "" {
						history = steps[2].WorkEvidence
					}
					if got.WorkEvidence != history {
						t.Fatalf("plan hit history=%q, want %q", got.WorkEvidence, history)
					}
				}
			})
			if visits != 1 {
				t.Fatalf("got %d replay hops", visits)
			}
		})
	}
}
