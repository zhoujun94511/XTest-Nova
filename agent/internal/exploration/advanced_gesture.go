package exploration

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/scrcpy"
	"github.com/zhoujun94511/xtest-nova/agent/internal/sessionpolicy"
	"github.com/zhoujun94511/xtest-nova/agent/internal/system"
)

// RunAdvancedGesture executes a gesture requested by the owning explorer or
// an authorized Runner. Both callers gate these actions on the session policy.
func (m *Manager) RunAdvancedGesture(parent context.Context, pkg, activity, kind string) error {
	if m == nil || m.foreground == nil || m.executor == nil || activity == "" || !strings.HasPrefix(activity, pkg+"/") {
		return errors.New("foreground component required for advanced gesture")
	}
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	verify := func() error {
		foreground, current, _, err := m.currentForeground(ctx)
		if err != nil {
			return err
		}
		if foreground != pkg || sessionpolicy.Canonical(current) != sessionpolicy.Canonical(activity) {
			return errors.New("advanced gesture target is no longer foreground")
		}
		return m.beforeInput(ctx)
	}
	if err := verify(); err != nil {
		return err
	}
	switch kind {
	case "pinch":
		injector, ok := m.textInjector.(interface {
			InjectEvents(context.Context, []scrcpy.Event) error
		})
		if !ok {
			return errors.New("multi-touch controller unavailable")
		}
		size, err := m.executor.Run(ctx, "wm", "size")
		if err != nil {
			return err
		}
		width, height, valid := screenSize(size)
		if !valid || width > 65535 || height > 65535 {
			return errors.New("current display dimensions unavailable")
		}
		rotation, err := system.New(m.executor, 2*time.Second).Rotation(ctx)
		if err != nil {
			return err
		}
		if rotation%2 == 1 {
			width, height = height, width
		}
		if err = verify(); err != nil {
			return err
		}
		recordIncidentInput(ctx, activity, "pinch", 0, 0)
		return injector.InjectEvents(ctx, pinchEvents(width, height))
	case "rotate":
		return m.rotateAndRestore(ctx, func() error {
			if err := verify(); err != nil {
				return err
			}
			recordIncidentInput(ctx, activity, "rotate", 0, 0)
			return nil
		})
	default:
		return fmt.Errorf("unknown advanced gesture %q", kind)
	}
}

func pinchEvents(width, height int) []scrcpy.Event {
	var events []scrcpy.Event
	pair := func(op string, spread float64, delay int) {
		events = append(events,
			scrcpy.Event{ScreenWidth: width, ScreenHeight: height, Operation: op, Index: 0, PercentX: 0.5 - spread, PercentY: 0.5, Milliseconds: delay},
			scrcpy.Event{ScreenWidth: width, ScreenHeight: height, Operation: op, Index: 1, PercentX: 0.5 + spread, PercentY: 0.5},
		)
	}
	pair("d", 0.05, 0)
	for i := 1; i <= 6; i++ {
		pair("m", 0.05+float64(i)*0.025, 32)
	}
	pair("u", 0.20, 0)
	return events
}

func (m *Manager) rotateAndRestore(ctx context.Context, verify func() error) (err error) {
	original, err := m.executor.Run(ctx, "wm", "user-rotation")
	if err != nil {
		return err
	}
	restore := strings.Fields(original)
	free := len(restore) == 1 && restore[0] == "free"
	locked := len(restore) == 2 && restore[0] == "lock" && len(restore[1]) == 1 && strings.Contains("0123", restore[1])
	if !free && !locked {
		return fmt.Errorf("unrecognized user rotation mode %q", strings.TrimSpace(original))
	}
	display := system.New(m.executor, 2*time.Second)
	before, err := display.Rotation(ctx)
	if err != nil {
		return err
	}
	if err = verify(); err != nil {
		return err
	}
	// Restore the original policy even on timeout, cancellation, or if the
	// wm process exits after the Binder call but before reporting success.
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		args := append([]string{"user-rotation"}, restore...)
		if _, restoreErr := m.executor.Run(cleanup, "wm", args...); restoreErr != nil {
			err = errors.Join(err, fmt.Errorf("restore user rotation: %w", restoreErr))
		}
	}()
	target := (before + 1) % 4
	if _, err = m.executor.Run(ctx, "wm", "user-rotation", "lock", strconv.Itoa(target)); err != nil {
		return err
	}
	for {
		actual, readErr := display.Rotation(ctx)
		if readErr != nil {
			return readErr
		}
		if actual == target {
			return nil
		}
		if err := waitAction(ctx, 150*time.Millisecond); err != nil {
			return fmt.Errorf("display did not rotate to %d: %w", target, err)
		}
	}
}
