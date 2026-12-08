package exploration

import (
	"context"
	"encoding/xml"
	"errors"
	"math"
	"strings"

	"github.com/zhoujun94511/xtest-nova/agent/internal/sessionpolicy"
)

type regionContextKey struct{}
type pageExclusions struct {
	automatic    bool
	removal      removalProtection
	payment      []Bounds
	codeRequests []Bounds
	areas        []Bounds
	targetSeen   bool
	focused      []Bounds
	touchGuard   bool
	exposed      []Bounds
}

func onPage(ctx context.Context) *pageExclusions {
	page, _ := ctx.Value(regionContextKey{}).(*pageExclusions)
	return page
}

func (p *pageExclusions) filter(a *Analysis) {
	if p == nil {
		return
	}
	kept := a.Actions[:0]
	for _, action := range a.Actions {
		if inBlockedAreas(action, p.payment) {
			a.recordFiltered("payment_submission")
		} else if p.blocks(action) {
			a.recordFiltered("page_exclusion")
		} else {
			kept = append(kept, action)
		}
	}
	a.Actions = kept
	if len(p.removal.areas) > 0 || p.removal.reason != "" || len(p.payment) > 0 || len(p.codeRequests) > 0 {
		a.unsafeForBlindGestures = true
	}
}

func controlValue(n *xmlNode, attribute string) string {
	switch attribute {
	case "resource-id":
		return n.ResourceID
	case "content-desc":
		return n.Description
	case "text":
		return n.Text
	case "bounds":
		return n.Bounds
	}
	return ""
}

// The segment includes its endpoints, so a swipe cannot cross a protected control.
func crosses(b Bounds, x, y, endX, endY int) bool {
	lo, hi := 0.0, 1.0
	for _, axis := range [][4]int{{x, endX, b.Left, b.Right - 1}, {y, endY, b.Top, b.Bottom - 1}} {
		delta := float64(axis[1] - axis[0])
		if delta == 0 {
			if axis[0] < axis[2] || axis[0] > axis[3] {
				return false
			}
			continue
		}
		from, to := float64(axis[2]-axis[0])/delta, float64(axis[3]-axis[0])/delta
		lo = math.Max(lo, math.Min(from, to))
		hi = math.Min(hi, math.Max(from, to))
		if lo > hi {
			return false
		}
	}
	return true
}

func (p *pageExclusions) blocks(action Action) bool {
	if p == nil {
		return false
	}
	if p.touchGuard {
		switch action.Type {
		case "tap", "input", "long_press", "swipe":
			x, y := action.X, action.Y
			if action.Type == "swipe" {
				x, y = action.EndX, action.EndY
			}
			inside := false
			for _, r := range p.exposed {
				if r.Left <= min(action.X, x) && max(action.X, x) < r.Right &&
					r.Top <= min(action.Y, y) && max(action.Y, y) < r.Bottom {
					inside = true
					break
				}
			}
			if !inside {
				return true
			}
		case "pinch", "rotate":
			return true
		}
	}
	if p.automatic && action.Type != "back" {
		if p.removal.reason != "" || removalControl(action.Text, action.Description, action.ResourceID) ||
			((action.Type == "tap" || action.Type == "long_press") && verificationCodeRequest(action.Text, action.Description)) {
			return true
		}
		if (len(p.removal.areas) > 0 || len(p.payment) > 0 || len(p.codeRequests) > 0) && (action.Type == "pinch" || action.Type == "rotate") {
			return true
		}
	}
	return inBlockedAreas(action, p.areas)
}

func inBlockedAreas(action Action, areas []Bounds) bool {
	endX, endY := action.X, action.Y
	switch action.Type {
	case "swipe":
		endX, endY = action.EndX, action.EndY
	case "tap", "input", "long_press":
	default:
		return false
	}
	for _, area := range areas {
		if crosses(area, action.X, action.Y, endX, endY) {
			return true
		}
	}
	return false
}

func visitControls(nodes []xmlNode, visit func(*xmlNode)) {
	for i := range nodes {
		visit(&nodes[i])
		visitControls(nodes[i].Children, visit)
	}
}

func (p *pageExclusions) update(config Config, activity, hierarchy string) error {
	p.areas = p.areas[:0]
	p.focused = p.focused[:0]
	p.exposed = p.exposed[:0]
	p.touchGuard = false
	p.targetSeen = false
	var tree xmlDocument
	if err := xml.Unmarshal([]byte(hierarchy), &tree); err != nil {
		return err
	}
	active := sessionpolicy.Canonical(activity)
	owner, _, _ := strings.Cut(activity, "/")
	for _, root := range tree.Nodes {
		if root.Package == owner && root.WindowTouchGuard {
			p.touchGuard = true
			break
		}
	}
	roots := tree.inputRoots()
	if p.automatic {
		p.removal = removalProtection{}
		p.payment = p.payment[:0]
		p.codeRequests = p.codeRequests[:0]
		p.readAutomatic(roots, config.Package, activity)
		p.areas = append(p.areas, p.removal.areas...)
		p.areas = append(p.areas, p.payment...)
		p.areas = append(p.areas, p.codeRequests...)
	}
	visitControls(roots, func(n *xmlNode) {
		if p.touchGuard && n.Package == owner && n.Visible != "false" {
			// Only the provider's effective rectangle proves touch ownership.
			// It may be smaller than the layout bounds or entirely empty.
			if r, ok := parseBounds(n.VisibleBounds); ok {
				p.exposed = append(p.exposed, r)
			}
		}
		if n.Package != config.Package || n.Visible == "false" {
			return
		}
		p.targetSeen = true
		bounds, ok := parseBounds(firstNonEmpty(n.VisibleBounds, n.Bounds))
		if !ok {
			return
		}
		if n.Focused == "true" {
			p.focused = append(p.focused, bounds)
		}
		blocked := controlBlocked(Action{Text: n.Text, Description: n.Description, ResourceID: n.ResourceID}, config.ControlBlacklist)
		for _, r := range config.BlockedRegions {
			if sessionpolicy.Canonical(r.Activity) == active && controlValue(n, r.Attribute) == r.Value {
				blocked = true
				break
			}
		}
		if blocked {
			p.areas = append(p.areas, bounds)
		}
	})
	return nil
}

// CheckHostedInput checks every pointer path against the current stable window.
func (m *Manager) CheckHostedInput(ctx context.Context, config Config, paths [][4]int, checkFocus bool) error {
	pkg, activity, _, document, err := m.capture(ctx)
	if err != nil {
		return err
	}
	if pkg != config.Package || activity == "" {
		return errors.New("target foreground unavailable for hosted input")
	}
	// Hosted input includes signed target-page replays. Automatic safety policy
	// must remain enabled even when the caller did not configure explicit
	// blacklist entries or blocked regions, otherwise a replay can bypass the
	// same removal and irreversible-confirmation guard used by exploration.
	page := pageExclusions{automatic: true}
	if err := page.update(config, activity, document); err != nil {
		return err
	}
	if !page.targetSeen {
		return errors.New("target window unavailable for hosted input")
	}
	if page.removal.reason != "" {
		return errors.New("hosted input is blocked on a protected page")
	}
	for _, path := range paths {
		if page.blocks(Action{Type: "swipe", X: path[0], Y: path[1], EndX: path[2], EndY: path[3]}) {
			return errors.New("input intersects a blocked control")
		}
	}
	if (checkFocus || len(paths) == 0) && (len(page.areas) > 0 || page.touchGuard) {
		if len(page.focused) != 1 {
			return errors.New("cannot identify focused control for text input")
		}
		for _, area := range page.areas {
			f := page.focused[0]
			if f.Left < area.Right && f.Right > area.Left && f.Top < area.Bottom && f.Bottom > area.Top {
				return errors.New("focused control intersects blocked area")
			}
		}
	}
	return nil
}

type ControlChoice struct {
	sessionpolicy.ControlRegion
	Label string `json:"label"`
}

// Read the live hierarchy, including passive controls absent from the action preview.
func (m *Manager) ControlChoices(ctx context.Context, pkg string) ([]ControlChoice, error) {
	if !sessionpolicy.ValidPackage(pkg) {
		return nil, errors.New("invalid Android package name")
	}
	foreground, activity, _, hierarchy, err := m.capture(ctx)
	if err != nil {
		return nil, err
	}
	if foreground != pkg || activity == "" {
		return nil, errors.New("target activity is not in the foreground")
	}
	var doc xmlDocument
	if err = xml.Unmarshal([]byte(hierarchy), &doc); err != nil {
		return nil, err
	}
	choices := []ControlChoice{}
	// Count over the same visible target nodes used by the execution guard.
	// Count the entire page even when the picker displays only the first 512 choices.
	attributes := []string{"resource-id", "content-desc", "text", "bounds"}
	counts := make(map[sessionpolicy.ControlRegion]int)
	var candidates []*xmlNode
	visitControls(doc.inputRoots(), func(n *xmlNode) {
		if n.Package != pkg || n.Visible == "false" {
			return
		}
		if _, ok := parseBounds(firstNonEmpty(n.VisibleBounds, n.Bounds)); !ok {
			return
		}
		for _, attr := range attributes {
			value := controlValue(n, attr)
			if strings.TrimSpace(value) != "" && len(value) <= 1024 {
				counts[sessionpolicy.ControlRegion{Activity: activity, Attribute: attr, Value: value}]++
			}
		}
		if n.Password != "true" {
			candidates = append(candidates, n)
		}
	})
	for _, n := range candidates {
		for _, attr := range attributes {
			if attr == "text" && strings.Contains(classSimpleName(n.Class), "edittext") {
				continue
			}
			rule := sessionpolicy.ControlRegion{Activity: activity, Attribute: attr, Value: controlValue(n, attr)}
			if counts[rule] != 1 {
				continue
			}
			label := firstNonEmpty(n.Description, n.ResourceID, n.Class) + " " + n.Bounds
			choices = append(choices, ControlChoice{rule, label})
			break
		}
		if len(choices) == 512 {
			break
		}
	}
	return choices, nil
}
