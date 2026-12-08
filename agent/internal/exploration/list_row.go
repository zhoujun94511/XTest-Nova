package exploration

import (
	"strings"
	"unicode"
)

type listRow struct {
	owner *string // same instance only for rows in the same captured collection
	name  string
}

// Scope the full, unclipped accessibility label to a named scrolling
// collection. Avoid settings switches, quantities, timestamps and prices.
func namedListRow(n *xmlNode, bounds Bounds, audit controlAuditLabel) *listRow {
	if n.Checkable == "true" || n.Selected == "true" || n.Editable == "true" || n.Visible != "true" ||
		n.Scrollable == "true" || n.LongClickable == "true" || declaresAction(n.ActionIDs, "32") ||
		(audit.source == "unresolved" && audit.reason != "multiple_child_labels") {
		return nil
	}
	for p := n.parent; p != nil; p = p.parent {
		if p.ScrollCollection == "true" || ScrollRoleFromClass(p.Class) == ScrollRoleContainer {
			if p.Package != n.Package || p.Visible == "false" ||
				strings.Contains(classSimpleName(p.Class), "viewpager") {
				return nil
			}
			if p.listOwner == nil {
				scope := p.Class + "|" + p.ResourceID
				for ancestor := p.parent; ancestor != nil; ancestor = ancestor.parent {
					if ancestor.ResourceID != "" && ancestor.Package == n.Package {
						scope += "|" + ancestor.Class + "|" + ancestor.ResourceID
						break
					}
				}
				if p.ResourceID == "" && scope == p.Class+"|" {
					return nil
				}
				p.listOwner = &scope
			}
			title := firstNonEmpty(n.Text, n.Description)
			if !safeRowLabels(n.Children, n.Package, bounds, &title) || !stableRowTitle(title) {
				return nil
			}
			return &listRow{owner: p.listOwner, name: strings.Join(strings.Fields(title), " ")}
		}
		// A nested button is a different interaction from selecting a row.
		if len(p.Children) != 1 || p.Clickable == "true" || p.Checkable == "true" || p.Editable == "true" ||
			declaresAction(p.ActionIDs, "16") || (p.Package != "" && p.Package != n.Package) {
			return nil
		}
	}
	return nil
}

func stableRowTitle(title string) bool {
	letters := 0
	for _, ch := range title {
		if unicode.IsDigit(ch) || unicode.Is(unicode.Sc, ch) {
			return false
		}
		if unicode.IsLetter(ch) {
			letters++
		}
	}
	return letters >= 6
}

// A collection item can own a heading and secondary text. All descendants
// must be passive, contained and eligible. Use the full first caption as its
// identity, independently of changing secondary counts and clipped previews.
func safeRowLabels(nodes []xmlNode, pkg string, owner Bounds, title *string) bool {
	for i := range nodes {
		n := &nodes[i]
		b, ok := parseBounds(firstNonEmpty(n.VisibleBounds, n.Bounds))
		if !ok || b.Left < owner.Left || b.Top < owner.Top || b.Right > owner.Right || b.Bottom > owner.Bottom ||
			passiveAuditRejection(n, pkg) != "" || n.Selected == "true" {
			return false
		}
		a := Action{Type: "tap", Text: n.Text, Description: n.Description, ResourceID: n.ResourceID}
		if label := firstNonEmpty(n.Text, n.Description); label != "" || n.ResourceID != "" {
			if strings.IndexFunc(label, func(r rune) bool { return unicode.Is(unicode.Sc, r) }) >= 0 ||
				ownedAuditLabel(n, "owned_child").risk != "clean" || isExternalRisk(a) ||
				isPurchaseControl(a) || removalControl(a.Text, a.Description, a.ResourceID) {
				return false
			}
			if *title == "" {
				*title = label
			}
		}
		if !safeRowLabels(n.Children, pkg, b, title) {
			return false
		}
	}
	return true
}

// Multiple passive captions still have unknown individual ownership in the
// audit receipt. Compare only like-risk rows; retain all page-level checks.
func eligibleListRow(a Action, page *pageExclusions) bool {
	if a.listRow == nil {
		return false
	}
	if a.auditLabel.reason == "multiple_child_labels" {
		a.auditLabel = controlAuditLabel{}
	}
	return cleanChildRouteAction(a, page, false)
}

func (r *listRow) key(activity string, a Action) [3]string {
	return [3]string{activity, *r.owner, a.familyShape + "|" + r.name}
}

type listRowVisit struct {
	source, destination string
	confirmed, mixed    bool
	lastStep            int
}

func (y *navigationYield) noteListRow(activity, source, destination string, a Action, step int) {
	if a.listRow == nil {
		return
	}
	if y.listRows == nil {
		y.listRows = make(map[[3]string]listRowVisit)
	}
	key := a.listRow.key(activity, a)
	v, seen := y.listRows[key]
	if !seen {
		v.source, v.destination = source, destination
	}
	v.mixed = v.mixed || destination == "" || destination != v.destination
	v.confirmed = v.confirmed || v.source != source
	v.lastStep = step
	y.listRows[key] = v
}

// A duplicated label or collection anchor cannot identify a row uniquely,
// even when its current coordinates happen to be different.
func listRowCounts(actions []Action, row *listRow) map[string]int {
	labels := make(map[string]int)
	var owner *string
	for _, peer := range actions {
		if peer.listRow == nil || *peer.listRow.owner != *row.owner {
			continue
		}
		if owner != nil && peer.listRow.owner != owner {
			return nil
		}
		owner = peer.listRow.owner
		labels[peer.listRow.name]++
	}
	return labels
}

// Replace an ordinary local choice only if the same named row has already
// led from two independent page variants to the same exact destination.
func (m *Manager) freshListPeer(node *graphNode, config Config, a Action, step int, blocked func(Action) bool) (Action, *ListRowChoice) {
	if a.listRow == nil || a.familyShape == "" || !eligibleListRow(a, nil) {
		return Action{}, nil
	}
	v := m.navigationYield.listRows[a.listRow.key(node.activity, a)]
	if !v.confirmed || v.mixed || step-v.lastStep >= childReturnCooldownSteps {
		return Action{}, nil
	}
	labels := listRowCounts(node.analysis.Actions, a.listRow)
	if labels[a.listRow.name] != 1 {
		return Action{}, nil
	}
	alt, ok := m.selectActionBlocked(node, config, func(peer Action) bool {
		if peer.listRow == nil || peer.listRow.owner != a.listRow.owner || peer.familyShape != a.familyShape ||
			peer.listRow.name == a.listRow.name || labels[peer.listRow.name] != 1 {
			return true
		}
		_, tried := m.navigationYield.listRows[peer.listRow.key(node.activity, peer)]
		return tried || blocked(peer) || !eligibleListRow(peer, nil) ||
			(peer.auditLabel.risk == "unknown" && a.auditLabel.risk != "unknown")
	})
	if !ok {
		return Action{}, nil
	}
	return alt, &ListRowChoice{ActionID: a.ID, Destination: v.destination}
}
