package exploration

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Require a focused Android ANR or system Crash dialog naming a different
// application. The resumed Activity can already belong to the target.
var anrWindow = regexp.MustCompile(`(?m)^\s*mCurrentFocus=Window\{([[:xdigit:]]+) u[0-9]+ Application (?:Not Responding|Error): ([A-Za-z][A-Za-z0-9_]*(?:\.[A-Za-z0-9_]+)+)\}\s*$`)

func systemANRClose(hierarchy string) (Action, bool) {
	hasClose := strings.Contains(hierarchy, "android:id/aerr_close")
	hasRestart := strings.Contains(hierarchy, "android:id/aerr_restart")
	if !hasClose && !hasRestart {
		return Action{}, false
	}
	nodes, err := visibleSpecialNodes(hierarchy)
	if err != nil {
		return Action{}, false
	}
	systemButton := func(id string) (Action, bool) {
		return findSpecialNodeAction(nodes, "android", func(n specialNode) bool { return n.Package == "android" && n.ResourceID == id })
	}
	if action, ok := systemButton("android:id/aerr_close"); ok {
		return action, true
	}
	return systemButton("android:id/aerr_restart")
}

func (m *Manager) dismissForeignANR(ctx context.Context, config Config, hierarchy string, lastWindow *string) (bool, error) {
	closeButton, ok := systemANRClose(hierarchy)
	if !ok {
		return false, nil
	}
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	focus := func() []string {
		dump, err := m.executor.Run(bounded, "dumpsys", "window", "displays")
		if err != nil {
			return nil
		}
		return anrWindow.FindStringSubmatch(dump)
	}
	window := focus()
	if window == nil || window[2] == config.Package || window[1] == *lastWindow {
		return false, nil
	}
	fresh, err := m.sessionHierarchy(bounded)
	if err != nil {
		return false, nil
	}
	button, ok := systemANRClose(fresh)
	if !ok || button.Bounds != closeButton.Bounds || onPage(ctx).blocks(button) {
		return false, nil
	}
	if again := focus(); again == nil || again[0] != window[0] {
		return false, nil
	}
	*lastWindow = window[1]
	started := time.Now().UTC()
	_, err = m.runInput(bounded, "input", "tap", strconv.Itoa(button.X), strconv.Itoa(button.Y))
	m.noteRecovery(recoverySource{Foreground: window[2], Reason: "foreign_anr_dialog"}, "dismiss_foreign_anr", "", started, err)
	return true, err
}
