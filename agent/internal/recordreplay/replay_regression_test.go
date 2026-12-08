package recordreplay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/color"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/touchreader"
)

const testReplayPackage = "com.example.app"

func TestSemanticSwipeRetainsRecordedVector(t *testing.T) {
	for _, tc := range []struct {
		name, bounds                   string
		old                            Bounds
		start, end, wantStart, wantEnd Point
	}{
		{"unchanged", "[0,0][1080,2400]", Bounds{0, 0, 1, 1}, Point{.5, .9}, Point{.5, .55}, Point{.5, .9}, Point{.5, .55}},
		{"translated", "[270,600][810,1800]", Bounds{0, 0, .5, .5}, Point{.25, .4}, Point{.25, .2}, Point{.5, .65}, Point{.5, .45}},
		{"clipped", "[270,1200][810,2400]", Bounds{0, 0, .5, .5}, Point{.25, .25}, Point{.75, .75}, Point{.5, .75}, Point{.75, 1}},
	} {
		for _, strict := range []bool{false, true} {
			t.Run(tc.name+strconv.FormatBool(strict), func(t *testing.T) {
				xml := `<hierarchy><node package="com.example.app" resource-id="surface" bounds="` + tc.bounds + `"/></hierarchy>`
				ex := &fakeExecutor{}
				m := New(t.TempDir(), nil, fakeForeground{testReplayPackage}, ex, nil, fakeObservation{hierarchy: xml})
				a := Action{Type: "swipe", Start: tc.start, End: tc.end, DurationMillis: 400, Target: &ActionTarget{ResourceID: "surface", Bounds: tc.old}}
				s := archivedReplay(t, m, ReplayConfig{Case: sealedActions(t, a), StrictTarget: strict})
				if s.Completed != 1 {
					t.Fatalf("state=%+v", s)
				}
				for _, args := range ex.commands {
					if len(args) != 7 || args[1] != "swipe" {
						continue
					}
					for i, want := range []int{pixel(tc.wantStart.X, 1080), pixel(tc.wantStart.Y, 2400), pixel(tc.wantEnd.X, 1080), pixel(tc.wantEnd.Y, 2400)} {
						got, err := strconv.Atoi(args[2+i])
						if err != nil || got < want-1 || got > want+1 {
							t.Fatalf("gesture=%v, expect coordinate %d=%d", args, i, want)
						}
					}
					return
				}
				t.Fatal("missing swipe")
			})
		}
	}
}

type durationCapture struct{ hold time.Duration }

func TestRecoverLegacyOverlongDraft(t *testing.T) {
	m := New(t.TempDir(), nil, nil, nil, nil, nil)
	tap := Action{Type: "tap", Start: Point{.1, .2}}
	c := sealedActions(t, tap)
	c.Integrity = ""
	c.Actions = append(c.Actions, Action{Type: "long_press", DurationMillis: 61000, Start: tap.Start}, tap)
	path := filepath.Join(m.root, c.Package, "Replay", ".drafts", "old", "draft.json")
	if err := writeJSONAtomic(path, c); err != nil {
		t.Fatal(err)
	}
	drafts, err := m.Drafts(c.Package)
	if err != nil || len(drafts) != 1 || drafts[0].Actions != 2 {
		t.Fatalf("drafts=%v err=%v", drafts, err)
	}
	s, err := m.FinalizeDraft(context.Background(), drafts[0].ID)
	if err != nil || s.Path == "" || s.Actions != 2 || !strings.Contains(s.Error, "overlong") {
		t.Fatalf("state=%+v error=%v", s, err)
	}
}

func (c durationCapture) Capture(ctx context.Context, sink func(time.Time, touchreader.Event)) error {
	at := time.Now()
	for _, duration := range []time.Duration{50 * time.Millisecond, c.hold} {
		sink(at, touchreader.Event{Operation: "d", XP: .2, YP: .3})
		sink(at.Add(duration), touchreader.Event{Operation: "u", XP: .2, YP: .3})
		at = at.Add(duration + time.Second)
	}
	return ctx.Err()
}

func TestRecordingKeepsValidStepsAfterOverlongGesture(t *testing.T) {
	for _, seconds := range []int{60, 61} {
		m := New(t.TempDir(), durationCapture{time.Duration(seconds) * time.Second}, fakeForeground{testReplayPackage}, &fakeExecutor{}, nil, nil)
		mustStartRecording(t, m, RecordingConfig{Package: testReplayPackage, Name: "boundary"})
		m.mu.Lock()
		done := m.recordDone
		m.mu.Unlock()
		<-done
		s, err := m.StopRecording(context.Background())
		want := 2
		if seconds > 60 {
			want = 1
		}
		c := m.CurrentCase()
		if err != nil || s.Path == "" || len(c.Actions) != want || c.Verify() != nil || (s.Error != "") != (seconds > 60) {
			t.Fatalf("%ds state=%+v err=%v", seconds, s, err)
		}
		mustStartRecording(t, m, RecordingConfig{Package: testReplayPackage, Name: "next"})
		if _, err = m.StopRecording(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReplayClosesUninjectedReceipts(t *testing.T) {
	for _, manual := range []bool{false, true} {
		fg := &sequencedForeground{packages: []string{testReplayPackage, testReplayPackage, "another.app"}}
		m := New(t.TempDir(), nil, fg, &fakeExecutor{}, nil, nil)
		tap := Action{Type: "tap", Start: Point{.1, .5}}
		next := tap
		if manual {
			next.OffsetMillis = 30000
		}
		cfg := ReplayConfig{Execute: true, Case: sealedActions(t, tap, next)}
		s, err := m.StartReplay(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if manual {
			deadline := time.Now().Add(3 * time.Second)
			for len(m.replayReceipts.All()) != 2 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			s, err = m.StopReplay(context.Background())
			if err != nil {
				t.Fatal(err)
			}
		} else {
			<-m.replayDone
			s = m.ReplayState()
		}
		data, err := os.ReadFile(filepath.Join(s.ArtifactDir, "receipts.json"))
		if err != nil {
			t.Fatal(err)
		}
		var receipts []execution.ActionReceipt
		if err = json.Unmarshal(data, &receipts); err != nil {
			t.Fatal(err)
		}
		if len(receipts) != 2 || s.Completed != 1 {
			t.Fatalf("state=%+v receipts=%+v", s, receipts)
		}
		code := "foreground_check_failed"
		if manual {
			code = "stopped_before_input"
		}
		for _, r := range receipts {
			if r.FinishedAt == nil || r.Status == execution.ReceiptAccepted || (strings.HasSuffix(r.StepID, "000002") && (r.Status != execution.ReceiptRejected || r.ErrorCode != code)) {
				t.Fatalf("receipt=%+v", r)
			}
		}
	}
}

func sealedActions(t *testing.T, actions ...Action) Case {
	t.Helper()
	c := Case{SchemaVersion: SchemaVersion, Name: "replay-check", Package: testReplayPackage, RecordedAt: time.Now().UTC(), Actions: actions}
	if err := c.Seal(); err != nil {
		t.Fatal(err)
	}
	return c
}

func archivedReplay(t *testing.T, m *Manager, cfg ReplayConfig) ReplayState {
	t.Helper()
	cfg.Execute = true
	if _, err := m.StartReplay(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	done := m.replayDone
	m.mu.Unlock()
	select {
	case <-done:
		return m.ReplayState()
	case <-time.After(5 * time.Second):
		t.Fatal("replay did not finish")
	}
	return ReplayState{}
}

func TestTargetUsesVisibleEnabledOwnedClippedBounds(t *testing.T) {
	xml := `<hierarchy><node package="com.example.app" resource-id="item" bounds="[0,0][20,20]" visible-to-user="false"/><node package="com.example.app" resource-id="item" bounds="[0,0][20,20]" enabled="false"/><node package="other.app" resource-id="item" bounds="[0,0][20,20]"/><node package="com.example.app" resource-id="item" bounds="[0,0][80,80]" visible-bounds="[50,50][70,70]"/></hierarchy>`
	target := ActionTarget{ResourceID: "item", Bounds: Bounds{Right: .2, Bottom: .2}}
	p, match := relocateTarget(xml, testReplayPackage, target, 100, 100)
	if match != targetLocated || p != (Bounds{.5, .5, .7, .7}) {
		t.Fatalf("relocation=%v match=%v", p, match)
	}
	hidden := `<hierarchy><node visible-to-user="false" resource-id="item" bounds="[0,0][20,20]"/></hierarchy>`
	if _, match := relocateTarget(hidden, testReplayPackage, target, 100, 100); match != targetUnavailable {
		t.Fatalf("hidden-only target allowed coordinate fallback: %v", match)
	}
	if got := targetAt(xml, testReplayPackage, .1, .1, 100, 100); got != nil {
		t.Fatalf("captured outside visible target: %+v", got)
	}
	if got, ok := guideNode(xml, testReplayPackage, &target); !ok || got != "[50,50][70,70]" {
		t.Fatalf("guided bounds=%s found=%t", got, ok)
	}
}

type captureError struct{}

func (captureError) Screenshot(context.Context) ([]byte, error) {
	return nil, errors.New("capture unavailable")
}

func TestReplayCheckpointEvidenceAndVerdict(t *testing.T) {
	image := pngImage(color.Black, color.White)
	hash, err := screenshotHash(bytes.NewReader(image))
	if err != nil {
		t.Fatal(err)
	}
	assertion := Action{Type: "assert_screenshot", ScreenshotHash: hash}
	for name, source := range map[string]ScreenshotSource{"capture": captureError{}, "decode": fakeScreenshot{[]byte("broken")}} {
		t.Run(name, func(t *testing.T) {
			m := New(t.TempDir(), nil, fakeForeground{testReplayPackage}, &fakeExecutor{}, nil, source)
			state := archivedReplay(t, m, ReplayConfig{Case: sealedActions(t, assertion)})
			if state.StopReason != "screenshot_unavailable" || state.Verdict != "not_tested" {
				t.Fatalf("stop=%s verdict=%s", state.StopReason, state.Verdict)
			}
		})
	}
	m := New(t.TempDir(), nil, fakeForeground{testReplayPackage}, &fakeExecutor{}, nil, fakeScreenshot{image})
	state := archivedReplay(t, m, ReplayConfig{Case: sealedActions(t, assertion, Action{Type: "tap", Start: Point{.5, .5}}), ResumeFrom: 1, Loops: 2})
	if state.StopReason != "completed" || state.Verdict != "passed" {
		t.Fatalf("stop=%s verdict=%s", state.StopReason, state.Verdict)
	}
}

func TestReplayConflictPrecedesPermissionDismissal(t *testing.T) {
	for _, busy := range []string{"recording", "coordinator"} {
		t.Run(busy, func(t *testing.T) {
			foreground := &sequencedForeground{packages: []string{"com.android.permissioncontroller", testReplayPackage}}
			m := New(t.TempDir(), nil, foreground, &fakeExecutor{}, nil, nil)
			if busy == "recording" {
				m.recording.Running = true
			} else {
				owner := execution.NewCoordinator()
				if _, err := owner.Acquire("other", "1"); err != nil {
					t.Fatal(err)
				}
				m.SetExecutionCoordinator(owner)
			}
			_, err := m.StartReplay(context.Background(), ReplayConfig{Execute: true, Case: sealedActions(t, Action{Type: "tap", Start: Point{.5, .5}})})
			if err == nil || foreground.index != 0 {
				t.Fatalf("err=%v foreground queries=%d", err, foreground.index)
			}
		})
	}
}

func TestLegacyNaturalAxisRecordingKeepsIntegrity(t *testing.T) {
	const archived = `{"schemaVersion":"xtest-recording/v1","name":"legacy","package":"com.example.app","recordedAt":"2020-01-01T00:00:00Z","recordedWidth":1080,"recordedHeight":2400,"actions":[{"type":"tap","offsetMillis":0,"start":{"x":0.5,"y":0.25},"end":{"x":0,"y":0}}],"integrity":"sha256:44f3948537accd4c81fcd6165356806d64042204a2c7f00e50dfc5ed12294a2a"}`
	var c Case
	if err := json.Unmarshal([]byte(archived), &c); err != nil {
		t.Fatal(err)
	}
	if err := c.Verify(); err != nil {
		t.Fatal(err)
	}
	for _, rotation := range []int{0, 1, 2, 3} {
		manager := New(t.TempDir(), nil, fakeForeground{c.Package}, &rotationExecutor{rotation: rotation}, nil, nil)
		_, err := manager.StartReplay(context.Background(), ReplayConfig{Execute: true, Case: c})
		if rotation != 0 {
			if !errors.Is(err, errDisplayIncompatible) {
				t.Fatalf("legacy rotation %d: %v", rotation, err)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			manager.mu.Lock()
			done := manager.replayDone
			manager.mu.Unlock()
			<-done
			if manager.ReplayState().Completed != 1 {
				t.Fatalf("legacy replay: %+v", manager.ReplayState())
			}
		}
	}
}

type rotatingAfterTap struct {
	rotationExecutor
	taps int
}

func (e *rotatingAfterTap) Run(ctx context.Context, name string, args ...string) (string, error) {
	result, err := e.rotationExecutor.Run(ctx, name, args...)
	if name == "input" && len(args) > 0 && args[0] == "tap" {
		e.taps++
		e.rotation = 3
	}
	return result, err
}
func TestReplayRejectsOrientationChangeBetweenCoordinateSteps(t *testing.T) {
	executor := &rotatingAfterTap{rotationExecutor: rotationExecutor{rotation: 1}}
	m := New(t.TempDir(), nil, fakeForeground{testReplayPackage}, executor, nil, nil)
	c := sealedActions(t, Action{Type: "tap", Start: Point{.2, .3}}, Action{Type: "tap", Start: Point{.4, .6}})
	c.RecordedWidth, c.RecordedHeight = 2400, 1080
	c.Display = &RecordedDisplay{CoordinateSpace: displayCoordinates, Rotation: 1}
	if err := c.Seal(); err != nil {
		t.Fatal(err)
	}
	state := archivedReplay(t, m, ReplayConfig{Case: c})
	if state.StopReason != "display_incompatible" || state.Completed != 1 || executor.taps != 1 {
		t.Fatalf("reason=%s completed=%d injected=%d", state.StopReason, state.Completed, executor.taps)
	}
}

func TestCaptureStopsBeforeRecordingRotatedContact(t *testing.T) {
	capture := &rotateDuringContact{}
	m := New(t.TempDir(), capture, fakeForeground{testReplayPackage}, &capture.executor, nil, nil)
	if _, err := m.StartRecording(context.Background(), RecordingConfig{Package: testReplayPackage, Name: "rotate"}); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	done := m.recordDone
	m.mu.Unlock()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("recording did not stop")
	}
	state, err := m.StopRecording(context.Background())
	if err != nil || !strings.Contains(state.Error, "orientation changed") || state.Actions != 0 {
		t.Fatalf("state=%+v err=%v", state, err)
	}
}

type rotateDuringContact struct{ executor rotationExecutor }

func (c *rotateDuringContact) Capture(ctx context.Context, sink func(time.Time, touchreader.Event)) error {
	t := time.Now()
	sink(t, touchreader.Event{Operation: "d", XP: .2, YP: .5})
	c.executor.rotation = 1
	sink(t.Add(20*time.Millisecond), touchreader.Event{Operation: "u", XP: .2, YP: .5})
	<-ctx.Done()
	return ctx.Err()
}

type rotationExecutor struct {
	fakeExecutor
	rotation int
}

func (e *rotationExecutor) Run(ctx context.Context, name string, args ...string) (string, error) {
	if name == "dumpsys" && len(args) == 1 && args[0] == "input" {
		return "SurfaceOrientation: " + strconv.Itoa(e.rotation), nil
	}
	return e.fakeExecutor.Run(ctx, name, args...)
}
func TestRecordingAndReplayUseRotatedDisplay(t *testing.T) {
	for rotation, point := range []Point{{.25, .5}, {.5, .75}, {.75, .5}, {.5, .25}} {
		t.Run(strconv.Itoa(rotation), func(t *testing.T) {
			ctx := context.Background()
			m := New(t.TempDir(), fakeCapture{}, fakeForeground{testReplayPackage}, &rotationExecutor{rotation: rotation}, nil, nil)
			if _, err := m.StartRecording(ctx, RecordingConfig{Package: testReplayPackage, Name: "rotation"}); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(time.Second)
			for m.RecordingState().Actions == 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if _, err := m.StopRecording(ctx); err != nil {
				t.Fatal(err)
			}
			c := m.CurrentCase()
			if len(c.Actions) != 1 || c.Actions[0].Start != point || (c.RecordedWidth > c.RecordedHeight) != (rotation%2 == 1) {
				t.Fatalf("rotated case %+v", c)
			}
			if rotation%2 != 0 {
				portrait := New(t.TempDir(), nil, fakeForeground{testReplayPackage}, &fakeExecutor{}, nil, nil)
				if _, err := portrait.StartReplay(ctx, ReplayConfig{Execute: true, Case: c}); err == nil || !strings.Contains(err.Error(), "orientation") {
					t.Fatalf("rotated case accepted on portrait: %v", err)
				}
			}
		})
	}
}
