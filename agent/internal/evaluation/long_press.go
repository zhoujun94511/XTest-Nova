package evaluation

import (
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

type LongPressCounts struct {
	First                 int `json:"first"`
	FingerprintOnly       int `json:"fingerprintOnly"`
	Resamples             int `json:"resamples"`
	UnknownHistory        int `json:"unknownHistory"`
	ResamplesChangedPage  int `json:"resamplesChangedPage"`
	ResamplesStayedOnPage int `json:"resamplesStayedOnPage"`
	ResamplesUnmeasured   int `json:"resamplesUnmeasured"`
}

func (c *LongPressCounts) observe(s exploration.Step, r execution.ActionReceipt, semantic map[string]string, breaks []time.Time) {
	if s.StepID == "" || s.From == "" || s.ObservationID == "" || s.ObservationID != r.ObservationID || r.SourceFingerprint != s.From || r.Status != execution.ReceiptExecuted {
		c.UnknownHistory++
		return
	}
	switch s.LongPressAttempt {
	case exploration.LongPressFirst:
		c.First++
	case exploration.LongPressFingerprint:
		c.FingerprintOnly++
	case exploration.LongPressResample:
		c.Resamples++
		from, to := semantic[s.From], semantic[s.Destination]
		if s.Interruption != nil || s.Destination != r.SettledFingerprint || from == "" || to == "" || r.AcceptedAt.IsZero() ||
			r.FinishedAt == nil || r.FinishedAt.Before(r.AcceptedAt) || crossedBreak(breaks, r.AcceptedAt.Add(-time.Nanosecond), *r.FinishedAt) {
			c.ResamplesUnmeasured++
		} else if from == to {
			c.ResamplesStayedOnPage++
		} else {
			c.ResamplesChangedPage++
		}
	default:
		c.UnknownHistory++
	}
}
