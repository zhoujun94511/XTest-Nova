package execution

import "time"

// ProgressCheckpoint counts direct actions with two observed semantic endpoints.
// Checkpoints include observations strictly before the end of the interval.
type ProgressCheckpoint struct {
	ElapsedMillis       int64 `json:"elapsedMillis"`
	ObservedActions     int   `json:"observedActions"`
	SemanticStates      int   `json:"semanticStates"`
	SemanticTransitions int   `json:"semanticTransitions"`
}

type ProgressTracker struct {
	Start           time.Time
	InitialActivity string
	initialSemantic string
	initialSet      bool
	stepPrefix      StepProgress
	last            time.Time
	invalid         bool
	truncatedReason string
	states          map[string]bool
	edges           map[[2]string]bool
	current         ProgressCheckpoint
	points          []ProgressCheckpoint
}

// Store only the positions where a new directed transition first appeared.
// This preserves exact counts at any common prefix without saving every pair.
type StepProgress struct {
	Basis                string `json:"basis"`
	ThroughSteps         int    `json:"throughSteps"`
	FirstTransitionSteps []int  `json:"firstTransitionSteps"`
}

func (p *ProgressTracker) SetInitialPage(activity, semantic string) {
	if !p.initialSet {
		p.initialSet, p.InitialActivity, p.initialSemantic = true, activity, semantic
	}
}

func (p *ProgressTracker) BeginStep(basis string) {
	if !p.invalid && p.truncatedReason == "" {
		p.stepPrefix.Basis = basis
		p.stepPrefix.ThroughSteps++
	}
}

// An executed special or interrupted input advances the known time and step
// prefix without supplying a transition between ordinary application pages.
func (p *ProgressTracker) RecordNonGraphStep(at time.Time) {
	if p.invalid || p.truncatedReason != "" {
		return
	}
	if p.Start.IsZero() || at.Before(p.Start) {
		p.Truncate("missing_step_time")
		return
	}
	p.BeginStep("recorded_steps")
	if at.After(p.last) {
		p.last = at
	}
}

// Below a minute keep 10-second checkpoints; longer runs use whole minutes.
func (p *ProgressTracker) Observe(at time.Time, from, to, activity string) {
	if from == "" || to == "" || p.invalid || p.truncatedReason != "" {
		return
	}
	if p.Start.IsZero() || at.Before(p.Start) || at.Before(p.last) {
		p.invalid = true
		return
	}
	if p.states == nil {
		p.SetInitialPage(activity, from)
		p.states = make(map[string]bool)
		p.edges = make(map[[2]string]bool)
	}
	p.last = at
	elapsed := at.Sub(p.Start)
	width := time.Minute
	if elapsed < time.Minute {
		width = 10 * time.Second
	}
	end := (elapsed.Truncate(width) + width).Milliseconds()
	if p.current.ElapsedMillis != 0 && end != p.current.ElapsedMillis {
		p.points = append(p.points, p.current)
	}
	p.states[from], p.states[to] = true, true
	edge := [2]string{from, to}
	if from != to && !p.edges[edge] {
		p.edges[edge] = true
		if p.stepPrefix.ThroughSteps > 0 {
			p.stepPrefix.FirstTransitionSteps = append(p.stepPrefix.FirstTransitionSteps, p.stepPrefix.ThroughSteps)
		}
	}
	p.current = ProgressCheckpoint{ElapsedMillis: end, ObservedActions: p.current.ObservedActions + 1,
		SemanticStates: len(p.states), SemanticTransitions: len(p.edges)}
}

// Stop accepting samples at the first evidence gap. Without a timestamp for
// the missing observation, only the prefix through the last good sample is known.
func (p *ProgressTracker) Truncate(reason string) {
	if p.truncatedReason == "" {
		p.truncatedReason = reason
	}
}

type ProgressSeries struct {
	InitialSemantic string               `json:"initialSemantic,omitempty"`
	StepPrefix      *StepProgress        `json:"stepPrefix,omitempty"`
	TruncatedReason string               `json:"truncatedReason,omitempty"`
	InitialActivity string               `json:"initialObservedActivity,omitempty"`
	ThroughMillis   int64                `json:"throughMillis"`
	Checkpoints     []ProgressCheckpoint `json:"checkpoints"`
}

func (p *ProgressTracker) Series(end time.Time) *ProgressSeries {
	if p.invalid || p.last.IsZero() || end.Before(p.last) {
		return nil
	}
	if p.truncatedReason != "" {
		end = p.last
	}
	through := end.Sub(p.Start).Milliseconds()
	points := p.points
	if p.current.ElapsedMillis > 0 && p.current.ElapsedMillis <= through {
		points = append(points, p.current)
	}
	s := &ProgressSeries{InitialSemantic: p.initialSemantic, TruncatedReason: p.truncatedReason, InitialActivity: p.InitialActivity, ThroughMillis: through, Checkpoints: points}
	if p.stepPrefix.ThroughSteps > 0 {
		prefix := p.stepPrefix
		s.StepPrefix = &prefix
	}
	return s
}
