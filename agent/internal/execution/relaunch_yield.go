package execution

// RelaunchYield counts discoveries during complete 30-second windows following
// a verified cold start. Repeated observations of the same semantic state or
// directed transition contribute only on their first appearance in the run.
type RelaunchYield struct {
	FullWindows      int `json:"fullWindows"`
	NewStates        int `json:"newStates"`
	NewTransitions   int `json:"newTransitions"`
	ZeroYieldWindows int `json:"zeroYieldWindows"`
}

func (y *RelaunchYield) AddWindow(states, edges int) {
	y.FullWindows++
	y.NewStates += states
	y.NewTransitions += edges
	if states == 0 && edges == 0 {
		y.ZeroYieldWindows++
	}
}
