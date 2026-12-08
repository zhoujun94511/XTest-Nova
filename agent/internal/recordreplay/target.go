package recordreplay

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

type hierarchyTargetNode struct {
	Text          string                `xml:"text,attr"`
	Class         string                `xml:"class,attr"`
	ResourceID    string                `xml:"resource-id,attr"`
	Description   string                `xml:"content-desc,attr"`
	Bounds        string                `xml:"bounds,attr"`
	VisibleBounds string                `xml:"visible-bounds,attr"`
	Package       string                `xml:"package,attr"`
	Visible       string                `xml:"visible-to-user,attr"`
	Enabled       string                `xml:"enabled,attr"`
	Clickable     string                `xml:"clickable,attr"`
	Children      []hierarchyTargetNode `xml:"node"`
}

func (n hierarchyTargetNode) usableBounds(pkg string) string {
	if n.Visible == "false" || n.Enabled == "false" || (n.Package != "" && n.Package != pkg) {
		return ""
	}
	if n.VisibleBounds != "" {
		return n.VisibleBounds
	}
	return n.Bounds
}

type targetMatch uint8

const (
	targetUnknown targetMatch = iota
	targetUnavailable
	targetLocated
)

func relocateTarget(document, pkg string, target ActionTarget, width, height int) (Bounds, targetMatch) {
	if document == "" || width < 1 || height < 1 {
		return Bounds{}, targetUnknown
	}
	var root hierarchyTargetNode
	if xml.Unmarshal([]byte(document), &root) != nil {
		return Bounds{}, targetUnknown
	}
	original := Point{X: (target.Bounds.Left + target.Bounds.Right) / 2, Y: (target.Bounds.Top + target.Bounds.Bottom) / 2}
	bestScore, bestDistance := 0, math.MaxFloat64
	var best Bounds
	result := targetUnknown
	var visit func(hierarchyTargetNode, bool)
	visit = func(node hierarchyTargetNode, parentVisible bool) {
		visible := parentVisible && node.Visible != "false"
		bounds, ok := normalizedTargetBounds(node.usableBounds(pkg), width, height)
		score := targetScore(target, node)
		if score > 0 && ok && visible {
			center := Point{X: (bounds.Left + bounds.Right) / 2, Y: (bounds.Top + bounds.Bottom) / 2}
			distance := math.Hypot(center.X-original.X, center.Y-original.Y)
			if score > bestScore || score == bestScore && distance < bestDistance {
				bestScore, bestDistance, best = score, distance, bounds
				result = targetLocated
			}
		} else if score > 0 && result == targetUnknown {
			// The control is present but cannot receive a tap. Its old coordinate is unsafe.
			result = targetUnavailable
		}
		for _, child := range node.Children {
			visit(child, visible)
		}
	}
	visit(root, true)
	return best, result
}

func (a *Action) relocate(bounds Bounds) bool {
	if a.Type != "swipe" {
		a.Start = Point{(bounds.Left + bounds.Right) / 2, (bounds.Top + bounds.Bottom) / 2}
		return true
	}
	// Keep the contact's position within the matched control and the original
	// display-relative drag vector. Clip the vector as a whole at screen edges.
	old := a.Target.Bounds
	dx, dy := a.End.X-a.Start.X, a.End.Y-a.Start.Y
	x := bounds.Left + clamp((a.Start.X-old.Left)/(old.Right-old.Left))*(bounds.Right-bounds.Left)
	y := bounds.Top + clamp((a.Start.Y-old.Top)/(old.Bottom-old.Top))*(bounds.Bottom-bounds.Top)
	scale := min(swipeFraction(x, dx), swipeFraction(y, dy))
	if scale <= 0 {
		return false
	}
	a.Start = Point{x, y}
	a.End = Point{clamp(x + scale*dx), clamp(y + scale*dy)}
	return true
}

func swipeFraction(start, delta float64) float64 {
	if start+delta > 1 {
		return (1 - start) / delta
	}
	if start+delta < 0 {
		return -start / delta
	}
	return 1
}

func targetScore(target ActionTarget, node hierarchyTargetNode) int {
	score := 0
	if target.ResourceID != "" {
		if node.ResourceID != target.ResourceID {
			return 0
		}
		score = 100
	}
	if target.Text != "" && node.Text == target.Text {
		score += 40
	}
	if target.ContentDescription != "" && node.Description == target.ContentDescription {
		score += 40
	}
	if score > 0 && target.ClassName != "" && node.Class == target.ClassName {
		score += 10
	}
	return score
}

var targetBoundsPattern = regexp.MustCompile(`^\[(\d+),(\d+)]\[(\d+),(\d+)]$`)

func targetAt(document, pkg string, x, y float64, width, height int) *ActionTarget {
	if document == "" || width < 1 || height < 1 || !validPoint(Point{X: x, Y: y}) {
		return nil
	}
	var root hierarchyTargetNode
	if xml.Unmarshal([]byte(document), &root) != nil {
		return nil
	}
	var selected *ActionTarget
	selectedArea := 2.0
	var visit func(hierarchyTargetNode)
	visit = func(node hierarchyTargetNode) {
		if node.Visible == "false" {
			return
		}
		if bounds, ok := normalizedTargetBounds(node.usableBounds(pkg), width, height); ok && bounds.contains(Point{X: x, Y: y}) {
			area := (bounds.Right - bounds.Left) * (bounds.Bottom - bounds.Top)
			if area <= selectedArea && (node.ResourceID != "" || node.Text != "" || node.Description != "" || node.Class != "") {
				digest := sha256.Sum256([]byte(document))
				selected = &ActionTarget{
					ResourceID: sanitizeTargetValue(node.ResourceID), Text: sanitizeTargetValue(node.Text), ContentDescription: sanitizeTargetValue(node.Description),
					ClassName: sanitizeTargetValue(node.Class), Bounds: bounds, ObservationID: "hierarchy:" + hex.EncodeToString(digest[:8]),
				}
				selectedArea = area
			}
		}
		for _, child := range node.Children {
			visit(child)
		}
	}
	visit(root)
	return selected
}

func normalizedTargetBounds(value string, width, height int) (Bounds, bool) {
	match := targetBoundsPattern.FindStringSubmatch(strings.TrimSpace(value))
	if len(match) != 5 {
		return Bounds{}, false
	}
	values := make([]int, 4)
	for index := range values {
		parsed, err := strconv.Atoi(match[index+1])
		if err != nil {
			return Bounds{}, false
		}
		values[index] = parsed
	}
	bounds := Bounds{Left: float64(values[0]) / float64(width), Top: float64(values[1]) / float64(height), Right: float64(values[2]) / float64(width), Bottom: float64(values[3]) / float64(height)}
	if !bounds.valid() {
		return Bounds{}, false
	}
	return bounds, true
}

func sanitizeTargetValue(value string) string {
	value = strings.TrimSpace(strings.ReplaceAll(value, "\x00", ""))
	if utf8.RuneCountInString(value) <= 256 {
		return value
	}
	runes := []rune(value)
	return string(runes[:256])
}
