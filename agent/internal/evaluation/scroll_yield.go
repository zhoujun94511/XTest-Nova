package evaluation

import (
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

type ScrollYield struct {
	Recorded int                        `json:"recorded"`
	ByRole   map[string]*ScrollOutcomes `json:"byRole"`
}

// Each change counter has its own measured denominator. Missing observations
// in old archives remain distinguishable from measured zero change.
type ScrollOutcomes struct {
	Attempts                 int `json:"attempts"`
	Interrupted              int `json:"interrupted"`
	RawMeasured              int `json:"rawMeasured"`
	RawChanged               int `json:"rawChanged"`
	SemanticMeasured         int `json:"semanticMeasured"`
	SemanticChanged          int `json:"semanticChanged"`
	CandidatesMeasured       int `json:"candidatesMeasured"`
	ExposedCandidates        int `json:"exposedCandidates"`
	SwipesExposingCandidates int `json:"swipesExposingCandidates"`
	RangeValueMeasured       int `json:"rangeValueMeasured"`
	RangeValueChanged        int `json:"rangeValueChanged"`
}

func (y *ScrollYield) observe(step exploration.Step, r execution.ActionReceipt, semantic map[string]string, breaks []time.Time) {
	role := exploration.ScrollRoleFromClass(step.Action.Class)
	e := step.ScrollEvidence
	if e != nil {
		switch e.Role {
		case exploration.ScrollRoleContainer, exploration.ScrollRoleRange, exploration.ScrollRoleUnknown:
			role = e.Role
		}
	}
	if y.ByRole == nil {
		y.ByRole = make(map[string]*ScrollOutcomes)
	}
	if y.ByRole[role] == nil {
		y.ByRole[role] = &ScrollOutcomes{}
	}
	c := y.ByRole[role]
	y.Recorded++
	c.Attempts++
	if step.Interruption != nil || r.InterruptedBy != "" {
		c.Interrupted++
		return
	}
	if step.StepID == "" || step.StepID != r.StepID || step.ObservationID == "" || r.Status != execution.ReceiptExecuted || r.ObservationID != step.ObservationID ||
		r.AcceptedAt.IsZero() || r.FinishedAt == nil || r.FinishedAt.Before(r.AcceptedAt) || step.From == "" || r.SourceFingerprint != step.From {
		return
	}
	if crossedBreak(breaks, r.AcceptedAt.Add(-time.Nanosecond), *r.FinishedAt) {
		c.Interrupted++
		return
	}
	if step.Destination == "" || r.SettledFingerprint != step.Destination {
		return
	}
	c.RawMeasured++
	if step.From != step.Destination {
		c.RawChanged++
	}
	from, to := semantic[step.From], semantic[step.Destination]
	if from != "" && to != "" {
		c.SemanticMeasured++
		if from != to {
			c.SemanticChanged++
		}
	}
	if e == nil {
		return
	}
	if n := e.NewlyVisibleCandidates; n != nil && *n >= 0 {
		c.CandidatesMeasured++
		c.ExposedCandidates += *n
		if *n > 0 {
			c.SwipesExposingCandidates++
		}
	}
	if role == exploration.ScrollRoleRange && e.ValueChanged != nil {
		c.RangeValueMeasured++
		if *e.ValueChanged {
			c.RangeValueChanged++
		}
	}
}
