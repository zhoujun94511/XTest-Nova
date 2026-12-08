package evaluation

import (
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

func TestLongPressCountsRespectReceiptAndUnknownLegacyHistory(t *testing.T) {
	from := time.Unix(10, 0)
	end := from.Add(time.Second)
	s := exploration.Step{StepID: "action", ObservationID: "observed", From: "page", Destination: "menu"}
	r := execution.ActionReceipt{StepID: s.StepID, ObservationID: s.ObservationID, SourceFingerprint: s.From,
		SettledFingerprint: s.Destination, AcceptedAt: from, FinishedAt: &end, Status: execution.ReceiptExecuted}
	semantic := map[string]string{"page": "list", "menu": "menu"}
	c := LongPressCounts{}
	s.WorkEvidence = exploration.WorkNewFrontier
	c.observe(s, r, semantic, nil)
	s.LongPressAttempt = exploration.LongPressFirst
	c.observe(s, r, semantic, nil)
	s.LongPressAttempt = exploration.LongPressResample
	c.observe(s, r, semantic, nil)
	c.observe(s, r, semantic, []time.Time{end})
	semantic["menu"] = "list"
	c.observe(s, r, semantic, nil)
	r.Status = execution.ReceiptRejected
	c.observe(s, r, semantic, nil)
	if c != (LongPressCounts{First: 1, Resamples: 3, UnknownHistory: 2, ResamplesChangedPage: 1, ResamplesUnmeasured: 1, ResamplesStayedOnPage: 1}) {
		t.Fatalf("counts=%+v", c)
	}
}
