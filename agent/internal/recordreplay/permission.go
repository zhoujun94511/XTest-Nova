package recordreplay

import (
	"encoding/xml"
	"strings"

	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

func isPermissionController(packageName string) bool {
	return exploration.IsPermissionControllerPackage(packageName)
}

func permissionAllowPoint(document string, width, height int) (Point, bool) {
	if document == "" || width < 1 || height < 1 {
		return Point{}, false
	}
	var root hierarchyTargetNode
	if xml.Unmarshal([]byte(document), &root) != nil {
		return Point{}, false
	}
	bestPriority := -1
	bestArea := 2.0
	var best Point
	found := false
	var visit func(hierarchyTargetNode)
	visit = func(node hierarchyTargetNode) {
		if node.Visible != "false" && node.Enabled != "false" && matchesPermissionAllow(node) {
			priority, eligible := permissionNodePriority(node)
			if eligible {
				if bounds, ok := normalizedTargetBounds(node.Bounds, width, height); ok {
					area := (bounds.Right - bounds.Left) * (bounds.Bottom - bounds.Top)
					if area > 0 && (priority > bestPriority || (priority == bestPriority && area < bestArea)) {
						bestPriority = priority
						bestArea = area
						best = Point{X: (bounds.Left + bounds.Right) / 2, Y: (bounds.Top + bounds.Bottom) / 2}
						found = true
					}
				}
			}
		}
		for _, child := range node.Children {
			visit(child)
		}
	}
	visit(root)
	return best, found
}

func permissionNodePriority(node hierarchyTargetNode) (int, bool) {
	isButton := strings.Contains(strings.ToLower(node.Class), "button")
	hasAllowID := strings.Contains(strings.ToLower(node.ResourceID), "permission_allow")
	if node.Clickable == "false" && !isButton && !hasAllowID {
		return 0, false
	}
	if node.Clickable == "true" || isButton || hasAllowID {
		return 2, true
	}
	return 1, true
}

func matchesPermissionAllow(node hierarchyTargetNode) bool {
	return exploration.MatchesPermissionAllowControl(node.Text, node.Description, node.ResourceID)
}
