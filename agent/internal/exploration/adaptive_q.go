package exploration

import "math"

const (
	qRewardNewActivity        = 10.0
	qRewardNewStructuralState = 6.0
	qRewardLocalProgress      = 3.0
	qPenaltyIneffective       = -2.5
	qPenaltyEscapeOrPingPong  = -5.0

	defaultQAlpha      = 0.35
	defaultQGamma      = 0.50
	defaultQUCBC       = 1.80
	maxQTableEntries   = 4096
)

// TransitionOutcome captures objective, app-agnostic feedback observed after
// dispatching an exploration action.
type TransitionOutcome struct {
	NewActivity        bool
	NewStructuralState bool
	LocalProgress      bool // semantic/layout change or visual pixel diff
	ImmediateReturn    bool // ping-pong back to previous state
	ExternalEscape     bool // left the target package
}

func (o TransitionOutcome) reward() float64 {
	switch {
	case o.ExternalEscape:
		return qPenaltyEscapeOrPingPong
	case o.NewActivity:
		return qRewardNewActivity
	case o.NewStructuralState:
		return qRewardNewStructuralState
	case o.ImmediateReturn:
		return qPenaltyEscapeOrPingPong
	case o.LocalProgress:
		return qRewardLocalProgress
	default:
		return qPenaltyIneffective
	}
}

type qEntry struct {
	value  float64
	visits int
}

// adaptiveQTable implements a lightweight Fastbot2/UCB1-inspired value table
// over (structuralState, structuralActionKey) pairs. Controls that yield new
// activities, new structural screens, or visual progress gain weight; controls
// that do nothing, ping-pong, or escape the app decay automatically.
type adaptiveQTable struct {
	entries     map[[2]string]*qEntry
	stateVisits map[string]int
	seenStruct  map[string]bool
	alpha       float64
	gamma       float64
	ucbC        float64
}

func newAdaptiveQTable() *adaptiveQTable {
	return &adaptiveQTable{
		entries:     make(map[[2]string]*qEntry),
		stateVisits: make(map[string]int),
		seenStruct:  make(map[string]bool),
		alpha:       defaultQAlpha,
		gamma:       defaultQGamma,
		ucbC:        defaultQUCBC,
	}
}

func (t *adaptiveQTable) observeState(structState string) (isNew bool) {
	if t == nil || structState == "" {
		return false
	}
	if t.seenStruct == nil {
		t.seenStruct = make(map[string]bool)
	}
	if !t.seenStruct[structState] {
		if len(t.seenStruct) >= maxQTableEntries {
			for k := range t.seenStruct {
				delete(t.seenStruct, k)
				delete(t.stateVisits, k)
				break
			}
		}
		t.seenStruct[structState] = true
		return true
	}
	return false
}

func (t *adaptiveQTable) maxStateQ(structState string) float64 {
	if t == nil || structState == "" || len(t.entries) == 0 {
		return 0
	}
	best := 0.0
	hasAny := false
	for key, entry := range t.entries {
		if key[0] != structState {
			continue
		}
		if !hasAny || entry.value > best {
			best = entry.value
			hasAny = true
		}
	}
	if !hasAny {
		return 0
	}
	return best
}

// observeTransition applies a Q-Learning update for (fromStruct, actionKey) -> toStruct.
func (t *adaptiveQTable) observeTransition(fromStruct, actionKey, toStruct string, outcome TransitionOutcome) float64 {
	if t == nil || fromStruct == "" || actionKey == "" {
		return 0
	}
	if t.entries == nil {
		t.entries = make(map[[2]string]*qEntry)
	}
	if t.stateVisits == nil {
		t.stateVisits = make(map[string]int)
	}
	alpha := t.alpha
	if alpha <= 0 {
		alpha = defaultQAlpha
	}
	gamma := t.gamma
	if gamma <= 0 {
		gamma = defaultQGamma
	}
	reward := outcome.reward()
	nextMax := 0.0
	if !outcome.ExternalEscape && toStruct != "" {
		nextMax = t.maxStateQ(toStruct)
	}
	key := [2]string{fromStruct, actionKey}
	entry := t.entries[key]
	if entry == nil {
		if len(t.entries) >= maxQTableEntries {
			// Evict one existing entry to keep memory bounded during multi-day runs.
			for k := range t.entries {
				delete(t.entries, k)
				break
			}
		}
		entry = &qEntry{}
		t.entries[key] = entry
	}
	entry.visits++
	entry.value += alpha * (reward + gamma*nextMax - entry.value)
	t.stateVisits[fromStruct]++
	return reward
}

// multiplier converts the UCB1-augmented Q-value into a bounded positive weight
// factor for the weighted action scheduler.
func (t *adaptiveQTable) multiplier(structState, actionKey string) float64 {
	if t == nil || structState == "" || actionKey == "" {
		return 1.0
	}
	totalVisits := t.stateVisits[structState]
	if totalVisits == 0 {
		return 1.0
	}
	ucbC := t.ucbC
	if ucbC <= 0 {
		ucbC = defaultQUCBC
	}
	entry := t.entries[[2]string{structState, actionKey}]
	qVal := 0.0
	visits := 0
	if entry != nil {
		qVal = entry.value
		visits = entry.visits
	}
	bonus := ucbC * math.Sqrt(math.Log(float64(totalVisits)+1.0)/float64(visits+1))
	score := (qVal + bonus) / 6.0
	if score > 2.0 {
		score = 2.0
	} else if score < -2.0 {
		score = -2.0
	}
	return math.Exp(score)
}
