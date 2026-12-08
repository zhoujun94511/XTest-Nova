package exploration

import (
	"fmt"
	"math"
)

const (
	blackboxGridCols = 6
	blackboxGridRows = 10
	blackboxGridSize = blackboxGridCols * blackboxGridRows
)

// blackboxGridExplorer provides a generic, Monkey-grade safety net for screens
// whose accessibility tree is empty or opaque (Flutter, Unity, Cocos, custom
// canvas views, or obfuscated overlays). It samples a safe interior 6x10 grid
// with least-visited priority, periodic directional swipes, and universal
// top-corner dismiss hotspots while avoiding system chrome and blocked regions.
type blackboxGridExplorer struct {
	visits     map[string][]int
	stepCounts map[string]int
}

func (e *blackboxGridExplorer) ensureActivity(activity string) []int {
	if e.visits == nil {
		e.visits = make(map[string][]int)
	}
	if e.stepCounts == nil {
		e.stepCounts = make(map[string]int)
	}
	grid := e.visits[activity]
	if len(grid) != blackboxGridSize {
		grid = make([]int, blackboxGridSize)
		e.visits[activity] = grid
	}
	return grid
}

// nextAction selects the next safe fallback gesture for an opaque screen.
func (e *blackboxGridExplorer) nextAction(activity string, screenW, screenH int, seed int64, page *pageExclusions) (Action, bool) {
	if screenW <= 0 || screenH <= 0 {
		return Action{}, false
	}
	grid := e.ensureActivity(activity)
	step := e.stepCounts[activity]
	e.stepCounts[activity] = step + 1

	// Periodically probe universal dismiss corners (both immersive fullscreen
	// top band and below-status-bar band) and bottom primary CTA buttons
	// (START / PLAY / CONTINUE) above the system gesture bar.
	var hx, hy int
	isHotspot := false
	switch step % 15 {
	case 2: // immersive fullscreen top-right X (e.g. Unity/Cocos promo overlay)
		hx, hy, isHotspot = (screenW*94)/100, (screenH*3)/100+10, true
	case 5: // standard below-status-bar top-right X
		hx, hy, isHotspot = (screenW*92)/100, (screenH*8)/100, true
	case 7: // bottom-right/center primary CTA (START / PLAY / OK)
		hx, hy, isHotspot = (screenW*64)/100, (screenH*92)/100, true
	case 10: // immersive fullscreen top-left X / Back
		hx, hy, isHotspot = (screenW*6)/100, (screenH*3)/100+10, true
	case 11: // standard below-status-bar top-left X / Skip
		hx, hy, isHotspot = (screenW*8)/100, (screenH*8)/100, true
	case 14: // bottom-center primary CTA
		hx, hy, isHotspot = (screenW*50)/100, (screenH*92)/100, true
	}
	if isHotspot {
		hotspot := Action{
			ID:     fmt.Sprintf("blackbox:hotspot:%d", step),
			Type:   "tap",
			Policy: "blackbox_hotspot_fallback",
			X:      hx,
			Y:      hy,
			Bounds: Bounds{Left: max(0, hx-20), Top: max(0, hy-20), Right: min(screenW, hx+20), Bottom: min(screenH, hy+20)},
		}
		if page == nil || !page.blocks(hotspot) {
			return hotspot, true
		}
	}

	// Every 4th step, perform a safe interior directional swipe to advance
	// scrollable blackbox canvases or carousels, starting with swipe up (scroll forward).
	if step > 0 && step%4 == 0 {
		dirIdx := ((step / 4) - 1) % 4
		cx, cy := screenW/2, screenH/2
		var action Action
		switch dirIdx {
		case 0: // swipe up (scroll forward)
			action = Action{ID: fmt.Sprintf("blackbox:swipe:up:%d", step), Type: "swipe", Direction: "forward", Policy: "blackbox_grid_fallback", X: cx, Y: (screenH * 72) / 100, EndX: cx, EndY: (screenH * 28) / 100}
		case 1: // swipe left (horizontal forward)
			action = Action{ID: fmt.Sprintf("blackbox:swipe:left:%d", step), Type: "swipe", Direction: "horizontal", Policy: "blackbox_grid_fallback", X: (screenW * 80) / 100, Y: cy, EndX: (screenW * 20) / 100, EndY: cy}
		case 2: // swipe down (scroll backward)
			action = Action{ID: fmt.Sprintf("blackbox:swipe:down:%d", step), Type: "swipe", Direction: "backward", Policy: "blackbox_grid_fallback", X: cx, Y: (screenH * 28) / 100, EndX: cx, EndY: (screenH * 72) / 100}
		default: // swipe right
			action = Action{ID: fmt.Sprintf("blackbox:swipe:right:%d", step), Type: "swipe", Direction: "horizontal", Policy: "blackbox_grid_fallback", X: (screenW * 20) / 100, Y: cy, EndX: (screenW * 80) / 100, EndY: cy}
		}
		if page == nil || !page.blocks(action) {
			return action, true
		}
	}

	// Safe interior band: X in [8%, 92%], Y in [10%, 88%].
	leftMargin := (screenW * 8) / 100
	rightEdge := (screenW * 92) / 100
	topMargin := (screenH * 10) / 100
	bottomEdge := (screenH * 88) / 100
	spanW := max(1, rightEdge-leftMargin)
	spanH := max(1, bottomEdge-topMargin)

	bestIdx := -1
	bestVisits := math.MaxInt
	var bestRank uint64 = math.MaxUint64
	var bestAction Action

	for row := 0; row < blackboxGridRows; row++ {
		cellTop := topMargin + (row*spanH)/blackboxGridRows
		cellBottom := topMargin + ((row+1)*spanH)/blackboxGridRows
		cy := (cellTop + cellBottom) / 2
		for col := 0; col < blackboxGridCols; col++ {
			idx := row*blackboxGridCols + col
			cellLeft := leftMargin + (col*spanW)/blackboxGridCols
			cellRight := leftMargin + ((col+1)*spanW)/blackboxGridCols
			cx := (cellLeft + cellRight) / 2
			candidate := Action{
				ID:     fmt.Sprintf("blackbox:grid:%d:%d", col, row),
				Type:   "tap",
				Policy: "blackbox_grid_fallback",
				X:      cx,
				Y:      cy,
				Bounds: Bounds{Left: cellLeft, Top: cellTop, Right: cellRight, Bottom: cellBottom},
			}
			if page != nil && page.blocks(candidate) {
				continue
			}
			v := grid[idx]
			rank := actionRank(seed+int64(step), candidate.ID)
			if v < bestVisits || (v == bestVisits && rank < bestRank) {
				bestVisits = v
				bestRank = rank
				bestIdx = idx
				bestAction = candidate
			}
		}
	}
	if bestIdx < 0 {
		return Action{}, false
	}
	grid[bestIdx]++
	return bestAction, true
}
