package exploration

import (
	"sort"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

const (
	WorkNewFrontier = "new_frontier"
	WorkRepeated    = "repeated"
	WorkOther       = "other"
)

func executedWorkEvidence(a Action, repeated, newWork bool) string {
	if a.Recovery || a.Backtrack || a.SpecialKind != "" {
		return WorkOther
	}
	switch {
	case repeated:
		return WorkRepeated
	case newWork:
		return WorkNewFrontier
	default:
		return WorkOther
	}
}

// Each result describes one executed graph hop. A target can be further away
// than the expected next hop. Only a verified target arrival has a next outcome.
type ReplayTargetWork struct {
	Landing      string `json:"landing"`
	NextAction   string `json:"nextAction,omitempty"`
	WorkEvidence string `json:"workEvidence,omitempty"`
	ResultStepID string `json:"resultStepId,omitempty"`
}

// ActionTimeline indexes the same receipts and navigation breaks for the on-device
// archive and offline evaluation. Failed inputs can break attribution too.
type ActionTimeline struct {
	Receipts    map[string]execution.ActionReceipt
	InputStarts []time.Time
	Breaks      []time.Time
}

func IndexActionTimeline(state State, receipts []execution.ActionReceipt) ActionTimeline {
	t := ActionTimeline{Receipts: make(map[string]execution.ActionReceipt, len(receipts))}
	for _, r := range receipts {
		if r.StepID != "" {
			t.Receipts[r.StepID] = r
			if r.Status != execution.ReceiptRejected && !r.AcceptedAt.IsZero() {
				t.InputStarts = append(t.InputStarts, r.AcceptedAt)
			}
		}
	}
	for _, e := range state.RecoveryActions {
		t.Breaks = append(t.Breaks, e.RequestedAt)
	}
	for _, e := range state.Relaunches {
		if e.Status != "skipped_budget" {
			t.Breaks = append(t.Breaks, e.RequestedAt)
		}
	}
	sort.Slice(t.Breaks, func(i, j int) bool { return t.Breaks[i].Before(t.Breaks[j]) })
	sort.Slice(t.InputStarts, func(i, j int) bool { return t.InputStarts[i].Before(t.InputStarts[j]) })
	return t
}

func CrossedNavigationBreak(breaks []time.Time, from, to time.Time) bool {
	i := sort.Search(len(breaks), func(i int) bool { return breaks[i].After(from) })
	return i < len(breaks) && !breaks[i].After(to)
}

func executedFrom(s Step, r execution.ActionReceipt) bool {
	return s.StepID != "" && s.From != "" && s.Action.ID != "" && r.Status == execution.ReceiptExecuted &&
		s.ObservationID == r.ObservationID &&
		r.SourceFingerprint == s.From && !r.AcceptedAt.IsZero() && r.FinishedAt != nil && !r.FinishedAt.Before(r.AcceptedAt)
}

func settledReplayReceipt(step Step, receipt execution.ActionReceipt) bool {
	return executedFrom(step, receipt) && receipt.StepID == step.StepID && receipt.InterruptedBy == "" &&
		receipt.SettledFingerprint == step.Destination && receipt.ActionFingerprint == actionFingerprint(step.Action)
}

func (t ActionTimeline) annotateReplayWork(steps []Step, semantic map[string]string) {
	t.VisitReplayTargetWork(steps, semantic, func(i int, result ReplayTargetWork) {
		steps[i].ReplayTargetWork = &result
	})
}

// VisitReplayTargetWork reads only original evidence, including when importing
// an archive that already contains the derived result. History can prove that
// an old action repeated; its absence cannot prove frontier eligibility.
func (t ActionTimeline) VisitReplayTargetWork(steps []Step, semantic map[string]string, visit func(int, ReplayTargetWork)) {
	executed := make(map[[2]string]bool)
	for i, step := range steps {
		r := t.Receipts[step.StepID]
		if executedFrom(step, r) {
			executed[[2]string{step.From, step.Action.ID}] = true
		}
		if step.ReplayLanding == nil && (step.KnownPathReplay == nil || !*step.KnownPathReplay) {
			continue
		}
		landing := t.targetLanding(step, r, semantic)
		result := ReplayTargetWork{Landing: landing}
		if landing == "reached" {
			result.NextAction = "unmeasured"
			if i+1 < len(steps) {
				next := steps[i+1]
				repeated := executed[[2]string{next.From, next.Action.ID}]
				result.NextAction, result.ResultStepID = t.targetNextAction(step, next, r, repeated)
				if result.ResultStepID != "" {
					result.WorkEvidence = result.NextAction
					if next.Action.ID == step.ReplayLanding.TargetActionID {
						result.NextAction = "planned"
					}
				}
			} else if len(t.Breaks) != 0 && t.Breaks[len(t.Breaks)-1].After(*r.FinishedAt) {
				result.NextAction = "interrupted"
			}
		}
		visit(i, result)
	}
}

func (t ActionTimeline) targetLanding(s Step, r execution.ActionReceipt, semantic map[string]string) string {
	l := s.ReplayLanding
	if s.Interruption != nil || (l != nil && l.Outcome == "interrupted") {
		return "interrupted"
	}
	if !executedFrom(s, r) || l == nil || l.TargetSemantic == "" || l.TargetActionID == "" ||
		l.SourceSemantic == "" || l.SourceSemantic != semantic[s.From] || l.ActualSemantic == "" ||
		l.ActualSemantic != semantic[s.Destination] || s.Destination != r.SettledFingerprint ||
		(l.Outcome != "matched" && l.Outcome != "mismatched" && l.Outcome != "activity_matched" && l.Outcome != "activity_mismatched") {
		return "unmeasured"
	}
	if CrossedNavigationBreak(t.Breaks, r.AcceptedAt.Add(-time.Nanosecond), *r.FinishedAt) {
		return "interrupted"
	}
	if l.ActualSemantic == l.TargetSemantic {
		return "reached"
	}
	return "not_at_target"
}

func (t ActionTimeline) targetNextAction(s, next Step, r execution.ActionReceipt, repeated bool) (string, string) {
	if next.Interruption != nil && next.Interruption.Kind != "" {
		return "interrupted", ""
	}
	n := t.Receipts[next.StepID]
	if n.AcceptedAt.IsZero() || !r.FinishedAt.Before(n.AcceptedAt) {
		return "unmeasured", ""
	}
	if CrossedNavigationBreak(t.Breaks, *r.FinishedAt, n.AcceptedAt) {
		return "interrupted", ""
	}
	input := sort.Search(len(t.InputStarts), func(i int) bool { return t.InputStarts[i].After(r.AcceptedAt) })
	if input < len(t.InputStarts) && t.InputStarts[input].Before(n.AcceptedAt) {
		return "interrupted", ""
	}
	if next.Number != s.Number+1 || s.Destination != next.From || !executedFrom(next, n) {
		return "unmeasured", ""
	}
	if next.Action.Recovery || next.Action.Backtrack || next.Action.SpecialKind != "" || next.Action.Type == "back" {
		return WorkOther, next.StepID
	}
	switch next.WorkEvidence {
	case WorkNewFrontier, WorkRepeated, WorkOther:
		return next.WorkEvidence, next.StepID
	}
	if c := s.CooldownReplay; c != nil && c.ResultStepID == next.StepID && c.TargetSemantic == s.ReplayLanding.TargetSemantic &&
		c.TargetActionID == s.ReplayLanding.TargetActionID && c.Outcome == "new_action_executed" {
		return WorkNewFrontier, next.StepID
	}
	if repeated {
		return WorkRepeated, next.StepID
	}
	return "unknown_history", next.StepID
}
