package exploration

import "strings"

// Only an ownership relation and the resulting classification travel with a
// candidate. Never use inherited audit evidence as the selector for input.
type controlAuditLabel struct {
	source string
	risk   string
	reason string
}

func unresolvedLabel(reason string) controlAuditLabel {
	return controlAuditLabel{source: "unresolved", risk: "unknown", reason: reason}
}

// A sole contained, passive label can describe its actionable wrapper. A
// passive parent can label its only control when the two hit rectangles agree.
// Siblings, nested action targets and competing parent/child labels are ambiguous.
func anonymousControlLabel(node *xmlNode, pkg string, bounds Bounds) controlAuditLabel {
	if pkg == "" || node.Package != pkg || node.Visible != "true" || node.Password == "true" {
		return unresolvedLabel("unverified_owner")
	}
	var labelNode *xmlNode
	if reason := collectPassiveLabel(node.Children, pkg, bounds, &labelNode); reason != "" {
		return unresolvedLabel(reason)
	}
	if p := node.parent; p != nil && len(p.Children) == 1 && firstNonEmpty(p.Text, p.Description) != "" && passiveAuditRejection(p, pkg) == "" {
		if b, ok := parseBounds(firstNonEmpty(p.VisibleBounds, p.Bounds)); ok && b == bounds {
			if labelNode != nil {
				return unresolvedLabel("competing_parent_label")
			}
			return ownedAuditLabel(p, "owner_parent")
		}
	}
	if labelNode != nil {
		return ownedAuditLabel(labelNode, "owned_child")
	}
	return unresolvedLabel("no_owned_label")
}

// Count distinct labelled nodes, including through passive layout wrappers.
// A decoration without a label is not a second source of evidence.
func collectPassiveLabel(nodes []xmlNode, pkg string, owner Bounds, found **xmlNode) string {
	for i := range nodes {
		child := &nodes[i]
		b, valid := parseBounds(firstNonEmpty(child.VisibleBounds, child.Bounds))
		if !valid || b.Left < owner.Left || b.Top < owner.Top || b.Right > owner.Right || b.Bottom > owner.Bottom {
			return "uncontained_child"
		}
		if reason := passiveAuditRejection(child, pkg); reason != "" {
			return reason
		}
		if firstNonEmpty(child.Text, child.Description) != "" {
			if *found != nil {
				return "multiple_child_labels"
			}
			*found = child
		}
		if reason := collectPassiveLabel(child.Children, pkg, b, found); reason != "" {
			return reason
		}
	}
	return ""
}

func passiveAuditRejection(n *xmlNode, pkg string) string {
	if n.Package != pkg || n.Visible != "true" || n.Enabled == "false" {
		return "unverified_child"
	}
	if n.Password == "true" || n.Editable == "true" || n.InputType != 0 || strings.Contains(classSimpleName(n.Class), "edittext") {
		return "sensitive_or_editable_child"
	}
	if n.Clickable == "true" || n.LongClickable == "true" || n.Checkable == "true" || n.Scrollable == "true" || n.Focusable == "true" {
		return "interactive_child"
	}
	var canSelect, canClearSelection bool
	for _, id := range strings.Split(n.ActionIDs, ",") {
		// Read-only accessibility focus / clear focus / show on screen.
		switch strings.TrimSpace(id) {
		case "", "64", "128", "16908342":
		case "4":
			canSelect = true
		case "8":
			canClearSelection = true
		case "256", "512", "131072":
			// Text traversal and selection on a labelled, non-editable
			// accessibility node. The complete action list must qualify.
			if firstNonEmpty(n.Text, n.Description) == "" {
				return "unlabelled_text_action"
			}
		default:
			return "unverified_accessibility_action"
		}
	}
	// Android View advertises SELECT and CLEAR_SELECTION together on passive
	// views. Require the complete default pair and an unselected node before
	// using its label. The explorer never invokes either action here.
	if canSelect != canClearSelection || (canSelect && n.Selected != "false") {
		return "unverified_selection_action"
	}
	return ""
}

func ownedAuditLabel(n *xmlNode, source string) controlAuditLabel {
	a := Action{Type: "tap", Text: n.Text, Description: n.Description, ResourceID: n.ResourceID}
	if verificationCodeRequest(a.Text, a.Description) || paymentSubmitControl(a) || removalControl(a.Text, a.Description, a.ResourceID) {
		return controlAuditLabel{source: source, risk: "dangerous"}
	}
	if !safeInputField(n, n.Text) {
		return unresolvedLabel("sensitive_label")
	}
	return controlAuditLabel{source: source, risk: "clean"}
}
