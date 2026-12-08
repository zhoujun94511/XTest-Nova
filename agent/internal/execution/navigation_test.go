package execution

import (
	"encoding/json"
	"testing"
)

func TestSameActivitySemanticVisits(t *testing.T) {
	var tracker NavigationTracker
	replay, ordinary := true, false
	step := func(from, to, action string, replay *bool) {
		tracker.Observe(NavigationSample{From: from, To: to, FromActivity: "Main", ToActivity: "Main",
			FromSemantic: from[:1], ToSemantic: to[:1], ActionID: action, KnownPathReplay: replay})
	}
	for _, mode := range []*bool{&replay, &ordinary, nil} {
		tracker.Break()
		step("A1", "B1", "open", nil)
		step("B1", "A2", "close", mode) // source layout has changed, semantic page is the same
	}
	for i := 0; i < 2; i++ {
		tracker.Break()
		step("A1", "B1", "open", nil)
		step("B1", "B2", "edit", &ordinary)
		step("B2", "A1", "close", &ordinary)
	}
	tracker.Break()
	step("A1", "B1", "open", nil)
	step("B2", "A1", "close", nil) // raw endpoint discontinuity
	tracker.Break()
	step("A1", "B1", "open", nil)
	tracker.Observe(NavigationSample{From: "B1", To: "C1", FromActivity: "Main", ToActivity: "Other", FromSemantic: "B", ToSemantic: "C"})
	p := tracker.Summary().SameActivityPages
	if p.Entries != 13 || p.ObservedNextActions != 5 || p.ImmediateReturns != 3 || *p.ImmediateReturnRate != .6 ||
		p.ImmediateReplayReturns != 1 || p.ImmediateNonReplayReturns != 1 || p.ImmediateUnknownReplayReturns != 1 ||
		p.ReturnsAfterChildAction != 2 || p.ReturnsAfterNewChildAction != 1 {
		t.Fatalf("semantic visits %+v", p)
	}
}

func TestRouteYieldUsesContinuousSettledActions(t *testing.T) {
	var tracker NavigationTracker
	step := func(from, to, action string) {
		tracker.Observe(NavigationSample{From: from, To: to, FromActivity: from[:1], ToActivity: to[:1], FromSemantic: from, ActionID: action})
	}
	step("A1", "B1", "enter")
	step("B1", "A2", "unlabelled") // same source Activity, different UI
	step("A2", "B1", "enter")
	step("B1", "B1", "expand")
	step("B1", "B1", "expand")
	step("B1", "A1", "unlabelled")
	step("A1", "B1", "enter")
	tracker.Break() // a recovery between actions invalidates their adjacency
	step("B1", "A1", "unlabelled")
	step("A1", "B1", "enter")
	step("B2", "A1", "unlabelled") // unknown change between raw observations
	q := tracker.Summary()
	r := q.Routes[0]
	if r.From != "A" || r.To != "B" || r.Entries != 4 || r.ObservedNextActions != 2 || r.ImmediateReturns != 1 ||
		r.DistinctChildActions != 1 || r.ImmediateReturnRate == nil || *r.ImmediateReturnRate != .5 ||
		r.ImmediateUnknownReplayReturns != 1 || r.ImmediateReplayReturns != 0 {
		t.Fatalf("route metrics = %+v", r)
	}
}

func TestRouteReturnCountsUseTheChildActionAndPreserveOldReports(t *testing.T) {
	var tracker NavigationTracker
	replay, ordinary := true, false
	for _, leaving := range []*bool{&ordinary, &replay, &replay, nil} {
		tracker.Break()
		tracker.Observe(NavigationSample{From: "a", To: "b", FromActivity: "A", ToActivity: "B", KnownPathReplay: &ordinary})
		tracker.Observe(NavigationSample{From: "b", To: "a", FromActivity: "B", ToActivity: "A", KnownPathReplay: leaving})
	}
	route := tracker.Summary().Routes[0]
	if route.ImmediateReturns != 4 || route.ImmediateReplayReturns != 2 || route.ImmediateNonReplayReturns != 1 || route.ImmediateUnknownReplayReturns != 1 {
		t.Fatalf("return decisions=%+v, returns=%d", route.ImmediateReturnCounts, route.ImmediateReturns)
	}
	var historical RouteYield
	if err := json.Unmarshal([]byte(`{"entries":2,"immediateReturns":1}`), &historical); err != nil || historical.ImmediateReturnCounts != nil {
		t.Fatalf("older route report acquired replay evidence: %+v, %v", historical, err)
	}
}
