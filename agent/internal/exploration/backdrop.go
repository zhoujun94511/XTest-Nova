package exploration

import "strings"

func backdropLeaf(n *xmlNode, parentBounds string) bool {
	if len(n.Children) != 0 || n.Visible == "false" || n.Enabled == "false" ||
		n.Text != "" || n.Description != "" || firstNonEmpty(n.VisibleBounds, n.Bounds) != parentBounds ||
		n.Editable == "true" || n.Scrollable == "true" || strings.Contains(classSimpleName(n.Class), "edittext") ||
		declaresAction(n.ActionIDs, "2097152") {
		return false
	}
	horizontal, forward, backward := scrollDirections(n.Class, n.ActionIDs)
	return !horizontal && !forward && !backward && (n.Clickable == "true" || n.LongClickable == "true" ||
		declaresAction(n.ActionIDs, "16") || declaresAction(n.ActionIDs, "32"))
}

// A backdrop and a panel in the same window may both report the full hit
// bounds of their views. Pick a point outside interactive sibling branches
// without assuming that accessibility traversal order is drawing order.
func prepareBackdropHits(n *xmlNode) bool {
	if n.Visible == "false" {
		return false
	}
	clickable := n.Clickable == "true" || n.LongClickable == "true" ||
		declaresAction(n.ActionIDs, "16") || declaresAction(n.ActionIDs, "32")
	interactive := clickable || n.Scrollable == "true" || n.Editable == "true" ||
		declaresAction(n.ActionIDs, "2097152")
	parentBounds := firstNonEmpty(n.VisibleBounds, n.Bounds)
	var backdrop *xmlNode
	if len(n.Children) >= 2 && parentBounds != "" {
		for i := range n.Children {
			c := &n.Children[i]
			if backdropLeaf(c, parentBounds) {
				if backdrop != nil {
					// Multiple full-size click targets leave no unambiguous point.
					backdrop.backdropHit, c.backdropHit = &Bounds{}, &Bounds{}
				}
				backdrop = c
			}
		}
	}

	var full, covered Bounds
	var centerX, centerY int
	if backdrop != nil && backdrop.backdropHit == nil {
		full, _ = parseBounds(parentBounds)
		centerX, centerY = full.Center()
	}
	centerCovered := false
	for i := range n.Children {
		child := &n.Children[i]
		if !prepareBackdropHits(child) {
			continue
		}
		interactive = true
		if !full.Valid() || child == backdrop {
			continue
		}
		b, ok := parseBounds(firstNonEmpty(child.VisibleBounds, child.Bounds))
		if !ok {
			// An interactive sibling with unknown geometry can receive this tap.
			covered, centerCovered = full, true
			continue
		}
		r := Bounds{max(b.Left, full.Left), max(b.Top, full.Top), min(b.Right, full.Right), min(b.Bottom, full.Bottom)}
		if !r.Valid() {
			continue
		}
		centerCovered = centerCovered || (r.Left <= centerX && centerX < r.Right && r.Top <= centerY && centerY < r.Bottom)
		if covered.Valid() {
			covered = Bounds{min(covered.Left, r.Left), min(covered.Top, r.Top), max(covered.Right, r.Right), max(covered.Bottom, r.Bottom)}
		} else {
			covered = r
		}
	}
	if centerCovered {
		backdrop.backdropHit = exposedBackdropStrip(full, covered)
	} else if covered.Valid() {
		// Even a clear center must be rechecked if its sibling panel moves.
		backdrop.backdropHit = &full
	}
	return interactive
}

func exposedBackdropStrip(full, covered Bounds) *Bounds {
	strips := [...]Bounds{
		{full.Left, full.Top, full.Right, covered.Top},
		{full.Left, covered.Bottom, full.Right, full.Bottom},
		{full.Left, full.Top, covered.Left, full.Bottom},
		{covered.Right, full.Top, full.Right, full.Bottom},
	}
	var best Bounds
	var maxArea int64
	for _, strip := range strips {
		if area := int64(strip.Right-strip.Left) * int64(strip.Bottom-strip.Top); area > maxArea {
			best, maxArea = strip, area
		}
	}
	return &best
}
