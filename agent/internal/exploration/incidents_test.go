package exploration

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/evidence"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

type fakeIncidentLog struct {
	logs     string
	pictures []runner.IncidentScreenshot
	stopErr  error
	stopped  bool
}

func (l *fakeIncidentLog) EndSession() time.Time { return time.Now().UTC() }

func (l *fakeIncidentLog) Stop() (string, bool, error) {
	l.stopped = true
	return l.logs, true, l.stopErr
}
func (l *fakeIncidentLog) Screenshots() []runner.IncidentScreenshot { return l.pictures }

type unusedScreenshotSource struct{}

func (unusedScreenshotSource) Screenshot(context.Context) ([]byte, error) {
	return nil, errors.New("unexpected screen capture")
}

func TestIncidentSessionPublishesDisabledCrashAndCaptureStatus(t *testing.T) {
	device := &cancelCaptureDevice{started: make(chan struct{})}
	m := New(device, device, device)
	m.SetArtifactRoot(t.TempDir())
	stream := &fakeIncidentLog{stopErr: errors.New("logcat stopped early")}
	var captureDir string
	m.incidentCapture = &incidentCapture{source: unusedScreenshotSource{}, startLog: func(_ context.Context, pkg string, start time.Time, dir string, source runner.ScreenshotSource) (incidentLog, error) {
		if source != nil {
			return nil, errors.New("disabled session received a screenshot source")
		}
		captureDir = dir
		at := start.Truncate(time.Millisecond)
		stream.logs = fmt.Sprintf("%d.%03d 900 907 I am_crash: [0,222,%s,java.lang.IllegalStateException]", at.Unix(), at.Nanosecond()/1e6, pkg)
		stream.pictures = []runner.IncidentScreenshot{{Kind: "java_crash", PID: 222, IncidentAt: at, Status: "disabled", Signal: "am_crash"}}
		return stream, nil
	}}
	if _, err := m.Start(Config{Package: "com.example", Execute: true, SkipScreenshots: true}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-device.started:
	case <-time.After(5 * time.Second):
		t.Fatal("exploration did not enter hierarchy acquisition")
	}
	if _, err := os.Stat(captureDir); err != nil || m.State().ArtifactDir != filepath.ToSlash(captureDir) {
		t.Fatalf("live incident directory=%q, stat=%v", captureDir, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	state, err := m.Stop(ctx)
	if err != nil || !stream.stopped || state.Error != "" || !state.IncidentLogTruncated || !strings.Contains(state.IncidentCaptureError, "logcat stopped early") {
		t.Fatalf("stop=%v state=%+v error=%v", stream.stopped, state, err)
	}
	contents, err := os.ReadFile(state.EvidenceIndexPath)
	if err != nil {
		t.Fatal(err)
	}
	var index evidence.Index
	if err := json.Unmarshal(contents, &index); err != nil {
		t.Fatal(err)
	}
	indexedCrash := false
	for _, f := range index.Items {
		if _, err := os.Stat(f.Path); err != nil || !strings.HasPrefix(f.Path, state.ArtifactDir+"/") {
			t.Fatalf("invalid published evidence %q: %v", f.Path, err)
		}
		if strings.HasSuffix(f.Path, ".png") {
			t.Fatalf("disabled session published a screenshot: %s", f.Path)
		}
		if filepath.Base(f.Path) == "incident.json" {
			doc, err := os.ReadFile(f.Path)
			var item struct{ Screenshot runner.IncidentScreenshot }
			if err != nil || json.Unmarshal(doc, &item) != nil || item.Screenshot.Status != "disabled" {
				t.Fatalf("incident: %q error=%v", doc, err)
			}
			indexedCrash = true
		}
	}
	if state.Incidents == nil || state.Incidents.CrashCount != 1 || state.Incidents.Complete || !state.Incidents.Available {
		t.Fatalf("partially observed crash source missing from session: %+v", state.Incidents)
	}
	if !indexedCrash {
		t.Fatal("missing indexed target crash")
	}
	tmp, err := filepath.Glob(filepath.Join(state.ArtifactDir, ".incident-capture-*"))
	if err != nil || len(tmp) != 0 {
		t.Fatalf("published temporary capture directories %v: %v", tmp, err)
	}
}

func TestIncidentSessionStartErrorPreservesReport(t *testing.T) {
	m := New(nil, nil, nil)
	m.SetArtifactRoot(t.TempDir())
	config := Config{Package: "com.example"}
	c := &incidentCapture{source: unusedScreenshotSource{}, startLog: func(_ context.Context, _ string, _ time.Time, _ string, source runner.ScreenshotSource) (incidentLog, error) {
		if source == nil {
			t.Fatal("screenshot source missing from enabled session")
		}
		return nil, errors.New("logcat unavailable")
	}}
	s := c.startSession(context.Background(), m.artifactRoot, config, time.Now())
	s.stop(m)
	m.persistArtifacts(config, s)
	state := m.State()
	if !strings.Contains(state.IncidentCaptureError, "logcat unavailable") || state.ArtifactDir == "" || state.Error != "" {
		t.Fatalf("state=%+v", state)
	}
}

func TestIncidentSessionIndexesCapturedAndMarkedFrames(t *testing.T) {
	d := &fakeDevice{}
	m := New(d, d, d)
	m.SetArtifactRoot(t.TempDir())
	stream := &fakeIncidentLog{}
	cfg := Config{Package: "com.example"}
	capture := &incidentCapture{startLog: func(context.Context, string, time.Time, string, runner.ScreenshotSource) (incidentLog, error) {
		return stream, nil
	}}
	session := capture.startSession(context.Background(), m.artifactRoot, cfg, time.Now().UTC())
	if session.err != nil {
		t.Fatal(session.err)
	}
	ctx := context.WithValue(context.Background(), incidentSessionKey{}, session)
	if err := m.executeAction(ctx, "com.example/.Main", Action{Type: "tap", X: 21, Y: 32}); err != nil {
		t.Fatal(err)
	}
	if len(session.taps) != 1 {
		t.Fatalf("tap count=%d", len(session.taps))
	}
	at := session.taps[0].Time.Add(time.Second).Truncate(time.Millisecond)
	var frame bytes.Buffer
	if err := png.Encode(&frame, image.NewRGBA(image.Rect(0, 0, 64, 64))); err != nil {
		t.Fatal(err)
	}
	rawPath := filepath.Join(t.TempDir(), "frame.png")
	if err := os.WriteFile(rawPath, frame.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	stream.logs = fmt.Sprintf("%d.%03d 900 907 I am_anr: [0,222,%s,Input dispatching timed out]", at.Unix(), at.Nanosecond()/1e6, cfg.Package)
	stream.pictures = []runner.IncidentScreenshot{{Kind: "anr", PID: 222, IncidentAt: at, CapturedAt: at.Add(time.Millisecond), Signal: "am_anr", Path: rawPath, Status: "captured"}}
	session.stop(m)
	m.persistArtifacts(cfg, session)
	var index evidence.Index
	data, err := os.ReadFile(m.State().EvidenceIndexPath)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &index); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, item := range index.Items {
		name := filepath.Base(item.Path)
		seen[name] = true
		if name == "last_tap.png" {
			marked, err := os.ReadFile(item.Path)
			if err != nil {
				t.Fatal(err)
			}
			img, err := png.Decode(bytes.NewReader(marked))
			if err != nil {
				t.Fatal(err)
			}
			if _, _, _, alpha := img.At(21, 32).RGBA(); alpha == 0 {
				t.Fatal("confirmed touch pixel is unmarked in archived frame")
			}
		}
	}
	if !seen["anr.png"] || !seen["last_tap.png"] || !seen["incident.json"] || !seen["anr.log"] || seen["frame.png"] {
		t.Fatalf("unexpected evidence files %v", seen)
	}
}

type failedInputDevice struct {
	fakeDevice
	fail    string
	onPoint func()
}

func (d *failedInputDevice) Run(ctx context.Context, name string, args ...string) (string, error) {
	if d.onPoint != nil && name == "input" && len(args) > 0 && args[0] == "tap" {
		d.onPoint()
	}
	if len(args) > 0 && args[0] == d.fail {
		return "", errors.New("input failed")
	}
	return d.fakeDevice.Run(ctx, name, args...)
}

func TestIncidentTapRecordedAtExecutionBeforeLaterInputFailure(t *testing.T) {
	d := &failedInputDevice{fail: "keycombination"}
	m := New(d, d, d, &fakeTextInjector{})
	s := &incidentSession{stream: &fakeIncidentLog{}}
	ctx := context.WithValue(context.Background(), incidentSessionKey{}, s)
	ctx = context.WithValue(ctx, incidentStepKey{}, "step-1524")
	var focusDispatch time.Time
	d.onPoint = func() {
		if len(s.taps) == 0 {
			t.Fatal("shell command dispatched before recording input")
		}
		tap := s.taps[len(s.taps)-1]
		if tap.StepID != "step-1524" || tap.Result != "pending" || tap.Time.IsZero() || !tap.FinishedAt.IsZero() {
			t.Fatalf("incorrect evidence at dispatch: %+v", tap)
		}
		if len(s.taps) == 1 {
			focusDispatch = tap.Time
		}
	}
	const activity = "com.example/.Editor"
	if err := m.executeAction(ctx, activity, Action{Type: "input", X: 0, Y: 42, Text: "hi"}); err == nil {
		t.Fatal("edit command unexpectedly succeeded")
	}
	d.fail = "tap"
	if err := m.executeAction(ctx, activity, Action{Type: "tap", X: 12, Y: 34}); err == nil {
		t.Fatal("tap command unexpectedly succeeded")
	}
	if err := m.executeAction(ctx, activity, Action{Type: "swipe", X: 12, Y: 34}); err != nil {
		t.Fatal(err)
	}
	if len(s.taps) != 2 || s.taps[0].Result != "succeeded" || s.taps[1].Result != "failed" || s.taps[1].FinishedAt.Before(s.taps[1].Time) {
		t.Fatalf("executed taps: %+v", s.taps)
	}
	tap := s.taps[0]
	if tap.Type != "tap" || tap.Activity != activity || tap.X != 0 || tap.Y != 42 || !tap.Time.Equal(focusDispatch) {
		t.Fatalf("focus tap missing or timestamped at edit completion: %+v", tap)
	}
}
