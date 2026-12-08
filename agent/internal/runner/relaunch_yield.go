package runner

import "github.com/zhoujun94511/xtest-nova/agent/internal/execution"

const relaunchWindowMillis = 30_000

type runnerRelaunchYield struct {
	started                       bool
	requestedAt, deadline         int64
	baselineStates, baselineEdges int
	total                         execution.RelaunchYield
}

// The event at the deadline is outside the half-open window. Snapshot the
// coverage counts before admitting that event, just as the live Go engine does.
func (r *runnerRelaunchYield) observe(event eventRecord, states, edges int) {
	if event.Time <= 0 {
		return
	}
	if r.deadline != 0 && event.Time >= r.deadline {
		r.total.AddWindow(states-r.baselineStates, edges-r.baselineEdges)
		r.deadline = 0
	}
	switch event.State {
	case "started":
		r.started = true
	case "relaunch_requested":
		r.requestedAt, r.deadline = event.Time, 0
	case "relaunch_completed":
		if r.requestedAt != 0 && event.Time >= r.requestedAt {
			r.deadline = event.Time + relaunchWindowMillis
			r.baselineStates, r.baselineEdges = states, edges
		}
		r.requestedAt = 0
	}
}
