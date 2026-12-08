package exploration

import (
	"context"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/automation"
	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

const healthSampleInterval = 30 * time.Second

type measuredHierarchy interface {
	HierarchyMeasured(context.Context) (string, automation.CaptureMetrics, error)
}

// HealthSample is cumulative within this exploration session. Attempts count
// completed selected hierarchy calls. Retries can see several empty trees or
// physical HTTP 503s within one call. Fallbacks count successful calls.
type HealthSample struct {
	Timestamp  time.Time `json:"timestamp"`
	Attempts   *int64    `json:"attempts"`
	Successes  *int64    `json:"successes"`
	Fallbacks  *int64    `json:"fallbacks"`
	EmptyTrees *int64    `json:"emptyTrees"`
	HTTP503    *int64    `json:"http503"`
	Steps      *int64    `json:"steps"`
	States     *int64    `json:"states"`
	Recoveries *int64    `json:"recoveries"`
}

type healthSessionKey struct{}

// Counters belong to the exploration context, so concurrent previews, other
// callers and a restarted provider cannot change this session's totals.
type sessionHealth struct {
	attempts, successes, fallbacks, emptyTrees, http503 int64
	measured                                            bool
	samples                                             []HealthSample
}

func (m *Manager) sessionHierarchy(ctx context.Context) (string, error) {
	session, _ := ctx.Value(healthSessionKey{}).(*sessionHealth)
	provider, measured := m.hierarchy.(measuredHierarchy)
	if session == nil || !measured {
		return m.hierarchy.Hierarchy(ctx)
	}
	document, counts, err := provider.HierarchyMeasured(ctx)
	m.mu.Lock()
	session.attempts++
	if err == nil {
		session.successes++
		if counts.Fallback {
			session.fallbacks++
		}
	}
	session.emptyTrees += counts.EmptyTrees
	session.http503 += counts.HTTP503
	m.mu.Unlock()
	return document, err
}

func count(n int64) *int64 { return &n }

func (m *Manager) sampleLocked(at time.Time) HealthSample {
	sample := HealthSample{Timestamp: at.UTC(), Steps: count(int64(m.state.Steps)), States: count(int64(len(m.nodes))), Recoveries: count(int64(m.state.Recoveries))}
	h := m.health
	if h.measured {
		sample.Attempts, sample.Successes, sample.Fallbacks = count(h.attempts), count(h.successes), count(h.fallbacks)
		sample.EmptyTrees, sample.HTTP503 = count(h.emptyTrees), count(h.http503)
	}
	return sample
}

// HealthSamples includes the current counters when a session is running. It
// reads memory only. A manager that has never started has no samples.
func (m *Manager) HealthSamples() []HealthSample {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.healthSamplesLocked()
}

func (m *Manager) healthSamplesLocked() []HealthSample {
	if m.health == nil {
		return nil
	}
	samples := make([]HealthSample, len(m.health.samples), len(m.health.samples)+1)
	for i, sample := range m.health.samples {
		samples[i] = sample
		// Callers may retain or edit their report without modifying history.
		cloned := &samples[i]
		for _, field := range []**int64{&cloned.Attempts, &cloned.Successes, &cloned.Fallbacks, &cloned.EmptyTrees, &cloned.HTTP503, &cloned.Steps, &cloned.States, &cloned.Recoveries} {
			if *field != nil {
				*field = count(**field)
			}
		}
	}
	if m.state.Running {
		samples = append(samples, m.sampleLocked(time.Now()))
	}
	return samples
}

// ReportSnapshot reads a single session under the manager lock, including during finalization.
func (m *Manager) ReportSnapshot() (State, Graph, []Step, []execution.ActionReceipt, []HealthSample) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reportSnapshotLocked()
}

func (m *Manager) reportSnapshotLocked() (State, Graph, []Step, []execution.ActionReceipt, []HealthSample) {
	graph := m.graphLocked()
	if graph.Edges == nil {
		graph.Edges = []GraphEdge{}
	}
	receipts := []execution.ActionReceipt{}
	if m.receipts != nil {
		receipts = m.receipts.All()
	}
	state := cloneState(m.state)
	state.Identity.OwnerToken = ""
	return state, graph, m.copyStepsLocked([]Step{}), receipts, m.healthSamplesLocked()
}
