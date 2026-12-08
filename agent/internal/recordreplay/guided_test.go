package recordreplay

import (
	"context"
	"errors"
	novasystem "github.com/zhoujun94511/xtest-nova/agent/internal/system"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestGuidanceRequiresUniqueVisibleTargetAndRecordedActivity(t *testing.T) {
	const pkg = "com.example.app"
	m := New(t.TempDir(), nil, nil, nil, nil, nil)
	target := &ActionTarget{Activity: pkg + "/.Entry", ResourceID: "button", Text: "Start"}
	value := Case{Package: pkg, Actions: []Action{{Type: "tap", Target: target}, {Type: "key", KeyCode: 4}, {Type: "tap", Target: target}}}
	node := "<node package='com.example.app' text='Start' resource-id='button' bounds='[0,0][20,30]'/>"
	for _, tc := range []struct {
		nodes, activity string
		ready           bool
	}{
		{node, pkg + "/com.example.app.Entry", true}, {node, pkg + "/.Other", false}, {node + node, pkg + "/.Entry", false}, {strings.Replace(node, pkg, "com.other", 1), pkg + "/.Entry", false}, {strings.Replace(node, "bounds", "visible-to-user='false' bounds", 1), pkg + "/.Entry", false},
	} {
		end, ok := m.GuidedRange(context.Background(), value, 0, pkg+".Destination", tc.activity, "<hierarchy>"+tc.nodes+"</hierarchy>")
		if ok != tc.ready || ok && end != 2 {
			t.Errorf("end=%d ready=%v wanted %v for %v", end, ok, tc.ready, tc)
		}
	}
}

type replayPerfFixture struct{}

func (replayPerfFixture) Performance(context.Context, string) (novasystem.Performance, error) {
	return novasystem.Performance{CollectedAt: time.Now().UTC()}, nil
}
func TestReplayRangeRevisionAndPerformanceAreLinked(t *testing.T) {
	const pkg = "com.example.app"
	root := t.TempDir()
	executor := &fakeExecutor{}
	m := New(root, nil, fakeForeground{pkg}, executor, nil, nil)
	m.SetPerformanceCollector(replayPerfFixture{})
	value := Case{SchemaVersion: SchemaVersion, Name: "range", Package: pkg, RecordedAt: time.Now().UTC(), Actions: []Action{
		{Type: "key", KeyCode: 4}, {Type: "tap", Start: Point{X: .25, Y: .5}}, {Type: "key", KeyCode: 4},
	}}
	if _, err := persistRecording(recordingSnapshot{value: value, root: root}); err != nil {
		t.Fatal(err)
	}
	entries, err := m.Cases(pkg)
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	saved := entries[0]
	value, err = m.ReviseStep(saved.ID, saved.CaseFingerprint, 1, Action{Type: "tap", Start: Point{X: .5, Y: .25}}, false)
	if err != nil {
		t.Fatal(err)
	}
	entries, err = m.Cases(pkg)
	if err != nil || len(entries) != 2 || entries[0].CaseFingerprint != value.Integrity {
		t.Fatal(entries, err)
	}
	inserted, err := m.ReviseStep(entries[0].ID, value.Integrity, 1, Action{Type: "long_press", Start: Point{X: .5, Y: .5}}, true)
	if err != nil || len(inserted.Actions) != 4 || inserted.Actions[1].Type != "long_press" || inserted.Actions[2].Type != "tap" || len(value.Actions) != 3 {
		t.Fatalf("inserted revision %+v, err %v", inserted, err)
	}
	if _, err = m.StartReplay(context.Background(), ReplayConfig{Execute: true, Case: value, Loops: 2, ResumeFrom: 1, EndBefore: 2, CollectPerformance: true}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for replayBusy(m) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	state, err := m.LatestCaseResult(entries[0].ID)
	if err != nil || state == nil || state.StopReason != "completed" || state.Cycle != 2 || state.EndBefore != 2 || state.PerformanceError != "" || state.PerformanceSummary == nil || state.PerformanceSummary.Rows == 0 {
		t.Fatalf("missing result %+v: %v", state, err)
	}
	if _, err := os.Stat(state.PerformancePath); err != nil {
		t.Fatal(err)
	}
	if old, err := m.LatestCaseResult(saved.ID); err != nil || old != nil {
		t.Fatal("different revision has a result", old, err)
	}
	executor.mu.Lock()
	defer executor.mu.Unlock()
	taps := 0
	for _, cmd := range executor.commands {
		if cmd[0] == "input" {
			if strings.Join(cmd, " ") != "input tap 539 599" {
				t.Fatal(cmd)
			}
			taps++
		}
	}
	if taps != 2 {
		t.Fatalf("selected step injected %d times", taps)
	}
}

func TestHostedReplayRechecksDoubleTapAndCancelsOnScreenOff(t *testing.T) {
	executor := &fakeExecutor{}
	m := New(t.TempDir(), nil, fakeForeground{"com.example.app"}, executor, nil, nil)
	checks := 0
	denied := errors.New("blocked")
	policy := ReplayConfig{CheckInput: func(_ context.Context, paths [][4]int, _ bool) error {
		if len(paths) != 1 || paths[0] != ([4]int{49, 49, 49, 49}) {
			t.Fatal(paths)
		}
		checks++
		if checks == 2 {
			return denied
		}
		return nil
	}}
	if err := m.executeGuarded(context.Background(), Action{Type: "double_tap", Start: Point{X: .5, Y: .5}, DurationMillis: 1}, 100, 100, policy); !errors.Is(err, denied) || len(executor.commands) != 1 {
		t.Fatal(err, executor.commands)
	}
	var screen atomic.Bool
	c := Case{SchemaVersion: SchemaVersion, Name: "screen", Package: "com.example.app", RecordedAt: time.Now().UTC(), Actions: []Action{{Type: "key", KeyCode: 4}, {Type: "key", KeyCode: 4, OffsetMillis: 60000}}}
	if err := c.Seal(); err != nil {
		t.Fatal(err)
	}
	_, err := m.StartReplay(context.Background(), ReplayConfig{Case: c, Execute: true, ScreenOff: func(context.Context) bool { return screen.Load() }})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for m.ReplayState().Completed == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	screen.Store(true)
	for replayBusy(m) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if state := m.ReplayState(); state.StopReason != "screen_off" || state.Completed != 1 {
		t.Fatalf("%+v", state)
	}
}
