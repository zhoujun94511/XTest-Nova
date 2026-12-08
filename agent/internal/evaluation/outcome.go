package evaluation

import (
	"strings"

	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

// RunOutcome keeps the producer's terminal reason independent of target
// diagnostics, which may arrive after an otherwise successful session.
type RunOutcome struct {
	Session       string `json:"session"`
	SessionReason string `json:"sessionReason,omitempty"`
	SessionDetail string `json:"sessionDetail,omitempty"`
	Target        string `json:"target"`
	Engine        string `json:"engine"`
}

// Go's State.Error historically carries both stop explanations and persistence
// failures appended during finalization. Preserve both when they occur together.
func goStopMessage(reason, message string) (detail, engineError string) {
	switch reason {
	case "policy_required", "frontier_exhausted", "target_window_unavailable", "unstable_capture_limit":
		if strings.HasPrefix(message, "persist exploration: ") {
			return "", message
		}
		if i := strings.Index(message, "; persist exploration: "); i >= 0 {
			return message[:i], message[i+2:]
		}
		return message, ""
	}
	return "", message
}

func (r *RunReport) normalizeLegacyGoStop() {
	if r.Outcome != nil || r.Engine != "nova" || r.RunnerQuality != nil || r.Error == "" {
		return
	}
	detail, engineError := goStopMessage(r.StopReason, r.Error)
	if detail != "" {
		r.Error = engineError
		if r.StartedAt != nil && r.EndedAt != nil {
			r.Completed = engineError == "" && goExplorationFinished(r.StopReason)
		}
	}
}

func (r *RunReport) setOutcome(active bool, reason string, engineError bool, diagnostics *runner.IncidentSummary) {
	o := &RunOutcome{Session: "unknown", Target: "unknown", Engine: "unknown", SessionReason: reason}
	switch {
	case active:
		o.Session = "active"
	case r.Completed:
		o.Session = "completed"
	case reason != "" || engineError:
		o.Session = "ended_early"
	}
	if engineError {
		o.Engine = "execution_error"
	} else if reason != "" || active {
		o.Engine = "no_error_observed"
	}
	if diagnostics != nil {
		switch {
		case diagnostics.HasIncidents():
			o.Target = "incident_observed"
		case diagnostics.Available:
			o.Target = "none_observed"
		}
	}
	r.Outcome = o
	r.Verdict = Judge(r.Completed, r.Error, false, RunCheckpoints(*r))
	switch {
	case o.Target == "incident_observed" && engineError:
		r.Verdict = Verdict{Status: VerdictFailed, Reason: "target application incident observed and execution engine reported an error"}
	case o.Target == "incident_observed":
		r.Verdict = Verdict{Status: VerdictFailed, Reason: "target application incident observed"}
	case engineError:
		r.Verdict = Verdict{Status: VerdictNotTested, Reason: "execution engine reported an error"}
	}
}

func (r RunReport) executionFailed() bool {
	if r.Outcome != nil {
		return r.Outcome.Engine == "execution_error"
	}
	// Historical Go reports always set crashed from the target's diagnostics.
	knownTarget := r.GoQuality != nil && r.Incidents != nil && r.Incidents.HasIncidents()
	return r.Error != "" || (r.Crashed && !knownTarget)
}
