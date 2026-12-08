package exploration

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zhoujun94511/xtest-nova/agent/internal/sessionpolicy"
)

var digitsPattern = regexp.MustCompile(`\d+`)
var verificationFieldPattern = regexp.MustCompile(`(?:sms|verification|security|one[\s_-]*time)[\s_-]*code(?:$|[^a-z]|input|field|edit|view|text|digit|box|entry)`)
var errHierarchyNoNodes = errors.New("hierarchy has no nodes")

type inputProbe struct{ Kind, Text string }

type InputStrategy struct {
	CasesPerField int `json:"casesPerField,omitempty"`
	MaxLength     int `json:"maxLength,omitempty"`
}

const defaultInputCasesPerField = 1
const maxInputCasesPerField = 18
const defaultInputMaxLength = 64

type Bounds struct {
	Left, Top, Right, Bottom int
}

func (b Bounds) Valid() bool {
	return b.Left >= 0 && b.Top >= 0 && b.Right > b.Left && b.Bottom > b.Top
}
func (b Bounds) Center() (int, int) { return b.Left + (b.Right-b.Left)/2, b.Top + (b.Bottom-b.Top)/2 }

type Rules struct {
	DenyText              []string `json:"denyText,omitempty"`
	AllowText             []string `json:"allowText,omitempty"`
	AllowResourcePrefixes []string `json:"allowResourcePrefixes,omitempty"`
	RecoveryText          []string `json:"recoveryText,omitempty"`
}

type Action struct {
	ID                string `json:"id"`
	Type              string `json:"type"`
	X                 int    `json:"x"`
	Y                 int    `json:"y"`
	EndX              int    `json:"endX,omitempty"`
	EndY              int    `json:"endY,omitempty"`
	Direction         string `json:"direction,omitempty"`
	Recovery          bool   `json:"recovery,omitempty"`
	Backtrack         bool   `json:"backtrack,omitempty"`
	SpecialKind       string `json:"specialKind,omitempty"`
	AdCandidateSource string `json:"adCandidateSource,omitempty"`
	Policy            string `json:"policy,omitempty"`
	InputKind         string `json:"inputKind,omitempty"`
	InputLength       *int   `json:"inputLength,omitempty"`
	InputSeed         int64  `json:"inputSeed,omitempty"`
	Text              string `json:"text,omitempty"`
	Description       string `json:"description,omitempty"`
	ResourceID        string `json:"resourceId,omitempty"`
	Class             string `json:"class,omitempty"`
	Bounds            Bounds `json:"bounds"`
	PickerColumn      int    `json:"pickerColumn,omitempty"`
	familyShape       string
	listRow           *listRow
	checkable         bool
	selected          bool
	standaloneButton  bool
	exposedBackdrop   bool
	auditLabel        controlAuditLabel
	swipeRole         string
	inputPurpose      string
	rangeControl      rangeControlKey
}

// WindowObservation retains window ownership for stalled sessions without retaining page text.
type WindowObservation struct {
	Package string `json:"package,omitempty"`
	ID      string `json:"id,omitempty"`
	Type    string `json:"type,omitempty"`
	Layer   *int   `json:"layer,omitempty"`
	Active  string `json:"active,omitempty"`
	Focused string `json:"focused,omitempty"`
	HasRoot string `json:"hasRoot,omitempty"`
}

type Analysis struct {
	Windows                []WindowObservation `json:"windows,omitempty"`
	targetInteractive      bool
	visibleTarget          bool
	appLanguagePrompt      bool
	otherPickerHeading     bool
	visibleProgressBar     bool
	disabledBottomButton   string
	wizardPrompt           string
	unsafeForBlindGestures bool
	pinchCanvas            bool
	hasRenderSurface       bool
	screenWidth            int
	screenHeight           int
	imeBounds              *Bounds
	pickerColumns          int
	rangeControls          map[rangeControlKey]rangePosition
	ObservationID          string `json:"observationId,omitempty"`
	Fingerprint            string `json:"fingerprint"`
	Semantic               string `json:"semantic,omitempty"`
	SemanticFingerprint    string `json:"-"`
	Package                string `json:"package"`
	Activity               string `json:"activity,omitempty"`
	NodeCount              int    `json:"nodeCount"`
	TargetNodeCount        int    `json:"targetNodeCount"`
	ForeignNodeCount       int    `json:"foreignNodeCount"`
	probeCandidates        []Action
	regionProbes           []Action
	Filtered               int            `json:"filtered"`
	FilteredReasons        map[string]int `json:"filteredReasons,omitempty"`
	InputFields            int            `json:"inputFields"`
	Actions                []Action       `json:"actions"`
}

// activeSystemOverlay returns an Android-owned window that is currently
// active or focused above the target. It is used when the foreground package
// parser still reports the target activity underneath a system surface.
func (a Analysis) activeSystemOverlay(targetPackage string) (string, string, bool) {
	for _, window := range a.Windows {
		packageName := strings.TrimSpace(window.Package)
		if packageName == "" || packageName == targetPackage {
			continue
		}
		active := strings.EqualFold(window.Active, "true") || strings.EqualFold(window.Focused, "true")
		if !active || !isSystemRecoverySurface(packageName, window.ID) {
			continue
		}
		return packageName, window.ID, true
	}
	return "", "", false
}

func activeSystemOverlayInHierarchy(hierarchy, targetPackage string) bool {
	var document xmlDocument
	if err := xml.Unmarshal([]byte(hierarchy), &document); err != nil {
		return false
	}
	for _, root := range document.Nodes {
		window := root.windowObservation()
		if window.Package != "" && window.Package != targetPackage &&
			(strings.EqualFold(window.Active, "true") || strings.EqualFold(window.Focused, "true")) &&
			isSystemRecoverySurface(window.Package, window.ID) {
			return true
		}
	}
	for _, root := range document.RootlessWindows {
		window := root.windowObservation()
		if window.Package != "" && window.Package != targetPackage &&
			(strings.EqualFold(window.Active, "true") || strings.EqualFold(window.Focused, "true")) &&
			isSystemRecoverySurface(window.Package, window.ID) {
			return true
		}
	}
	return false
}

// Each previously counted rejection has one reason, using the evaluation order below.
func (a *Analysis) recordFiltered(reason string) {
	if a.FilteredReasons == nil {
		a.FilteredReasons = make(map[string]int)
	}
	a.Filtered++
	a.FilteredReasons[reason]++
}

type xmlDocument struct {
	ScreenWidth     int       `xml:"screen-width,attr"`
	ScreenHeight    int       `xml:"screen-height,attr"`
	Nodes           []xmlNode `xml:"node"`
	RootlessWindows []xmlNode `xml:"window"`
}

type xmlNode struct {
	parent           *xmlNode
	listOwner        *string
	backdropHit      *Bounds
	Hint             string    `xml:"hint,attr"`
	InputType        int       `xml:"input-type,attr"`
	WindowID         string    `xml:"window-id,attr"`
	WindowType       string    `xml:"window-type,attr"`
	WindowHasRoot    string    `xml:"window-has-root,attr"`
	WindowActive     string    `xml:"window-active,attr"`
	WindowLayer      *int      `xml:"window-layer,attr"`
	WindowTouchGuard bool      `xml:"window-touch-guard,attr"`
	WindowFocused    string    `xml:"window-focused,attr"`
	Text             string    `xml:"text,attr"`
	Description      string    `xml:"content-desc,attr"`
	ResourceID       string    `xml:"resource-id,attr"`
	Class            string    `xml:"class,attr"`
	Package          string    `xml:"package,attr"`
	Bounds           string    `xml:"bounds,attr"`
	VisibleBounds    string    `xml:"visible-bounds,attr"`
	ActionIDs        string    `xml:"action-ids,attr"`
	LongClickable    string    `xml:"long-clickable,attr"`
	Editable         string    `xml:"editable,attr"`
	Clickable        string    `xml:"clickable,attr"`
	Checkable        string    `xml:"checkable,attr"`
	Checked          string    `xml:"checked,attr"`
	Selected         string    `xml:"selected,attr"`
	Enabled          string    `xml:"enabled,attr"`
	Visible          string    `xml:"visible-to-user,attr"`
	Password         string    `xml:"password,attr"`
	Focusable        string    `xml:"focusable,attr"`
	Focused          string    `xml:"focused,attr"`
	Scrollable       string    `xml:"scrollable,attr"`
	ScrollCollection string    `xml:"scroll-collection,attr"`
	RangeDomain      string    `xml:"range-domain,attr"`
	RangePosition    string    `xml:"range-position,attr"`
	Children         []xmlNode `xml:"node"`
}

func (n *xmlNode) windowObservation() WindowObservation {
	return WindowObservation{Package: n.Package, ID: n.WindowID, Type: n.WindowType, Layer: n.WindowLayer, Active: n.WindowActive, Focused: n.WindowFocused, HasRoot: n.WindowHasRoot}
}

// An in-app panel can be above its activity while the activity retains focus.
// Compare Android application-window layers before falling back to focus.
type inputWindow struct {
	pkg, active, focused, bounds string
	windowType                   string
	layer                        *int
}

func (w inputWindow) coveredBy(roots []inputWindow) bool {
	a, valid := parseBounds(w.bounds)
	if w.pkg == "" || !valid {
		return false
	}
	for _, other := range roots {
		if other.pkg != w.pkg {
			continue
		}
		above := w.active == "false" && w.focused == "false" && (other.active == "true" || other.focused == "true")
		if w.windowType == "1" && other.windowType == "1" && w.layer != nil && other.layer != nil && *w.layer != *other.layer {
			above = *other.layer > *w.layer
		}
		if !above {
			continue
		}
		b, ok := parseBounds(other.bounds)
		if ok && a.Left < b.Right && b.Left < a.Right && a.Top < b.Bottom && b.Top < a.Bottom {
			return true
		}
	}
	return false
}

func (document *xmlDocument) inputRoots() []xmlNode {
	if len(document.Nodes) < 2 {
		return document.Nodes
	}
	windows := make([]inputWindow, len(document.Nodes))
	for i, root := range document.Nodes {
		windows[i] = inputWindow{root.Package, root.WindowActive, root.WindowFocused, firstNonEmpty(root.VisibleBounds, root.Bounds), root.WindowType, root.WindowLayer}
	}
	roots := make([]xmlNode, 0, len(windows))
	for i, root := range document.Nodes {
		if !windows[i].coveredBy(windows) {
			roots = append(roots, root)
		}
	}
	return roots
}

func Analyze(hierarchy, targetPackage string, rules Rules) (Analysis, error) {
	return AnalyzeWithInputStrategy(hierarchy, targetPackage, rules, 0, InputStrategy{CasesPerField: defaultInputCasesPerField, MaxLength: defaultInputMaxLength})
}

func AnalyzeWithInputStrategy(hierarchy, targetPackage string, rules Rules, seed int64, input InputStrategy) (Analysis, error) {
	if strings.TrimSpace(hierarchy) == "" {
		return Analysis{}, errors.New("hierarchy is empty")
	}
	var document xmlDocument
	if err := xml.Unmarshal([]byte(hierarchy), &document); err != nil {
		return Analysis{}, fmt.Errorf("parse hierarchy: %w", err)
	}
	if len(document.Nodes) == 0 && len(document.RootlessWindows) == 0 {
		return Analysis{}, errHierarchyNoNodes
	}
	analysis := Analysis{Package: targetPackage, Actions: []Action{}, screenWidth: document.ScreenWidth, screenHeight: document.ScreenHeight}
	signatures := make([]string, 0, 64)
	semanticSignatures := make([]string, 0, 64)
	for _, root := range document.Nodes {
		if root.Package == targetPackage && root.WindowTouchGuard {
			analysis.unsafeForBlindGestures = true
		}
		if root.WindowType == "2" && root.Visible != "false" {
			if imeB, ok := parseBounds(firstNonEmpty(root.VisibleBounds, root.Bounds)); ok && imeB.Valid() {
				copyB := imeB
				analysis.imeBounds = &copyB
			}
		}
		if len(analysis.Windows) < 32 {
			analysis.Windows = append(analysis.Windows, root.windowObservation())
		}
	}
	roots := document.inputRoots()
	for i := range roots {
		walkNode(&roots[i], targetPackage, rules, seed, input, &analysis, &signatures, &semanticSignatures)
	}
	for _, w := range document.RootlessWindows {
		if len(analysis.Windows) >= 32 {
			break
		}
		analysis.Windows = append(analysis.Windows, w.windowObservation())
	}
	analysis.Actions = filterMinorScrollTargets(analysis.Actions)
	if len(analysis.Actions) == 0 && !analysis.targetInteractive {
		if len(analysis.probeCandidates) > 8 {
			analysis.Actions = append(analysis.Actions, analysis.probeCandidates[:8]...)
		} else {
			analysis.Actions = analysis.probeCandidates
		}
	} else if len(analysis.regionProbes) > 0 {
		analysis.Actions = appendRegionProbes(analysis.Actions, analysis.regionProbes, 6)
	}
	analysis.probeCandidates = nil
	analysis.regionProbes = nil
	sort.Strings(signatures)
	sort.Strings(semanticSignatures)
	sum := sha256.Sum256([]byte(strings.Join(signatures, "\n")))
	analysis.Fingerprint = hex.EncodeToString(sum[:16])
	semanticSum := sha256.Sum256([]byte(strings.Join(semanticSignatures, "\n")))
	analysis.SemanticFingerprint = hex.EncodeToString(semanticSum[:16])
	sort.Slice(analysis.Actions, func(i, j int) bool {
		left, right := analysis.Actions[i], analysis.Actions[j]
		if left.Bounds.Top != right.Bounds.Top {
			return left.Bounds.Top < right.Bounds.Top
		}
		if left.Bounds.Left != right.Bounds.Left {
			return left.Bounds.Left < right.Bounds.Left
		}
		return left.ID < right.ID
	})
	return analysis, nil
}

func walkNode(node *xmlNode, targetPackage string, rules Rules, seed int64, input InputStrategy, analysis *Analysis, signatures, semanticSignatures *[]string) string {
	prepareBackdropHits(node)
	return walkNodeContext(node, targetPackage, rules, seed, input, analysis, signatures, semanticSignatures, false, false)
}

func pointInBounds(x, y int, b *Bounds) bool {
	return b != nil && x >= b.Left && x < b.Right && y >= b.Top && y < b.Bottom
}

func appendRegionProbes(existing, probes []Action, limit int) []Action {
	if limit <= 0 || len(probes) == 0 {
		return existing
	}
	seen := make(map[string]bool, len(existing))
	for _, a := range existing {
		seen[a.ID] = true
	}
	added := 0
	for _, probe := range probes {
		if added >= limit {
			break
		}
		if seen[probe.ID] {
			continue
		}
		overlapsExplicit := false
		for _, a := range existing {
			if a.Type == "swipe" || !a.Bounds.Valid() {
				continue
			}
			b := a.Bounds
			if pointInBounds(probe.X, probe.Y, &b) {
				overlapsExplicit = true
				break
			}
		}
		if overlapsExplicit {
			continue
		}
		seen[probe.ID] = true
		existing = append(existing, probe)
		added++
	}
	return existing
}

func walkNodeContext(node *xmlNode, targetPackage string, rules Rules, seed int64, input InputStrategy, analysis *Analysis, signatures, semanticSignatures *[]string, parentAdContext, parentWebView bool) string {
	analysis.NodeCount++
	if node.Package == targetPackage {
		analysis.TargetNodeCount++
	} else if node.Package != "" {
		analysis.ForeignNodeCount++
	}
	hasAction := func(id string) bool { return declaresAction(node.ActionIDs, id) }
	click := node.Clickable == "true" || hasAction("16") || hasAction("262144") || hasAction("524288") || node.Checkable == "true"
	longClick := node.LongClickable == "true" || hasAction("32")
	horizontal, forward, backward := scrollDirections(node.Class, node.ActionIDs)
	vertical := forward || backward
	adContext := parentAdContext || isEmbeddedAdContainer(node.ResourceID, node.Description, node.Class)
	inWebView := parentWebView || strings.EqualFold(node.Class, "android.webkit.WebView")
	labels := make([]string, 0, 3)
	firstChildAction := len(analysis.Actions)
	firstChildProbe := len(analysis.probeCandidates)
	for i := range node.Children {
		node.Children[i].parent = node
		if label := walkNodeContext(&node.Children[i], targetPackage, rules, seed, input, analysis, signatures, semanticSignatures, adContext, inWebView); label != "" {
			labels = append(labels, label)
		}
	}
	// A range widget can expose each visible value as a separate accessible
	// button. Its ordinal within the target hierarchy survives changes to row
	// values and positions, including on pickers with no labels or resource IDs.
	if (node.Class == "android.widget.NumberPicker" || node.Class == "android.widget.SeekBar") &&
		(node.Package == targetPackage || node.Package == "" || targetPackage == "") {
		analysis.pickerColumns++
		for i := firstChildAction; i < len(analysis.Actions); i++ {
			action := &analysis.Actions[i]
			if action.Type == "tap" && action.PickerColumn == 0 && numericPickerValue(firstNonEmpty(action.Text, action.Description)) {
				action.PickerColumn = analysis.pickerColumns
			}
		}
	}
	label := firstNonEmpty(node.Text, node.Description, strings.Join(labels, " "))
	fingerprintLabel := label
	class := classSimpleName(node.Class)
	if strings.Contains(class, "edittext") {
		fingerprintLabel = firstNonEmpty(node.Description, node.ResourceID, "<editable-value>")
	}
	bounds, boundsOK := parseBounds(firstNonEmpty(node.VisibleBounds, node.Bounds))
	if node.Package == targetPackage && boundsOK && node.Visible != "false" && node.Password != "true" && !adContext &&
		(isAppLanguagePrompt(node.Text) || isAppLanguagePrompt(node.Description)) {
		analysis.appLanguagePrompt = true
	}
	if node.Package == targetPackage && boundsOK && node.Visible != "false" && !adContext && !click && len(node.Children) == 0 &&
		class == "textview" && unrelatedPickerHeading(firstNonEmpty(node.Text, node.Description)) {
		analysis.otherPickerHeading = true
	}
	if analysis.wizardPrompt == "" && node.Package == targetPackage && node.Visible == "true" && node.Password != "true" &&
		!adContext && !click && len(node.Children) == 0 && class == "textview" && node.Text != "" && boundsOK &&
		analysis.screenHeight > 0 && bounds.Top > analysis.screenHeight/10 && bounds.Bottom < 3*analysis.screenHeight/4 &&
		strings.IndexFunc(node.Text, unicode.IsLetter) >= 0 {
		analysis.wizardPrompt = stableText(node.Text)
	}
	if node.Package == targetPackage && node.Enabled == "false" && node.Visible == "true" && node.Password != "true" &&
		!adContext && (click || strings.HasSuffix(class, "button")) && label != "" && boundsOK &&
		analysis.screenWidth > 0 && analysis.screenHeight > 0 && bounds.Top >= 2*analysis.screenHeight/3 &&
		bounds.Bottom-bounds.Top <= analysis.screenHeight/5 && bounds.Right-bounds.Left >= analysis.screenWidth/2 {
		analysis.disabledBottomButton = actionID("tap", node, label)
	}
	var rangeKey rangeControlKey
	if node.RangeDomain != "" && node.Package == targetPackage && targetPackage != "" && boundsOK &&
		node.Visible != "false" && node.Enabled != "false" && !adContext {
		rangeKey = analysis.observeRange(node, bounds)
	}
	if node.Package == targetPackage && boundsOK && node.Visible == "true" && !adContext {
		analysis.visibleTarget = true
		if class == "progressbar" && targetPackage != "" {
			analysis.visibleProgressBar = true
		}
		if analysis.screenWidth > 0 && analysis.screenHeight > 0 && bounds.Left <= 3*analysis.screenWidth/10 &&
			bounds.Right > 7*analysis.screenWidth/10 && bounds.Top <= analysis.screenHeight/2 && bounds.Bottom > analysis.screenHeight/2 {
			analysis.pinchCanvas = analysis.pinchCanvas || containsFragment(class, "imageview", "mapview", "pdfview", "documentview", "photoview", "zoomview")
			analysis.hasRenderSurface = analysis.hasRenderSurface || containsFragment(class, "surfaceview", "glsurfaceview", "textureview")
		}
	}
	// System UI, launchers and transient notification windows are included by
	// the multi-window provider. They are not part of the target application's
	// state and must not create artificial graph nodes.
	if node.Package == "" || targetPackage == "" || node.Package == targetPackage {
		*signatures = append(*signatures, strings.Join([]string{
			node.Package, node.Class, node.ResourceID, stableText(fingerprintLabel), node.Bounds,
			node.Clickable, node.Scrollable, node.ActionIDs, node.LongClickable, node.Visible, node.VisibleBounds,
		}, "|"))
		*semanticSignatures = append(*semanticSignatures, strings.Join([]string{
			node.Package, node.Class, node.ResourceID, stableText(fingerprintLabel), node.Clickable, node.Scrollable,
		}, "|"))
	}
	clickable := click && !strings.EqualFold(node.Class, "android.webkit.WebView")
	editable := node.Editable == "true" || hasAction("2097152") || strings.Contains(class, "edittext")
	actionable := clickable || longClick || editable || node.Scrollable == "true" || vertical || horizontal
	if len(node.Children) > 0 && len(analysis.Actions) == firstChildAction && len(analysis.probeCandidates) > firstChildProbe &&
		node.Package == targetPackage && !adContext {
		isWebViewContainer := strings.EqualFold(node.Class, "android.webkit.WebView")
		isLargeDeadContainer := !clickable && boundsOK && analysis.screenWidth > 0 && analysis.screenHeight > 0 &&
			int64(bounds.Right-bounds.Left)*int64(bounds.Bottom-bounds.Top)*5 >= int64(analysis.screenWidth)*int64(analysis.screenHeight)*2
		if isWebViewContainer || isLargeDeadContainer {
			analysis.regionProbes = append(analysis.regionProbes, analysis.probeCandidates[firstChildProbe:]...)
		}
	}
	if actionable && node.Package == targetPackage {
		analysis.targetInteractive = true
	}
	if !actionable {
		// Probe visible leaf controls in the target package when the page or a
		// large embedded WebView/custom container exposes no explicit
		// accessibility-clickable controls (common in Flutter, React Native,
		// WebView, and custom OnTouchListener views).
		const maxProbeCandidates = 16
		if len(analysis.probeCandidates) < maxProbeCandidates && len(node.Children) == 0 && node.Package == targetPackage &&
			node.Visible == "true" && node.Enabled == "true" && node.Password != "true" && boundsOK &&
			!adContext && allowed(label, node.Description, node.ResourceID, rules) && safeInputField(node, label) {
			w, h := bounds.Right-bounds.Left, bounds.Bottom-bounds.Top
			notFullScreen := analysis.screenWidth <= 0 || analysis.screenHeight <= 0 ||
				int64(w)*int64(h)*5 < int64(analysis.screenWidth)*int64(analysis.screenHeight)*4
			reasonableSize := w >= 24 && h >= 24 && notFullScreen
			explicitSignal := label != "" && (node.Focusable == "true" || strings.HasSuffix(node.Class, "Button") || (node.ResourceID != "" && node.Description != ""))
			webViewLeaf := inWebView && reasonableSize && label != "" && len([]rune(label)) <= 24
			implicitSignal := reasonableSize && (node.Description != "" || (node.ResourceID != "" && (label != "" || strings.HasSuffix(node.Class, "ImageView") || strings.HasSuffix(node.Class, "ImageButton") || strings.HasSuffix(node.Class, "View"))))
			if explicitSignal || implicitSignal || webViewLeaf {
				x, y := bounds.Center()
				if !pointInBounds(x, y, analysis.imeBounds) {
					analysis.probeCandidates = append(analysis.probeCandidates, Action{ID: actionID("probe", node, label), Type: "tap", Policy: "visible_leaf_probe", X: x, Y: y, Text: node.Text, Description: node.Description, ResourceID: node.ResourceID, Class: node.Class, Bounds: bounds})
				}
			}
		}
		return label
	}
	var reason string
	switch {
	case node.Enabled == "false":
		reason = "disabled"
	case node.Visible == "false":
		reason = "not_visible"
	case node.Password == "true":
		reason = "password"
	case !boundsOK:
		reason = "invalid_bounds"
	case node.Package != "" && targetPackage != "" && node.Package != targetPackage:
		reason = "foreign_package"
	case adContext && !isAdDismissControl(label, node.ResourceID):
		reason = "embedded_ad"
	case !allowed(label, node.Description, node.ResourceID, rules):
		reason = "control_policy"
	}
	if reason != "" {
		analysis.recordFiltered(reason)
		return label
	}
	tapBounds := bounds
	if node.backdropHit != nil {
		tapBounds = *node.backdropHit
		if !tapBounds.Valid() {
			analysis.recordFiltered("occluded_control")
			return label
		}
	}
	if editable && safeInputField(node, label) {
		analysis.InputFields++
		x, y := bounds.Center()
		fieldLabel := firstNonEmpty(node.Description, node.ResourceID, node.Class)
		purpose := fieldPurpose(node)
		for _, probe := range generateFieldProbes(seed, input, inputFieldIdentity(node, fieldLabel, bounds), purpose) {
			inputLength := utf8.RuneCountInString(probe.Text)
			analysis.Actions = append(analysis.Actions, Action{
				ID: inputActionID(probe.Kind, node, fieldLabel, bounds), Type: "input", InputKind: probe.Kind, InputLength: &inputLength, InputSeed: seed,
				X: x, Y: y, Text: probe.Text, Description: node.Description, ResourceID: node.ResourceID, Class: node.Class, Bounds: bounds,
				inputPurpose: purpose,
			})
		}
	}
	var audit controlAuditLabel
	if (clickable || longClick) && !editable && node.Text == "" && node.Description == "" && node.ResourceID == "" {
		audit = anonymousControlLabel(node, targetPackage, bounds)
	}
	if clickable && !editable {
		x, y := tapBounds.Center()
		if pointInBounds(x, y, analysis.imeBounds) {
			analysis.recordFiltered("ime_occluded")
			return label
		}
		text, description := inheritedControlLabel(node.Text, node.Description, firstNonEmpty(labels...))
		analysis.Actions = append(analysis.Actions, Action{
			ID: actionID("tap", node, label), Type: "tap", X: x, Y: y, Text: text,
			Description: description, ResourceID: node.ResourceID, Class: node.Class, Bounds: bounds,
			Recovery: isRecoveryText(label, rules), familyShape: listControlShape(node, label), listRow: namedListRow(node, bounds, audit), checkable: node.Checkable == "true", auditLabel: audit,
			standaloneButton: standaloneNamedButton(node),
			selected:         node.Selected == "true" || node.Checked == "true",
			exposedBackdrop:  node.backdropHit != nil,
		})
	}
	if longClick && !editable {
		x, y := tapBounds.Center()
		analysis.Actions = append(analysis.Actions, Action{ID: actionID("long_press", node, label), Type: "long_press", X: x, Y: y, Text: label, Description: node.Description, ResourceID: node.ResourceID, Class: node.Class, Bounds: bounds, auditLabel: audit, exposedBackdrop: node.backdropHit != nil})
	}
	firstSwipe := len(analysis.Actions)
	if horizontal && bounds.Right-bounds.Left >= 80 {
		_, y := bounds.Center()
		start, end := bounds.Right-(bounds.Right-bounds.Left)/4, bounds.Left+(bounds.Right-bounds.Left)/4
		if hasAction("16908345") && !hasAction("16908347") {
			start, end = end, start
		}
		analysis.Actions = append(analysis.Actions, Action{ID: actionID("swipe-horizontal", node, label), Type: "swipe", Direction: "horizontal", X: start, Y: y, EndX: end, EndY: y, Text: node.Text, Description: node.Description, ResourceID: node.ResourceID, Class: node.Class, Bounds: bounds})
	}
	if (vertical || (node.Scrollable == "true" && !horizontal)) && bounds.Bottom-bounds.Top >= 80 {
		x, _ := bounds.Center()
		upper, lower := bounds.Top+(bounds.Bottom-bounds.Top)/4, bounds.Top+(bounds.Bottom-bounds.Top)*3/4
		add := func(direction string, start, end int) {
			analysis.Actions = append(analysis.Actions, Action{
				ID: actionID("swipe-"+direction, node, label), Type: "swipe", Direction: direction,
				X: x, Y: start, EndX: x, EndY: end,
				Text: node.Text, Description: node.Description, ResourceID: node.ResourceID, Class: node.Class, Bounds: bounds,
			})
		}
		if forward || !backward {
			add("forward", lower, upper)
		}
		if backward {
			add("backward", upper, lower)
		}
	}
	if len(analysis.Actions) > firstSwipe {
		role := ScrollRoleFromClass(node.Class)
		if role == ScrollRoleRange || node.RangeDomain != "" || hasAction("16908349") { // ACTION_SET_PROGRESS
			role = ScrollRoleRange
		} else if node.ScrollCollection == "true" {
			role = ScrollRoleContainer
		}
		for i := firstSwipe; i < len(analysis.Actions); i++ {
			analysis.Actions[i].swipeRole = role
			analysis.Actions[i].rangeControl = rangeKey
		}
	}
	return label
}

// Keep one implementation of the token-boundary check for node and ad analysis.
//
//go:noinline
func declaresAction(ids, id string) bool {
	return strings.Contains(","+ids+",", ","+id+",")
}

func scrollDirections(class, ids string) (horizontal, forward, backward bool) {
	class = classSimpleName(class)
	horizontal = declaresAction(ids, "16908345") || declaresAction(ids, "16908347") || containsFragment(class, "horizontalscroll", "viewpager")
	forward = declaresAction(ids, "16908346") || (!horizontal && declaresAction(ids, "4096"))
	backward = declaresAction(ids, "16908344") || (!horizontal && declaresAction(ids, "8192"))
	return
}

func inputFieldIdentity(node *xmlNode, label string, bounds Bounds) string {
	return stableInputFieldIdentity(node.ResourceID, node.Description, node.Class, label, bounds)
}

// Compose and custom forms can expose the caption and editor as adjacent
// children of one row. Ambiguous rows do not provide a field label.
func fieldSiblingLabel(node *xmlNode) string {
	if node.parent == nil || len(node.parent.Children) != 2 {
		return ""
	}
	for i := range node.parent.Children {
		sibling := &node.parent.Children[i]
		if sibling != node && sibling.Visible != "false" && sibling.Package == node.Package && sibling.Clickable != "true" &&
			sibling.Editable != "true" && !strings.Contains(classSimpleName(sibling.Class), "edittext") {
			return firstNonEmpty(sibling.Text, sibling.Description)
		}
	}
	return ""
}

func fieldPurpose(node *xmlNode) string {
	switch node.InputType & 0xf {
	case 2: // TYPE_CLASS_NUMBER
		if node.InputType&0x2000 != 0 {
			return "decimal"
		}
		return "number"
	case 1:
		if variation := node.InputType & 0xff0; variation == 0x20 || variation == 0xd0 {
			return "email"
		}
	}
	label := strings.ToLower(strings.Join([]string{node.Hint, resourceEntry(node.ResourceID), node.Description, fieldSiblingLabel(node)}, " "))
	if containsAny(label, []string{"email", "e-mail", "邮箱", "邮件地址"}) {
		return "email"
	}
	if containsAny(label, []string{"search", "query", "keyword", "搜索", "搜尋", "关键词"}) {
		return "search"
	}
	if containsAny(label, []string{"quantity", "amount", "weight", "height", "duration", "数量", "重量", "时长"}) {
		return "number"
	}
	// Old accessibility providers may only expose the current numeric value.
	if _, err := strconv.ParseFloat(strings.TrimSpace(node.Text), 64); err == nil {
		return "number"
	}
	return ""
}

func stableInputFieldIdentity(resourceID, description, className, label string, bounds Bounds) string {
	// Resource IDs and accessibility descriptions identify the logical field
	// across viewport movement. Coordinates are only a last resort for legacy
	// layouts that expose no stable accessibility anchor.
	anchor := firstNonEmpty(resourceID, description)
	if anchor != "" {
		return strings.Join([]string{resourceID, description, className, stableText(anchor)}, "|")
	}
	return strings.Join([]string{className, stableText(label), strconv.Itoa(bounds.Left), strconv.Itoa(bounds.Top)}, "|")
}

func generateInputProbes(seed int64, strategy InputStrategy, field string) []inputProbe {
	return generateFieldProbes(seed, strategy, field, "")
}

func generateFieldProbes(seed int64, strategy InputStrategy, field, purpose string) []inputProbe {
	if strategy.CasesPerField <= 0 {
		strategy.CasesPerField = defaultInputCasesPerField
	}
	if strategy.MaxLength <= 0 {
		strategy.MaxLength = defaultInputMaxLength
	}
	ascii := []rune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789")
	digits := []rune("0123456789")
	cjk := []rune("测试边界中文输入验证内容样例")
	symbols := []rune("!@#$%^&*()_+-=[]{}:,.?/\\|")
	emoji := []rune("😀🚀✨🧪✅🌟🌈🎉")
	value := func(kind string, alphabet []rune, length int) string {
		if length > strategy.MaxLength {
			length = strategy.MaxLength
		}
		return deterministicRunes(seed, field+"|"+kind, alphabet, length)
	}
	boundary := 32
	probes := []inputProbe{
		{Kind: "ascii_short", Text: value("ascii_short", ascii, 8)},
		{Kind: "empty", Text: ""},
		{Kind: "whitespace", Text: "   "},
		{Kind: "ascii_min", Text: value("ascii_min", ascii, 1)},
		{Kind: "ascii_boundary_minus_1", Text: value("ascii_boundary_minus_1", ascii, boundary-1)},
		{Kind: "ascii_boundary", Text: value("ascii_boundary", ascii, boundary)},
		{Kind: "ascii_boundary_plus_1", Text: value("ascii_boundary_plus_1", ascii, boundary+1)},
		{Kind: "ascii_max", Text: value("ascii_max", ascii, strategy.MaxLength)},
		{Kind: "cjk", Text: value("cjk", cjk, 8)},
		{Kind: "symbols", Text: value("symbols", symbols, 12)},
		{Kind: "emoji", Text: value("emoji", emoji, 4)},
		{Kind: "mixed", Text: value("mixed_ascii", ascii, 5) + value("mixed_cjk", cjk, 3) + value("mixed_symbol", symbols, 3) + value("mixed_emoji", emoji, 2)},
		{Kind: "numeric_zero", Text: "0"},
		{Kind: "numeric_negative", Text: "-" + value("numeric_negative", digits, 6)},
		{Kind: "numeric_decimal", Text: value("numeric_decimal_a", digits, 3) + "." + value("numeric_decimal_b", digits, 4)},
		{Kind: "email_valid", Text: strings.ToLower(value("email_valid", ascii, 8)) + "@example.test"},
		{Kind: "email_invalid", Text: strings.ToLower(value("email_invalid", ascii, 6)) + "..@"},
		{Kind: "leading_trailing_space", Text: "  " + value("trim", ascii, 8) + "  "},
	}
	// Keep the configured corpus size and every boundary class. The ordinary
	// first case uses a valid field-specific example when a purpose is known.
	switch purpose {
	case "email":
		if strategy.MaxLength >= len("a@b.co") {
			probes[0], probes[15] = probes[15], probes[0]
			if len(probes[0].Text) > strategy.MaxLength {
				probes[0].Text = "a@b.co"
			}
		}
	case "number":
		probes[0] = inputProbe{Kind: "numeric_positive", Text: "1"}
	case "decimal":
		probes[0] = inputProbe{Kind: "numeric_positive", Text: "1"}
		if strategy.MaxLength >= 3 {
			probes[0] = inputProbe{Kind: "decimal_positive", Text: "1.5"}
		}
	case "search":
		probes[0] = inputProbe{Kind: "search_prefix", Text: "a"}
	}
	for index := range probes {
		probes[index].Text = limitRunes(probes[index].Text, strategy.MaxLength)
	}
	if strategy.CasesPerField < len(probes) {
		probes = probes[:strategy.CasesPerField]
	}
	return probes
}

func limitRunes(value string, maximum int) string {
	runes := []rune(value)
	if len(runes) <= maximum {
		return value
	}
	return string(runes[:maximum])
}

func deterministicRunes(seed int64, key string, alphabet []rune, length int) string {
	if length <= 0 || len(alphabet) == 0 {
		return ""
	}
	result := make([]rune, length)
	var seedBytes [8]byte
	binary.LittleEndian.PutUint64(seedBytes[:], uint64(seed))
	for index := range result {
		sum := sha256.Sum256(append(append(append([]byte{}, seedBytes[:]...), key...), byte(index), byte(index>>8)))
		result[index] = alphabet[binary.LittleEndian.Uint32(sum[:4])%uint32(len(alphabet))]
	}
	return string(result)
}

func inputActionID(kind string, node *xmlNode, label string, bounds Bounds) string {
	identity := "input|" + kind + "|" + inputFieldIdentity(node, label, bounds)
	sum := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(sum[:8])
}

func safeInputField(node *xmlNode, label string) bool {
	variation := node.InputType & 0xfff
	if node.Password == "true" || variation == 0x81 || variation == 0x91 || variation == 0xe1 || variation == 0x12 {
		return false
	}
	candidate := strings.ToLower(strings.Join([]string{label, node.Hint, node.Description, resourceEntry(node.ResourceID), fieldSiblingLabel(node)}, "|"))
	if verificationFieldPattern.MatchString(candidate) {
		return false
	}
	return !activeLexicon().sensitiveInputMatcher.contains(candidate)
}

func filterMinorScrollTargets(actions []Action) []Action {
	maxBottom := 0
	for _, action := range actions {
		if action.Bounds.Bottom > maxBottom {
			maxBottom = action.Bounds.Bottom
		}
	}
	if maxBottom == 0 {
		return actions
	}
	filtered := make([]Action, 0, len(actions))
	seen := map[string]bool{}
	for _, action := range actions {
		if action.Type == "swipe" && action.Direction != "horizontal" && (action.Bounds.Bottom-action.Bounds.Top)*4 < maxBottom {
			continue
		}
		if seen[action.ID] {
			continue
		}
		seen[action.ID] = true
		filtered = append(filtered, action)
	}
	return filtered
}

func actionID(kind string, node *xmlNode, label string) string {
	identity := strings.Join([]string{kind, node.ResourceID, node.Class, node.Bounds, stableText(label)}, "|")
	if kind == "long_press" && (label != "" || node.Description != "") {
		// A recycled row can expose a different item's menu at the same
		// bounds, even when only its number changed in the accessibility tree.
		identity += "\x00" + label + "\x00" + node.Description
	}
	sum := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(sum[:8])
}

func isRecoveryText(label string, rules Rules) bool {
	normalized := stableText(label)
	if normalized == "" {
		return false
	}
	if _, ok := activeLexicon().defaultRecoverySet[normalized]; ok {
		return true
	}
	for _, value := range rules.RecoveryText {
		if normalized == stableText(value) {
			return true
		}
	}
	return false
}

func parseBounds(value string) (Bounds, bool) {
	l, t, r, b, ok := sessionpolicy.ParseBounds(value)
	if !ok {
		return Bounds{}, false
	}
	return Bounds{Left: l, Top: t, Right: r, Bottom: b}, true
}

func allowed(text, description, resourceID string, rules Rules) bool {
	if verificationCodeRequest(text, description) || removalControl(text, description, resourceID) || isLanguageSwitch(Action{Text: text, Description: description, ResourceID: resourceID}) {
		return false
	}
	visible := strings.ToLower(text + " " + description)
	if activeLexicon().defaultDeniedMatcher.contains(visible + " " + resourceEntry(resourceID)) {
		return false
	}
	// Explicit caller rules may name a fully qualified resource.
	haystack := visible + " " + strings.ToLower(resourceID)
	for _, value := range rules.DenyText {
		if normalized := strings.ToLower(strings.TrimSpace(value)); normalized != "" && strings.Contains(haystack, normalized) {
			return false
		}
	}
	if len(rules.AllowText) == 0 && len(rules.AllowResourcePrefixes) == 0 {
		return true
	}
	for _, value := range rules.AllowText {
		if normalized := strings.ToLower(strings.TrimSpace(value)); normalized != "" && strings.Contains(haystack, normalized) {
			return true
		}
	}
	for _, prefix := range rules.AllowResourcePrefixes {
		if prefix = strings.TrimSpace(prefix); prefix != "" && strings.HasPrefix(resourceID, prefix) {
			return true
		}
	}
	return false
}

func stableText(value string) string {
	if value == "" {
		return ""
	}
	if !isAlreadyNormalizedSpecial(value) {
		value = strings.ToLower(strings.Join(strings.Fields(value), " "))
	}
	for i := 0; i < len(value); i++ {
		if value[i] >= '0' && value[i] <= '9' {
			return digitsPattern.ReplaceAllString(value, "#")
		}
	}
	return value
}

// inheritedControlLabel copies the first child label onto a clickable parent
// that exposes no text of its own. Otherwise every empty parent shares one
// semantic key and a single control is selected on every page.
func inheritedControlLabel(text, description, childLabel string) (string, string) {
	if strings.TrimSpace(text) != "" || strings.TrimSpace(description) != "" {
		return text, description
	}
	childLabel = strings.TrimSpace(childLabel)
	runes := []rune(childLabel)
	if len(runes) == 0 {
		return text, description
	}
	if len(runes) > 32 {
		childLabel = string(runes[:32])
	}
	return text, childLabel
}

// Share the trimming loop across traversal and policy call sites in the mobile binary.
//
//go:noinline
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}
