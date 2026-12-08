package evaluation

import (
	"testing"
	"time"
)

func healthCount(n int64) *int64 { return &n }

func sampleAt(second, successes, steps, states int64) HealthSample {
	return HealthSample{
		Timestamp:    time.Unix(second, 0).UTC(),
		HealthTotals: HealthTotals{Attempts: healthCount(successes), Successes: healthCount(successes), Steps: healthCount(steps), States: healthCount(states)},
	}
}

func TestEvaluateHealthRatesRequireExplicitTotals(t *testing.T) {
	final := HealthTotals{Attempts: healthCount(10), Successes: healthCount(8), Fallbacks: healthCount(2), EmptyTrees: healthCount(0)}
	result := EvaluateHealth(nil, final, 0)
	if result.SuccessRate == nil || *result.SuccessRate != 0.8 || result.FallbacksPerSuccess == nil || *result.FallbacksPerSuccess != 0.25 {
		t.Fatalf("incorrect rate denominators: %+v", result)
	}
	if result.Totals.EmptyTrees == nil || *result.Totals.EmptyTrees != 0 || result.Totals.HTTP503 != nil {
		t.Fatalf("missing attribution or measured zero lost: %+v", result.Totals)
	}
	final.HTTP503 = healthCount(1)
	if got := EvaluateHealth(nil, final, 0).Totals.HTTP503; got == nil || *got != 1 {
		t.Fatalf("explicit HTTP 503 count=%v", got)
	}
	final = HealthTotals{Attempts: healthCount(0), Successes: healthCount(0)}
	result = EvaluateHealth(nil, final, 0)
	if result.SuccessRate != nil || result.FallbacksPerSuccess != nil || result.Totals.EmptyTrees != nil {
		t.Fatalf("zero denominator or missing counters became measured rates: %+v", result)
	}
}

func TestEvaluateHealthSeparatesStepAndStatePlateaus(t *testing.T) {
	samples := []HealthSample{
		sampleAt(0, 0, 0, 0), sampleAt(10, 2, 0, 0), sampleAt(20, 5, 0, 1),
		sampleAt(30, 8, 0, 1), sampleAt(40, 10, 0, 1), sampleAt(50, 11, 1, 1),
	}
	samples[0].Recoveries = healthCount(0)
	samples[2].Recoveries = healthCount(2)
	samples[4].Recoveries = healthCount(5)
	report := EvaluateHealth(samples, samples[5].HealthTotals, 10*time.Second)
	if p := report.LongestStepPlateau; p == nil || !p.Start.Equal(samples[0].Timestamp) || p.DurationMillis != 40000 || p.SuccessfulCaptures != 10 || p.Recoveries == nil || *p.Recoveries != 5 {
		t.Fatalf("steps: %+v", p)
	}
	if p := report.LongestStatePlateau; p == nil || !p.Start.Equal(samples[2].Timestamp) || p.DurationMillis != 30000 || p.Recoveries != nil {
		t.Fatalf("states: %+v", p)
	}
	if p := report.LongestStepAndStatePlateau; p == nil || !p.Start.Equal(samples[2].Timestamp) || p.DurationMillis != 20000 || p.Recoveries == nil || *p.Recoveries != 3 {
		t.Fatalf("combined: %+v", p)
	}
}

func TestEvaluateHealthBreaksUnobservedIntervals(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*HealthSample)
	}{
		{"no successful acquisition", func(s *HealthSample) { s.Successes = healthCount(1) }},
		{"missing successes", func(s *HealthSample) { s.Successes = nil }},
		{"missing steps", func(s *HealthSample) { s.Steps = nil }},
		{"missing states", func(s *HealthSample) { s.States = nil }},
		{"missing time", func(s *HealthSample) { s.Timestamp = time.Time{} }},
		{"same timestamp", func(s *HealthSample) { s.Timestamp = time.Unix(10, 0) }},
		{"clock reversal", func(s *HealthSample) { s.Timestamp = time.Unix(5, 0) }},
		{"sample gap", func(s *HealthSample) { s.Timestamp = time.Unix(50, 0) }},
		{"inconsistent attempts", func(s *HealthSample) { s.Attempts = healthCount(1) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			samples := []HealthSample{sampleAt(10, 1, 1, 1), sampleAt(20, 2, 1, 1)}
			test.change(&samples[1])
			report := EvaluateHealth(samples, HealthTotals{}, 10*time.Second)
			if report.LongestStepAndStatePlateau != nil || report.Totals.Successes != nil {
				t.Fatalf("unsupported observation: %+v", report)
			}
		})
	}
	samples := []HealthSample{sampleAt(0, 0, 0, 0), sampleAt(10, 1, 0, 0)}
	if p := EvaluateHealth(samples, HealthTotals{}, 0).LongestStepPlateau; p != nil {
		t.Fatalf("unknown sampling cadence inferred plateau %+v", p)
	}
}

func TestEvaluateHealthResetInvalidatesTotalsButAllowsNewLocalPlateau(t *testing.T) {
	samples := []HealthSample{
		sampleAt(0, 7, 3, 2), sampleAt(10, 8, 3, 2), sampleAt(20, 1, 1, 1),
		sampleAt(30, 5, 1, 1), sampleAt(40, 9, 1, 1),
	}
	samples[0].Fallbacks = healthCount(2)
	samples[4].Fallbacks = healthCount(0)
	result := EvaluateHealth(samples, samples[4].HealthTotals, 10*time.Second)
	if result.Totals.Successes != nil || result.Totals.Attempts != nil || result.Totals.Fallbacks != nil || result.SuccessRate != nil {
		t.Fatalf("counter reset treated as a session total: %+v", result)
	}
	if p := result.LongestStepPlateau; p == nil || p.DurationMillis != 10000 {
		t.Fatalf("field reset across missing fallback observations joined intervals: %+v", p)
	}
	samples[4].Fallbacks = nil
	result = EvaluateHealth(samples, samples[4].HealthTotals, 10*time.Second)
	if p := result.LongestStepPlateau; p == nil || !p.Start.Equal(samples[2].Timestamp) || p.DurationMillis != 20000 || p.SuccessfulCaptures != 8 {
		t.Fatalf("post-reset local plateau: %+v", p)
	}
}
