package exploration

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestFrontierWaitReasonsInLiveStateAndArchive(t *testing.T) {
	m := New(nil, nil, nil)
	m.SetArtifactRoot(t.TempDir())
	start := time.Now()
	m.state.StartedAt = &start
	cfg := Config{Package: "com.example", RequireFullDuration: true, DurationSeconds: 60}
	for _, reason := range []string{"no_eligible_launcher_route", "no_eligible_launcher_route", "insufficient_remaining_time"} {
		if signal := m.finishOrReobserveLocked(cfg, reason); signal != loopWaitFrontier {
			t.Fatalf("expected wait for %q, got %v", reason, signal)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
		completed := m.waitForFrontier(ctx, cfg)
		cancel()
		if completed {
			t.Fatal("wait unexpectedly reached the five-second limit")
		}
	}
	live := m.State()
	if len(live.FrontierWaitReasons) != 2 {
		t.Fatalf("expected two wait reasons: %+v", live.FrontierWaitReasons)
	}
	first, second := live.FrontierWaitReasons[0], live.FrontierWaitReasons[1]
	if first.Reason != "no_eligible_launcher_route" || second.Reason != "insufficient_remaining_time" || first.Count != 2 || second.Count != 1 ||
		live.FrontierWaits != first.Count+second.Count || live.FrontierWaitMillis != first.WaitMillis+second.WaitMillis {
		t.Fatalf("reason totals differ: %+v; total %d waits, %d ms", live.FrontierWaitReasons, live.FrontierWaits, live.FrontierWaitMillis)
	}
	snapshot := m.State()
	snapshot.FrontierWaitReasons[0].Count = 0
	m.persistArtifacts(cfg, nil)
	data, err := os.ReadFile(filepath.Join(m.State().ArtifactDir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved State
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saved.FrontierWaitReasons, live.FrontierWaitReasons) ||
		saved.FrontierWaits != live.FrontierWaits || saved.FrontierWaitMillis != live.FrontierWaitMillis {
		t.Fatalf("archive totals differ: %+v", saved.FrontierWaitReasons)
	}
	var old State
	if err := json.Unmarshal([]byte(`{"frontierWaits":3,"frontierWaitMillis":15}`), &old); err != nil ||
		old.FrontierWaitReasons != nil || old.FrontierWaits != 3 || old.FrontierWaitMillis != 15 {
		t.Fatal("historical wait totals did not decode")
	}
}
