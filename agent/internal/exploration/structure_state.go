package exploration

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// structuralStateKey builds a text-agnostic, list-collapsed layout skeleton
// identity for the current page. Unlike semanticStateKey (which includes item
// text), scrolling a feed or refreshing dynamic card titles keeps the same
// structuralStateKey, preventing state explosion and repeated clicking of
// persistent chrome controls.
func structuralStateKey(analysis Analysis, activity string) string {
	seen := make(map[string]struct{}, len(analysis.Actions))
	tokens := make([]string, 0, len(analysis.Actions))
	for _, action := range analysis.Actions {
		var token string
		switch {
		case action.PickerColumn > 0:
			token = "picker|" + strconv.Itoa(action.PickerColumn)
		case action.familyShape != "":
			// Collapse all repeated list/grid/pager rows sharing the same
			// container+child geometry template into a single skeleton token.
			token = "family|" + action.Type + "|" + action.familyShape
		default:
			token = strings.Join([]string{
				"ctrl",
				action.Type,
				action.ResourceID,
				classSimpleName(action.Class),
				action.Direction,
			}, "|")
		}
		if _, dup := seen[token]; dup {
			continue
		}
		seen[token] = struct{}{}
		tokens = append(tokens, token)
	}
	sort.Strings(tokens)
	sum := sha256.Sum256([]byte(activity + "\n" + strings.Join(tokens, "\n")))
	return hex.EncodeToString(sum[:12])
}

// structuralActionKey identifies a logical control independent of transient
// numeric or dynamic text so Q-values and cooldowns transfer across feed churn.
func structuralActionKey(action Action) string {
	if action.PickerColumn > 0 {
		return "tap|picker|" + strconv.Itoa(action.PickerColumn)
	}
	if action.familyShape != "" && action.Type == "tap" {
		return "tap|family|" + action.familyShape
	}
	if action.ResourceID != "" {
		return strings.Join([]string{action.Type, action.ResourceID, classSimpleName(action.Class), action.Direction}, "|")
	}
	return semanticActionKey(action)
}

// widgetCooldownKey identifies a persistent widget within an Activity by its
// resource/class and quantized screen position bucket.
func widgetCooldownKey(activity string, action Action, screenW, screenH int) string {
	cx, cy := action.X, action.Y
	if action.Bounds.Valid() {
		cx, cy = action.Bounds.Center()
	}
	bx, by := quantizeCoord(cx, screenW, 10), quantizeCoord(cy, screenH, 20)
	return fmt.Sprintf("%s|%s|%s|%s|%d,%d", activity, action.Type, action.ResourceID, classSimpleName(action.Class), bx, by)
}

func quantizeCoord(value, span, buckets int) int {
	if value < 0 {
		return 0
	}
	if span > 0 && buckets > 0 {
		b := (value * buckets) / span
		if b >= buckets {
			b = buckets - 1
		}
		return b
	}
	return value / 64
}

// widgetCooldownTracker applies smooth cross-state frequency decay to widgets
// that are repeatedly clicked across dynamic sub-states of the same Activity
// (such as bottom navigation bars, headers, or ineffective decorative controls).
type widgetCooldownTracker struct {
	executions       map[string]int
	ineffective      map[string]int
	consecutiveIneff map[string]int
	hardCooldownEnd  map[string]int
}

const maxWidgetCooldownEntries = 4096
const widgetHardCooldownSteps = 8

func (t *widgetCooldownTracker) observe(activity string, action Action, screenW, screenH int, effective bool) {
	t.observeAt(activity, action, screenW, screenH, 0, effective)
}

func (t *widgetCooldownTracker) observeAt(activity string, action Action, screenW, screenH, step int, effective bool) {
	t.observeTransition(activity, action, screenW, screenH, step, effective, effective)
}

func (t *widgetCooldownTracker) observeTransition(activity string, action Action, screenW, screenH, step int, effective, structuralProgress bool) {
	if t == nil || action.Backtrack || action.Recovery || action.Type == "back" {
		return
	}
	if t.executions == nil {
		t.executions = make(map[string]int)
	}
	key := widgetCooldownKey(activity, action, screenW, screenH)
	if _, exists := t.executions[key]; !exists && len(t.executions) >= maxWidgetCooldownEntries {
		for k := range t.executions {
			delete(t.executions, k)
			delete(t.ineffective, k)
			delete(t.consecutiveIneff, k)
			delete(t.hardCooldownEnd, k)
			break
		}
	}
	t.executions[key]++
	if !effective || (!structuralProgress && t.executions[key] >= 4) {
		if t.ineffective == nil {
			t.ineffective = make(map[string]int)
		}
		if t.consecutiveIneff == nil {
			t.consecutiveIneff = make(map[string]int)
		}
		if !effective {
			t.ineffective[key]++
		}
		t.consecutiveIneff[key]++
		if step > 0 && t.consecutiveIneff[key] >= 2 {
			if t.hardCooldownEnd == nil {
				t.hardCooldownEnd = make(map[string]int)
			}
			shift := t.consecutiveIneff[key] - 2
			if shift > 3 {
				shift = 3
			}
			t.hardCooldownEnd[key] = step + (widgetHardCooldownSteps << shift)
		}
	} else if structuralProgress && t.consecutiveIneff != nil {
		t.consecutiveIneff[key] = 0
		if t.hardCooldownEnd != nil {
			delete(t.hardCooldownEnd, key)
		}
	}
}

func (t *widgetCooldownTracker) hardCooled(activity string, action Action, screenW, screenH, step int) bool {
	if t == nil || len(t.hardCooldownEnd) == 0 || step <= 0 || action.Backtrack || action.Recovery || action.Type == "back" {
		return false
	}
	key := widgetCooldownKey(activity, action, screenW, screenH)
	return step < t.hardCooldownEnd[key]
}

func (t *widgetCooldownTracker) factor(activity string, action Action, screenW, screenH int) float64 {
	if t == nil || len(t.executions) == 0 || action.Backtrack || action.Recovery || action.Type == "back" {
		return 1.0
	}
	key := widgetCooldownKey(activity, action, screenW, screenH)
	execs := t.executions[key]
	if execs == 0 {
		return 1.0
	}
	ineff := t.ineffective[key]
	decay := 1.0 / (1.0 + 0.35*float64(execs) + 0.85*float64(ineff))
	return math.Max(0.10, decay)
}
