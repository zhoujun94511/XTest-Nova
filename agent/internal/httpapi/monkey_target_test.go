package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
	"github.com/zhoujun94511/xtest-nova/agent/internal/platform"
	"github.com/zhoujun94511/xtest-nova/agent/internal/recordreplay"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

type blockingStateRunner struct {
	mu      sync.Mutex
	state   runner.State
	entered chan struct{}
	release chan struct{}
	stopped chan struct{}
	once    sync.Once
}

func (f *blockingStateRunner) State() runner.State {
	f.mu.Lock()
	state := f.state
	f.mu.Unlock()
	f.once.Do(func() {
		close(f.entered)
		<-f.release
	})
	return state
}
func (f *blockingStateRunner) Start(runner.RunConfig) (runner.State, error) { return f.State(), nil }
func (f *blockingStateRunner) Stop() (runner.State, error) {
	f.mu.Lock()
	f.state.Running = false
	state := f.state
	f.mu.Unlock()
	close(f.stopped)
	return state, nil
}
func (f *blockingStateRunner) WaitFinalized(context.Context) (runner.State, error) {
	return f.State(), nil
}

type monkeyTargetForeground struct{ packageName string }

func (f monkeyTargetForeground) ForegroundPackage(context.Context) (string, error) {
	return f.packageName, nil
}

type monkeyTargetExecutor struct{}

func (monkeyTargetExecutor) Run(_ context.Context, name string, _ ...string) (string, error) {
	if name == "wm" {
		return "Physical size: 100x200", nil
	}
	if name == "dumpsys" {
		return "SurfaceOrientation: 0", nil
	}
	return "", nil
}
func (monkeyTargetExecutor) RunBytes(context.Context, string, ...string) ([]byte, error) {
	return nil, nil
}

var _ platform.Executor = monkeyTargetExecutor{}

func TestMonkeyTargetCasePausesRunnerAndExecutesSignedCaseOnce(t *testing.T) {
	value := recordreplay.Case{SchemaVersion: recordreplay.SchemaVersion, Task: "checkout", Name: "pay", Package: "com.example.app", RecordedAt: time.Now().UTC(), Actions: []recordreplay.Action{{Type: "tap", Start: recordreplay.Point{X: .5, Y: .5}}}}
	if err := value.Seal(); err != nil {
		t.Fatal(err)
	}
	runs := &fakeRunner{state: runner.State{RequestID: "run-1", Running: true}}
	replay := recordreplay.New(t.TempDir(), nil, monkeyTargetForeground{"com.example.app"}, monkeyTargetExecutor{}, nil, nil)
	key := targetCaseKey("com.example.app/.Checkout", "checkout", "pay")
	api := &API{runner: runs, recordReplay: replay, monkeyTarget: &monkeyTargetPlan{token: "token-1", requestID: "run-1", cases: map[string]recordreplay.Case{key: value}, used: map[string]bool{}}}
	body := `{"token":"token-1","activity":"com.example.app/.Checkout","task":"checkout","case":"pay"}`
	response := httptest.NewRecorder()
	api.runMonkeyTargetCase(response, httptest.NewRequest(http.MethodPost, "/v1/monkey/target-case", strings.NewReader(body)))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"completedActions":1`) {
		t.Fatalf("response=%d %s", response.Code, response.Body.String())
	}
	response = httptest.NewRecorder()
	api.runMonkeyTargetCase(response, httptest.NewRequest(http.MethodPost, "/v1/monkey/target-case", strings.NewReader(body)))
	if response.Code != http.StatusForbidden {
		t.Fatalf("one-shot token reuse returned %d", response.Code)
	}
}

func TestIdempotentTargetPlanReusesTokenAndNormalizedActivities(t *testing.T) {
	config := runner.RunConfig{RequestID: "run-1", Package: "com.example.app", TargetCases: []runner.TargetCase{{Activity: "com.example.app/.Checkout", Task: "checkout", Case: "pay"}}}
	existing := &monkeyTargetPlan{token: "stable-token", requestID: config.RequestID, fingerprint: monkeyTargetFingerprint(config), cases: map[string]recordreplay.Case{}, used: map[string]bool{}}
	api := &API{recordReplay: recordreplay.New(t.TempDir(), nil, monkeyTargetForeground{"com.example.app"}, monkeyTargetExecutor{}, nil, nil), monkeyTarget: existing}
	plan, err := api.prepareMonkeyTargetPlan(&config)
	if err != nil || plan != existing || config.TargetToken != "stable-token" || len(config.TargetActivities) != 1 || config.TargetActivities[0] != "com.example.app/.Checkout" {
		t.Fatalf("plan=%p existing=%p config=%+v err=%v", plan, existing, config, err)
	}
}

func TestRunnerStopCannotCrossTargetCaseAuthorizationBoundary(t *testing.T) {
	value := recordreplay.Case{SchemaVersion: recordreplay.SchemaVersion, Task: "checkout", Name: "pay", Package: "com.example.app", RecordedAt: time.Now().UTC(), Actions: []recordreplay.Action{{Type: "tap", Start: recordreplay.Point{X: .5, Y: .5}}}}
	if err := value.Seal(); err != nil {
		t.Fatal(err)
	}
	runs := &blockingStateRunner{state: runner.State{RequestID: "run-1", Running: true}, entered: make(chan struct{}), release: make(chan struct{}), stopped: make(chan struct{})}
	replay := recordreplay.New(t.TempDir(), nil, monkeyTargetForeground{"com.example.app"}, monkeyTargetExecutor{}, nil, nil)
	key := targetCaseKey("com.example.app/.Checkout", "checkout", "pay")
	api := &API{runner: runs, recordReplay: replay, monkeyTarget: &monkeyTargetPlan{token: "token-1", requestID: "run-1", cases: map[string]recordreplay.Case{key: value}, used: map[string]bool{}}}
	targetDone := make(chan struct{})
	go func() {
		defer close(targetDone)
		body := `{"token":"token-1","activity":"com.example.app/.Checkout","task":"checkout","case":"pay"}`
		api.runMonkeyTargetCase(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/monkey/target-case", strings.NewReader(body)))
	}()
	select {
	case <-runs.entered:
	case <-time.After(time.Second):
		t.Fatal("target request did not reach Runner state validation")
	}
	stopDone := make(chan struct{})
	go func() {
		defer close(stopDone)
		api.monkey(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/v1/monkey/runs/current", nil))
	}()
	select {
	case <-runs.stopped:
		close(runs.release)
		t.Fatal("Runner Stop crossed target-case authorization")
	case <-time.After(100 * time.Millisecond):
	}
	close(runs.release)
	select {
	case <-stopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Runner Stop did not finish")
	}
	select {
	case <-targetDone:
	case <-time.After(2 * time.Second):
		t.Fatal("target request did not finish")
	}
}

func TestFinalizingCompletedTargetCaseStaysPlayed(t *testing.T) {
	state := recordreplay.ReplayState{Finalizing: true, StopReason: "completed"}
	if !targetCaseCompleted(state) {
		t.Fatal("completed replay was rejected while artifacts were still being written")
	}
	state.Running = true
	if targetCaseCompleted(state) {
		t.Fatal("running replay was treated as completed")
	}
	if targetCaseCompleted(recordreplay.ReplayState{Finalizing: true, StopReason: "stopped"}) {
		t.Fatal("stopped replay was treated as completed")
	}
}

func TestMonkeyViewFollowsTheExplorationSession(t *testing.T) {
	started := time.Now()
	explored := exploration.State{StartedAt: &started, StopReason: "duration_elapsed"}
	if !useExplorationForMonkey(explored, runner.State{}) {
		t.Fatal("finished exploration was hidden behind the idle runner")
	}
	if useExplorationForMonkey(exploration.State{}, runner.State{Running: true}) {
		t.Fatal("runner session was replaced before exploration started")
	}
	later := started.Add(time.Minute)
	if useExplorationForMonkey(explored, runner.State{StartedAt: &later, StopReason: "completed"}) {
		t.Fatal("a later finished runner was hidden behind the earlier exploration")
	}
	if !useExplorationForMonkey(exploration.State{StartedAt: &later, StopReason: "duration_elapsed"}, runner.State{StartedAt: &started, StopReason: "completed"}) {
		t.Fatal("a later finished exploration was hidden behind the earlier runner")
	}
}

func TestExplorationStartPreparesTargetReplay(t *testing.T) {
	explorer := exploration.New(nil, nil, nil)
	api := &API{runner: &fakeRunner{}, explorer: explorer}
	response := httptest.NewRecorder()
	body := `{"package":"com.example.app","execute":false,"maxSteps":1,"targetCases":[{"activity":".Feed","task":"smoke","case":"open"}]}`
	api.startExploration(response, httptest.NewRequest(http.MethodPost, "/v1/exploration/sessions", strings.NewReader(body)))
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "record/replay engine unavailable") {
		t.Fatalf("response=%d %s", response.Code, response.Body.String())
	}
	if explorer.State().Running {
		t.Fatal("missing target case started exploration")
	}
}

func TestRejectedExplorationStartPreservesRunningPlan(t *testing.T) {
	explorer := exploration.New(idleCapture{}, idleCapture{}, idleExecutor{})
	t.Cleanup(func() { _, _ = explorer.Stop(context.Background()) })
	root := t.TempDir()
	value := recordreplay.Case{SchemaVersion: recordreplay.SchemaVersion, Name: "open", Task: "smoke", Package: "com.example.app", RecordedAt: time.Now().UTC(), Actions: []recordreplay.Action{{Type: "tap", Start: recordreplay.Point{X: .5, Y: .5}}}}
	if err := value.Seal(); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, value.Package, "Replay", "smoke", "open")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "case.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	api := &API{runner: &fakeRunner{}, explorer: explorer, recordReplay: recordreplay.New(root, nil, monkeyTargetForeground{value.Package}, monkeyTargetExecutor{}, nil, nil)}
	const request = `{"requestId":"exploration-a","package":"com.example.app","execute":true,"targetCases":[{"activity":".Feed","task":"smoke","case":"open"}]}`
	submit := func(body string) int {
		w := httptest.NewRecorder()
		api.startExploration(w, httptest.NewRequest(http.MethodPost, "/v1/exploration/sessions", strings.NewReader(body)))
		return w.Code
	}
	if code := submit(request); code != http.StatusAccepted {
		t.Fatalf("initial start = %d", code)
	}
	plan := api.monkeyTarget
	key := targetCaseKey(".Feed", "smoke", "open")
	if plan == nil || plan.cases[key].Integrity != value.Integrity {
		t.Fatal("first request did not bind the recorded case")
	}
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"requestId":"exploration-b","package":"com.example.app","execute":true}`, http.StatusConflict},
		{strings.Replace(request, `"execute":true`, `"execute":true,"seed":64`, 1), http.StatusConflict},
		{request, http.StatusAccepted},
	} {
		if code := submit(tc.body); code != tc.status {
			t.Fatalf("start %s = %d, want %d", tc.body, code, tc.status)
		}
		if api.monkeyTarget != plan || plan.cases[key].Integrity != value.Integrity || !explorer.State().Running {
			t.Fatalf("existing target plan changed on %s", tc.body)
		}
	}
}
