package runner

// The device acceptance compares exploration in five-minute intervals.
const terminalInactivityMillis = 5 * 60_000

// Continuity records confirmed ordinary actions and cold recoveries on the
// same Runner event clock. Line numbers refer to the original events.jsonl.
type Continuity struct {
	LastExhaustion            *ExhaustionEvidence `json:"lastExhaustion,omitempty"`
	Status                    string              `json:"status"`
	Reason                    string              `json:"reason"`
	LastAction                string              `json:"lastAction,omitempty"`
	LastActionLine            int                 `json:"lastActionLine,omitempty"`
	TerminalLine              int                 `json:"terminalLine"`
	TerminalActionGapMillis   *int64              `json:"terminalActionGapMillis,omitempty"`
	TrailingRelaunches        int                 `json:"trailingRelaunches"`
	MaxConsecutiveRelaunches  int                 `json:"maxConsecutiveRelaunches"`
	NoActionRelaunchIntervals int                 `json:"noActionRelaunchIntervals"`
	InterruptedWindows        int                 `json:"interruptedWindows"`
	TerminalPartialWindows    int                 `json:"terminalPartialWindows"`
	FirstLoopLine             int                 `json:"firstLoopLine,omitempty"`
	FrontierVerified          bool                `json:"frontierVerified,omitempty"`
}

// Links a stop back to the Runner's most recent candidate classification.
type ExhaustionEvidence struct {
	Line                int    `json:"line"`
	Scene               string `json:"scene"`
	KnownFrontier       bool   `json:"knownFrontier"`
	KnownFrontierScene  string `json:"knownFrontierScene,omitempty"`
	KnownFrontierAction string `json:"knownFrontierAction,omitempty"`
}

type continuityTracker struct {
	result                                             Continuity
	started, invalid, requested                        bool
	lastTime, lastActionTime, firstColdTime, windowEnd int64
}

func (c *continuityTracker) observe(e eventRecord, line int) {
	if e.State == "started" {
		if c.started {
			c.invalid = true
		}
		c.started = e.NavigationVersion >= 1 && e.WindowRecoveryVersion >= 1
	}
	if !c.started || c.result.TerminalLine != 0 {
		return
	}
	if e.Time <= 0 || e.Time < c.lastTime {
		c.invalid = true
	}
	c.lastTime = e.Time
	// The third completed cold launch exceeds the two-recovery budget.
	// Require a full observation window with no ordinary action as well.
	c.checkLoop(e.Time, line)
	switch e.State {
	case "scene_exhausted":
		if e.KnownFrontier != nil && e.Scene != "" {
			c.result.LastExhaustion = &ExhaustionEvidence{Line: line, Scene: e.Scene, KnownFrontier: *e.KnownFrontier, KnownFrontierScene: e.KnownFrontierScene, KnownFrontierAction: e.KnownFrontierAction}
		}
	case "node_tap", "node_long_click", "node_scroll", "node_input", "dfs_backtrack", "advanced_gesture", "coordinate_action", "fallback_back":
		c.result.LastAction, c.result.LastActionLine = e.State, line
		c.lastActionTime = e.Time
		c.result.TrailingRelaunches, c.firstColdTime = 0, 0
	case "relaunch_requested":
		if c.windowEnd > e.Time {
			c.result.InterruptedWindows++
		}
		c.windowEnd = 0
		c.requested = true
	case "relaunch_completed":
		if !c.requested {
			c.invalid = true
			return
		}
		c.requested = false
		if c.result.TrailingRelaunches > 0 {
			c.result.NoActionRelaunchIntervals++
		} else {
			c.firstColdTime = e.Time
		}
		c.result.TrailingRelaunches++
		c.result.MaxConsecutiveRelaunches = max(c.result.MaxConsecutiveRelaunches, c.result.TrailingRelaunches)
		c.windowEnd = e.Time + relaunchWindowMillis
		c.checkLoop(e.Time, line)
	}
}

func (c *continuityTracker) checkLoop(now int64, line int) {
	if c.result.FirstLoopLine == 0 && c.result.TrailingRelaunches >= 3 && now-c.firstColdTime >= relaunchWindowMillis {
		c.result.FirstLoopLine = line
	}
}

func (c *continuityTracker) finish(e eventRecord, line int) *Continuity {
	if !c.started || c.invalid || c.result.TerminalLine != 0 {
		return nil
	}
	r := &c.result
	r.TerminalLine = line
	if c.lastActionTime > 0 {
		gap := e.Time - c.lastActionTime
		r.TerminalActionGapMillis = &gap
	}
	if c.windowEnd > e.Time {
		r.TerminalPartialWindows++
	}
	r.FrontierVerified = e.State == "graph_exhausted" && e.FrontierVerified
	switch {
	case r.FirstLoopLine > 0:
		r.Status, r.Reason = "failed", "relaunch_loop_without_ordinary_action"
	case e.State == "exploration_stalled":
		r.Status, r.Reason = "failed", "exploration_stalled"
	case r.FrontierVerified:
		r.Status, r.Reason = "passed", "verified_frontier_exhausted"
	case e.State == "completed" && r.TerminalActionGapMillis != nil && *r.TerminalActionGapMillis >= terminalInactivityMillis:
		r.Status, r.Reason = "failed", "no_ordinary_action_in_final_five_minutes"
	case e.State == "completed" && r.LastActionLine > 0:
		r.Status, r.Reason = "passed", "no_relaunch_loop_or_terminal_action_plateau"
	default:
		r.Status, r.Reason = "not_tested", "insufficient_completed_exploration"
	}
	return r
}
