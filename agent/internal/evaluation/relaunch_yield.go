package evaluation

import (
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

type RelaunchYield = execution.RelaunchYield

func completedRelaunchYield(events []exploration.RelaunchEvent) *RelaunchYield {
	if events == nil {
		return nil
	}
	y := &RelaunchYield{}
	for _, e := range events {
		if !e.ColdLaunch() || e.Status != "observed" || e.ConfirmedAt == nil || e.ObservationMillis != 30000 {
			continue
		}
		y.AddWindow(e.NewSemanticStates, e.NewSemanticEdges)
	}
	return y
}

func crossedBreak(times []time.Time, from, to time.Time) bool {
	return exploration.CrossedNavigationBreak(times, from, to)
}
