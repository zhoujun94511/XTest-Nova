package runner

import (
	"bytes"
	"context"
	"testing"
	"time"
)

func TestANRFrameTimingAndConsumption(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		age  time.Duration
		from string
	}{
		{59 * time.Second, "slow_observation_cache"},
		{time.Minute, "expired_cache"},
		{-time.Second, ""},
	} {
		c := &slowANRFrame{data: []byte("frame"), at: now.Add(-tc.age)}
		data, at, from := c.take(now)
		if from != tc.from || from == "slow_observation_cache" && (!bytes.Equal(data, []byte("frame")) || !at.Equal(now.Add(-tc.age))) {
			t.Fatalf("frame age %v returned %s at %v", tc.age, from, at)
		}
		if _, _, from := c.take(now); from != "" {
			t.Fatalf("frame reused after consumption: %s", from)
		}
	}
	l := newLiveIncidentCapture("com.example", now, t.TempDir(), pngScreenshot{}, nil)
	l.slowFrame.data, l.slowFrame.at = []byte("anr only"), now
	_, _, origin, err := l.incidentFrame(context.Background(), IncidentScreenshot{Kind: "java_crash", IncidentAt: now})
	if err != nil || origin != "live" || l.slowFrame.data == nil {
		t.Fatalf("crash used cached ANR frame, origin=%q error=%v", origin, err)
	}
}

type slowDurations []time.Duration

func (d *slowDurations) NoteSlowObservation(v time.Duration) { *d = append(*d, v) }

func TestSlowObservationWriterAcceptsOnlyTargetSlowEvents(t *testing.T) {
	var out slowDurations
	w := slowObservationWriter{stream: &out, pkg: "com.example"}
	w.Write([]byte(`{"state":"slow_obs`))
	w.Write([]byte("ervation\",\"package\":\"com.example\",\"activity\":\"com.example/.Home\",\"elapsedMillis\":10501}\n"))
	w.Write([]byte("{\"state\":\"slow_observation\",\"package\":\"com.example\",\"activity\":\"other/.Home\",\"elapsedMillis\":20000}\n"))
	w.Write([]byte("{\"state\":\"slow_observation\",\"package\":\"com.example\",\"activity\":\"com.example/.Home\",\"elapsedMillis\":10000}\n"))
	if len(out) != 1 || out[0] != 10501*time.Millisecond {
		t.Fatalf("durations %v", out)
	}
}
