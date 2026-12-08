package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrFastActionUnsupported indicates that the running Nova UiAutomator
// instrumentation is either inactive or an older signed build that does not
// expose POST /v1/action, so callers should fall back to shell input.
var ErrFastActionUnsupported = errors.New("nova fast action endpoint unavailable")

var fastActionHTTPClient = &http.Client{}

func (m *Manager) InjectTap(ctx context.Context, x, y int) error {
	return m.injectAction(ctx, fmt.Sprintf(`{"type":"tap","x":%d,"y":%d}`, x, y), 2*time.Second)
}

func (m *Manager) InjectSwipe(ctx context.Context, x1, y1, x2, y2, durationMs int) error {
	timeout := max(2*time.Second, time.Duration(durationMs)*time.Millisecond+1500*time.Millisecond)
	return m.injectAction(ctx, fmt.Sprintf(`{"type":"swipe","x":%d,"y":%d,"endX":%d,"endY":%d,"durationMs":%d}`, x1, y1, x2, y2, durationMs), timeout)
}

func (m *Manager) InjectBack(ctx context.Context) error {
	return m.injectAction(ctx, `{"type":"key","keyCode":4}`, 2*time.Second)
}

func (m *Manager) InjectKey(ctx context.Context, keyCode int) error {
	return m.injectAction(ctx, fmt.Sprintf(`{"type":"key","keyCode":%d}`, keyCode), 2*time.Second)
}

func (m *Manager) InjectClickNode(ctx context.Context, x, y int) error {
	return m.injectAction(ctx, fmt.Sprintf(`{"type":"click_node","x":%d,"y":%d}`, x, y), 2*time.Second)
}

func (m *Manager) InjectSetText(ctx context.Context, x, y int, text string) error {
	payload, err := json.Marshal(struct {
		Type string `json:"type"`
		X    int    `json:"x"`
		Y    int    `json:"y"`
		Text string `json:"text"`
	}{
		Type: "set_text",
		X:    x,
		Y:    y,
		Text: text,
	})
	if err != nil {
		return err
	}
	return m.injectAction(ctx, string(payload), 3*time.Second)
}

func (m *Manager) injectAction(ctx context.Context, body string, timeout time.Duration) error {
	m.mu.Lock()
	running := m.running
	address := m.novaAddress
	token := m.novaToken
	gen := m.generation
	unsupported := m.novaActionUnsupportedGen == gen && gen > 0
	m.mu.Unlock()
	if !running || address == "" || token == "" || unsupported {
		return ErrFastActionUnsupported
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, "http://"+address+"/v1/action", strings.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := fastActionHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		m.mu.Lock()
		if m.generation == gen {
			m.novaActionUnsupportedGen = gen
		}
		m.mu.Unlock()
		return ErrFastActionUnsupported
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("nova action status %d", resp.StatusCode)
	}
	return nil
}

// LocateVisual queries NovaInstrumentation's in-process on-device vision
// endpoint (GET /v1/vision/locate?intent=...) which captures a Bitmap directly
// via UiAutomation and runs PP-OCRv3 ONNX + CornerCV/CanvasCV with zero PNG
// transfer overhead.
func (m *Manager) LocateVisual(ctx context.Context, intent string) ([]byte, error) {
	m.mu.Lock()
	running := m.running
	address := m.novaAddress
	token := m.novaToken
	gen := m.generation
	unsupported := m.novaVisionUnsupportedGen == gen && gen > 0
	m.mu.Unlock()
	if !running || address == "" || token == "" || unsupported {
		return nil, ErrFastActionUnsupported
	}
	reqCtx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+address+"/v1/vision/locate?intent="+url.QueryEscape(intent), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := fastActionHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		m.mu.Lock()
		if m.generation == gen {
			m.novaVisionUnsupportedGen = gen
		}
		m.mu.Unlock()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, ErrFastActionUnsupported
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("nova vision status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 256*1024))
}

// ReleaseVisual explicitly unloads the lazy-loaded ONNX sessions inside
// NovaInstrumentation when an exploration session stops so native memory is
// reclaimed immediately instead of waiting for the idle timeout.
func (m *Manager) ReleaseVisual(ctx context.Context) error {
	m.mu.Lock()
	running := m.running
	address := m.novaAddress
	token := m.novaToken
	gen := m.generation
	unsupported := m.novaVisionUnsupportedGen == gen && gen > 0
	m.mu.Unlock()
	if !running || address == "" || token == "" || unsupported {
		return nil
	}
	// Allow enough budget for an in-flight OCR inference on the single-threaded
	// NovaInstrumentation server to finish before /v1/vision/release is handled.
	reqCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, "http://"+address+"/v1/vision/release", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := fastActionHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}
