package exploration

import "strings"

const (
	LongPressFirst       = "first"
	LongPressResample    = "resample"
	LongPressFingerprint = "fingerprint_only"
	longPressRetryGap    = 64 // intervening executed steps before one local resample
)

type longPressSample struct {
	attemptsSincePageChange int
	lastStep                int
}

// Keep exact labels (including numbers) so different items can open different
// context menus. For unnamed controls the observed action ID includes bounds.
func longPressControl(a Action) string {
	if a.Text == "" && a.Description == "" && a.ResourceID == "" {
		if a.ID == "" {
			return ""
		}
		return "id\x00" + a.ID
	}
	return strings.Join([]string{"control", a.Class, a.ResourceID, a.Text, a.Description}, "\x00")
}

func longPressKey(node *graphNode, a Action) ([3]string, bool) {
	if a.Type != "long_press" || node.semantic == "" || node.activity == "" {
		return [3]string{}, false
	}
	control := longPressControl(a)
	count := 0
	for _, candidate := range node.analysis.Actions {
		if candidate.Type == "long_press" && longPressControl(candidate) == control {
			count++
		}
	}
	return [3]string{node.activity, node.semantic, control}, control != "" && count == 1
}

func (m *Manager) alreadyExecuted(node *graphNode, a Action) bool {
	if node.actionAttempts[a.ID] > 0 {
		return true
	}
	switch a.Type {
	case "tap":
		return m.semanticActionSeen[semanticActionScope(node.activity, node.semantic)][semanticActionKey(a)]
	case "input":
		return m.inputTried[inputExecutionKey(node.activity, a)]
	case "long_press":
		key, ok := longPressKey(node, a)
		return ok && m.longPressHistory[key].lastStep > 0
	}
	return false
}

func (m *Manager) longPressCooling(node *graphNode, a Action) bool {
	key, ok := longPressKey(node, a)
	if !ok {
		return false
	}
	h := m.longPressHistory[key]
	return h.attemptsSincePageChange >= 2 || (h.lastStep > 0 && len(m.steps)-h.lastStep < longPressRetryGap)
}

// A settled menu or other semantic transition keeps a productive control
// eligible for a later local resample.
func (m *Manager) noteLongPressPageChange(node *graphNode, a Action) {
	if key, ok := longPressKey(node, a); ok {
		h := m.longPressHistory[key]
		if h.lastStep > 0 {
			h.attemptsSincePageChange = 0
			m.longPressHistory[key] = h
		}
	}
}

func (m *Manager) recordLongPress(node *graphNode, a Action, repeated bool) string {
	key, ok := longPressKey(node, a)
	if ok {
		if m.longPressHistory == nil {
			m.longPressHistory = make(map[[3]string]longPressSample)
		}
		h := m.longPressHistory[key]
		h.attemptsSincePageChange++
		h.lastStep = len(m.steps) + 1
		m.longPressHistory[key] = h
	}
	if repeated {
		return LongPressResample
	}
	if !ok {
		return LongPressFingerprint
	}
	return LongPressFirst
}
