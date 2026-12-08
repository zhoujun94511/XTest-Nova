package execution

import "sort"

// NavigationSample is one target-owned action with observed endpoints.
type NavigationSample struct {
	From, To, FromActivity, ToActivity, FromSemantic, ToSemantic, ActionID string
	Back                                                                   bool
	KnownPathReplay                                                        *bool
}

type RouteYield struct {
	*ImmediateReturnCounts
	AllEntryOutcomes     *RouteEntryOutcomes `json:"allEntryOutcomes,omitempty"`
	From                 string              `json:"from"`
	To                   string              `json:"to"`
	Entries              int                 `json:"entries"`
	ObservedNextActions  int                 `json:"observedNextActions"`
	ImmediateReturns     int                 `json:"immediateReturns"`
	DistinctChildActions int                 `json:"distinctChildActions"`
	ImmediateReturnRate  *float64            `json:"immediateReturnRate,omitempty"`
}

// RouteEntryOutcomes partitions Entries using receipts and the recovery
// timeline. MeasuredReturnRate excludes entrances without an attributable
// next action or recovery landing.
type RouteEntryOutcomes struct {
	OrdinaryReturns    int      `json:"ordinaryReturns"`
	RecoveryReturns    int      `json:"recoveryReturns"`
	Continued          int      `json:"continued"`
	Unmeasured         int      `json:"unmeasured"`
	MeasuredReturnRate *float64 `json:"measuredReturnRate,omitempty"`
}

type NavigationQuality struct {
	SameActivityPages    *PageNavigationQuality `json:"sameActivityPages,omitempty"`
	DistinctChildActions int                    `json:"distinctChildActions"`
	ObservedNextActions  int                    `json:"observedNextActions"`
	ImmediateReturns     int                    `json:"immediateReturns"`
	ImmediateReturnRate  *float64               `json:"immediateReturnRate,omitempty"`
	Routes               []RouteYield           `json:"routes"`
}

// A page entry is a semantic change inside one Activity. Its next action
// contributes to the denominator only when observed in that same Activity.
type PageNavigationQuality struct {
	ImmediateReturnCounts
	Entries                    int      `json:"entries"`
	ObservedNextActions        int      `json:"observedNextActions"`
	ImmediateReturns           int      `json:"immediateReturns"`
	ImmediateReturnRate        *float64 `json:"immediateReturnRate,omitempty"`
	ReturnsAfterChildAction    int      `json:"returnsAfterChildAction"`
	ReturnsAfterNewChildAction int      `json:"returnsAfterNewChildAction"`
}

// KnownPathReplay describes the action leaving the child. Older action
// records may not identify how the scheduler selected it.
type ImmediateReturnCounts struct {
	ImmediateReplayReturns        int `json:"immediateReplayReturns"`
	ImmediateNonReplayReturns     int `json:"immediateNonReplayReturns"`
	ImmediateUnknownReplayReturns int `json:"immediateUnknownReplayReturns"`
}

func (c *ImmediateReturnCounts) note(replay *bool) {
	switch {
	case replay == nil:
		c.ImmediateUnknownReplayReturns++
	case *replay:
		c.ImmediateReplayReturns++
	default:
		c.ImmediateNonReplayReturns++
	}
}

type pageVisit struct {
	activity, origin, child string
	hadAction, hadNewAction bool
}

type routeHistory struct {
	RouteYield
	actions map[[2]string]bool
	returns ImmediateReturnCounts
}

type NavigationTracker struct {
	pages       *PageNavigationQuality
	visit       pageVisit
	pageActions map[[3]string]bool
	routes      map[[2]string]*routeHistory
	active      *routeHistory
	last        string
	first       bool
}

func (t *NavigationTracker) Break() {
	t.active, t.last, t.first = nil, "", false
	t.visit = pageVisit{}
}

func (t *NavigationTracker) Observe(s NavigationSample) {
	if s.From != t.last {
		t.Break()
	}
	if s.From == "" || s.To == "" || s.FromActivity == "" || s.ToActivity == "" {
		t.Break()
		return
	}
	t.observePages(s)
	if r := t.active; r != nil && r.To == s.FromActivity {
		returned := r.From == s.ToActivity
		if t.first {
			r.ObservedNextActions++
			if returned {
				r.ImmediateReturns++
				r.returns.note(s.KnownPathReplay)
			}
			t.first = false
		}
		if !returned && !s.Back && s.FromSemantic != "" && s.ActionID != "" {
			r.actions[[2]string{s.FromSemantic, s.ActionID}] = true
		}
	}
	if s.FromActivity != s.ToActivity {
		key := [2]string{s.FromActivity, s.ToActivity}
		if t.routes == nil {
			t.routes = make(map[[2]string]*routeHistory)
		}
		r := t.routes[key]
		if r == nil {
			r = &routeHistory{RouteYield: RouteYield{From: key[0], To: key[1]}, actions: make(map[[2]string]bool)}
			t.routes[key] = r
		}
		r.Entries++
		t.active, t.first = r, true
	}
	t.last = s.To
}

func (t *NavigationTracker) observePages(s NavigationSample) {
	if s.FromSemantic == "" || s.ToSemantic == "" {
		t.visit = pageVisit{}
		return
	}
	if t.pages == nil {
		t.pages = &PageNavigationQuality{}
		t.pageActions = make(map[[3]string]bool)
	}
	// Scope action novelty to its recorded identity on the semantic source page
	// for this run. A later visit can use the same action without new coverage.
	key := [3]string{s.FromActivity, s.FromSemantic, s.ActionID}
	newAction := s.ActionID != "" && !t.pageActions[key]
	if newAction {
		t.pageActions[key] = true
	}
	if s.FromActivity != s.ToActivity {
		t.visit = pageVisit{}
		return
	}
	p := t.pages
	v := &t.visit
	if v.activity == s.FromActivity && v.child == s.FromSemantic {
		returned := v.origin == s.ToSemantic
		if !v.hadAction {
			p.ObservedNextActions++
			if returned {
				p.ImmediateReturns++
				p.ImmediateReturnCounts.note(s.KnownPathReplay)
			}
		} else if returned {
			p.ReturnsAfterChildAction++
			if v.hadNewAction {
				p.ReturnsAfterNewChildAction++
			}
		}
		v.hadAction = true
		v.hadNewAction = v.hadNewAction || (newAction && !s.Back)
	} else {
		t.visit = pageVisit{}
	}
	if s.FromSemantic != s.ToSemantic {
		p.Entries++
		t.visit = pageVisit{activity: s.FromActivity, origin: s.FromSemantic, child: s.ToSemantic}
	}
}

func (t *NavigationTracker) Summary() *NavigationQuality {
	q := &NavigationQuality{Routes: []RouteYield{}}
	if t.pages != nil {
		p := *t.pages
		p.ImmediateReturnRate = returnRate(p.ImmediateReturns, p.ObservedNextActions)
		q.SameActivityPages = &p
	}
	for _, history := range t.routes {
		r := history.RouteYield
		counts := history.returns
		r.ImmediateReturnCounts = &counts
		r.DistinctChildActions = len(history.actions)
		r.ImmediateReturnRate = returnRate(r.ImmediateReturns, r.ObservedNextActions)
		q.ObservedNextActions += r.ObservedNextActions
		q.ImmediateReturns += r.ImmediateReturns
		q.DistinctChildActions += r.DistinctChildActions
		q.Routes = append(q.Routes, r)
	}
	q.ImmediateReturnRate = returnRate(q.ImmediateReturns, q.ObservedNextActions)
	sort.Slice(q.Routes, func(i, j int) bool {
		a, b := q.Routes[i], q.Routes[j]
		if a.From != b.From {
			return a.From < b.From
		}
		return a.To < b.To
	})
	return q
}

func returnRate(numerator, denominator int) *float64 {
	if denominator == 0 {
		return nil
	}
	rate := float64(numerator) / float64(denominator)
	return &rate
}
