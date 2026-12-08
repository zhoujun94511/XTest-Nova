package exploration

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zhoujun94511/xtest-nova/agent/internal/scrcpy"
)

type gestureDevice struct {
	fakeDevice
	calls        []string
	events       []scrcpy.Event
	mode         string
	rotation     string
	cancelOnLock context.CancelFunc
}

func (d *gestureDevice) InjectText(context.Context, string) error { return nil }
func (d *gestureDevice) InjectEvents(_ context.Context, events []scrcpy.Event) error {
	d.events = events
	return nil
}
func (d *gestureDevice) ForegroundActivity(context.Context) (string, error) {
	return "com.example/.Main", nil
}
func (d *gestureDevice) Run(ctx context.Context, name string, args ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	command := name + " " + strings.Join(args, " ")
	d.calls = append(d.calls, command)
	switch command {
	case "wm size":
		return "Physical size: 1080x2400", nil
	case "wm user-rotation":
		return d.mode, nil
	case "dumpsys input":
		return "SurfaceOrientation: " + d.rotation, nil
	case "wm user-rotation lock 1":
		d.rotation = "1"
		if d.cancelOnLock != nil {
			d.cancelOnLock()
		}
	case "wm user-rotation free", "wm user-rotation lock 0":
		d.rotation = "0"
	default:
		return "", errors.New("unexpected command " + command)
	}
	return "", nil
}

func TestAdvancedGesturesPreserveControlScopeAndRestoreRotation(t *testing.T) {
	for _, mode := range []string{"free", "lock 0"} {
		d := &gestureDevice{mode: mode, rotation: "0"}
		m := New(d, d, d, d)
		ctx, cancel := context.WithCancel(context.Background())
		d.cancelOnLock = cancel
		err := m.RunAdvancedGesture(ctx, "com.example", "com.example/com.example.Main", "rotate")
		cancel()
		if !errors.Is(err, context.Canceled) || d.calls[len(d.calls)-1] != "wm user-rotation "+mode {
			t.Fatalf("rotation %q not restored after cancellation: %v %v", mode, err, d.calls)
		}
		d.cancelOnLock = nil
		if err := m.RunAdvancedGesture(context.Background(), "com.example", "com.example/.Main", "rotate"); err != nil {
			t.Fatal(err)
		}
	}
	d := &gestureDevice{rotation: "1"}
	m := New(d, d, d, d)
	if err := m.RunAdvancedGesture(context.Background(), "com.example", "com.example/.Other", "pinch"); err == nil || len(d.events) != 0 {
		t.Fatal("stale gesture reached controller")
	}
	if err := m.RunAdvancedGesture(context.Background(), "com.example", "com.example/.Main", "pinch"); err != nil {
		t.Fatal(err)
	}
	if len(d.events) != 16 || d.events[0].Operation != "d" || d.events[15].Operation != "u" || d.events[0].ScreenWidth != 2400 || d.events[0].ScreenHeight != 1080 || d.events[0].Index == d.events[1].Index {
		t.Fatalf("invalid multi-touch sequence: %+v", d.events)
	}
}
