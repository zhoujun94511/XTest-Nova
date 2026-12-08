package evaluation

import "time"

// HealthTotals contains cumulative counters relative to the start of one session.
// HTTP503 is the count of explicitly observed HTTP 503 responses.
type HealthTotals struct {
	Attempts   *int64 `json:"attempts,omitempty"`
	Successes  *int64 `json:"successes,omitempty"`
	Fallbacks  *int64 `json:"fallbacks,omitempty"`
	EmptyTrees *int64 `json:"emptyTrees,omitempty"`
	HTTP503    *int64 `json:"http503,omitempty"`
	Steps      *int64 `json:"steps,omitempty"`
	States     *int64 `json:"states,omitempty"`
	Recoveries *int64 `json:"recoveries,omitempty"`
}

type HealthSample struct {
	Timestamp time.Time `json:"timestamp"`
	HealthTotals
}

type HealthPlateau struct {
	Start              time.Time `json:"start"`
	End                time.Time `json:"end"`
	DurationMillis     int64     `json:"durationMillis"`
	SuccessfulCaptures int64     `json:"successfulCaptures"`
	Recoveries         *int64    `json:"recoveries,omitempty"`
}

type HealthMetrics struct {
	Totals                     HealthTotals   `json:"totals"`
	SuccessRate                *float64       `json:"successRate,omitempty"`
	FallbacksPerSuccess        *float64       `json:"fallbacksPerSuccess,omitempty"`
	LongestStepPlateau         *HealthPlateau `json:"longestStepPlateau,omitempty"`
	LongestStatePlateau        *HealthPlateau `json:"longestStatePlateau,omitempty"`
	LongestStepAndStatePlateau *HealthPlateau `json:"longestStepAndStatePlateau,omitempty"`
}

// EvaluateHealth takes samples in acquisition order and optional independent final
// counters. The maximum gap is the longest interval the caller considers observed.
// Each interval in a plateau must contain at least one successful capture.
func EvaluateHealth(samples []HealthSample, final HealthTotals, maxSampleGap time.Duration) HealthMetrics {
	var history healthCounterHistory
	var steps, states, both plateauWindow
	for i, current := range samples {
		reset := history.observe(current.HealthTotals)
		if i == 0 {
			continue
		}
		previous := samples[i-1]
		interval := current.Timestamp.Sub(previous.Timestamp)
		valid := !reset && !previous.Timestamp.IsZero() && !current.Timestamp.IsZero() && interval > 0 && interval <= maxSampleGap
		successes, capturesKnown := healthDelta(previous.Successes, current.Successes)
		valid = valid && capturesKnown && successes > 0
		if attempts, known := healthDelta(previous.Attempts, current.Attempts); known && attempts < successes {
			valid = false
		}
		stepDelta, stepsKnown := healthDelta(previous.Steps, current.Steps)
		stateDelta, statesKnown := healthDelta(previous.States, current.States)
		stepPlateau := valid && stepsKnown && stepDelta == 0
		statePlateau := valid && statesKnown && stateDelta == 0
		steps.record(stepPlateau, previous, current, successes)
		states.record(statePlateau, previous, current, successes)
		both.record(stepPlateau && statePlateau, previous, current, successes)
	}
	history.observe(final)
	for index, field := range final.counters() {
		if history.invalid[index] {
			*field = nil
		}
	}
	return HealthMetrics{
		Totals:              final,
		SuccessRate:         healthRatio(final.Successes, final.Attempts),
		FallbacksPerSuccess: healthRatio(final.Fallbacks, final.Successes),
		LongestStepPlateau:  steps.longest, LongestStatePlateau: states.longest, LongestStepAndStatePlateau: both.longest,
	}
}

func healthRatio(part, total *int64) *float64 {
	if part == nil || total == nil || *total <= 0 || *part > *total {
		return nil
	}
	ratio := float64(*part) / float64(*total)
	return &ratio
}

func healthDelta(first, last *int64) (int64, bool) {
	if first == nil || last == nil || *first < 0 || *last < *first {
		return 0, false
	}
	return *last - *first, true
}

func (c *HealthTotals) counters() [8]**int64 {
	return [8]**int64{&c.Attempts, &c.Successes, &c.Fallbacks, &c.EmptyTrees, &c.HTTP503, &c.Steps, &c.States, &c.Recoveries}
}

type healthCounterHistory struct {
	last    [8]*int64
	invalid [8]bool
}

// A decrease splits the timeline even when some intermediate readings were missing.
func (h *healthCounterHistory) observe(counters HealthTotals) (reset bool) {
	for index, field := range counters.counters() {
		value := *field
		if value == nil {
			continue
		}
		if *value < 0 || (h.last[index] != nil && *value < *h.last[index]) {
			h.invalid[index] = true
			reset = true
		}
		h.last[index] = value
	}
	return reset
}

type plateauWindow struct {
	active          *HealthPlateau
	longest         *HealthPlateau
	startRecoveries *int64
}

func (p *plateauWindow) record(matches bool, previous, current HealthSample, successes int64) {
	if !matches {
		p.active = nil
		return
	}
	if p.active == nil {
		p.active = &HealthPlateau{Start: previous.Timestamp.UTC()}
		p.startRecoveries = previous.Recoveries
	}
	value := p.active
	value.End = current.Timestamp.UTC()
	value.DurationMillis = value.End.Sub(value.Start).Milliseconds()
	value.SuccessfulCaptures += successes
	value.Recoveries = nil
	if delta, known := healthDelta(p.startRecoveries, current.Recoveries); known {
		value.Recoveries = &delta
	}
	if p.longest == nil || value.End.Sub(value.Start) > p.longest.End.Sub(p.longest.Start) {
		p.longest = value
	}
}
