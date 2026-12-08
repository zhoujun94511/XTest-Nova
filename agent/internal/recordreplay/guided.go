package recordreplay

import (
	"context"
	"encoding/xml"
	"strings"
	"time"
)

type activitySource interface {
	ForegroundActivity(context.Context) (string, error)
}

func fullActivity(pkg, value string) string {
	if i := strings.IndexByte(value, '/'); i >= 0 {
		if value[:i] != pkg {
			return ""
		}
		value = value[i+1:]
	}
	if strings.HasPrefix(value, ".") {
		return pkg + value
	}
	return value
}

func hasGuideTarget(action Action) bool {
	t := action.Target
	return t != nil && (t.ResourceID != "" || t.Text != "" || t.ContentDescription != "")
}

// GuidedRange never starts a coordinate-only recording before its configured Activity.
// New recordings can use an earlier Activity and an exact semantic control to navigate.
func (m *Manager) GuidedRange(ctx context.Context, c Case, next int, configured, observed, document string) (int, bool) {
	if observed == "" || fullActivity(c.Package, observed) == "" || next < 0 || next > len(c.Actions) {
		return 0, false
	}
	entry := fullActivity(c.Package, observed) == fullActivity(c.Package, configured)
	if next == len(c.Actions) {
		return next, entry
	}
	action := c.Actions[next]
	if hasGuideTarget(action) {
		if action.Target.Activity != "" {
			if fullActivity(c.Package, action.Target.Activity) != fullActivity(c.Package, observed) {
				return 0, false
			}
		} else if !entry {
			return 0, false
		}
		if document == "" && m.hierarchy != nil {
			bounded, cancel := context.WithTimeout(ctx, time.Second)
			defer cancel()
			document, _ = m.hierarchy.Hierarchy(bounded)
		}
		if _, ok := guideNode(document, c.Package, action.Target); !ok {
			return 0, false
		}
	} else if next == 0 && !entry {
		return 0, false
	}
	// Consecutive legacy coordinate steps keep their recorded timing.
	end := next + 1
	for end < len(c.Actions) && !hasGuideTarget(c.Actions[end]) {
		end++
	}
	return end, true
}

func guideNode(document, pkg string, t *ActionTarget) (string, bool) {
	var root hierarchyTargetNode
	if xml.Unmarshal([]byte(document), &root) != nil {
		return "", false
	}
	var bounds string
	matches := 0
	var visit func(hierarchyTargetNode)
	visit = func(n hierarchyTargetNode) {
		if n.Visible == "false" {
			return
		}
		visibleBounds := n.usableBounds(pkg)
		if n.Package == pkg && (t.ResourceID == "" || n.ResourceID == t.ResourceID) &&
			(t.Text == "" || n.Text == t.Text) && (t.ContentDescription == "" || n.Description == t.ContentDescription) &&
			(t.ClassName == "" || n.Class == t.ClassName) && targetBoundsPattern.MatchString(visibleBounds) {
			bounds = visibleBounds
			matches++
		}
		for _, child := range n.Children {
			visit(child)
		}
	}
	visit(root)
	return bounds, matches == 1
}

func (m *Manager) guideBounds(ctx context.Context, pkg string, t *ActionTarget, width, height int) (Bounds, bool) {
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if m.hierarchy == nil {
		return Bounds{}, false
	}
	if source, ok := m.foreground.(activitySource); ok && t.Activity != "" {
		activity, err := source.ForegroundActivity(bounded)
		if err != nil || fullActivity(pkg, activity) != fullActivity(pkg, t.Activity) {
			return Bounds{}, false
		}
	}
	doc, err := m.hierarchy.Hierarchy(bounded)
	if err != nil {
		return Bounds{}, false
	}
	value, unique := guideNode(doc, pkg, t)
	if !unique {
		return Bounds{}, false
	}
	return normalizedTargetBounds(value, width, height)
}
