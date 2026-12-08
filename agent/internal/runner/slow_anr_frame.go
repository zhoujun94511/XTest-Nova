package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// A slow acquisition can precede Android's ANR report. Retain at most one
// frame in memory until an ANR consumes it or the session closes.
type slowANRFrame struct {
	mu              sync.Mutex
	data            []byte
	at              time.Time
	pending, closed bool
	generation      uint64
}

func (s *IncidentLog) NoteSlowObservation(elapsed time.Duration) {
	if s == nil || elapsed <= 10*time.Second {
		return
	}
	l := s.writer.incidents
	if l != nil && l.source != nil {
		l.slowFrame.remember(l.source)
	}
}

func (c *slowANRFrame) remember(source ScreenshotSource) {
	c.mu.Lock()
	if c.closed || c.pending || time.Since(c.at) < time.Minute {
		c.mu.Unlock()
		return
	}
	c.pending = true
	generation := c.generation
	c.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), finalScreenshotTimeout)
		defer cancel()
		data, err := source.Screenshot(ctx)
		at := time.Now().UTC()
		c.mu.Lock()
		defer c.mu.Unlock()
		c.pending = false
		if !c.closed && generation == c.generation && err == nil && bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
			c.data, c.at = data, at
		}
	}()
}

func (c *slowANRFrame) take(incident time.Time) ([]byte, time.Time, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.generation++
	data, at := c.data, c.at
	c.data, c.at = nil, time.Time{}
	if len(data) == 0 || at.After(incident) {
		return nil, time.Time{}, ""
	}
	if incident.Sub(at) >= time.Minute {
		return nil, time.Time{}, "expired_cache"
	}
	return data, at, "slow_observation_cache"
}

func (c *slowANRFrame) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.data = nil
}

func (l *liveIncidentCapture) incidentFrame(ctx context.Context, ev IncidentScreenshot) ([]byte, time.Time, string, error) {
	if ev.Kind == "anr" {
		if data, at, origin := l.slowFrame.take(ev.IncidentAt); origin != "" {
			return data, at, origin, nil
		}
	}
	data, err := l.source.Screenshot(ctx)
	return data, time.Now().UTC(), "live", err
}

// Stdout/stderr share a single os/exec writer. Chunk boundaries do not
// necessarily coincide with Java's JSONL records.
type slowObservationWriter struct {
	stream  interface{ NoteSlowObservation(time.Duration) }
	pkg     string
	partial []byte
	discard bool
}

func (w *slowObservationWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		size := len(p)
		if i >= 0 {
			size = i
		}
		if len(w.partial)+size > 4096 {
			w.discard = true
		}
		if !w.discard {
			w.partial = append(w.partial, p[:size]...)
		}
		if i < 0 {
			break
		}
		if !w.discard && bytes.Contains(w.partial, []byte(`"slow_observation"`)) {
			var e struct {
				State, Package, Activity string
				ElapsedMillis            int64
			}
			if json.Unmarshal(w.partial, &e) == nil && e.State == "slow_observation" && e.Package == w.pkg &&
				strings.HasPrefix(e.Activity, w.pkg+"/") && e.ElapsedMillis > 10000 && e.ElapsedMillis <= int64((24*time.Hour)/time.Millisecond) {
				w.stream.NoteSlowObservation(time.Duration(e.ElapsedMillis) * time.Millisecond)
			}
		}
		w.partial, w.discard = w.partial[:0], false
		p = p[i+1:]
	}
	return n, nil
}
