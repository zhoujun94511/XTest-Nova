package exploration

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	specialModeSafe     = "safe"
	specialModeDisabled = "disabled"
	policyPause         = "pause"
	policyAccept        = "accept"
	policyDecline       = "decline"
	policyAllow         = "allow"
	policyDeny          = "deny"
	policyDismiss       = "dismiss"
	policyExplore       = "explore"
	policyAdvance       = "advance"
)

// SpecialHandling controls the deterministic pre-processing performed before
// ordinary graph exploration. Empty values select the conservative defaults.
type SpecialHandling struct {
	Mode             string `json:"mode,omitempty"`
	ConsentPolicy    string `json:"consentPolicy,omitempty"`
	PermissionPolicy string `json:"permissionPolicy,omitempty"`
	PaywallPolicy    string `json:"paywallPolicy,omitempty"`
	AdPolicy         string `json:"adPolicy,omitempty"`
	ReviewPolicy     string `json:"reviewPolicy,omitempty"`
	OnboardingPolicy string `json:"onboardingPolicy,omitempty"`
	MaxAttempts      int    `json:"maxAttempts,omitempty"`
	AdMaxWaitSeconds int    `json:"adMaxWaitSeconds,omitempty"`
}

func (p *SpecialHandling) normalize() error {
	if p.Mode == "" {
		p.Mode = specialModeSafe
	}
	if p.ConsentPolicy == "" {
		p.ConsentPolicy = policyAccept
	}
	if p.PermissionPolicy == "" {
		p.PermissionPolicy = policyAllow
	}
	if p.PaywallPolicy == "" {
		p.PaywallPolicy = policyExplore
	}
	if p.AdPolicy == "" {
		p.AdPolicy = policyDismiss
	}
	if p.ReviewPolicy == "" {
		p.ReviewPolicy = policyDismiss
	}
	if p.OnboardingPolicy == "" {
		p.OnboardingPolicy = policyAdvance
	}
	if p.MaxAttempts == 0 {
		p.MaxAttempts = 3
	}
	if p.AdMaxWaitSeconds == 0 {
		p.AdMaxWaitSeconds = 75
	}
	if !oneOf(p.Mode, specialModeSafe, specialModeDisabled) {
		return errors.New("specialHandling.mode must be safe or disabled")
	}
	if !oneOf(p.ConsentPolicy, policyPause, policyAccept, policyDecline) {
		return errors.New("specialHandling.consentPolicy must be pause, accept, or decline")
	}
	if !oneOf(p.PermissionPolicy, policyPause, policyAllow, policyDeny) {
		return errors.New("specialHandling.permissionPolicy must be pause, allow, or deny")
	}
	if !oneOf(p.PaywallPolicy, policyPause, policyDismiss, policyExplore) {
		return errors.New("specialHandling.paywallPolicy must be pause, dismiss, or explore")
	}
	if !oneOf(p.AdPolicy, policyPause, policyDismiss) {
		return errors.New("specialHandling.adPolicy must be pause or dismiss")
	}
	if !oneOf(p.ReviewPolicy, policyPause, policyDismiss) {
		return errors.New("specialHandling.reviewPolicy must be pause or dismiss")
	}
	if !oneOf(p.OnboardingPolicy, policyPause, policyAdvance) {
		return errors.New("specialHandling.onboardingPolicy must be pause or advance")
	}
	if p.MaxAttempts < 1 || p.MaxAttempts > 20 {
		return errors.New("specialHandling.maxAttempts must be between 1 and 20")
	}
	if p.AdMaxWaitSeconds < 1 || p.AdMaxWaitSeconds > 180 {
		return errors.New("specialHandling.adMaxWaitSeconds must be between 1 and 180")
	}
	return nil
}

// Share this comparison loop across the mobile scene policies.
//
//go:noinline
func oneOf(value string, values ...string) bool {
	for _, candidate := range values {
		if value == candidate {
			return true
		}
	}
	return false
}

type SpecialEvent struct {
	Kind             string  `json:"kind"`
	Policy           string  `json:"policy"`
	Outcome          string  `json:"outcome"`
	Fingerprint      string  `json:"fingerprint,omitempty"`
	Foreground       string  `json:"foreground,omitempty"`
	OnboardingRule   string  `json:"onboardingRule,omitempty"`
	EvidenceStepID   string  `json:"evidenceStepId,omitempty"`
	AdType           string  `json:"adType,omitempty"`
	AdPhase          string  `json:"adPhase,omitempty"`
	WaitLimitSeconds int     `json:"waitLimitSeconds,omitempty"`
	Reason           string  `json:"reason,omitempty"`
	Action           *Action `json:"action,omitempty"`
	PostWaitAction   *Action `json:"postWaitAction,omitempty"`
	FallbackAction   *Action `json:"fallbackAction,omitempty"`
}

type specialNode struct {
	WindowType    string        `xml:"window-type,attr"`
	WindowLayer   *int          `xml:"window-layer,attr"`
	WindowActive  string        `xml:"window-active,attr"`
	WindowFocused string        `xml:"window-focused,attr"`
	VisibleBounds string        `xml:"visible-bounds,attr"`
	Text          string        `xml:"text,attr"`
	Description   string        `xml:"content-desc,attr"`
	ResourceID    string        `xml:"resource-id,attr"`
	Class         string        `xml:"class,attr"`
	Package       string        `xml:"package,attr"`
	Bounds        string        `xml:"bounds,attr"`
	Clickable     string        `xml:"clickable,attr"`
	Checkable     string        `xml:"checkable,attr"`
	Scrollable    string        `xml:"scrollable,attr"`
	ActionIDs     string        `xml:"action-ids,attr"`
	Enabled       string        `xml:"enabled,attr"`
	Visible       string        `xml:"visible-to-user,attr"`
	Password      string        `xml:"password,attr"`
	Children      []specialNode `xml:"node"`
	scrollParent  *specialNode
}

type specialDocument struct {
	Nodes []specialNode `xml:"node"`
}

var currencyPrice = regexp.MustCompile(`\p{Sc}\s*[0-9]|[0-9][0-9.,]*\s*\p{Sc}`)

// hasPossibleCurrency quickly skips RE2 \p{Sc} scanning on ASCII text with no '$'.
func hasPossibleCurrency(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '$' || s[i] >= 0x80 {
			return true
		}
	}
	return false
}

func hasCurrencyPrice(s string) bool {
	return hasPossibleCurrency(s) && currencyPrice.MatchString(s)
}

func isPaywallPage(activity, pageText string) bool {
	lex := activeLexicon()
	return strings.Contains(activitySimpleName(activity), "paywall") || lex.paywallMatcher.contains(pageText) ||
		(hasCurrencyPrice(pageText) && lex.billingPeriodMatcher.contains(pageText))
}

func isSkippableAuthWall(nodes []specialNode, foreground, activity, pageText string) bool {
	lex := activeLexicon()
	if !lex.authWallMatcher.contains(pageText) {
		return false
	}
	if !hasSpecialTarget(nodes, foreground, lex.authSkipTargets, lex.dismissResourceFragments) {
		return false
	}
	act := activitySimpleName(activity)
	authActivity := strings.Contains(act, "login") || strings.Contains(act, "signin") ||
		strings.Contains(act, "auth") || strings.Contains(act, "register") || strings.Contains(act, "welcome")
	if authActivity {
		return true
	}
	// On non-explicitly-named Activities, require additional auth context
	// (password/input/OAuth cues) and a focused surface (<= 12 clickable nodes)
	// so ordinary main screens that merely show a "Sign in" button are untouched.
	if !lex.authContextMatcher.contains(pageText) {
		return false
	}
	clickable := 0
	hasEdit := false
	for _, n := range nodes {
		if n.Package != foreground || n.Visible == "false" {
			continue
		}
		if n.Clickable == "true" || declaresAction(n.ActionIDs, "16") {
			clickable++
		}
		if n.Password == "true" || strings.Contains(strings.ToLower(n.Class), "edittext") {
			hasEdit = true
		}
	}
	return clickable <= 12 && (hasEdit || clickable <= 8)
}

func inspectSpecial(hierarchy, targetPackage, foreground string, policy SpecialHandling) (SpecialEvent, bool, error) {
	return inspectSpecialActivity(hierarchy, targetPackage, foreground, "", policy)
}

func inspectSpecialActivity(hierarchy, targetPackage, foreground, activity string, policy SpecialHandling) (SpecialEvent, bool, error) {
	return inspectSpecialWithWizard(hierarchy, targetPackage, foreground, activity, policy, &wizardObservation{}, nil)
}

// The same observation informs special dispatch and ordinary graph scheduling.
// A numeric picker can continue an established wizard, but cannot establish one.
type wizardObservation struct {
	prior         bool
	numericPicker bool
	forward       Action
	rule          string
}

func inspectSpecialWithWizard(hierarchy, targetPackage, foreground, activity string, policy SpecialHandling, wizard *wizardObservation, rejected []rejectedAdCandidate) (SpecialEvent, bool, error) {
	if policy.Mode == specialModeDisabled {
		return SpecialEvent{}, false, nil
	}
	nodes, err := visibleSpecialNodes(hierarchy)
	if err != nil {
		return SpecialEvent{}, false, fmt.Errorf("parse special-scene hierarchy: %w", err)
	}
	pageText := specialPageText(nodes, foreground)
	kind, selectedPolicy := "", ""
	var targets, resourceFragments []string
	var action Action
	var ok bool
	lex := activeLexicon()
	if foreground != targetPackage && isPermissionController(foreground) && isPermissionSurface(activity, foreground, nodes) {
		kind, selectedPolicy = "permission", policy.PermissionPolicy
		action, ok = permissionDecision(nodes, foreground, selectedPolicy)
	} else if foreground != targetPackage && isSystemPicker(foreground) {
		kind, selectedPolicy = "system_picker", policyDismiss
	} else if foreground != targetPackage && isSystemSettings(foreground) {
		kind, selectedPolicy = "system_settings", policyDismiss
	} else if foreground != targetPackage && foreground == "android" && lex.resolverMatcher.contains(pageText) {
		kind, selectedPolicy = "system_resolver", policyDismiss
	} else if isReviewController(foreground) && lex.reviewMatcher.contains(pageText) {
		kind, selectedPolicy, targets, resourceFragments = "review", policy.ReviewPolicy, lex.dismissTargets, lex.dismissResourceFragments
	} else if isReviewController(foreground) && lex.billingErrorMatcher.contains(pageText) {
		kind, selectedPolicy, targets = "billing_error", policyDismiss, lex.billingErrorTargets
	} else if isReviewController(foreground) && lex.purchaseMatcher.contains(pageText) {
		kind, selectedPolicy = "purchase_confirmation", policyDismiss
	} else if foreground != targetPackage {
		return SpecialEvent{}, false, nil
	} else if lex.targetPurchaseConfirmationMatcher.contains(pageText) {
		kind, selectedPolicy, targets, resourceFragments = "purchase_confirmation", policyDismiss, lex.dismissTargets, lex.dismissResourceFragments
	} else if event, found := inspectConsent(nodes, targetPackage, foreground, pageText, policy.ConsentPolicy); found {
		return event, true, nil
	} else if isKnownAdActivity(activity) {
		kind, selectedPolicy, targets, resourceFragments = "ad", policy.AdPolicy, lex.dismissTargets, lex.dismissResourceFragments
	} else if retry, loadOK := loadFailureAction(nodes, foreground); foreground == targetPackage && loadOK {
		retry.SpecialKind, retry.Policy, retry.Recovery = "load_failure", policyDismiss, true
		// BACK is the fallback when the current page has no observed safe route.
		fallback := Action{ID: "load-failure-back", Type: "back", Description: "leave load failure page", SpecialKind: "load_failure", Policy: policyDismiss, Recovery: true}
		event := SpecialEvent{Kind: "load_failure", Policy: policyDismiss, Outcome: "action", Foreground: foreground, Reason: "visible page reported a load failure and exposed a retry control", Action: &retry, FallbackAction: &fallback}
		event.Fingerprint = specialFingerprint(event.Kind, foreground, specialPageText(onScreenSpecialNodes(nodes, foreground), foreground))
		return event, true, nil
	} else if foreground == targetPackage && lex.purchaseFailureMatcher.contains(pageText) && hasSpecialTarget(nodes, foreground, lex.dismissTargets, lex.dismissResourceFragments) {
		kind, selectedPolicy, targets, resourceFragments = "purchase_failure", policyDismiss, lex.dismissTargets, lex.dismissResourceFragments
	} else if foreground == targetPackage && lex.updateDialogMatcher.contains(pageText) && hasSpecialTarget(nodes, foreground, lex.updateDismissTargets, lex.dismissResourceFragments) {
		kind, selectedPolicy, targets, resourceFragments = "update_dialog", policyDismiss, lex.updateDismissTargets, lex.dismissResourceFragments
	} else if candidate, found := inAppAdDismiss(nodes, foreground, pageText, adCandidateFilter{}); foreground == targetPackage && found {
		kind, selectedPolicy, action, ok = "ad", policy.AdPolicy, candidate, true
	} else if foreground == targetPackage && isPaywallPage(activity, pageText) {
		kind, selectedPolicy, targets, resourceFragments = "paywall", policy.PaywallPolicy, lex.dismissTargets, lex.dismissResourceFragments
	} else if foreground == targetPackage && isOnboardingPage(nodes, foreground, activity, wizard) {
		kind, selectedPolicy = "onboarding", policy.OnboardingPolicy
		if wizard.forward.ID != "" {
			action, ok = wizard.forward, true
		}
	} else if foreground == targetPackage && isSkippableAuthWall(nodes, foreground, activity, pageText) {
		kind, selectedPolicy, targets, resourceFragments = "auth_wall", policyDismiss, lex.authSkipTargets, lex.dismissResourceFragments
	} else if foreground == targetPackage && lex.premiumFeatureMatcher.contains(pageText) {
		kind, selectedPolicy, targets, resourceFragments = "paywall", policy.PaywallPolicy, lex.dismissTargets, lex.dismissResourceFragments
	} else {
		return SpecialEvent{}, false, nil
	}
	event := SpecialEvent{Kind: kind, Policy: selectedPolicy, Foreground: foreground, OnboardingRule: wizard.rule}
	if kind == "ad" {
		scene := classifyAdScene(activity, pageText)
		filter := adCandidateFilter{rejected, activity, scene, time.Now()}
		source := "in_app_explicit"
		if ok {
			// Keep an embedded ad recognized even when its only exit handed off externally.
			if len(rejected) > 0 {
				action, ok = inAppAdDismiss(nodes, foreground, pageText, filter)
			}
		} else {
			action, ok = findExplicitAdDismissAction(nodes, foreground, scene.Phase, filter)
			source = "explicit_dismiss"
			// When the exit dialog's controls are exhausted, Back is safer than
			// tapping the underlying creative while the dialog is still active.
			confirmDialog := !ok && scene.Phase == adPhaseConfirm && len(adConfirmationChoices(nodes, foreground)) > 0
			if !ok && !confirmDialog {
				action, ok = findSpecialNodeAction(nodes, foreground, func(node specialNode) bool {
					return !adLaunchNode(node) && (matchesSpecialTarget(normalizeSpecial(firstNonEmpty(node.Text, node.Description)), targets) || containsAny(resourceEntry(node.ResourceID), resourceFragments)) && filter.allows(node)
				})
				source = "generic_dismiss"
			}
			if !ok && !confirmDialog {
				action, ok = findAdCornerAction(nodes, foreground, filter)
				source = "corner_control"
			}
		}
		if ok {
			action.AdCandidateSource = source
		}
		// Only report a ready exit when this observation provides an actual
		// target. Ordinary resource names can contain the dismiss label "x".
		if ok && scene.Phase == adPhaseWaiting {
			scene.Phase = adPhaseClose
		}
		event.AdType, event.AdPhase = scene.Type, scene.Phase
	}
	event.Fingerprint = specialFingerprint(kind, foreground, pageText)
	if kind == "onboarding" && wizard.rule == "disabled_forward_and_back" && selectedPolicy == policyAdvance {
		event.Outcome = "explore"
		event.Reason = "a wizard step needs a selection before its forward control is enabled"
		return event, true, nil
	}
	if selectedPolicy == policyExplore {
		event.Outcome = "explore"
		event.Reason = "paywall is retained for safe graph exploration"
		return event, true, nil
	}
	if selectedPolicy == policyPause {
		event.Outcome = "policy_required"
		event.Reason = kind + " requires an explicit policy"
		return event, true, nil
	}
	if kind == "purchase_confirmation" && len(targets) > 0 {
		if action, ok := findSpecialAction(nodes, foreground, targets, resourceFragments); ok {
			action.SpecialKind, action.Policy, action.Recovery = kind, selectedPolicy, true
			event.Outcome, event.Action = "action", &action
			return event, true, nil
		}
	}
	if kind == "purchase_confirmation" || kind == "system_picker" || kind == "system_settings" || kind == "system_resolver" {
		sum := sha256.Sum256([]byte(kind + "-back|" + foreground + "|" + pageText))
		action := Action{ID: hex.EncodeToString(sum[:8]), Type: "back", Description: "dismiss " + strings.ReplaceAll(kind, "_", " ")}
		action.SpecialKind = kind
		action.Policy = selectedPolicy
		action.Recovery = true
		event.Outcome = "action"
		event.Action = &action
		return event, true, nil
	}
	if kind == "ad" && !ok {
		fallback := specialBackAction("ad", foreground, pageText)
		event.Outcome, event.Action = "action", &fallback
		event.Reason = "known full-screen ad has no dismiss node"
		return event, true, nil
	}
	if !ok {
		action, ok = findSpecialAction(nodes, foreground, targets, resourceFragments)
	}
	if kind == "onboarding" {
		if fallback, fallbackOK := onboardingSwipe(nodes, foreground, ok); fallbackOK {
			fallback.SpecialKind = kind
			fallback.Policy = selectedPolicy
			fallback.Recovery = true
			event.FallbackAction = &fallback
			if !ok {
				action, ok = fallback, true
			}
		}
	}
	if !ok {
		if kind == "permission" {
			event.Outcome = "wait"
			event.WaitLimitSeconds = 5
			event.Reason = "permission controller has not exposed a safe decision control"
			return event, true, nil
		}
		if kind == "review" {
			action = specialBackAction(kind, foreground, pageText)
			action.SpecialKind = kind
			action.Policy = selectedPolicy
			action.Recovery = true
			event.Outcome = "action"
			event.Action = &action
			event.Reason = "review dialog has no safe dismiss control"
			return event, true, nil
		}
		event.Outcome = "unhandled"
		event.Reason = "no safe action matched the selected policy"
		return event, true, nil
	}
	action.SpecialKind = kind
	action.Policy = selectedPolicy
	action.Recovery = true
	event.Outcome = "action"
	event.Action = &action
	return event, true, nil
}

func isPermissionController(packageName string) bool {
	_, ok := activeLexicon().permissionControllerPackages[packageName]
	return ok
}

var permissionRequestActivities = []string{
	"grantpermissionsactivity", "requestpermissionsactivity", "permissionrequestactivity",
	"permissiondialogactivity", "requestpermissionactivity", "grantpermissionactivity",
}

func isPermissionSurface(activity, foreground string, nodes []specialNode) bool {
	if oneOf(activitySimpleName(activity), permissionRequestActivities...) {
		return true
	}
	hasAllow, hasCompanion := false, false
	for _, node := range nodes {
		if node.Package != foreground || node.Visible == "false" {
			continue
		}
		id := resourceEntry(node.ResourceID)
		hasAllow = hasAllow || strings.HasPrefix(id, "permission_allow")
		hasCompanion = hasCompanion || strings.HasPrefix(id, "permission_deny") || id == "permission_message"
	}
	if hasAllow && hasCompanion {
		return true
	}
	// Dedicated controllers can expose a single decision button. Shared
	// installers and security centers also host unrelated management pages, so
	// they require both an allow and a deny decision button to be present.
	dedicatedController := strings.HasSuffix(foreground, ".permissioncontroller") ||
		strings.HasSuffix(foreground, ".permissionmanager") ||
		strings.HasSuffix(foreground, ".securitypermission")
	lex := activeLexicon()
	hasAllowBtn, hasDenyBtn := false, false
	for _, node := range nodes {
		if node.Package == foreground && node.Class == "android.widget.Button" && node.Clickable == "true" && node.Visible != "false" && node.Enabled != "false" {
			label := normalizeSpecial(firstNonEmpty(node.Text, node.Description))
			id := resourceEntry(node.ResourceID)
			if strings.HasPrefix(id, "permission_allow") || oneOf(label, lex.permissionAllowTargets...) {
				hasAllowBtn = true
			}
			if strings.HasPrefix(id, "permission_deny") || oneOf(label, lex.permissionDenyTargets...) {
				hasDenyBtn = true
			}
		}
	}
	if dedicatedController {
		return hasAllowBtn || hasDenyBtn
	}
	return hasAllowBtn && hasDenyBtn
}

func permissionDecision(nodes []specialNode, foreground, policy string) (Action, bool) {
	lex := activeLexicon()
	labels, prefix := lex.permissionAllowTargets, "permission_allow"
	if policy == policyDeny {
		labels, prefix = lex.permissionDenyTargets, "permission_deny"
	} else if policy != policyAllow {
		return Action{}, false
	}
	return findMatchingSpecialAction(nodes, foreground, func(label, resource string) bool {
		id := resourceEntry(resource)
		return strings.HasPrefix(id, prefix) && strings.HasSuffix(id, "_button") || oneOf(label, labels...)
	})
}

func isReviewController(packageName string) bool {
	_, ok := activeLexicon().reviewControllerPackages[packageName]
	return ok
}

func isSystemPicker(packageName string) bool {
	_, ok := activeLexicon().systemPickerPackages[packageName]
	return ok
}

func isSystemSettings(packageName string) bool {
	_, ok := activeLexicon().systemSettingsPackages[packageName]
	return ok
}

func isTransientController(packageName string) bool {
	return isPermissionController(packageName) || isReviewController(packageName) || isSystemPicker(packageName) || isSystemSettings(packageName)
}

// isSystemOverlay identifies Android-owned transient surfaces that can remain
// above the target after a gesture. It deliberately uses platform package and
// activity conventions rather than any target-application identifiers.
func isSystemOverlay(foreground, activity string) bool {
	packageName := strings.ToLower(strings.TrimSpace(foreground))
	if packageName == "" {
		return false
	}
	if packageName == "com.android.systemui" || strings.HasPrefix(packageName, "com.android.systemui:") ||
		strings.HasSuffix(packageName, ".systemui") || strings.HasSuffix(packageName, ".systemuiplugin") {
		return true
	}
	lex := activeLexicon()
	if oneOf(packageName, lex.overlayNames...) {
		return true
	}
	name := strings.ToLower(activitySimpleName(activity))
	return oneOf(name, lex.overlayNames...) || oneOf(name, lex.overlayActivityNames...)
}

func isSystemRecoverySurface(foreground, activity string) bool {
	return isTransientController(strings.ToLower(strings.TrimSpace(foreground))) || isSystemOverlay(foreground, activity)
}

func isConsentPage(pageText string) bool {
	lex := activeLexicon()
	return lex.consentMatcher.contains(pageText) && lex.consentIntentMatcher.contains(pageText)
}

func consentLabelPolicy(label string) string {
	if label == "" {
		return ""
	}
	lex := activeLexicon()
	label = normalizeSpecial(label)
	if _, ok := lex.consentAcceptSet[label]; ok {
		return policyAccept
	}
	if _, ok := lex.consentDeclineSet[label]; ok {
		return policyDecline
	}
	return ""
}

func inspectConsent(nodes []specialNode, target, foreground, pageText, policy string) (SpecialEvent, bool) {
	if foreground != target || !isConsentPage(pageText) {
		return SpecialEvent{}, false
	}
	seen := false
	action, ok := findSpecialNodeAction(nodes, foreground, func(node specialNode) bool {
		decision, description := consentLabelPolicy(node.Text), consentLabelPolicy(node.Description)
		seen = seen || decision != "" || description != ""
		if strings.TrimSpace(node.Text) == "" {
			decision = description
		}
		return decision != "" && decision == policy && (description == "" || decision == description)
	})
	if !seen {
		return SpecialEvent{}, false
	}
	event := SpecialEvent{Kind: "consent", Policy: policy, Foreground: foreground, Fingerprint: specialFingerprint("consent", foreground, pageText)}
	if ok {
		action.SpecialKind, action.Policy, action.Recovery = event.Kind, policy, true
		event.Outcome, event.Action = "action", &action
	} else {
		event.Outcome, event.Reason = "policy_required", "no unambiguous consent control matches the selected policy"
	}
	return event, true
}

func hasSpecialTarget(nodes []specialNode, foreground string, targets, resourceFragments []string) bool {
	_, ok := findSpecialAction(nodes, foreground, targets, resourceFragments)
	return ok
}

func visibleSpecialNodes(hierarchy string) ([]specialNode, error) {
	var document specialDocument
	if err := xml.Unmarshal([]byte(hierarchy), &document); err != nil {
		return nil, err
	}
	nodes := make([]specialNode, 0, 64)
	for _, root := range document.inputRoots() {
		flattenSpecialNodes(&root, nil, &nodes)
	}
	return nodes, nil
}

func (document specialDocument) inputRoots() []specialNode {
	if len(document.Nodes) < 2 {
		return document.Nodes
	}
	windows := make([]inputWindow, len(document.Nodes))
	for i, root := range document.Nodes {
		windows[i] = inputWindow{root.Package, root.WindowActive, root.WindowFocused, firstNonEmpty(root.VisibleBounds, root.Bounds), root.WindowType, root.WindowLayer}
	}
	roots := make([]specialNode, 0, len(windows))
	for i := range document.Nodes {
		if !windows[i].coveredBy(windows) {
			roots = append(roots, document.Nodes[i])
		}
	}
	return roots
}

func flattenSpecialNodes(node, scrollParent *specialNode, result *[]specialNode) string {
	childScrollParent := scrollParent
	if node.Visible != "false" && node.Enabled != "false" && (node.Scrollable == "true" || node.ActionIDs != "") {
		horizontal, forward, backward := scrollDirections(node.Class, node.ActionIDs)
		if forward || backward || (node.Scrollable == "true" && !horizontal) {
			childScrollParent = node
		}
	}
	labels := make([]string, 0, len(node.Children)+2)
	if value := firstNonEmpty(node.Text, node.Description); value != "" && node.Visible != "false" {
		labels = append(labels, value)
	}
	for i := range node.Children {
		if label := flattenSpecialNodes(&node.Children[i], childScrollParent, result); label != "" {
			labels = append(labels, label)
		}
	}
	label := strings.Join(labels, " ")
	if node.Visible == "false" {
		return label
	}
	flattened := *node
	flattened.scrollParent = scrollParent
	flattened.Bounds = firstNonEmpty(node.VisibleBounds, node.Bounds)
	if flattened.Text == "" && flattened.Description == "" {
		flattened.Description = label
	}
	*result = append(*result, flattened)
	return label
}

func specialPageText(nodes []specialNode, foreground string) string {
	parts := make([]string, 0, len(nodes)*2)
	for _, node := range nodes {
		if node.Package != "" && foreground != "" && node.Package != foreground {
			continue
		}
		parts = append(parts, node.Text, node.Description, resourceEntry(node.ResourceID))
	}
	return normalizeSpecial(strings.Join(parts, " "))
}

func findSpecialAction(nodes []specialNode, foreground string, targets, resourceFragments []string) (Action, bool) {
	return findMatchingSpecialAction(nodes, foreground, func(label, resource string) bool {
		return matchesSpecialTarget(label, targets) || containsAny(resource, resourceFragments)
	})
}

func findMatchingSpecialAction(nodes []specialNode, foreground string, matches func(label, resource string) bool) (Action, bool) {
	return findSpecialNodeAction(nodes, foreground, func(node specialNode) bool {
		return matches(normalizeSpecial(firstNonEmpty(node.Text, node.Description)), resourceEntry(node.ResourceID))
	})
}

func findSpecialNodeAction(nodes []specialNode, foreground string, matches func(specialNode) bool) (Action, bool) {
	for _, node := range nodes {
		if node.Package != "" && foreground != "" && node.Package != foreground {
			continue
		}
		if node.Enabled == "false" || node.Visible == "false" || node.Password == "true" || node.Clickable != "true" {
			continue
		}
		if strings.EqualFold(node.Class, "android.webkit.WebView") {
			continue
		}
		bounds, ok := parseBounds(node.Bounds)
		if !ok {
			continue
		}
		label := normalizeSpecial(firstNonEmpty(node.Text, node.Description))
		if !matches(node) {
			continue
		}
		x, y := bounds.Center()
		identity := strings.Join([]string{"special", foreground, node.ResourceID, node.Class, node.Bounds, label}, "|")
		sum := sha256.Sum256([]byte(identity))
		return Action{ID: hex.EncodeToString(sum[:8]), Type: "tap", X: x, Y: y, Text: node.Text, Description: node.Description, ResourceID: node.ResourceID, Class: node.Class, Bounds: bounds}, true
	}
	return Action{}, false
}

func matchesSpecialTarget(label string, targets []string) bool {
	if label == "" || len(targets) == 0 {
		return false
	}
	asciiValue := isASCIIOnly(label)
	for _, target := range targets {
		if asciiValue && !isASCIIOnly(target) {
			continue
		}
		target = normalizeSpecial(target)
		if label == target || (len(target) > 2 && strings.Contains(label, target)) {
			return true
		}
	}
	return false
}

func containsFragment(value string, fragments ...string) bool {
	for _, fragment := range fragments {
		if strings.Contains(value, fragment) {
			return true
		}
	}
	return false
}

func containsAny(value string, candidates []string) bool {
	if value == "" || len(candidates) == 0 {
		return false
	}
	asciiValue := isASCIIOnly(value)
	for _, candidate := range candidates {
		if asciiValue && !isASCIIOnly(candidate) {
			continue
		}
		if candidate = normalizeSpecial(candidate); candidate != "" && strings.Contains(value, candidate) {
			return true
		}
	}
	return false
}

func containsAllGroups(value string, groups ...[]string) bool {
	for _, group := range groups {
		if !containsAny(value, group) {
			return false
		}
	}
	return true
}

func isWizardActivity(activity string) bool {
	return containsAny(activitySimpleName(activity), []string{"onboarding", "welcomeflow", "setupwizard", "introflow"})
}

func isOnboardingPage(nodes []specialNode, foreground, activity string, wizard *wizardObservation) bool {
	if isLanguageSettingsActivity(activity) || pageHasLanguageOptions(nodes, foreground) {
		return false
	}
	// A document may mention every navigation word in its body or resource IDs.
	// Only a distinct visible label can provide navigation evidence.
	lex := activeLexicon()
	var skip, forwardLabel, disabledForward, welcome bool
	for _, n := range nodes {
		if (n.Package != "" && n.Package != foreground) || n.Password == "true" {
			continue
		}
		label := normalizeSpecial(firstNonEmpty(n.Text, n.Description))
		if n.Enabled == "false" {
			disabledForward = disabledForward || slices.Contains(lex.onboardingForwardMarkers, label)
			continue
		}
		skip = skip || slices.Contains(lex.onboardingSkipMarkers, label)
		forwardLabel = forwardLabel || slices.Contains(lex.onboardingForwardMarkers, label)
		welcome = welcome || label == "welcome" || label == "bienvenue" || label == "欢迎" ||
			(len(strings.Fields(label)) <= 8 && (strings.HasPrefix(label, "welcome ") || strings.HasPrefix(label, "bienvenue ")))
	}
	wizardActivity := isWizardActivity(activity)
	if !forwardLabel && disabledForward && (wizard.prior || wizardActivity) {
		if _, back := findMatchingSpecialAction(nodes, foreground, func(label, resource string) bool {
			return isOnboardingBack(Action{Type: "tap", Text: label, ResourceID: resource})
		}); back {
			wizard.rule = "disabled_forward_and_back"
			return true
		}
	}
	if !forwardLabel {
		return false
	}
	forward, actionable := findMatchingSpecialAction(nodes, foreground, func(label, _ string) bool {
		return slices.Contains(lex.onboardingForwardMarkers, label)
	})
	wizard.forward = forward
	wizard.numericPicker = hasNumericScrollPicker(nodes, foreground)
	switch {
	case skip && (actionable || welcome):
		wizard.rule = "skip_and_forward"
	case welcome && actionable:
		wizard.rule = "welcome_and_forward"
	case actionable && slices.Contains([]string{"get started", "开始使用", "马上开始", "立即开始", "commencer"}, normalizeSpecial(firstNonEmpty(forward.Text, forward.Description))):
		wizard.rule = "start_control"
	case actionable && !wizard.numericPicker && wizardActivity:
		if _, back := findMatchingSpecialAction(nodes, foreground, func(label, resource string) bool {
			return isOnboardingBack(Action{Type: "tap", Text: label, ResourceID: resource})
		}); back {
			wizard.rule = "wizard_back_and_forward"
		}
	case wizard.numericPicker && wizard.prior && actionable:
		_, back := findMatchingSpecialAction(nodes, foreground, func(label, resource string) bool {
			return isOnboardingBack(Action{Type: "tap", Text: label, ResourceID: resource})
		})
		if back {
			wizard.rule = "guided_numeric_picker"
		}
	case !wizard.numericPicker && actionable && onboardingChoiceCount(nodes, foreground) >= 2:
		wizard.rule = "forward_and_choices"
	}
	return wizard.rule != ""
}

func numericPickerValue(label string) bool {
	return label != "" && strings.IndexFunc(label, func(r rune) bool { return !unicode.IsDigit(r) }) < 0
}

func hasNumericScrollPicker(nodes []specialNode, foreground string) bool {
	firstRow := make(map[*specialNode]string)
	for _, node := range nodes {
		parent := node.scrollParent
		if parent == nil || (parent.Package != "" && parent.Package != foreground) || (node.Package != "" && node.Package != foreground) ||
			(node.Clickable != "true" && !declaresAction(node.ActionIDs, "16")) || node.Enabled == "false" || node.Password == "true" {
			continue
		}
		label := strings.TrimSpace(firstNonEmpty(node.Text, node.Description))
		if !numericPickerValue(label) {
			continue
		}
		if _, ok := parseBounds(node.Bounds); !ok {
			continue
		}
		if first, ok := firstRow[parent]; ok && first != label {
			return true
		}
		firstRow[parent] = label
	}
	return false
}

func onboardingChoiceCount(nodes []specialNode, foreground string) int {
	count := 0
	seen := map[string]bool{}
	for _, node := range nodes {
		if node.Package != "" && foreground != "" && node.Package != foreground {
			continue
		}
		if node.Checkable != "true" || node.Clickable != "true" || node.Enabled == "false" || node.Visible == "false" || node.Password == "true" {
			continue
		}
		label := normalizeSpecial(firstNonEmpty(node.Text, node.Description))
		if label == "" || isOnboardingAdvanceLabel(label) || isOnboardingBack(Action{Type: "tap", Text: label}) || label == "cancel" || label == "annuler" || label == "取消" {
			continue
		}
		if _, ok := parseBounds(node.Bounds); !ok {
			continue
		}
		identity := strings.Join([]string{node.ResourceID, node.Class, node.Bounds, label}, "|")
		if seen[identity] {
			continue
		}
		seen[identity] = true
		count++
	}
	return count
}

func pageHasLanguageOptions(nodes []specialNode, foreground string) bool {
	options := 0
	var walk func([]specialNode)
	walk = func(list []specialNode) {
		for _, node := range list {
			if node.Package == foreground && node.Clickable == "true" && node.Enabled != "false" && node.Visible != "false" {
				if isLanguageOptionLabel(node.Text) || isLanguageOptionLabel(node.Description) {
					options++
				}
			}
			walk(node.Children)
		}
	}
	walk(nodes)
	return options >= 2
}

func onboardingSwipe(nodes []specialNode, foreground string, hasForwardControl bool) (Action, bool) {
	var selected Bounds
	bestArea := 0
	for _, node := range nodes {
		if node.Package != "" && foreground != "" && node.Package != foreground {
			continue
		}
		// A failed forward button does not establish that this page is swipeable.
		// Only offer it an alternate gesture on a horizontal scrolling surface.
		if hasForwardControl {
			horizontal, _, _ := scrollDirections(node.Class, node.ActionIDs)
			if !horizontal || node.Enabled == "false" || (declaresAction(node.ActionIDs, "16908345") && !declaresAction(node.ActionIDs, "16908347")) {
				continue
			}
		}
		bounds, ok := parseBounds(node.Bounds)
		if !ok {
			continue
		}
		area := (bounds.Right - bounds.Left) * (bounds.Bottom - bounds.Top)
		if area > bestArea {
			selected, bestArea = bounds, area
		}
	}
	if bestArea == 0 || selected.Right-selected.Left < 200 {
		return Action{}, false
	}
	y := selected.Top + (selected.Bottom-selected.Top)/2
	startX := selected.Left + (selected.Right-selected.Left)*4/5
	endX := selected.Left + (selected.Right-selected.Left)/5
	sum := sha256.Sum256([]byte(fmt.Sprintf("onboarding-swipe|%s|%d|%d|%d", foreground, startX, endX, y)))
	return Action{ID: hex.EncodeToString(sum[:8]), Type: "swipe", Direction: "left", X: startX, Y: y, EndX: endX, EndY: y, Bounds: selected, Description: "onboarding swipe left"}, true
}

func isAlreadyNormalizedSpecial(value string) bool {
	n := len(value)
	if n == 0 {
		return true
	}
	if value[0] == ' ' || value[n-1] == ' ' {
		return false
	}
	prevSpace := false
	for i := 0; i < n; i++ {
		c := value[i]
		if c >= 0x80 {
			// Fall back to full normalization for non-ASCII uppercase or curly apostrophes.
			return false
		}
		if c >= 'A' && c <= 'Z' {
			return false
		}
		if c == ' ' {
			if prevSpace {
				return false
			}
			prevSpace = true
			continue
		}
		if c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f' {
			return false
		}
		prevSpace = false
	}
	return true
}

func normalizeSpecial(value string) string {
	if isAlreadyNormalizedSpecial(value) {
		return value
	}
	value = strings.ToLower(strings.Join(strings.Fields(value), " "))
	return strings.ReplaceAll(value, "’", "'")
}

func specialFingerprint(kind, foreground, pageText string) string {
	sum := sha256.Sum256([]byte(kind + "|" + foreground + "|" + stableText(pageText)))
	return hex.EncodeToString(sum[:12])
}
