package automation

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestDisconnectedBridgeReleasesOwnerAndNextCaptureReacquires(t *testing.T) {
	for _, path := range []string{"/health", "/v1/hierarchy"} {
		t.Run(path, func(t *testing.T) {
			const hierarchy = `<hierarchy><node text="recovered"/></hierarchy>`
			var disconnected atomic.Bool
			var failures atomic.Int32
			disconnected.Store(true)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == path && disconnected.Load() {
					failures.Add(1)
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = w.Write([]byte(`{"code":"ui_automation_disconnected","error":"diagnostic-secret"}`))
					return
				}
				if r.URL.Path == "/v1/hierarchy" {
					_, _ = w.Write([]byte(hierarchy))
				}
			}))
			defer server.Close()
			executor := &novaExecutor{started: make(chan struct{})}
			system := &fakeHierarchyProvider{name: "system-dump"}
			manager := NewWithProviders(executor, time.Second, system)
			if err := manager.ConfigureNova("nova", server.Listener.Addr().String()); err != nil {
				t.Fatal(err)
			}
			manager.markSystemDumpUnreliable()
			ctx := context.Background()
			t.Cleanup(func() { _ = manager.Stop(ctx) })
			_, err := manager.Hierarchy(ctx)
			if !errors.Is(err, ErrUiAutomationDisconnected) || strings.Contains(err.Error(), "diagnostic-secret") {
				t.Fatalf("first capture error = %v", err)
			}
			if failures.Load() != 1 || manager.Running() || executor.forceStop != novaHostPackage || manager.novaSuppressed() {
				t.Fatalf("responses=%d running=%t stopped=%q suppressed=%t", failures.Load(), manager.Running(), executor.forceStop, manager.novaSuppressed())
			}
			disconnected.Store(false)
			document, err := manager.Hierarchy(ctx)
			if document != hierarchy || err != nil || !manager.Running() || system.calls != 0 {
				t.Fatalf("next capture=%q error=%v running=%t system calls=%d", document, err, manager.Running(), system.calls)
			}
		})
	}
}

func TestNovaSuppressionRequiresSuccessfulAlternative(t *testing.T) {
	temporary := errors.New("connection refused")
	nova := &fakeHierarchyProvider{name: "nova-provider", err: temporary}
	fallback := &fakeHierarchyProvider{name: "legacy-9008", err: errors.New("legacy unavailable")}
	manager := NewWithProviders(nil, time.Second, nova, fallback)
	ctx := context.Background()
	if _, err := manager.Hierarchy(ctx); !errors.Is(err, temporary) || manager.novaSuppressed() {
		t.Fatalf("failed alternative: error=%v suppressed=%t", err, manager.novaSuppressed())
	}
	fallback.err = nil
	fallback.value = Snapshot{Source: fallback.name, XML: `<hierarchy><node text="alternate" /></hierarchy>`}
	if _, err := manager.Hierarchy(ctx); err != nil || !manager.novaSuppressed() {
		t.Fatalf("working alternative: error=%v suppressed=%t", err, manager.novaSuppressed())
	}
	fallback.err = errors.New("legacy unavailable")
	if _, err := manager.Hierarchy(ctx); err == nil || manager.novaSuppressed() || nova.calls != 2 {
		t.Fatalf("lost alternative: error=%v suppressed=%t nova calls=%d", err, manager.novaSuppressed(), nova.calls)
	}
}

func TestPrepareExplicitNovaAcrossSDKVersions(t *testing.T) {
	for _, sdk := range []string{"33", "34", "36"} {
		t.Run(sdk, func(t *testing.T) {
			system := &fakeHierarchyProvider{name: "system-dump", value: Snapshot{XML: `<hierarchy><node text="platform" /></hierarchy>`}}
			manager := NewWithProviders(sdkExecutor{sdk: sdk}, time.Second, system)
			if err := manager.ConfigureNova("nova", "127.0.0.1:9009"); err != nil {
				t.Fatal(err)
			}
			if err := manager.PrepareHierarchy(context.Background()); err == nil {
				t.Fatal("explicit Nova must attempt startup on every SDK")
			}
			_, err := manager.Hierarchy(context.Background())
			if sdk == "33" && (system.calls != 1 || err != nil) {
				t.Fatalf("expected platform fallback on SDK 33: calls=%d err=%v", system.calls, err)
			}
			if sdk != "33" && (system.calls != 0 || err == nil || !strings.Contains(err.Error(), "package")) {
				t.Fatalf("expected Nova startup failure on SDK %s: platform calls=%d err=%v", sdk, system.calls, err)
			}
		})
	}
}

func TestPersistentBridgeDisconnectBacksOffAcrossAPIs(t *testing.T) {
	var occupied atomic.Bool
	var probes atomic.Int32
	occupied.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			probes.Add(1)
			if occupied.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"code":"ui_automation_disconnected"}`))
			}
			return
		}
		_, _ = w.Write([]byte(`<hierarchy><node text="recovered"/></hierarchy>`))
	}))
	defer server.Close()
	fallback := &fakeHierarchyProvider{name: "legacy-9008", err: errors.New("also unavailable")}
	manager := NewWithProviders(&novaExecutor{started: make(chan struct{})}, time.Second, fallback)
	if err := manager.ConfigureNova("nova", server.Listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	t.Cleanup(func() { _ = manager.Stop(ctx) })
	var requests sync.WaitGroup
	for i := 0; i < 16; i++ {
		requests.Add(1)
		go func(explicitStart bool) {
			defer requests.Done()
			var err error
			if explicitStart {
				err = manager.Start()
			} else {
				_, err = manager.Hierarchy(ctx)
			}
			if !errors.Is(err, ErrUiAutomationDisconnected) {
				t.Errorf("missing bridge reason: %v", err)
			}
		}(i%2 == 0)
	}
	requests.Wait()
	if count := probes.Load(); count != 2 {
		t.Fatalf("simultaneous requests triggered %d physical probes, want 2", count)
	}
	fallback.err = nil
	fallback.value = Snapshot{Source: fallback.name, XML: `<hierarchy><node text="fallback"/></hierarchy>`}
	if value, err := manager.Hierarchy(ctx); err != nil || value != fallback.value.XML || probes.Load() != 2 {
		t.Fatalf("fallback during backoff: hierarchy=%q error=%v probes=%d", value, err, probes.Load())
	}
	occupied.Store(false)
	// Advance the retry deadline without adding a wall-clock sleep to the test.
	manager.mu.Lock()
	manager.bridgeRetry.retryAt = time.Now()
	manager.mu.Unlock()
	value, err := manager.Hierarchy(ctx)
	if err != nil || !strings.Contains(value, "recovered") || probes.Load() != 4 {
		t.Fatalf("first eligible capture: hierarchy=%q error=%v probes=%d", value, err, probes.Load())
	}
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.bridgeRetry != (bridgeBackoff{}) {
		t.Fatalf("successful capture left retry state %+v", manager.bridgeRetry)
	}
}

func TestBridgeBackoffCapsAtEightSeconds(t *testing.T) {
	now := time.Now()
	var retry bridgeBackoff
	for _, seconds := range []time.Duration{0, 1, 2, 4, 8, 8, 8} {
		retry.failed(now)
		if got := retry.retryAt.Sub(now); got != seconds*time.Second {
			t.Fatalf("retry delay %v, want %d seconds", got, seconds)
		}
		now = retry.retryAt
		if err := retry.pending(now); err != nil {
			t.Fatalf("mature deadline blocked recovery: %v", err)
		}
	}
}

type trackingNovaExecutor struct {
	novaExecutor
	stops atomic.Int32
}

func (e *trackingNovaExecutor) Run(ctx context.Context, name string, args ...string) (string, error) {
	if name == "am" && len(args) == 2 && args[0] == "force-stop" && args[1] == novaHostPackage {
		e.stops.Add(1)
	}
	return e.novaExecutor.Run(ctx, name, args...)
}

func TestShadowStopWaitsForOwnedCaptureBeforeRestart(t *testing.T) {
	capturing := make(chan struct{})
	release := make(chan struct{})
	releaseCapture := sync.OnceFunc(func() { close(release) })
	var first sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/hierarchy" {
			first.Do(func() {
				close(capturing)
				<-release
			})
			_, _ = w.Write([]byte(`<hierarchy><node text="nova"/></hierarchy>`))
		}
	}))
	defer server.Close()
	defer releaseCapture()
	executor := &trackingNovaExecutor{novaExecutor: novaExecutor{started: make(chan struct{})}}
	primary := &fakeHierarchyProvider{name: "system-dump", value: Snapshot{XML: `<hierarchy><node text="platform"/></hierarchy>`}}
	manager := NewWithProviders(executor, 2*time.Second, primary)
	ctx := context.Background()
	address := server.Listener.Addr().String()
	if err := manager.ConfigureNova("shadow", address); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Hierarchy(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-capturing:
	case <-time.After(time.Second):
		t.Fatal("shadow never acquired its host")
	}
	stopped := make(chan error, 1)
	go func() { stopped <- manager.Stop(ctx) }()
	select {
	case <-stopped:
		t.Fatal("Stop returned while the old shadow still owned the host")
	case <-time.After(20 * time.Millisecond):
	}
	releaseCapture()
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if err := manager.ConfigureNova("nova", address); err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Stop(ctx) })
	if _, err := manager.Hierarchy(ctx); err != nil || executor.stops.Load() != 1 {
		t.Fatalf("replacement capture error=%v previous host stops=%d", err, executor.stops.Load())
	}
}

func TestPrepareHierarchyAutoPrefersNovaOnAPI29To33WithSystemFallback(t *testing.T) {
	system := &fakeHierarchyProvider{name: "system-dump", value: Snapshot{XML: `<hierarchy><node text="platform" /></hierarchy>`}}
	manager := NewWithProviders(sdkExecutor{sdk: "30"}, time.Second, system)
	if err := manager.PrepareHierarchy(context.Background()); err == nil {
		t.Fatal("API 30 should attempt Nova startup automatically when novaMode is system")
	}
	if manager.isSystemDumpUnreliable() {
		t.Fatal("API 30 must keep platform system-dump reliable as fallback")
	}
	xml, err := manager.Hierarchy(context.Background())
	if err != nil || !strings.Contains(xml, "platform") || system.calls != 1 {
		t.Fatalf("expected seamless system-dump fallback on API 30 when Nova is missing: calls=%d err=%v xml=%q", system.calls, err, xml)
	}

	legacy := NewWithProviders(sdkExecutor{sdk: "28"}, time.Second, &fakeHierarchyProvider{name: "system-dump"})
	if err := legacy.PrepareHierarchy(context.Background()); err != nil {
		t.Fatalf("API 28 should not force Nova startup, got err=%v", err)
	}
}

