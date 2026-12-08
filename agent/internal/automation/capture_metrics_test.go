package automation

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCaptureCountsPhysical503AndIgnoresCachedBackoff(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"code":"ui_automation_disconnected"}`))
	}))
	defer server.Close()
	manager := NewWithProviders(&novaExecutor{started: make(chan struct{})}, time.Second)
	if err := manager.ConfigureNova("nova", server.Listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []int64{1, 1, 0} {
		_, metrics, err := manager.HierarchyMeasured(context.Background())
		if !errors.Is(err, ErrUiAutomationDisconnected) || metrics.HTTP503 != expected || metrics.Fallback || metrics.EmptyTrees != 0 {
			t.Fatalf("metrics=%+v wanted physical 503s=%d, err=%v", metrics, expected, err)
		}
	}
}

func TestCaptureCountsEmptyProviderResultsBeforeSuccessfulFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/hierarchy" {
			_, _ = w.Write([]byte("<hierarchy/>"))
		}
	}))
	defer server.Close()
	fallback := &fakeHierarchyProvider{name: "legacy-9008", value: Snapshot{XML: "<hierarchy><node/></hierarchy>"}}
	manager := NewWithProviders(&novaExecutor{started: make(chan struct{})}, time.Second, fallback)
	if err := manager.ConfigureNova("nova", server.Listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	document, metrics, err := manager.HierarchyMeasured(context.Background())
	if err != nil || document != fallback.value.XML || metrics.HTTP503 != 0 || !metrics.Fallback || metrics.EmptyTrees != 2 {
		t.Fatalf("document=%q metrics=%+v err=%v", document, metrics, err)
	}
}
