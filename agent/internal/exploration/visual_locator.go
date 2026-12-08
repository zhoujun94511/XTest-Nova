package exploration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// VisualIntent describes the generic visual target category requested by the
// exploration engine when accessibility trees are missing or opaque.
type VisualIntent string

const (
	IntentDismissAd  VisualIntent = "dismiss_ad"
	IntentPrimaryCTA VisualIntent = "primary_cta"
	IntentCanvasPlay VisualIntent = "canvas_play"
)

// VisualTarget represents a candidate tap target located directly from pixels
// (either by the built-in corner icon detector or an external on-device OCR/UI
// detection sidecar).
type VisualTarget struct {
	X          int     `json:"x"`
	Y          int     `json:"y"`
	Width      int     `json:"width,omitempty"`
	Height     int     `json:"height,omitempty"`
	Confidence float64 `json:"confidence"`
	Label      string  `json:"label,omitempty"`
	Kind       string  `json:"kind,omitempty"` // e.g. "corner_icon", "ocr_cta", "ocr_dismiss", "canvas_object"
}

// VisualLocator abstracts on-device visual element localization so the core
// Go exploration engine remains decoupled from any specific ML runtime.
type VisualLocator interface {
	Locate(ctx context.Context, pngBytes []byte, intent VisualIntent) ([]VisualTarget, error)
}

// DirectVisualSource queries an in-process instrumentation vision engine (such
// as NovaInstrumentation on 127.0.0.1:9009) that captures its own in-memory
// Bitmap directly without needing Go to capture or transfer a PNG.
type DirectVisualSource interface {
	LocateVisual(ctx context.Context, intent string) ([]byte, error)
}

// DirectVisualReleaser is optionally implemented by a DirectVisualSource to
// unload native on-device vision models when an exploration session ends.
type DirectVisualReleaser interface {
	ReleaseVisual(ctx context.Context) error
}

// DefaultVisionEndpoint is the local loopback endpoint for the optional
// standalone on-device vision sidecar (PP-OCR + UI icon detector).
const DefaultVisionEndpoint = "http://127.0.0.1:9010/v1/vision/locate"

// HTTPVisualLocator queries an optional on-device/LAN vision sidecar over HTTP.
// Failures or timeouts are non-fatal so callers fall back cleanly.
type HTTPVisualLocator struct {
	Endpoint string
	Client   *http.Client
}

type visionLocateResponse struct {
	Targets []VisualTarget `json:"targets"`
}

var defaultVisionHTTPClient = &http.Client{Timeout: 1500 * time.Millisecond}

func (l *HTTPVisualLocator) Locate(ctx context.Context, pngBytes []byte, intent VisualIntent) ([]VisualTarget, error) {
	if l == nil || strings.TrimSpace(l.Endpoint) == "" || len(pngBytes) == 0 {
		return nil, nil
	}
	client := l.Client
	if client == nil {
		client = defaultVisionHTTPClient
	}
	targetURL := l.Endpoint
	if sep := "?"; strings.Contains(targetURL, "?") {
		sep = "&"
		targetURL += sep + "intent=" + url.QueryEscape(string(intent))
	} else {
		targetURL += sep + "intent=" + url.QueryEscape(string(intent))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(pngBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "image/png")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("vision sidecar HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return nil, err
	}
	var parsed visionLocateResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	return parsed.Targets, nil
}

// ChainedVisualLocator tries locators in order and returns the first non-empty
// result set.
type ChainedVisualLocator struct {
	Locators []VisualLocator
}

func (c *ChainedVisualLocator) Locate(ctx context.Context, pngBytes []byte, intent VisualIntent) ([]VisualTarget, error) {
	if c == nil || len(pngBytes) == 0 {
		return nil, nil
	}
	var lastErr error
	for _, loc := range c.Locators {
		if loc == nil {
			continue
		}
		targets, err := loc.Locate(ctx, pngBytes, intent)
		if err != nil {
			lastErr = err
			continue
		}
		if len(targets) > 0 {
			return targets, nil
		}
	}
	return nil, lastErr
}

// BuiltinCornerIconLocator is a zero-dependency, pure-Go computer-vision
// detector that scans only the top-left and top-right 16% corner bands of a
// PNG screenshot for compact high-contrast dismiss/skip icons (X, >|, <).
// It stops decoding the PNG after the top 16% scanlines so it runs in a few
// milliseconds with minimal memory on-device.
type BuiltinCornerIconLocator struct{}

func (BuiltinCornerIconLocator) Locate(_ context.Context, pngBytes []byte, intent VisualIntent) ([]VisualTarget, error) {
	if intent != IntentDismissAd && intent != IntentPrimaryCTA {
		return nil, nil
	}
	w, h, topH, luma, ok := decodePNGTopBandLuma(pngBytes, 16)
	if !ok || w < 300 || h < 500 || topH < 32 {
		return nil, nil
	}
	// Downsample by factor ds so corner ROI processing stays ultra-fast (<5ms).
	ds := max(1, w/540)
	sw, sh := w/ds, topH/ds
	if sw < 64 || sh < 16 {
		return nil, nil
	}
	gray := make([]uint8, sw*sh)
	for y := 0; y < sh; y++ {
		sy := y * ds
		rowOff := sy * w
		dstOff := y * sw
		for x := 0; x < sw; x++ {
			gray[dstOff+x] = luma[rowOff+x*ds]
		}
	}

	// Scan top-right (78%..100%) and top-left (0..22%) corner ROIs.
	type roi struct {
		label          string
		x0, x1         int
		preferRightEnd bool
	}
	rois := []roi{
		{label: "top_right_corner_icon", x0: (sw * 78) / 100, x1: sw, preferRightEnd: true},
		{label: "top_left_corner_icon", x0: 0, x1: (sw * 22) / 100, preferRightEnd: false},
	}

	minIcon := max(10, (sw*25)/1000) // >= 2.5% screen width
	maxIcon := max(24, (sw*14)/100)  // <= 14% screen width

	var targets []VisualTarget
	for _, r := range rois {
		rw := r.x1 - r.x0
		if rw < 16 {
			continue
		}
		// Compute Sobel gradient edge mask inside ROI.
		edge := make([]uint8, rw*sh)
		for y := 1; y < sh-1; y++ {
			for x := 1; x < rw-1; x++ {
				gx := int(gray[y*sw+r.x0+x+1]) - int(gray[y*sw+r.x0+x-1])
				gy := int(gray[(y+1)*sw+r.x0+x]) - int(gray[(y-1)*sw+r.x0+x])
				if gx < 0 {
					gx = -gx
				}
				if gy < 0 {
					gy = -gy
				}
				if gx+gy >= 55 {
					edge[y*rw+x] = 1
				}
			}
		}
		// 3x3 dilation (2 passes) to bridge thin X / >| strokes into one blob.
		edge = dilateBinary(edge, rw, sh, 2)

		// Connected components (4-connected flood fill).
		visited := make([]uint8, rw*sh)
		queue := make([]int, 0, 256)
		bestScore := -1
		var best VisualTarget
		for y := 0; y < sh; y++ {
			for x := 0; x < rw; x++ {
				idx := y*rw + x
				if edge[idx] == 0 || visited[idx] != 0 {
					continue
				}
				visited[idx] = 1
				queue = append(queue[:0], idx)
				minX, maxX, minY, maxY := x, x, y, y
				pixels := 0
				for len(queue) > 0 {
					cur := queue[0]
					queue = queue[1:]
					pixels++
					cx, cy := cur%rw, cur/rw
					if cx < minX {
						minX = cx
					}
					if cx > maxX {
						maxX = cx
					}
					if cy < minY {
						minY = cy
					}
					if cy > maxY {
						maxY = cy
					}
					if cx > 0 && edge[cur-1] != 0 && visited[cur-1] == 0 {
						visited[cur-1] = 1
						queue = append(queue, cur-1)
					}
					if cx+1 < rw && edge[cur+1] != 0 && visited[cur+1] == 0 {
						visited[cur+1] = 1
						queue = append(queue, cur+1)
					}
					if cy > 0 && edge[cur-rw] != 0 && visited[cur-rw] == 0 {
						visited[cur-rw] = 1
						queue = append(queue, cur-rw)
					}
					if cy+1 < sh && edge[cur+rw] != 0 && visited[cur+rw] == 0 {
						visited[cur+rw] = 1
						queue = append(queue, cur+rw)
					}
				}
				bw, bh := maxX-minX+1, maxY-minY+1
				if bw < minIcon || bh < minIcon || bw > maxIcon || bh > maxIcon {
					continue
				}
				if bw*100 < bh*55 || bw*100 > bh*185 {
					continue
				}
				// Require reasonable fill density (reject tiny isolated specks).
				if pixels < (bw*bh)/8 {
					continue
				}
				fullX := (r.x0 + (minX+maxX)/2) * ds
				fullY := ((minY + maxY) / 2) * ds
				edgeDist := fullY
				if r.preferRightEnd {
					edgeDist += w - fullX
				} else {
					edgeDist += fullX
				}
				score := 10000 - edgeDist
				if score > bestScore {
					bestScore = score
					best = VisualTarget{
						X:          fullX,
						Y:          fullY,
						Width:      bw * ds,
						Height:     bh * ds,
						Confidence: 0.72,
						Label:      r.label,
						Kind:       "corner_icon",
					}
				}
			}
		}
		if bestScore >= 0 {
			targets = append(targets, best)
		}
	}
	sort.SliceStable(targets, func(i, j int) bool {
		return targets[i].Confidence > targets[j].Confidence
	})
	return targets, nil
}

func dilateBinary(src []uint8, w, h, passes int) []uint8 {
	cur := src
	for p := 0; p < passes; p++ {
		next := make([]uint8, len(cur))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				if cur[y*w+x] != 0 {
					for dy := -1; dy <= 1; dy++ {
						ny := y + dy
						if ny < 0 || ny >= h {
							continue
						}
						for dx := -1; dx <= 1; dx++ {
							nx := x + dx
							if nx >= 0 && nx < w {
								next[ny*w+nx] = 1
							}
						}
					}
				}
			}
		}
		cur = next
	}
	return cur
}

// decodePNGTopBandLuma streams only the top pct% scanlines of an 8-bit RGB/RGBA
// PNG into a flat luminance buffer without linking Go's image/png package.
func decodePNGTopBandLuma(pngBytes []byte, pct int) (width, height, bandH int, luma []uint8, ok bool) {
	width, height, bandH, ok = streamPNGScanlines(pngBytes, 1, 1, func(_, h int) int {
		return (h * pct) / 100
	}, func(y, w, h, bpp int, curr []byte) {
		if luma == nil {
			rows := (h * pct) / 100
			if rows < 1 {
				rows = 1
			}
			if rows > h {
				rows = h
			}
			luma = make([]uint8, w*rows)
		}
		rowOff := y * w
		for x := 0; x < w; x++ {
			off := x * bpp
			r, g, b := uint32(curr[off]), uint32(curr[off+1]), uint32(curr[off+2])
			luma[rowOff+x] = uint8((299*r + 587*g + 114*b) / 1000)
		}
	})
	if !ok {
		return 0, 0, 0, nil, false
	}
	return width, height, bandH, luma, true
}

// locateVisualAction queries the on-device locator, which runs corner-icon
// detection before PP-OCRv3 and skips the models when a corner icon hits.
// A direct miss falls back to the built-in corner detector. Page exclusions
// and per-activity coordinate cooldowns still apply. Must be called with m.mu UNLOCKED.
func (m *Manager) locateVisualAction(ctx context.Context, loop *runLoop, activity string, intent VisualIntent, page *pageExclusions) (Action, bool) {
	m.mu.Lock()
	direct := m.directVisual
	source := m.frameSource
	locator := m.visualLocator
	m.mu.Unlock()
	var targets []VisualTarget
	directHandled := false
	if direct != nil {
		if raw, err := direct.LocateVisual(ctx, string(intent)); err == nil && len(raw) > 0 {
			var parsed visionLocateResponse
			if json.Unmarshal(raw, &parsed) == nil {
				// Direct in-process vision already ran PP-OCR + CornerCV + CanvasCV;
				// do not redundantly invoke screencap -p when it legitimately found 0 targets.
				directHandled = true
				targets = parsed.Targets
			}
		}
	}
	if !directHandled && source != nil && locator != nil {
		captureCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		pngBytes, err := source.CapturePNG(captureCtx)
		cancel()
		if err == nil && len(pngBytes) > 0 {
			locateCtx, cancelLoc := context.WithTimeout(ctx, 2*time.Second)
			found, locErr := locator.Locate(locateCtx, pngBytes, intent)
			cancelLoc()
			if locErr == nil {
				targets = found
			}
		}
	}
	if len(targets) == 0 {
		return Action{}, false
	}
	const visualCellCooldownSteps = 8
	if loop != nil {
		if loop.visualTriedActivity != activity {
			loop.visualTriedActivity = activity
			loop.visualTried = make(map[[3]int]int)
		}
		if loop.visualTried == nil {
			loop.visualTried = make(map[[3]int]int)
		}
	}
	intentCode := 1
	if intent == IntentDismissAd {
		intentCode = 2
	}
	for _, t := range targets {
		if t.X <= 0 || t.Y <= 0 || t.Confidence < 0.45 {
			continue
		}
		cell := [3]int{intentCode, t.X / 40, t.Y / 40}
		if loop != nil {
			if lastStep, seen := loop.visualTried[cell]; seen && loop.actionAttemptNumber-lastStep < visualCellCooldownSteps {
				continue
			}
		}
		halfW := max(20, t.Width/2)
		halfH := max(20, t.Height/2)
		candidate := Action{
			ID:          fmt.Sprintf("visual:%s:%d:%d", intent, t.X, t.Y),
			Type:        "tap",
			X:           t.X,
			Y:           t.Y,
			Text:        t.Label,
			Description: firstNonEmpty(t.Kind, "visual_locator_target"),
			Policy:      "visual_locator_fallback",
			Bounds:      Bounds{Left: max(0, t.X-halfW), Top: max(0, t.Y-halfH), Right: t.X + halfW, Bottom: t.Y + halfH},
		}
		if intent == IntentDismissAd {
			candidate.SpecialKind = "ad"
			candidate.Policy = policyDismiss
			candidate.Recovery = true
			candidate.AdCandidateSource = "visual_locator_dismiss"
		}
		if page != nil && page.blocks(candidate) {
			continue
		}
		if loop != nil {
			loop.visualTried[cell] = loop.actionAttemptNumber
		}
		return candidate, true
	}
	return Action{}, false
}

func (m *Manager) releaseDirectVisual() {
	m.mu.Lock()
	direct := m.directVisual
	m.mu.Unlock()
	releaser, ok := direct.(DirectVisualReleaser)
	if !ok || releaser == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4500*time.Millisecond)
	defer cancel()
	_ = releaser.ReleaseVisual(ctx)
}
