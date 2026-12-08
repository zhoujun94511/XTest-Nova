package recordreplay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/artifacts"
	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/scrcpy"
	"github.com/zhoujun94511/xtest-nova/agent/internal/sessionpolicy"
	"github.com/zhoujun94511/xtest-nova/agent/internal/system"
)

func (m *Manager) ensureReplayForeground(ctx context.Context, target string) error {
	deadline := time.Now().Add(12 * time.Second)
	last := ""
	cachedWidth, cachedHeight := 0, 0
	for {
		foreground, err := m.foreground.ForegroundPackage(ctx)
		if err != nil {
			return err
		}
		last = foreground
		if foreground == target {
			return nil
		}
		if !isPermissionController(foreground) {
			return fmt.Errorf("target package is not foreground: %s", foreground)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("target package is not foreground: %s", last)
		}
		cachedWidth, cachedHeight = m.tryDismissPermissionDialog(ctx, cachedWidth, cachedHeight)
		if err = waitContext(ctx, 500*time.Millisecond); err != nil {
			return err
		}
	}
}

func (m *Manager) tryDismissPermissionDialog(ctx context.Context, cachedWidth, cachedHeight int) (int, int) {
	if m.hierarchy == nil || m.executor == nil {
		return cachedWidth, cachedHeight
	}
	observation, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	document, err := m.hierarchy.Hierarchy(observation)
	cancel()
	if err != nil || document == "" {
		return cachedWidth, cachedHeight
	}
	width, height := cachedWidth, cachedHeight
	if width < 1 || height < 1 {
		width, height, err = m.displaySize(ctx)
		if err != nil {
			return 0, 0
		}
	}
	point, ok := permissionAllowPoint(document, width, height)
	if !ok {
		return width, height
	}
	_, _ = m.executor.Run(ctx, "input", "tap", strconv.Itoa(pixel(point.X, width)), strconv.Itoa(pixel(point.Y, height)))
	return width, height
}

func compatibleDisplay(recordedWidth, recordedHeight, currentWidth, currentHeight int) error {
	recordedLandscape := recordedWidth > recordedHeight
	currentLandscape := currentWidth > currentHeight
	if recordedLandscape != currentLandscape {
		return fmt.Errorf("display orientation differs from recording: recorded=%dx%d current=%dx%d", recordedWidth, recordedHeight, currentWidth, currentHeight)
	}
	recordedAspect := float64(max(recordedWidth, recordedHeight)) / float64(min(recordedWidth, recordedHeight))
	currentAspect := float64(max(currentWidth, currentHeight)) / float64(min(currentWidth, currentHeight))
	if math.Abs(recordedAspect-currentAspect)/recordedAspect > 0.10 {
		return fmt.Errorf("display aspect ratio differs from recording: recorded=%dx%d current=%dx%d", recordedWidth, recordedHeight, currentWidth, currentHeight)
	}
	return nil
}

func (m *Manager) runReplay(ctx context.Context, config ReplayConfig, done chan struct{}) {
	defer close(done)
	if config.ScreenOff != nil {
		watched, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		ctx = watched
		if config.ScreenOff(ctx) {
			cancel(errScreenOff)
		} else {
			go watchReplayScreen(ctx, config.ScreenOff, cancel)
		}
	}
	finish := func(reason string, err error) {
		if errors.Is(context.Cause(ctx), errScreenOff) || errors.Is(err, errScreenOff) {
			m.finishReplay("screen_off", nil)
			return
		}
		m.finishReplay(reason, err)
	}
	if ctx.Err() != nil {
		finish("stopped", ctx.Err())
		return
	}
	if config.CollectPerformance {
		m.startReplayPerf(ctx, config.Case.Package)
	}
	for cycle := 1; config.Loops < 0 || cycle <= config.Loops; cycle++ {
		m.mu.Lock()
		m.replay.Cycle = cycle
		m.replay.Loops = config.Loops
		m.mu.Unlock()
		timelineStart := time.Now()
		startIndex := 0
		if cycle == 1 || config.EndBefore > 0 {
			startIndex = config.ResumeFrom
		}
		baseOffset := int64(0)
		if startIndex < len(config.Case.Actions) {
			baseOffset = config.Case.Actions[startIndex].OffsetMillis
		}
		end := len(config.Case.Actions)
		if config.EndBefore > 0 {
			end = config.EndBefore
		}
		for index := startIndex; index < end; index++ {
			action := config.Case.Actions[index]
			stepID := fmt.Sprintf("%s:cycle-%04d:step-%06d", config.RequestID, cycle, index+1)
			observationID := fmt.Sprintf("case:%s:%d:%d", strings.TrimPrefix(config.CaseFingerprint, "sha256:"), cycle, index)
			actionBytes, _ := json.Marshal(action)
			actionHash := sha256.Sum256(actionBytes)
			receipt, duplicate, receiptErr := m.replayReceipts.Accept(execution.ActionReceipt{StepID: stepID, ObservationID: observationID, SourceFingerprint: config.CaseFingerprint, ActionFingerprint: hex.EncodeToString(actionHash[:])})
			if receiptErr != nil {
				finish("safety_stop", receiptErr)
				return
			}
			if duplicate {
				if receipt.Status == execution.ReceiptFailed || receipt.Status == execution.ReceiptRejected {
					finish("input_failed", errors.New(receipt.Error))
					return
				}
				continue
			}
			target := timelineStart.Add(time.Duration(float64(action.OffsetMillis-baseOffset)/config.Speed) * time.Millisecond)
			delay := time.Until(target)
			if delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					m.replayReceipts.Finish(stepID, execution.ReceiptRejected, "stopped_before_input", context.Cause(ctx).Error(), "", "")
					finish("stopped", nil)
					return
				case <-timer.C:
				}
			}
			if foregroundErr := m.ensureReplayForeground(ctx, config.Case.Package); foregroundErr != nil {
				m.replayReceipts.Finish(stepID, execution.ReceiptRejected, "foreground_check_failed", foregroundErr.Error(), "", "")
				finish("safety_stop", foregroundErr)
				return
			}
			var width, height int
			if action.usesCoordinates() {
				var displayErr error
				width, height, displayErr = m.replayDisplay(ctx, config.Case)
				if displayErr != nil {
					reason := "display_unavailable"
					if errors.Is(displayErr, errDisplayIncompatible) {
						reason = "display_incompatible"
					}
					m.replayReceipts.Finish(stepID, execution.ReceiptRejected, reason, displayErr.Error(), "", "")
					finish(reason, displayErr)
					return
				}
			}
			if config.StrictTarget && hasGuideTarget(action) {
				bounds, ok := m.guideBounds(ctx, config.Case.Package, action.Target, width, height)
				if !ok || !action.relocate(bounds) {
					m.replayReceipts.Finish(stepID, execution.ReceiptRejected, "target_not_ready", "", "", "")
					finish("target_not_ready", nil)
					return
				}
			} else if action.Target != nil && m.hierarchy != nil && (action.Type == "tap" || action.Type == "double_tap" || action.Type == "long_press" || action.Type == "swipe") {
				observationContext, cancelObservation := context.WithTimeout(ctx, 750*time.Millisecond)
				document, hierarchyErr := m.hierarchy.Hierarchy(observationContext)
				cancelObservation()
				if hierarchyErr == nil {
					relocated, match := relocateTarget(document, config.Case.Package, *action.Target, width, height)
					if match == targetUnavailable || (match == targetLocated && !action.relocate(relocated)) {
						m.replayReceipts.Finish(stepID, execution.ReceiptRejected, "target_not_ready", "", "", "")
						finish("target_not_ready", nil)
						return
					}
				}
			}
			action.DurationMillis = int64(float64(action.DurationMillis) / config.Speed)
			if action.DurationMillis == 0 && (action.Type == "long_press" || action.Type == "swipe") {
				action.DurationMillis = 1
			}
			dispatch := time.Now().UTC()
			if err := m.executeGuarded(ctx, action, width, height, config); err != nil {
				reason := "input_failed"
				if action.Type == "assert_screenshot" {
					reason = "screenshot_unavailable"
					var assertion *screenshotAssertionError
					if errors.As(err, &assertion) {
						reason = "assertion_failed"
						if path, saveErr := m.saveAssertionFailure(config.Case, index, assertion); saveErr == nil {
							err = fmt.Errorf("%w; diagnostics=%s", err, filepath.ToSlash(path))
						} else {
							err = fmt.Errorf("%w; diagnostics error: %v", err, saveErr)
						}
					}
				}
				m.replayReceipts.Finish(stepID, execution.ReceiptFailed, reason, err.Error(), "", "")
				finish(reason, err)
				return
			}
			m.replayReceipts.Finish(stepID, execution.ReceiptExecuted, "", "", "", "")
			m.mu.Lock()
			if action.Type == "assert_screenshot" {
				m.replayPassedAssertion = true
			}
			m.replay.Completed = index + 1
			m.mu.Unlock()
			if config.Case.Incident != nil && index+1 == len(config.Case.Actions) {
				result, err := checkReplayIncident(ctx, config.Case, dispatch)
				if err != nil {
					finish("stopped", err)
					return
				}
				m.mu.Lock()
				m.replay.IncidentResult = &result
				m.mu.Unlock()
			}
		}
		if config.Loops > 0 && cycle == config.Loops {
			break
		}
		if waitErr := waitContext(ctx, 400*time.Millisecond); waitErr != nil {
			finish("stopped", nil)
			return
		}
		if foregroundErr := m.ensureReplayForeground(ctx, config.Case.Package); foregroundErr != nil {
			finish("safety_stop", foregroundErr)
			return
		}
	}
	finish("completed", nil)
}

func (m *Manager) execute(ctx context.Context, action Action, width, height int) error {
	return m.executeGuarded(ctx, action, width, height, ReplayConfig{})
}

var errScreenOff = errors.New("screen off during replay")

func watchReplayScreen(ctx context.Context, off func(context.Context) bool, cancel context.CancelCauseFunc) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if off(ctx) {
				cancel(errScreenOff)
				return
			}
		}
	}
}

func (m *Manager) executeGuarded(ctx context.Context, action Action, width, height int, config ReplayConfig) error {
	x1, y1 := pixel(action.Start.X, width), pixel(action.Start.Y, height)
	check := func(paths [][4]int, focus bool) error {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if config.ScreenOff != nil && config.ScreenOff(ctx) {
			return errScreenOff
		}
		if config.CheckInput != nil {
			return config.CheckInput(ctx, paths, focus)
		}
		return nil
	}
	point := [][4]int{{x1, y1, x1, y1}}
	var args []string
	switch action.Type {
	case "tap":
		args = []string{"tap", strconv.Itoa(x1), strconv.Itoa(y1)}
	case "double_tap":
		if err := check(point, false); err != nil {
			return err
		}
		if _, err := m.executor.Run(ctx, "input", "tap", strconv.Itoa(x1), strconv.Itoa(y1)); err != nil {
			return err
		}
		gap := action.DurationMillis
		if gap <= 0 {
			gap = 100
		}
		if err := waitContext(ctx, time.Duration(gap)*time.Millisecond); err != nil {
			return err
		}
		args = []string{"tap", strconv.Itoa(x1), strconv.Itoa(y1)}
	case "long_press":
		args = []string{"swipe", strconv.Itoa(x1), strconv.Itoa(y1), strconv.Itoa(x1), strconv.Itoa(y1), strconv.FormatInt(action.DurationMillis, 10)}
	case "swipe":
		args = []string{"swipe", strconv.Itoa(x1), strconv.Itoa(y1), strconv.Itoa(pixel(action.End.X, width)), strconv.Itoa(pixel(action.End.Y, height)), strconv.FormatInt(action.DurationMillis, 10)}
	case "key":
		args = []string{"keyevent", strconv.Itoa(action.KeyCode)}
	case "text":
		if action.Focus {
			if err := check(point, false); err != nil {
				return err
			}
			if _, err := m.executor.Run(ctx, "input", "tap", strconv.Itoa(x1), strconv.Itoa(y1)); err != nil {
				return err
			}
			if err := waitContext(ctx, 100*time.Millisecond); err != nil {
				return err
			}
		}
		if err := check(nil, true); err != nil {
			return err
		}
		if _, err := m.executor.Run(ctx, "input", "keycombination", "113", "29"); err != nil {
			return err
		}
		if err := waitContext(ctx, 100*time.Millisecond); err != nil {
			return err
		}
		if err := check(nil, true); err != nil {
			return err
		}
		if _, err := m.executor.Run(ctx, "input", "keyevent", "67"); err != nil {
			return err
		}
		if action.Text == "" {
			return nil
		}
		if err := check(nil, true); err != nil {
			return err
		}
		return m.controller.InjectText(ctx, action.Text)
	case "multi_touch":
		events := make([]scrcpy.Event, 0, len(action.Contacts)*3)
		for _, contact := range action.Contacts {
			events = append(events, scrcpy.Event{Type: 0, Operation: "d", Index: contact.Index, PercentX: contact.Start.X, PercentY: contact.Start.Y})
		}
		for index, contact := range action.Contacts {
			delay := 0
			if index == 0 {
				delay = int(action.DurationMillis)
			}
			events = append(events, scrcpy.Event{Type: 0, Operation: "m", Index: contact.Index, PercentX: contact.End.X, PercentY: contact.End.Y, Milliseconds: delay})
		}
		for _, contact := range action.Contacts {
			events = append(events, scrcpy.Event{Type: 0, Operation: "u", Index: contact.Index, PercentX: contact.End.X, PercentY: contact.End.Y})
		}
		paths := make([][4]int, 0, len(action.Contacts))
		for _, c := range action.Contacts {
			paths = append(paths, [4]int{pixel(c.Start.X, width), pixel(c.Start.Y, height), pixel(c.End.X, width), pixel(c.End.Y, height)})
		}
		if err := check(paths, false); err != nil {
			return err
		}
		return m.controller.InjectEvents(ctx, events)
	case "assert_screenshot":
		data, err := m.screenshot.Screenshot(ctx)
		if err != nil {
			return err
		}
		actual, err := screenshotHash(bytes.NewReader(data))
		if err != nil {
			return err
		}
		difference, err := hashDistance(action.ScreenshotHash, actual)
		if err != nil {
			return err
		}
		if difference > action.MaxHashDistance {
			return &screenshotAssertionError{data: append([]byte(nil), data...), expected: action.ScreenshotHash, actual: actual, difference: difference, maximum: action.MaxHashDistance}
		}
		return nil
	default:
		return fmt.Errorf("unsupported action: %s", action.Type)
	}
	if action.Type == "swipe" {
		point[0][2], point[0][3] = pixel(action.End.X, width), pixel(action.End.Y, height)
	}
	if action.Type == "key" {
		point = nil
	}
	// Back is the generic escape from a protected page. Other key events still
	// revalidate the current hierarchy so a replay cannot submit a confirmation
	// through ENTER or an equivalent keyboard action.
	if action.Type != "key" || action.KeyCode != 4 {
		focus := action.Type == "key"
		if err := check(point, focus); err != nil {
			return err
		}
	}
	_, err := m.executor.Run(ctx, "input", args...)
	return err
}

func (m *Manager) saveAssertionFailure(value Case, actionIndex int, assertion *screenshotAssertionError) (string, error) {
	transaction, err := artifacts.NewDeviceSessionTransaction(m.root, value.Package, "ReplayFailures")
	if err != nil {
		return "", err
	}
	defer func() { _ = transaction.Abort() }()
	actualPath := filepath.Join(transaction.Staging, "actual.png")
	if err = artifacts.WriteFileAtomic(actualPath, assertion.data, 0o644); err != nil {
		return "", err
	}
	report := map[string]any{
		"schemaVersion": "xtest-nova-replay-assertion/v1",
		"package":       value.Package, "task": value.Task, "case": value.Name,
		"actionIndex": actionIndex, "expectedHash": assertion.expected, "actualHash": assertion.actual,
		"distance": assertion.difference, "maximumDistance": assertion.maximum, "capturedAt": time.Now().UTC(),
	}
	content, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", err
	}
	if err = artifacts.WriteFileAtomic(filepath.Join(transaction.Staging, "assertion.json"), append(content, '\n'), 0o644); err != nil {
		return "", err
	}
	if err = transaction.Commit(); err != nil {
		return "", err
	}
	if err = artifacts.PruneSessions(filepath.Dir(transaction.Final), artifacts.MaxSessionsPerKind, transaction.Final); err != nil {
		return "", err
	}
	return filepath.Join(transaction.Final, "actual.png"), nil
}

func waitContext(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (m *Manager) displaySize(ctx context.Context) (int, int, error) {
	width, height, _, err := m.displayGeometry(ctx)
	return width, height, err
}

func (a Action) usesCoordinates() bool {
	switch a.Type {
	case "tap", "long_press", "double_tap", "swipe", "multi_touch":
		return true
	case "text":
		return a.Focus
	}
	return false
}

var errDisplayIncompatible = errors.New("display incompatible")

func (m *Manager) replayDisplay(ctx context.Context, c Case) (int, int, error) {
	width, height, rotation, err := m.displayGeometry(ctx)
	if err != nil {
		return 0, 0, err
	}
	if c.Display == nil && c.Incident == nil && rotation != 0 {
		return 0, 0, fmt.Errorf("%w: legacy case lacks recording orientation, replay its natural-axis coordinates at rotation 0 or record it again", errDisplayIncompatible)
	}
	if c.Display != nil && rotation != c.Display.Rotation {
		return 0, 0, fmt.Errorf("%w: display orientation differs from recording: rotation %d, current %d", errDisplayIncompatible, c.Display.Rotation, rotation)
	}
	if c.RecordedWidth > 0 {
		if err := compatibleDisplay(c.RecordedWidth, c.RecordedHeight, width, height); err != nil {
			return 0, 0, fmt.Errorf("%w: %w", errDisplayIncompatible, err)
		}
	}
	return width, height, nil
}

func (m *Manager) displayGeometry(ctx context.Context) (int, int, int, error) {
	out, err := m.executor.Run(ctx, "wm", "size")
	if err != nil {
		return 0, 0, 0, err
	}
	width, height, ok := sessionpolicy.ParseDisplaySize(out)
	if !ok {
		return 0, 0, 0, errors.New("display size unavailable")
	}
	rotation, err := m.displayRotation(ctx)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("display rotation: %w", err)
	}
	if rotation%2 == 1 {
		width, height = height, width
	}
	return width, height, rotation, nil
}

func (m *Manager) displayRotation(ctx context.Context) (int, error) {
	return system.New(m.executor, 2*time.Second).Rotation(ctx)
}

func pixel(value float64, maximum int) int {
	result := int(value * float64(maximum-1))
	if result < 0 {
		return 0
	}
	if result >= maximum {
		return maximum - 1
	}
	return result
}
