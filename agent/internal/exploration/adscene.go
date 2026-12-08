package exploration

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zhoujun94511/xtest-nova/agent/internal/sessionpolicy"
)

const (
	adTypeAppOpen      = "app_open"
	adTypeInterstitial = "interstitial"
	adTypeRewarded     = "rewarded_video"
	adTypePlayable     = "playable_fullscreen"
	adPhaseWaiting     = "waiting_close"
	adPhaseClose       = "close_ready"
	adPhaseConfirm     = "confirm_exit"
	adPhaseEndCard     = "end_card"
)

type adScene struct{ Type, Phase string }

const adCandidateCooldown = 5 * time.Minute
const maxRejectedAdCandidates = 32

type rejectedAdCandidate struct {
	activity string
	scene    adScene
	action   Action
	until    time.Time
}

type adCandidateFilter struct {
	rejected []rejectedAdCandidate
	activity string
	scene    adScene
	now      time.Time
}

func (f adCandidateFilter) allows(n specialNode) bool {
	for _, entry := range f.rejected {
		if entry.activity != f.activity || entry.scene != f.scene || !f.now.Before(entry.until) {
			continue
		}
		a := &entry.action
		if n.Class != a.Class || n.ResourceID != a.ResourceID || n.Text != a.Text {
			continue
		}
		bounds, ok := parseBounds(n.Bounds)
		if ok && bounds == a.Bounds && n.Description == a.Description {
			return false
		}
	}
	return true
}

func (l *runLoop) rejectAdCandidate(activity string, scene adScene, action Action, now time.Time) {
	if scene.Phase == adPhaseClose {
		// The inspector promotes waiting_close to close_ready after selecting a tap.
		scene.Phase = adPhaseWaiting
	}
	if action.Description == "explicit ad dismiss control" || action.Description == "top-corner ad dismiss control" {
		action.Description = ""
	}
	if len(l.rejectedAdCandidates) == maxRejectedAdCandidates {
		copy(l.rejectedAdCandidates, l.rejectedAdCandidates[1:])
		l.rejectedAdCandidates = l.rejectedAdCandidates[:maxRejectedAdCandidates-1]
	}
	l.rejectedAdCandidates = append(l.rejectedAdCandidates, rejectedAdCandidate{activity, scene, action, now.Add(adCandidateCooldown)})
}

var adDismissResource = regexp.MustCompile(`(?:^|[^a-z0-9])(?:interstitial_close|ad_close|close_ad)(?:$|[^a-z0-9]|button|btn|icon)`)
var adLaunchURI = regexp.MustCompile(`(?i)(?:https?|market)(?::|%3a)(?:/|%2f){2}|intent(?::|%3a|;scheme=|%3bscheme%3d)`)

var adContentASCIIWords = []string{
	"advertisement", "advertisements", "sponsored",
	"anuncio", "anuncios", "publicite", "werbung",
	"iklan", "patrocinado", "sponsorise", "gesponsert", "bersponsor", "quang cao",
}
var adContentNonASCIIWords = []string{
	"anúncio", "anúncios", "publicité", "sponsorisé", "quảng cáo",
}
var adContentNonASCIISubstrings = []string{
	"广告", "廣告", "広告", "광고", "โฆษณา", "реклама", "إعلان",
}
var adDismissASCIIWords = []string{
	"close ad", "close ads", "close advertisement", "close advertisements",
	"skip ad", "skip ads", "skip advertisement", "skip advertisements",
}
var adDismissNonASCIISubstrings = []string{
	"关闭广告", "跳过广告", "關閉廣告", "跳過廣告", "広告を閉じる", "광고 닫기", "광고닫기",
	"ปิดโฆษณา", "đóng quảng cáo", "закрыть рекламу", "إغلاق الإعلان",
}

func isWordBoundaryChar(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsNumber(r)
}

func containsWholeWord(haystack, word string) bool {
	if len(word) == 0 || len(haystack) < len(word) {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(haystack[offset:], word)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(word)
		leftOK := start == 0
		if !leftOK {
			r, _ := utf8.DecodeLastRuneInString(haystack[:start])
			leftOK = isWordBoundaryChar(r)
		}
		rightOK := end == len(haystack)
		if !rightOK {
			r, _ := utf8.DecodeRuneInString(haystack[end:])
			rightOK = isWordBoundaryChar(r)
		}
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
		if offset >= len(haystack) {
			return false
		}
	}
}

func matchesAdDismissLabel(page string) bool {
	if page == "" {
		return false
	}
	norm := normalizeSpecial(page)
	for _, phrase := range adDismissASCIIWords {
		if containsWholeWord(norm, phrase) {
			return true
		}
	}
	if isASCIIOnly(norm) {
		return false
	}
	for _, sub := range adDismissNonASCIISubstrings {
		if strings.Contains(norm, sub) {
			return true
		}
	}
	return false
}

func adLaunchNode(node specialNode) bool {
	return adLaunchURI.MatchString(node.Text) || adLaunchURI.MatchString(node.Description) || adLaunchURI.MatchString(node.ResourceID)
}

func hasAdContentEvidence(page string) bool {
	if page == "" {
		return false
	}
	norm := normalizeSpecial(page)
	for _, word := range adContentASCIIWords {
		if containsWholeWord(norm, word) {
			return true
		}
	}
	if matchesAdDismissLabel(norm) {
		return true
	}
	if isASCIIOnly(norm) {
		return false
	}
	for _, word := range adContentNonASCIIWords {
		if containsWholeWord(norm, word) {
			return true
		}
	}
	for _, sub := range adContentNonASCIISubstrings {
		if strings.Contains(norm, sub) {
			return true
		}
	}
	return false
}

func inAppAdDismiss(nodes []specialNode, foreground, pageText string, filter adCandidateFilter) (Action, bool) {
	if !hasAdContentEvidence(pageText) {
		return Action{}, false
	}
	return findSpecialNodeAction(nodes, foreground, func(node specialNode) bool {
		return !adLaunchNode(node) && isExplicitInAppAdDismiss(normalizeSpecial(firstNonEmpty(node.Text, node.Description)), resourceEntry(node.ResourceID)) && filter.allows(node)
	})
}

func isExplicitInAppAdDismiss(label, resource string) bool {
	return matchesAdDismissLabel(label) || strings.Contains(label, "interstitial close") || adDismissResource.MatchString(resource)
}

func classifyAdScene(activity, pageText string) adScene {
	lex := activeLexicon()
	activity, pageText = activitySimpleName(activity), normalizeSpecial(pageText)
	scene := adScene{Type: adTypeInterstitial, Phase: adPhaseWaiting}
	switch {
	case containsAny(pageText, lex.adAppOpenMarkers) || strings.Contains(activity, "appopen") || strings.Contains(activity, "splash"):
		scene.Type = adTypeAppOpen
	case containsAny(pageText, lex.adRewardMarkers) || strings.Contains(activity, "reward"):
		scene.Type = adTypeRewarded
	case containsAny(pageText, lex.adPlayableMarkers) || strings.Contains(activity, "playable"):
		scene.Type = adTypePlayable
	}
	switch {
	case containsAny(pageText, lex.adConfirmMarkers):
		scene.Phase = adPhaseConfirm
	case containsAny(pageText, lex.adEndCardMarkers) && !containsAny(pageText, lex.adAppOpenMarkers):
		scene.Phase = adPhaseEndCard
	}
	return scene
}

func isEmbeddedAdContainer(resourceID, description, className string) bool {
	entry := resourceEntry(resourceID)
	value := normalizeSpecial(strings.Join([]string{entry, description, classSimpleName(className)}, " "))
	markers := []string{"advertisement-card", "ad_iframe", "native_ad", "nativead", "banner_ad", "bannerad", "ad_container", "adcontainer", "ad_view", "adview"}
	return strings.HasPrefix(entry, "ad_") || containsAny(value, markers)
}

func isAdDismissControl(label, resourceID string) bool {
	lex := activeLexicon()
	value := normalizeSpecial(label + " " + resourceEntry(resourceID))
	return lex.adDismissMatcher.matchesSpecial(value) || containsAny(value, lex.dismissResourceFragments)
}

func isKnownAdActivity(activity string) bool {
	class := sessionpolicy.Canonical(strings.ToLower(strings.TrimSpace(activity)))
	if _, componentClass, ok := strings.Cut(class, "/"); ok {
		class = componentClass
	}
	for _, marker := range activeLexicon().adActivityMarkers {
		if class == marker || (strings.HasSuffix(marker, ".") && strings.HasPrefix(class, marker)) {
			return true
		}
	}
	return false
}

func specialBackAction(kind, foreground, pageText string) Action {
	sum := sha256.Sum256([]byte(kind + "-back|" + foreground + "|" + pageText))
	return Action{ID: hex.EncodeToString(sum[:8]), Type: "back", Description: "bounded " + kind + " fallback", SpecialKind: kind, Policy: policyDismiss, Recovery: true}
}

// A web dialog can expose both its confirmation buttons and the underlying
// creative's close control in a single accessibility window. Use the smallest
// visible container that groups a dismiss choice with a continue choice.
func adConfirmationChoices(nodes []specialNode, foreground string) []specialNode {
	var choices []specialNode
	smallest := int(^uint(0) >> 1)
	for _, n := range nodes {
		if len(n.Children) < 2 || n.Visible == "false" || (n.Package != "" && n.Package != foreground) {
			continue
		}
		bounds, ok := parseBounds(n.Bounds)
		if !ok {
			continue
		}
		area := (bounds.Right - bounds.Left) * (bounds.Bottom - bounds.Top)
		if area >= smallest {
			continue
		}
		var exits []specialNode
		stay := false
		lex := activeLexicon()
		for _, child := range n.Children {
			if child.Visible == "false" || child.Enabled == "false" {
				continue
			}
			label := normalizeSpecial(firstNonEmpty(child.Text, child.Description))
			if oneOf(label, lex.adConfirmExitLabels...) {
				exits = append(exits, child)
			} else if oneOf(label, lex.adConfirmStayLabels...) {
				stay = true
			}
		}
		if stay && len(exits) > 0 {
			choices, smallest = exits, area
		}
	}
	return choices
}

func findExplicitAdDismissAction(nodes []specialNode, foreground, phase string, filter adCandidateFilter) (Action, bool) {
	lex := activeLexicon()
	allNodes := nodes
	targets := lex.adDismissText
	if phase == adPhaseConfirm {
		targets = lex.adExitTargets
		if choices := adConfirmationChoices(nodes, foreground); len(choices) > 0 {
			nodes = choices
			targets = append(append([]string(nil), lex.adConfirmExitLabels...), targets...)
		}
	}
	viewport, viewportOK := specialViewport(allNodes, foreground)
	bestArea, bestScore := int(^uint(0)>>1), -1
	var best specialNode
	for _, node := range nodes {
		if node.Package != "" && foreground != "" && node.Package != foreground || node.Enabled == "false" || node.Visible == "false" || node.Password == "true" || adLaunchNode(node) {
			continue
		}
		bounds, ok := parseBounds(node.Bounds)
		if !ok {
			continue
		}
		entry := resourceEntry(node.ResourceID)
		label := normalizeSpecial(strings.Join([]string{node.Text, node.Description, entry}, " "))
		resourceMatch := containsAny(entry, lex.dismissResourceFragments)
		textMatch := matchesSpecialTarget(label, targets)
		if !textMatch && !resourceMatch || !filter.allows(node) {
			continue
		}
		area := (bounds.Right - bounds.Left) * (bounds.Bottom - bounds.Top)
		if viewportOK && area > (viewport.Right-viewport.Left)*(viewport.Bottom-viewport.Top)/4 {
			continue
		}
		score := 0
		if resourceMatch {
			score += 200
		}
		if textMatch {
			score += 100
		}
		if node.Clickable == "true" {
			score += 20
		}
		if strings.Contains(label, "interstitial close") {
			score += 400
		}
		if score > bestScore || score == bestScore && area < bestArea {
			best, bestArea, bestScore = node, area, score
		}
	}
	if bestScore < 0 {
		return Action{}, false
	}
	bounds, _ := parseBounds(best.Bounds)
	x, y := bounds.Center()
	// Web ads often expose the whole close bar as a non-clickable accessibility
	// node while the actual X is its rightmost square.
	if strings.Contains(resourceEntry(best.ResourceID), "close") && bounds.Right-bounds.Left > 2*(bounds.Bottom-bounds.Top) {
		x = bounds.Right - (bounds.Bottom-bounds.Top)/2
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{"ad-explicit", foreground, best.ResourceID, best.Text, best.Bounds}, "|")))
	return Action{ID: hex.EncodeToString(sum[:8]), Type: "tap", X: x, Y: y, Text: best.Text, Description: firstNonEmpty(best.Description, "explicit ad dismiss control"), ResourceID: best.ResourceID, Class: best.Class, Bounds: bounds}, true
}

func findAdCornerAction(nodes []specialNode, foreground string, filter adCandidateFilter) (Action, bool) {
	viewport, ok := specialViewport(nodes, foreground)
	if !ok || viewport.Right-viewport.Left < 400 || viewport.Bottom-viewport.Top < 600 {
		return Action{}, false
	}
	width, height := viewport.Right-viewport.Left, viewport.Bottom-viewport.Top
	maxArea := width * height / 30
	bestScore := -1
	var best specialNode
	for _, node := range nodes {
		if node.Package != "" && foreground != "" && node.Package != foreground {
			continue
		}
		if node.Enabled == "false" || node.Visible == "false" || node.Password == "true" || node.Clickable != "true" || strings.EqualFold(node.Class, "android.webkit.WebView") {
			continue
		}
		bounds, valid := parseBounds(node.Bounds)
		if !valid {
			continue
		}
		itemWidth, itemHeight := bounds.Right-bounds.Left, bounds.Bottom-bounds.Top
		area := itemWidth * itemHeight
		x, y := bounds.Center()
		if y > viewport.Top+height/4 || (x > viewport.Left+width/4 && x < viewport.Right-width/4) || area < 144 || area > maxArea || itemWidth > width/4 || itemHeight > height/5 {
			continue
		}
		label := normalizeSpecial(firstNonEmpty(node.Text, node.Description))
		if adLaunchNode(node) || !filter.allows(node) {
			continue
		}
		lex := activeLexicon()
		resource := resourceEntry(node.ResourceID)
		resourceExplicit := containsAny(resource, lex.dismissResourceFragments)
		if label != "" && !matchesSpecialTarget(label, lex.adDismissText) && !resourceExplicit {
			continue
		}
		// Generic top-corner surfaces are often the ad creative itself.
		// Keep unlabeled coordinate fallback for image/button controls or
		// an explicit dismiss resource only.
		if label == "" && !resourceExplicit && !cornerDismissClass(node.Class) {
			continue
		}
		score := 10
		if matchesSpecialTarget(label, lex.adDismissText) || resourceExplicit {
			score += 100
		}
		if label == "" {
			score += 20
		}
		if area < maxArea/3 {
			score += 10
		}
		if score > bestScore {
			bestScore, best = score, node
		}
	}
	if bestScore < 0 {
		return Action{}, false
	}
	bounds, _ := parseBounds(best.Bounds)
	x, y := bounds.Center()
	sum := sha256.Sum256([]byte(strings.Join([]string{"ad-corner", foreground, best.ResourceID, best.Class, best.Bounds}, "|")))
	return Action{ID: hex.EncodeToString(sum[:8]), Type: "tap", X: x, Y: y, Text: best.Text, Description: firstNonEmpty(best.Description, "top-corner ad dismiss control"), ResourceID: best.ResourceID, Class: best.Class, Bounds: bounds}, true
}

func cornerDismissClass(className string) bool {
	name := strings.ToLower(strings.TrimSpace(className))
	return strings.Contains(name, "imageview") || strings.Contains(name, "imagebutton") || strings.HasSuffix(name, "button")
}

// findDelayedAdCornerNode locates a compact top-corner WebView/icon node
// (including non-clickable SVG/icon-font glyphs such as >| or X) inside a known
// full-screen ad Activity after Back has already failed to dismiss the creative.
func findDelayedAdCornerNode(hierarchy, foreground string, filter adCandidateFilter) (Action, bool) {
	nodes, err := visibleSpecialNodes(hierarchy)
	if err != nil {
		return Action{}, false
	}
	viewport, ok := specialViewport(nodes, foreground)
	if !ok || viewport.Right-viewport.Left < 400 || viewport.Bottom-viewport.Top < 600 {
		return Action{}, false
	}
	width, height := viewport.Right-viewport.Left, viewport.Bottom-viewport.Top
	maxW, maxH := width/5, height/10
	bestScore := -1
	bestArea := int(^uint(0) >> 1)
	var best specialNode
	for _, node := range nodes {
		if node.Package != "" && foreground != "" && node.Package != foreground {
			continue
		}
		if node.Enabled == "false" || node.Visible == "false" || node.Password == "true" || strings.EqualFold(node.Class, "android.webkit.WebView") {
			continue
		}
		if adLaunchNode(node) || !filter.allows(node) {
			continue
		}
		bounds, valid := parseBounds(node.Bounds)
		if !valid {
			continue
		}
		w, h := bounds.Right-bounds.Left, bounds.Bottom-bounds.Top
		if w < 36 || h < 36 || w > maxW || h > maxH {
			continue
		}
		x, y := bounds.Center()
		// Must sit in the top-left or top-right corner band.
		if y > viewport.Top+height/5 || (x > viewport.Left+width/4 && x < viewport.Right-width/4) {
			continue
		}
		lex := activeLexicon()
		label := normalizeSpecial(firstNonEmpty(node.Text, node.Description))
		if containsAny(label, lex.adEndCardMarkers) || strings.Contains(label, "install") || strings.Contains(label, "download") {
			continue
		}
		// Accept empty icon nodes, explicit dismiss labels, or compact 1-2 char
		// icon-font glyphs (e.g., X, ×, >|, single-glyph skip icons).
		runeCount := len([]rune(strings.TrimSpace(node.Text)))
		if label != "" && !matchesSpecialTarget(label, lex.adDismissText) && runeCount > 2 {
			continue
		}
		area := w * h
		score := 10
		if matchesSpecialTarget(label, lex.adDismissText) || containsAny(resourceEntry(node.ResourceID), lex.dismissResourceFragments) {
			score += 100
		}
		if w <= h*2 && h <= w*2 {
			score += 30 // square-ish icon button
		}
		if runeCount == 1 {
			score += 20
		}
		if score > bestScore || (score == bestScore && area < bestArea) {
			bestScore, bestArea, best = score, area, node
		}
	}
	if bestScore < 0 {
		return Action{}, false
	}
	bounds, _ := parseBounds(best.Bounds)
	x, y := bounds.Center()
	sum := sha256.Sum256([]byte(strings.Join([]string{"ad-delayed-corner", foreground, best.ResourceID, best.Class, best.Bounds}, "|")))
	return Action{
		ID:                hex.EncodeToString(sum[:8]),
		Type:              "tap",
		X:                 x,
		Y:                 y,
		Text:              best.Text,
		Description:       firstNonEmpty(best.Description, "delayed top-corner ad dismiss icon"),
		ResourceID:        best.ResourceID,
		Class:             best.Class,
		Bounds:            bounds,
		SpecialKind:       "ad",
		Policy:            policyDismiss,
		Recovery:          true,
		AdCandidateSource: "delayed_corner_icon",
	}, true
}

func onScreenSpecialNodes(nodes []specialNode, foreground string) []specialNode {
	viewport, ok := specialViewport(nodes, foreground)
	if !ok {
		return nodes
	}
	selected := make([]specialNode, 0, len(nodes))
	for _, node := range nodes {
		if node.Package != "" && foreground != "" && node.Package != foreground {
			continue
		}
		bounds, valid := parseBounds(node.Bounds)
		if !valid || bounds.Left >= viewport.Right {
			continue
		}
		x, y := bounds.Center()
		if x < viewport.Left || x > viewport.Right || y < viewport.Top || y > viewport.Bottom {
			continue
		}
		selected = append(selected, node)
	}
	return selected
}

func loadFailureAction(nodes []specialNode, foreground string) (Action, bool) {
	lex := activeLexicon()
	visible := onScreenSpecialNodes(nodes, foreground)
	if !lex.loadFailureMatcher.contains(specialPageText(visible, foreground)) {
		return Action{}, false
	}
	return findSpecialAction(visible, foreground, lex.loadRetryTargets, nil)
}

func specialViewport(nodes []specialNode, foreground string) (Bounds, bool) {
	var selected Bounds
	bestArea := 0
	for _, node := range nodes {
		if node.Package != "" && foreground != "" && node.Package != foreground {
			continue
		}
		bounds, ok := parseBounds(node.Bounds)
		if !ok {
			continue
		}
		if area := (bounds.Right - bounds.Left) * (bounds.Bottom - bounds.Top); area > bestArea {
			selected, bestArea = bounds, area
		}
	}
	return selected, bestArea > 0
}
