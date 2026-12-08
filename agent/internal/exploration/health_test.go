package exploration

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/automation"
)

type slowMeasuredHierarchy struct{ captures atomic.Int64 }

func (h *slowMeasuredHierarchy) Hierarchy(context.Context) (string, error) {
	h.captures.Add(1)
	return sampleHierarchy, nil
}

func (h *slowMeasuredHierarchy) HierarchyMeasured(ctx context.Context) (string, automation.CaptureMetrics, error) {
	time.Sleep(31 * time.Second)
	document, err := h.Hierarchy(ctx)
	return document, automation.CaptureMetrics{Fallback: true, EmptyTrees: 2, HTTP503: 1}, err
}

func TestExplorationPublishesOnlyItsOwnHealthWithTerminalState(t *testing.T) {
	root := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		source := &slowMeasuredHierarchy{}
		device := &fakeDevice{foreground: "com.example"}
		manager := New(source, device, device)
		manager.SetArtifactRoot(root)
		state, graph, steps, receipts, samples := manager.ReportSnapshot()
		if state.StartedAt != nil || graph.States == nil || graph.Edges == nil || steps == nil || receipts == nil || samples != nil {
			t.Fatal("invalid unstarted snapshot")
		}
		mustStartExploration(t, manager, Config{RequestID: "health-session", Package: "com.example", DurationSeconds: 70, IntervalMillis: 100, Execute: true})
		if _, err := manager.Preview(context.Background(), "com.example", Rules{}); err != nil {
			t.Fatal(err)
		}
		<-manager.done
		state, _, _, _, samples = manager.ReportSnapshot()
		first, final := samples[0], samples[len(samples)-1]
		if len(samples) < 3 || !first.Timestamp.Equal(*state.StartedAt) || *first.Attempts != 0 || !final.Timestamp.Equal(*state.EndedAt) {
			t.Fatalf("sampling cadence or terminal timestamps: %v", samples)
		}
		collected := source.captures.Load() - 1 // the external preview is outside this run
		if *final.Attempts != collected || *final.Successes != collected || *final.Fallbacks != collected || *final.HTTP503 != collected || *final.EmptyTrees != 2*collected {
			t.Fatalf("counts=%+v measured calls=%d", final, collected)
		}
		if state.Identity.OwnerToken != "" || *final.Steps != int64(state.Steps) || *final.States != int64(state.DiscoveredStates) {
			t.Fatalf("invalid final snapshot: %+v", state)
		}
		stateData, err := os.ReadFile(filepath.Join(state.ArtifactDir, "state.json"))
		if err != nil || strings.Contains(string(stateData), "ownerToken") {
			t.Fatalf("state artifact missing or contains owner token: %v", err)
		}
		var stored State
		if err := json.Unmarshal(stateData, &stored); err != nil || stored.Finalizing || stored.EvidenceIndexPath != state.EvidenceIndexPath || !stored.EndedAt.Equal(final.Timestamp) {
			t.Fatalf("stored state inconsistent: %v", err)
		}
		healthData, err := os.ReadFile(filepath.Join(state.ArtifactDir, "health-samples.json"))
		var storedSamples []HealthSample
		if err != nil || json.Unmarshal(healthData, &storedSamples) != nil || len(storedSamples) != len(samples) || *storedSamples[len(samples)-1].HTTP503 != collected {
			t.Fatalf("stored samples inconsistent: %v", err)
		}
		index, err := os.ReadFile(state.EvidenceIndexPath)
		if err != nil || !strings.Contains(string(index), "health-samples.json") || !strings.Contains(string(index), "state.json") {
			t.Fatalf("missing state/health evidence: %v", err)
		}
	})
}

func TestUninstrumentedHierarchyHealthRemainsUnknown(t *testing.T) {
	manager := New(nil, nil, nil)
	manager.health = &sessionHealth{}
	sample := manager.sampleLocked(time.Now())
	if sample.Attempts != nil || sample.Successes != nil || sample.Fallbacks != nil || sample.EmptyTrees != nil || sample.HTTP503 != nil || sample.Steps == nil {
		t.Fatalf("unknown selected counters became zero: %+v", sample)
	}
}
