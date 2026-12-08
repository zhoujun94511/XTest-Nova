package evaluation

import "github.com/zhoujun94511/xtest-nova/agent/internal/exploration"

// ReplayHops partitions into the four landing outcomes. ReachedTarget partitions
// into ObservedNextActions, NextInterrupted and NextUnmeasured. All observed
// actions have a known identity; some legacy actions lack novelty evidence.
type ReplayTargetWorkCounts struct {
	ReplayWorkOutcomes
	ByPrediction map[string]*ReplayPredictionWork `json:"byPrediction,omitempty"`
}

type ReplayPredictionWork struct {
	ReplayWorkOutcomes
	HopMatched    int                       `json:"hopMatched"`
	HopMismatched int                       `json:"hopMismatched"`
	HopUnmeasured int                       `json:"hopUnmeasured"`
	Continuation  *ParentContinuationCounts `json:"continuation,omitempty"`
}

// Steps is the number of linked dispatches and partitions into the following
// four counters. An internal navigation hop can precede one exact goal action.
type ParentContinuationCounts struct {
	Steps               int `json:"steps"`
	RouteHops           int `json:"routeHops"`
	ExactNewActions     int `json:"exactNewActions"`
	RelocatedNewActions int `json:"relocatedNewActions"`
	UnverifiedSteps     int `json:"unverifiedSteps"`
}

type ReplayWorkOutcomes struct {
	ReplayHops                  int      `json:"replayHops"`
	ReachedTarget               int      `json:"reachedTarget"`
	NotAtTarget                 int      `json:"notAtTarget"`
	LandingInterrupted          int      `json:"landingInterrupted"`
	LandingUnmeasured           int      `json:"landingUnmeasured"`
	ObservedNextActions         int      `json:"observedNextActions"`
	PlannedAction               int      `json:"plannedAction"`
	PlannedNewAction            int      `json:"plannedNewAction"`
	PlannedRepeatedAction       int      `json:"plannedRepeatedAction"`
	PlannedUnknownHistory       int      `json:"plannedUnknownHistory"`
	OtherNewAction              int      `json:"otherNewAction"`
	RepeatedAction              int      `json:"repeatedAction"`
	OtherAction                 int      `json:"otherAction"`
	UnknownActionHistory        int      `json:"unknownActionHistory"`
	NextInterrupted             int      `json:"nextInterrupted"`
	NextUnmeasured              int      `json:"nextUnmeasured"`
	PlannedActionRate           *float64 `json:"plannedActionRate"`
	PlannedOrOtherNewActionRate *float64 `json:"plannedOrOtherNewActionRate"`
	NewActionRate               *float64 `json:"newActionRate"`
}

func (c *ReplayWorkOutcomes) observe(work exploration.ReplayTargetWork) {
	c.ReplayHops++
	switch work.Landing {
	case "reached":
		c.ReachedTarget++
	case "not_at_target":
		c.NotAtTarget++
		return
	case "interrupted":
		c.LandingInterrupted++
		return
	default:
		c.LandingUnmeasured++
		return
	}
	switch work.NextAction {
	case "planned":
		c.PlannedAction++
		switch work.WorkEvidence {
		case exploration.WorkNewFrontier:
			c.PlannedNewAction++
		case exploration.WorkRepeated:
			c.PlannedRepeatedAction++
		default:
			c.PlannedUnknownHistory++
		}
	case exploration.WorkNewFrontier:
		c.OtherNewAction++
	case exploration.WorkRepeated:
		c.RepeatedAction++
	case exploration.WorkOther:
		c.OtherAction++
	case "unknown_history":
		c.UnknownActionHistory++
	case "interrupted":
		c.NextInterrupted++
		return
	default:
		c.NextUnmeasured++
		return
	}
	c.ObservedNextActions++
}

func (c *ReplayWorkOutcomes) rates() {
	if c.ObservedNextActions == 0 {
		return
	}
	n := float64(c.ObservedNextActions)
	planned := float64(c.PlannedAction) / n
	c.PlannedActionRate = &planned
	if c.UnknownActionHistory == 0 {
		useful := float64(c.PlannedAction+c.OtherNewAction) / n
		c.PlannedOrOtherNewActionRate = &useful
		if c.PlannedUnknownHistory == 0 {
			newRate := float64(c.PlannedNewAction+c.OtherNewAction) / n
			c.NewActionRate = &newRate
		}
	}
}

// Group each hop by the precision the planner claimed before dispatch. A
// matched first hop and the final target arrival can be different outcomes.
func (c *ReplayTargetWorkCounts) observePrediction(steps []exploration.Step, i int, timeline exploration.ActionTimeline, activities, semantics map[string]string, work exploration.ReplayTargetWork) {
	step := steps[i]
	landing := step.ReplayLanding
	key := "unknown"
	if landing != nil {
		switch {
		case landing.ExpectedSemantic != "" && landing.ExpectedActivity == "":
			key = "semantic"
		case landing.ExpectedSemantic == "" && landing.ExpectedActivity != "" &&
			landing.ParentRoute != nil && landing.ParentRoute.PredictionBasis == "parent_activity_only" &&
			landing.ParentRoute.ParentActivity == landing.ExpectedActivity:
			key = "parent_activity"
		}
	}
	if c.ByPrediction == nil {
		c.ByPrediction = make(map[string]*ReplayPredictionWork)
	}
	group := c.ByPrediction[key]
	if group == nil {
		group = &ReplayPredictionWork{}
		c.ByPrediction[key] = group
	}
	group.observe(work)
	// The timeline has already checked source, destination, receipt and
	// recovery boundaries before producing either of these settled outcomes.
	if work.Landing != "reached" && work.Landing != "not_at_target" {
		group.HopUnmeasured++
		return
	}
	switch key {
	case "semantic":
		switch {
		case landing.Outcome == "matched" && landing.ExpectedSemantic == landing.ActualSemantic:
			group.HopMatched++
		case landing.Outcome == "mismatched" && landing.ExpectedSemantic != landing.ActualSemantic:
			group.HopMismatched++
		default:
			group.HopUnmeasured++
		}
	case "parent_activity":
		actualActivity := activities[step.Destination]
		switch {
		case actualActivity == "" || actualActivity != landing.ActualActivity:
			group.HopUnmeasured++
		case landing.Outcome == "activity_matched" && actualActivity == landing.ExpectedActivity:
			group.HopMatched++
			group.observeContinuations(steps[i:], timeline, activities, semantics)
		case landing.Outcome == "activity_mismatched" && actualActivity != landing.ExpectedActivity:
			group.HopMismatched++
		default:
			group.HopUnmeasured++
		}
	default:
		group.HopUnmeasured++
	}
}

func (g *ReplayPredictionWork) observeContinuations(steps []exploration.Step, timeline exploration.ActionTimeline, activities, semantics map[string]string) {
	origin := steps[0]
	goal := origin.ReplayLanding
	for i := 1; i < len(steps) && i <= 2; i++ {
		prev, next := steps[i-1], steps[i]
		c := next.ParentContinuation
		if c == nil || c.ReplayStepID != origin.StepID {
			return
		}
		if g.Continuation == nil {
			g.Continuation = &ParentContinuationCounts{}
		}
		counts := g.Continuation
		counts.Steps++
		r := timeline.Receipts[next.StepID]
		parent := timeline.Receipts[prev.StepID]
		page := semantics[next.From]
		if page == "" || activities[next.From] != goal.ExpectedActivity || c.TargetSemantic != goal.TargetSemantic ||
			c.TargetActionID != goal.TargetActionID || c.ActionID == "" || c.ActionID != next.Action.ID ||
			next.KnownPathReplay == nil || next.Action.Backtrack || next.Action.Type == "back" || r.PolicyRisk != "clean" ||
			!ordinaryRouteReceipt(next, r) || !ordinaryRouteReceipt(prev, parent) ||
			!adjacentSettledSteps(prev, next, timeline.Receipts, timeline.Breaks, timeline.InputStarts) ||
			len(routeTimeWindow(timeline.InputStarts, parent.AcceptedAt, *r.FinishedAt)) != 2 {
			counts.UnverifiedSteps++
			return
		}
		if c.Kind == "route_hop" {
			l := next.ReplayLanding
			if i != 1 || page == goal.TargetSemantic || !*next.KnownPathReplay || l == nil ||
				l.SourceSemantic != page || l.ExpectedSemantic != goal.TargetSemantic || l.TargetSemantic != goal.TargetSemantic ||
				l.TargetActionID != goal.TargetActionID {
				counts.UnverifiedSteps++
				return
			}
			counts.RouteHops++
			if l.Outcome != "matched" || l.ActualSemantic != goal.TargetSemantic || semantics[next.Destination] != goal.TargetSemantic {
				return
			}
			continue
		}
		fresh := next.WorkEvidence == exploration.WorkNewFrontier && !*next.KnownPathReplay && next.ReplayLanding == nil
		switch {
		case fresh && c.Kind == "exact_goal" && page == goal.TargetSemantic && next.Action.ID == goal.TargetActionID:
			counts.ExactNewActions++
		case fresh && c.Kind == "relocated_goal" && i == 1 && page != goal.TargetSemantic:
			counts.RelocatedNewActions++
		default:
			counts.UnverifiedSteps++
		}
		return
	}
}
