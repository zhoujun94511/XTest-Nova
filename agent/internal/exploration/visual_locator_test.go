package exploration

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBuiltinCornerIconLocatorDetectsTopRightCloseX(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 540, 1200))
	bg := color.RGBA{40, 60, 110, 255}
	for y := 0; y < 1200; y++ {
		for x := 0; x < 540; x++ {
			img.Set(x, y, bg)
		}
	}
	// Draw a crisp white 'X' icon centered at (510, 32) with 28x28 span.
	white := color.RGBA{255, 255, 255, 255}
	for d := -14; d <= 14; d++ {
		for w := -2; w <= 2; w++ {
			img.Set(510+d+w, 32+d, white)
			img.Set(510+d+w, 32-d, white)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	targets, err := (BuiltinCornerIconLocator{}).Locate(context.Background(), buf.Bytes(), IntentDismissAd)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(targets) == 0 {
		t.Fatal("expected top-right X icon target")
	}
	got := targets[0]
	if got.X < 495 || got.X > 525 || got.Y < 18 || got.Y > 46 {
		t.Fatalf("detected icon center (%d,%d) far from expected (510,32)", got.X, got.Y)
	}
}

func TestHTTPVisualLocatorAndChainFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("intent") != string(IntentPrimaryCTA) {
			t.Fatalf("unexpected intent: %s", r.URL.Query().Get("intent"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"targets":[{"x":772,"y":2352,"confidence":0.88,"label":"START","kind":"ocr_cta"}]}`))
	}))
	defer srv.Close()

	chain := &ChainedVisualLocator{
		Locators: []VisualLocator{
			&HTTPVisualLocator{Endpoint: srv.URL},
			BuiltinCornerIconLocator{},
		},
	}
	targets, err := chain.Locate(context.Background(), []byte("fake-png"), IntentPrimaryCTA)
	if err != nil || len(targets) != 1 || targets[0].Label != "START" || targets[0].X != 772 {
		t.Fatalf("unexpected targets=%+v err=%v", targets, err)
	}
}

type fakeDirectVisual struct {
	locateResp []byte
	locateErr  error
	released   bool
}

func (f *fakeDirectVisual) LocateVisual(_ context.Context, _ string) ([]byte, error) {
	return f.locateResp, f.locateErr
}

func (f *fakeDirectVisual) ReleaseVisual(_ context.Context) error {
	f.released = true
	return nil
}

func TestDirectVisualEmptyResponseSkipsRedundantScreencapAndReleases(t *testing.T) {
	m := New(nil, nil, nil)
	direct := &fakeDirectVisual{locateResp: []byte(`{"targets":[],"elapsedMs":12,"ocrReady":true}`)}
	m.SetDirectVisualLocator(direct)
	screencapCalls := 0
	m.SetFrameSource(FrameSourceFunc(func(context.Context) ([]byte, error) {
		screencapCalls++
		return []byte("should-not-capture"), nil
	}))
	if _, ok := m.locateVisualAction(context.Background(), &runLoop{}, "com.example/.Ad", IntentDismissAd, nil); ok {
		t.Fatal("expected no target for empty direct vision response")
	}
	if screencapCalls != 0 {
		t.Fatalf("expected 0 redundant screencap calls when direct vision succeeded, got %d", screencapCalls)
	}
	m.releaseDirectVisual()
	if !direct.released {
		t.Fatal("expected ReleaseVisual to be invoked on session cleanup")
	}
}
