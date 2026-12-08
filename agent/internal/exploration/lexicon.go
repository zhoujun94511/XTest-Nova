package exploration

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync/atomic"
)

//go:embed lexicon_default.json
var defaultLexiconJSON []byte

const LexiconSchemaVersion = "xtest-nova-lexicon/v1"

// LexiconDocument mirrors configs/lexicon/exploration-lexicon.json (shared by
// Go Agent, Java Runner, and UiAutomator OnDeviceVisionEngine).
type LexiconDocument struct {
	SchemaVersion   string                        `json:"schemaVersion,omitempty"`
	ReplacePackages bool                          `json:"replacePackages,omitempty"`
	ReplaceLocales  bool                          `json:"replaceLocales,omitempty"`
	Packages        LexiconPackages               `json:"packages,omitempty"`
	Safety          LexiconSafety                 `json:"safety,omitempty"`
	Locales         map[string]LexiconLocaleEntry `json:"locales,omitempty"`
}

type LexiconPackages struct {
	PermissionControllers    []string `json:"permissionControllers,omitempty"`
	ReviewControllers        []string `json:"reviewControllers,omitempty"`
	SystemPickers            []string `json:"systemPickers,omitempty"`
	SystemSettings           []string `json:"systemSettings,omitempty"`
	AdActivityMarkers        []string `json:"adActivityMarkers,omitempty"`
	DismissResourceFragments []string `json:"dismissResourceFragments,omitempty"`
	PermissionAllowIDs       []string `json:"permissionAllowIds,omitempty"`
	OverlayNames             []string `json:"overlayNames,omitempty"`
	OverlayActivityNames     []string `json:"overlayActivityNames,omitempty"`
	HomeActivityNames        []string `json:"homeActivityNames,omitempty"`
}

// LexiconSafety holds irreversible-action, sensitive-input, and billing
// guardrails. External overrides are strictly merge-append ONLY so
// misconfiguration can never disable built-in safety protections.
// Note: InstallOrDownloadMarkers, HandoffOrPayment, PaywallHints, and
// BillingLabels are shared schema fields also consumed by Java Runner.
type LexiconSafety struct {
	AccountRemoval                    []string `json:"accountRemoval,omitempty"`
	IrreversibleWarning               []string `json:"irreversibleWarning,omitempty"`
	ConfirmationLabels                []string `json:"confirmationLabels,omitempty"`
	PaymentOutcomePaid                []string `json:"paymentOutcomePaid,omitempty"`
	PaymentOutcomeUnpaid              []string `json:"paymentOutcomeUnpaid,omitempty"`
	SubscriptionSubmitLabels          []string `json:"subscriptionSubmitLabels,omitempty"`
	SubscriptionOfferMarkers          []string `json:"subscriptionOfferMarkers,omitempty"`
	PurchaseMarkers                   []string `json:"purchaseMarkers,omitempty"`
	TargetPurchaseConfirmationMarkers []string `json:"targetPurchaseConfirmationMarkers,omitempty"`
	PaymentSubmitLabels               []string `json:"paymentSubmitLabels,omitempty"`
	PaywallContextDeniedText          []string `json:"paywallContextDeniedText,omitempty"`
	ExternalRiskMarkers               []string `json:"externalRiskMarkers,omitempty"`
	InstallOrDownloadMarkers          []string `json:"installOrDownloadMarkers,omitempty"`
	HandoffOrPayment                  []string `json:"handoffOrPayment,omitempty"`
	PaywallHints                      []string `json:"paywallHints,omitempty"`
	BillingLabels                     []string `json:"billingLabels,omitempty"`
	SensitiveInputs                   []string `json:"sensitiveInputs,omitempty"`
	DefaultDeniedText                 []string `json:"defaultDeniedText,omitempty"`
	DefaultRecoveryText               []string `json:"defaultRecoveryText,omitempty"`
}

type LexiconLocaleEntry struct {
	ConsentMarkers           []string `json:"consentMarkers,omitempty"`
	ConsentIntentMarkers     []string `json:"consentIntentMarkers,omitempty"`
	ConsentAcceptLabels      []string `json:"consentAcceptLabels,omitempty"`
	ConsentDeclineLabels     []string `json:"consentDeclineLabels,omitempty"`
	PaywallMarkers           []string `json:"paywallMarkers,omitempty"`
	PremiumFeatureMarkers    []string `json:"premiumFeatureMarkers,omitempty"`
	BillingPeriodMarkers     []string `json:"billingPeriodMarkers,omitempty"`
	UpdateDialogMarkers      []string `json:"updateDialogMarkers,omitempty"`
	UpdateDismissTargets     []string `json:"updateDismissTargets,omitempty"`
	AuthWallMarkers          []string `json:"authWallMarkers,omitempty"`
	AuthSkipTargets          []string `json:"authSkipTargets,omitempty"`
	AuthContextSignals       []string `json:"authContextSignals,omitempty"`
	ReviewMarkers            []string `json:"reviewMarkers,omitempty"`
	PurchaseFailureMarkers   []string `json:"purchaseFailureMarkers,omitempty"`
	BillingErrorMarkers      []string `json:"billingErrorMarkers,omitempty"`
	BillingErrorTargets      []string `json:"billingErrorTargets,omitempty"`
	ResolverMarkers          []string `json:"resolverMarkers,omitempty"`
	LoadFailureMarkers       []string `json:"loadFailureMarkers,omitempty"`
	LoadRetryTargets         []string `json:"loadRetryTargets,omitempty"`
	PermissionAllowTargets   []string `json:"permissionAllowTargets,omitempty"`
	PermissionDenyTargets    []string `json:"permissionDenyTargets,omitempty"`
	DismissTargets           []string `json:"dismissTargets,omitempty"`
	OnboardingForwardMarkers []string `json:"onboardingForwardMarkers,omitempty"`
	OnboardingSkipMarkers    []string `json:"onboardingSkipMarkers,omitempty"`
	WizardBackLabels         []string `json:"wizardBackLabels,omitempty"`
	VisibleBackLabels        []string `json:"visibleBackLabels,omitempty"`
	HandoffLabels            []string `json:"handoffLabels,omitempty"`
	LanguageConfirmLabels    []string `json:"languageConfirmLabels,omitempty"`
	LanguageSettingLabels    []string `json:"languageSettingLabels,omitempty"`
	LanguageOptionLabels     []string `json:"languageOptionLabels,omitempty"`
	AdRewardMarkers          []string `json:"adRewardMarkers,omitempty"`
	AdPlayableMarkers        []string `json:"adPlayableMarkers,omitempty"`
	AdAppOpenMarkers         []string `json:"adAppOpenMarkers,omitempty"`
	AdConfirmMarkers         []string `json:"adConfirmMarkers,omitempty"`
	AdEndCardMarkers         []string `json:"adEndCardMarkers,omitempty"`
	AdExitTargets            []string `json:"adExitTargets,omitempty"`
	AdConfirmExitLabels      []string `json:"adConfirmExitLabels,omitempty"`
	AdConfirmStayLabels      []string `json:"adConfirmStayLabels,omitempty"`
	AdDismissExtra           []string `json:"adDismissExtra,omitempty"`
	VisionDismiss            []string `json:"visionDismiss,omitempty"`
	VisionCta                []string `json:"visionCta,omitempty"`
	VisionAvoid              []string `json:"visionAvoid,omitempty"`
}

// termMatcher partitions pre-normalized terms into ASCII-only and non-ASCII
// buckets so scanning an ASCII string skips all CJK/Kana/Hangul/Thai/Cyrillic/
// Arabic/accented-Latin terms in O(1) with zero heap allocations.
type termMatcher struct {
	all         []string
	ascii       []string
	nonASCII    []string
	subASCII    []string
	subNonASCII []string
	exact       map[string]struct{}
}

func isASCIIOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func compileTermMatcher(items []string) termMatcher {
	norm := dedupNormalized(items)
	m := termMatcher{
		all:   norm,
		exact: make(map[string]struct{}, len(norm)),
	}
	for _, item := range norm {
		m.exact[item] = struct{}{}
		if isASCIIOnly(item) {
			m.ascii = append(m.ascii, item)
			if len(item) > 2 {
				m.subASCII = append(m.subASCII, item)
			}
		} else {
			m.nonASCII = append(m.nonASCII, item)
			if len(item) > 2 {
				m.subNonASCII = append(m.subNonASCII, item)
			}
		}
	}
	return m
}

func (m termMatcher) contains(value string) bool {
	if value == "" {
		return false
	}
	for _, term := range m.ascii {
		if strings.Contains(value, term) {
			return true
		}
	}
	if len(m.nonASCII) == 0 || isASCIIOnly(value) {
		return false
	}
	for _, term := range m.nonASCII {
		if strings.Contains(value, term) {
			return true
		}
	}
	return false
}

func (m termMatcher) matchesSpecial(label string) bool {
	if label == "" {
		return false
	}
	if _, ok := m.exact[label]; ok {
		return true
	}
	for _, term := range m.subASCII {
		if strings.Contains(label, term) {
			return true
		}
	}
	if len(m.subNonASCII) == 0 || isASCIIOnly(label) {
		return false
	}
	for _, term := range m.subNonASCII {
		if strings.Contains(label, term) {
			return true
		}
	}
	return false
}

func (m termMatcher) hasExact(label string) bool {
	if label == "" {
		return false
	}
	_, ok := m.exact[label]
	return ok
}

// compiledLexicon is an immutable, pre-normalized snapshot swapped atomically
// via currentLexicon so concurrent readers are lock-free and data-race-free.
type compiledLexicon struct {
	permissionControllerPackages map[string]struct{}
	reviewControllerPackages     map[string]struct{}
	systemPickerPackages         map[string]struct{}
	systemSettingsPackages       map[string]struct{}

	consentMarkers                    []string
	consentIntentMarkers              []string
	consentAcceptLabels               []string
	consentDeclineLabels              []string
	paywallMarkers                    []string
	premiumFeatureMarkers             []string
	billingPeriodMarkers              []string
	updateDialogMarkers               []string
	updateDismissTargets              []string
	authWallMarkers                   []string
	authSkipTargets                   []string
	authContextSignals                []string
	paywallContextDeniedText          []string
	reviewMarkers                     []string
	purchaseMarkers                   []string
	purchaseFailureMarkers            []string
	targetPurchaseConfirmationMarkers []string
	paymentSubmitLabels               []string
	billingErrorMarkers               []string
	billingErrorTargets               []string
	resolverMarkers                   []string
	loadFailureMarkers                []string
	loadRetryTargets                  []string
	permissionAllowTargets            []string
	permissionDenyTargets             []string
	dismissTargets                    []string
	dismissResourceFragments          []string
	overlayNames                      []string
	overlayActivityNames              []string
	homeActivityNames                 []string
	onboardingForwardMarkers          []string
	onboardingSkipMarkers             []string
	wizardBackLabels                  []string
	visibleBackLabels                 []string
	handoffLabels                     []string
	languageConfirmLabels             []string
	languageSettingLabels             map[string]struct{}
	languageOptionLabels              map[string]struct{}
	externalRiskMarkers               []string

	adActivityMarkers   []string
	adRewardMarkers     []string
	adPlayableMarkers   []string
	adAppOpenMarkers    []string
	adConfirmMarkers    []string
	adEndCardMarkers    []string
	adExitTargets       []string
	adConfirmExitLabels []string
	adConfirmStayLabels []string
	adDismissText       []string

	accountRemovalMarkers      []string
	irreversibleWarningMarkers []string
	confirmationLabels         []string
	paymentOutcomeLabels       [2][]string
	subscriptionSubmitLabels   []string
	subscriptionOfferMarkers   []string
	sensitiveInputs            []string
	defaultDeniedText          []string
	defaultRecoveryText        []string

	// Pre-partitioned script matchers & O(1) lookup sets for hot per-node/per-frame paths.
	defaultDeniedMatcher              termMatcher
	sensitiveInputMatcher             termMatcher
	accountRemovalMatcher             termMatcher
	irreversibleWarningMatcher        termMatcher
	subscriptionOfferMatcher          termMatcher
	purchaseMatcher                   termMatcher
	targetPurchaseConfirmationMatcher termMatcher
	externalRiskMatcher               termMatcher
	consentMatcher                    termMatcher
	consentIntentMatcher              termMatcher
	paywallMatcher                    termMatcher
	premiumFeatureMatcher             termMatcher
	billingPeriodMatcher              termMatcher
	updateDialogMatcher               termMatcher
	authWallMatcher                   termMatcher
	authContextMatcher                termMatcher
	reviewMatcher                     termMatcher
	purchaseFailureMatcher            termMatcher
	billingErrorMatcher               termMatcher
	resolverMatcher                   termMatcher
	loadFailureMatcher                termMatcher
	dismissTargetMatcher              termMatcher
	adDismissMatcher                  termMatcher
	permissionAllowMatcher            termMatcher
	permissionDenyMatcher             termMatcher
	permissionAllowIDSet              map[string]struct{}

	defaultRecoverySet    map[string]struct{}
	confirmationLabelSet  map[string]struct{}
	paymentOutcomeSets    [2]map[string]struct{}
	subscriptionSubmitSet map[string]struct{}
	consentAcceptSet      map[string]struct{}
	consentDeclineSet     map[string]struct{}
	onboardingForwardSet  map[string]struct{}
	onboardingSkipSet     map[string]struct{}
	wizardBackSet         map[string]struct{}
	visibleBackSet        map[string]struct{}
	handoffSet            map[string]struct{}
	homeActivitySet       map[string]struct{}

	loadedLocales []string
}

var currentLexicon atomic.Pointer[compiledLexicon]

func init() {
	if err := ResetDefaultLexicon(); err != nil {
		panic("load embedded exploration lexicon: " + err.Error())
	}
}

func activeLexicon() *compiledLexicon {
	return currentLexicon.Load()
}

// ResetDefaultLexicon reloads the embedded default multi-locale lexicon.
func ResetDefaultLexicon() error {
	base, err := parseLexiconDocument(defaultLexiconJSON, true)
	if err != nil {
		return err
	}
	currentLexicon.Store(compileLexiconDocument(base))
	return nil
}

// LoadLexiconFile loads an optional external JSON override file on top of the
// embedded default lexicon. Missing files are ignored so single-binary zero-
// dependency deployments work out of the box.
func LoadLexiconFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read lexicon %q: %w", path, err)
	}
	return ApplyLexiconOverrideJSON(raw)
}

// ApplyLexiconOverrideJSON merges an external JSON override document onto the
// embedded default lexicon. Safety tables are always merge-appended (never
// replaced) so external files cannot disable safety guardrails.
func ApplyLexiconOverrideJSON(raw []byte) error {
	base, err := parseLexiconDocument(defaultLexiconJSON, true)
	if err != nil {
		return err
	}
	override, err := parseLexiconDocument(raw, false)
	if err != nil {
		return err
	}
	merged := mergeLexiconDocuments(base, override)
	currentLexicon.Store(compileLexiconDocument(merged))
	return nil
}

// LoadedLexiconLocales returns the sorted list of locale codes active in the
// current lexicon.
func LoadedLexiconLocales() []string {
	lex := activeLexicon()
	out := make([]string, len(lex.loadedLocales))
	copy(out, lex.loadedLocales)
	return out
}

// IsSensitiveInputText reports whether node metadata (resource-id, content-desc,
// hint, or input-type) matches any configured sensitive-input term across all
// supported locales.
func IsSensitiveInputText(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	return activeLexicon().sensitiveInputMatcher.contains(strings.ToLower(text))
}

// IsPermissionControllerPackage reports whether packageName identifies a system
// permission controller or installer using the active lexicon plus generic
// package-role fragments.
func IsPermissionControllerPackage(packageName string) bool {
	if packageName == "" {
		return false
	}
	if _, ok := activeLexicon().permissionControllerPackages[packageName]; ok {
		return true
	}
	lower := strings.ToLower(packageName)
	return strings.Contains(lower, "permissioncontroller") ||
		strings.Contains(lower, "packageinstaller") ||
		strings.Contains(lower, "permissionmanager") ||
		strings.Contains(lower, "securitypermission")
}

// MatchesPermissionAllowControl reports whether a UI control matches a positive
// permission-grant action across all active lexicon locales while strictly
// rejecting negative/deny controls.
func MatchesPermissionAllowControl(text, description, resourceID string) bool {
	resource := strings.ToLower(strings.TrimSpace(resourceID))
	if strings.Contains(resource, "permission_deny") || strings.Contains(resource, "permission_do_not") {
		return false
	}
	lex := activeLexicon()
	labelHaystack := normalizeSpecial(strings.Join([]string{text, description}, " "))
	denyHaystack := normalizeSpecial(strings.Join([]string{text, description, resource}, " "))
	if lex.permissionDenyMatcher.contains(denyHaystack) ||
		strings.Contains(denyHaystack, "dont allow") ||
		strings.Contains(denyHaystack, "do not allow") ||
		strings.Contains(denyHaystack, "not allow") ||
		strings.Contains(denyHaystack, "disallow") ||
		strings.Contains(denyHaystack, "禁止") {
		return false
	}
	if strings.Contains(resource, "permission_allow") {
		return true
	}
	if _, shortID, ok := strings.Cut(resource, ":id/"); ok {
		if _, matched := lex.permissionAllowIDSet[shortID]; matched {
			return true
		}
	}
	if _, matched := lex.permissionAllowIDSet[resource]; matched {
		return true
	}
	if labelHaystack == "" {
		return false
	}
	for _, candidate := range []string{normalizeSpecial(text), normalizeSpecial(description)} {
		if candidate == "" {
			continue
		}
		if _, exact := lex.permissionAllowMatcher.exact[candidate]; exact {
			return true
		}
	}
	for _, marker := range lex.permissionAllowMatcher.all {
		if marker == "allow" {
			for _, word := range strings.Fields(labelHaystack) {
				if word == "allow" {
					return true
				}
			}
			continue
		}
		if strings.Contains(labelHaystack, marker) {
			return true
		}
	}
	return false
}

func parseLexiconDocument(raw []byte, requireSchema bool) (LexiconDocument, error) {
	// Strip UTF-8 BOM so override files edited on Windows tools parse cleanly.
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	var doc LexiconDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return LexiconDocument{}, fmt.Errorf("decode lexicon json: %w", err)
	}
	if doc.SchemaVersion != "" && doc.SchemaVersion != LexiconSchemaVersion {
		return LexiconDocument{}, fmt.Errorf("unsupported lexicon schemaVersion %q", doc.SchemaVersion)
	}
	if requireSchema && doc.SchemaVersion != LexiconSchemaVersion {
		return LexiconDocument{}, fmt.Errorf("embedded lexicon missing schemaVersion %q", LexiconSchemaVersion)
	}
	return doc, nil
}

func mergeLexiconDocuments(base, over LexiconDocument) LexiconDocument {
	out := base
	mergeSlice := func(a, b []string, replace bool) []string {
		if replace && len(b) > 0 {
			return append([]string(nil), b...)
		}
		return append(append([]string(nil), a...), b...)
	}

	out.Packages = LexiconPackages{
		PermissionControllers:    mergeSlice(base.Packages.PermissionControllers, over.Packages.PermissionControllers, over.ReplacePackages),
		ReviewControllers:        mergeSlice(base.Packages.ReviewControllers, over.Packages.ReviewControllers, over.ReplacePackages),
		SystemPickers:            mergeSlice(base.Packages.SystemPickers, over.Packages.SystemPickers, over.ReplacePackages),
		SystemSettings:           mergeSlice(base.Packages.SystemSettings, over.Packages.SystemSettings, over.ReplacePackages),
		AdActivityMarkers:        mergeSlice(base.Packages.AdActivityMarkers, over.Packages.AdActivityMarkers, over.ReplacePackages),
		DismissResourceFragments: mergeSlice(base.Packages.DismissResourceFragments, over.Packages.DismissResourceFragments, over.ReplacePackages),
		PermissionAllowIDs:       mergeSlice(base.Packages.PermissionAllowIDs, over.Packages.PermissionAllowIDs, over.ReplacePackages),
		OverlayNames:             mergeSlice(base.Packages.OverlayNames, over.Packages.OverlayNames, over.ReplacePackages),
		OverlayActivityNames:     mergeSlice(base.Packages.OverlayActivityNames, over.Packages.OverlayActivityNames, over.ReplacePackages),
		HomeActivityNames:        mergeSlice(base.Packages.HomeActivityNames, over.Packages.HomeActivityNames, over.ReplacePackages),
	}

	// Safety guardrails are strictly merge-append ONLY.
	out.Safety = LexiconSafety{
		AccountRemoval:                    mergeSlice(base.Safety.AccountRemoval, over.Safety.AccountRemoval, false),
		IrreversibleWarning:               mergeSlice(base.Safety.IrreversibleWarning, over.Safety.IrreversibleWarning, false),
		ConfirmationLabels:                mergeSlice(base.Safety.ConfirmationLabels, over.Safety.ConfirmationLabels, false),
		PaymentOutcomePaid:                mergeSlice(base.Safety.PaymentOutcomePaid, over.Safety.PaymentOutcomePaid, false),
		PaymentOutcomeUnpaid:              mergeSlice(base.Safety.PaymentOutcomeUnpaid, over.Safety.PaymentOutcomeUnpaid, false),
		SubscriptionSubmitLabels:          mergeSlice(base.Safety.SubscriptionSubmitLabels, over.Safety.SubscriptionSubmitLabels, false),
		SubscriptionOfferMarkers:          mergeSlice(base.Safety.SubscriptionOfferMarkers, over.Safety.SubscriptionOfferMarkers, false),
		PurchaseMarkers:                   mergeSlice(base.Safety.PurchaseMarkers, over.Safety.PurchaseMarkers, false),
		TargetPurchaseConfirmationMarkers: mergeSlice(base.Safety.TargetPurchaseConfirmationMarkers, over.Safety.TargetPurchaseConfirmationMarkers, false),
		PaymentSubmitLabels:               mergeSlice(base.Safety.PaymentSubmitLabels, over.Safety.PaymentSubmitLabels, false),
		PaywallContextDeniedText:          mergeSlice(base.Safety.PaywallContextDeniedText, over.Safety.PaywallContextDeniedText, false),
		ExternalRiskMarkers:               mergeSlice(base.Safety.ExternalRiskMarkers, over.Safety.ExternalRiskMarkers, false),
		InstallOrDownloadMarkers:          mergeSlice(base.Safety.InstallOrDownloadMarkers, over.Safety.InstallOrDownloadMarkers, false),
		HandoffOrPayment:                  mergeSlice(base.Safety.HandoffOrPayment, over.Safety.HandoffOrPayment, false),
		PaywallHints:                      mergeSlice(base.Safety.PaywallHints, over.Safety.PaywallHints, false),
		BillingLabels:                     mergeSlice(base.Safety.BillingLabels, over.Safety.BillingLabels, false),
		SensitiveInputs:                   mergeSlice(base.Safety.SensitiveInputs, over.Safety.SensitiveInputs, false),
		DefaultDeniedText:                 mergeSlice(base.Safety.DefaultDeniedText, over.Safety.DefaultDeniedText, false),
		DefaultRecoveryText:               mergeSlice(base.Safety.DefaultRecoveryText, over.Safety.DefaultRecoveryText, false),
	}

	locales := make(map[string]LexiconLocaleEntry, len(base.Locales)+len(over.Locales))
	if !over.ReplaceLocales || len(over.Locales) == 0 {
		for k, v := range base.Locales {
			locales[k] = v
		}
	}
	for k, ov := range over.Locales {
		cur, exists := locales[k]
		if !exists || over.ReplaceLocales {
			locales[k] = ov
			continue
		}
		locales[k] = mergeLocaleEntry(cur, ov)
	}
	out.Locales = locales
	return out
}

func mergeLocaleEntry(a, b LexiconLocaleEntry) LexiconLocaleEntry {
	cat := func(x, y []string) []string { return append(append([]string(nil), x...), y...) }
	return LexiconLocaleEntry{
		ConsentMarkers:           cat(a.ConsentMarkers, b.ConsentMarkers),
		ConsentIntentMarkers:     cat(a.ConsentIntentMarkers, b.ConsentIntentMarkers),
		ConsentAcceptLabels:      cat(a.ConsentAcceptLabels, b.ConsentAcceptLabels),
		ConsentDeclineLabels:     cat(a.ConsentDeclineLabels, b.ConsentDeclineLabels),
		PaywallMarkers:           cat(a.PaywallMarkers, b.PaywallMarkers),
		PremiumFeatureMarkers:    cat(a.PremiumFeatureMarkers, b.PremiumFeatureMarkers),
		BillingPeriodMarkers:     cat(a.BillingPeriodMarkers, b.BillingPeriodMarkers),
		UpdateDialogMarkers:      cat(a.UpdateDialogMarkers, b.UpdateDialogMarkers),
		UpdateDismissTargets:     cat(a.UpdateDismissTargets, b.UpdateDismissTargets),
		AuthWallMarkers:          cat(a.AuthWallMarkers, b.AuthWallMarkers),
		AuthSkipTargets:          cat(a.AuthSkipTargets, b.AuthSkipTargets),
		AuthContextSignals:       cat(a.AuthContextSignals, b.AuthContextSignals),
		ReviewMarkers:            cat(a.ReviewMarkers, b.ReviewMarkers),
		PurchaseFailureMarkers:   cat(a.PurchaseFailureMarkers, b.PurchaseFailureMarkers),
		BillingErrorMarkers:      cat(a.BillingErrorMarkers, b.BillingErrorMarkers),
		BillingErrorTargets:      cat(a.BillingErrorTargets, b.BillingErrorTargets),
		ResolverMarkers:          cat(a.ResolverMarkers, b.ResolverMarkers),
		LoadFailureMarkers:       cat(a.LoadFailureMarkers, b.LoadFailureMarkers),
		LoadRetryTargets:         cat(a.LoadRetryTargets, b.LoadRetryTargets),
		PermissionAllowTargets:   cat(a.PermissionAllowTargets, b.PermissionAllowTargets),
		PermissionDenyTargets:    cat(a.PermissionDenyTargets, b.PermissionDenyTargets),
		DismissTargets:           cat(a.DismissTargets, b.DismissTargets),
		OnboardingForwardMarkers: cat(a.OnboardingForwardMarkers, b.OnboardingForwardMarkers),
		OnboardingSkipMarkers:    cat(a.OnboardingSkipMarkers, b.OnboardingSkipMarkers),
		WizardBackLabels:         cat(a.WizardBackLabels, b.WizardBackLabels),
		VisibleBackLabels:        cat(a.VisibleBackLabels, b.VisibleBackLabels),
		HandoffLabels:            cat(a.HandoffLabels, b.HandoffLabels),
		LanguageConfirmLabels:    cat(a.LanguageConfirmLabels, b.LanguageConfirmLabels),
		LanguageSettingLabels:    cat(a.LanguageSettingLabels, b.LanguageSettingLabels),
		LanguageOptionLabels:     cat(a.LanguageOptionLabels, b.LanguageOptionLabels),
		AdRewardMarkers:          cat(a.AdRewardMarkers, b.AdRewardMarkers),
		AdPlayableMarkers:        cat(a.AdPlayableMarkers, b.AdPlayableMarkers),
		AdAppOpenMarkers:         cat(a.AdAppOpenMarkers, b.AdAppOpenMarkers),
		AdConfirmMarkers:         cat(a.AdConfirmMarkers, b.AdConfirmMarkers),
		AdEndCardMarkers:         cat(a.AdEndCardMarkers, b.AdEndCardMarkers),
		AdExitTargets:            cat(a.AdExitTargets, b.AdExitTargets),
		AdConfirmExitLabels:      cat(a.AdConfirmExitLabels, b.AdConfirmExitLabels),
		AdConfirmStayLabels:      cat(a.AdConfirmStayLabels, b.AdConfirmStayLabels),
		AdDismissExtra:           cat(a.AdDismissExtra, b.AdDismissExtra),
		VisionDismiss:            cat(a.VisionDismiss, b.VisionDismiss),
		VisionCta:                cat(a.VisionCta, b.VisionCta),
		VisionAvoid:              cat(a.VisionAvoid, b.VisionAvoid),
	}
}

func compileLexiconDocument(doc LexiconDocument) *compiledLexicon {
	lex := &compiledLexicon{
		permissionControllerPackages: toExactSet(doc.Packages.PermissionControllers),
		reviewControllerPackages:     toExactSet(doc.Packages.ReviewControllers),
		systemPickerPackages:         toExactSet(doc.Packages.SystemPickers),
		systemSettingsPackages:       toExactSet(doc.Packages.SystemSettings),
		adActivityMarkers:            dedupLower(doc.Packages.AdActivityMarkers),
		dismissResourceFragments:     dedupLower(doc.Packages.DismissResourceFragments),
		overlayNames:                 dedupLower(doc.Packages.OverlayNames),
		overlayActivityNames:         dedupLower(doc.Packages.OverlayActivityNames),
		homeActivityNames:            dedupLower(doc.Packages.HomeActivityNames),

		accountRemovalMarkers:      dedupLower(doc.Safety.AccountRemoval),
		irreversibleWarningMarkers: dedupLower(doc.Safety.IrreversibleWarning),
		confirmationLabels:         dedupLower(doc.Safety.ConfirmationLabels),
		paymentOutcomeLabels: [2][]string{
			dedupLower(doc.Safety.PaymentOutcomePaid),
			dedupLower(doc.Safety.PaymentOutcomeUnpaid),
		},
		subscriptionSubmitLabels:          compileBillingSubmitLabels(doc.Safety.SubscriptionSubmitLabels),
		subscriptionOfferMarkers:          dedupLower(doc.Safety.SubscriptionOfferMarkers),
		purchaseMarkers:                   dedupLower(doc.Safety.PurchaseMarkers),
		targetPurchaseConfirmationMarkers: dedupLower(doc.Safety.TargetPurchaseConfirmationMarkers),
		paymentSubmitLabels:               dedupLower(doc.Safety.PaymentSubmitLabels),
		paywallContextDeniedText:          dedupLower(doc.Safety.PaywallContextDeniedText),
		externalRiskMarkers:               dedupLower(doc.Safety.ExternalRiskMarkers),
		sensitiveInputs:                   dedupLower(doc.Safety.SensitiveInputs),
		defaultDeniedText:                 dedupLower(doc.Safety.DefaultDeniedText),
		defaultRecoveryText:               dedupLower(doc.Safety.DefaultRecoveryText),
	}

	localeKeys := make([]string, 0, len(doc.Locales))
	for k := range doc.Locales {
		localeKeys = append(localeKeys, k)
	}
	sort.Strings(localeKeys)
	lex.loadedLocales = localeKeys

	collect := func(get func(LexiconLocaleEntry) []string) []string {
		var all []string
		for _, k := range localeKeys {
			all = append(all, get(doc.Locales[k])...)
		}
		return dedupLower(all)
	}

	lex.consentMarkers = collect(func(e LexiconLocaleEntry) []string { return e.ConsentMarkers })
	lex.consentIntentMarkers = collect(func(e LexiconLocaleEntry) []string { return e.ConsentIntentMarkers })
	lex.consentAcceptLabels = collect(func(e LexiconLocaleEntry) []string { return e.ConsentAcceptLabels })
	lex.consentDeclineLabels = collect(func(e LexiconLocaleEntry) []string { return e.ConsentDeclineLabels })
	lex.paywallMarkers = collect(func(e LexiconLocaleEntry) []string { return e.PaywallMarkers })
	lex.premiumFeatureMarkers = collect(func(e LexiconLocaleEntry) []string { return e.PremiumFeatureMarkers })
	lex.billingPeriodMarkers = collect(func(e LexiconLocaleEntry) []string { return e.BillingPeriodMarkers })
	lex.updateDialogMarkers = collect(func(e LexiconLocaleEntry) []string { return e.UpdateDialogMarkers })
	lex.updateDismissTargets = collect(func(e LexiconLocaleEntry) []string { return e.UpdateDismissTargets })
	lex.authWallMarkers = collect(func(e LexiconLocaleEntry) []string { return e.AuthWallMarkers })
	lex.authSkipTargets = collect(func(e LexiconLocaleEntry) []string { return e.AuthSkipTargets })
	lex.authContextSignals = collect(func(e LexiconLocaleEntry) []string { return e.AuthContextSignals })
	lex.reviewMarkers = collect(func(e LexiconLocaleEntry) []string { return e.ReviewMarkers })
	lex.purchaseFailureMarkers = collect(func(e LexiconLocaleEntry) []string { return e.PurchaseFailureMarkers })
	lex.billingErrorMarkers = collect(func(e LexiconLocaleEntry) []string { return e.BillingErrorMarkers })
	lex.billingErrorTargets = collect(func(e LexiconLocaleEntry) []string { return e.BillingErrorTargets })
	lex.resolverMarkers = collect(func(e LexiconLocaleEntry) []string { return e.ResolverMarkers })
	lex.loadFailureMarkers = collect(func(e LexiconLocaleEntry) []string { return e.LoadFailureMarkers })
	lex.loadRetryTargets = collect(func(e LexiconLocaleEntry) []string { return e.LoadRetryTargets })
	lex.permissionAllowTargets = collect(func(e LexiconLocaleEntry) []string { return e.PermissionAllowTargets })
	lex.permissionDenyTargets = collect(func(e LexiconLocaleEntry) []string { return e.PermissionDenyTargets })
	lex.dismissTargets = collect(func(e LexiconLocaleEntry) []string { return e.DismissTargets })
	lex.onboardingForwardMarkers = collect(func(e LexiconLocaleEntry) []string { return e.OnboardingForwardMarkers })
	lex.onboardingSkipMarkers = collect(func(e LexiconLocaleEntry) []string { return e.OnboardingSkipMarkers })
	lex.wizardBackLabels = collect(func(e LexiconLocaleEntry) []string { return e.WizardBackLabels })
	lex.visibleBackLabels = collect(func(e LexiconLocaleEntry) []string { return e.VisibleBackLabels })
	lex.handoffLabels = collect(func(e LexiconLocaleEntry) []string { return e.HandoffLabels })
	lex.languageConfirmLabels = collect(func(e LexiconLocaleEntry) []string { return e.LanguageConfirmLabels })

	lex.languageSettingLabels = make(map[string]struct{})
	for _, label := range collect(func(e LexiconLocaleEntry) []string { return e.LanguageSettingLabels }) {
		lex.languageSettingLabels[stableText(label)] = struct{}{}
	}
	lex.languageOptionLabels = make(map[string]struct{})
	for _, label := range collect(func(e LexiconLocaleEntry) []string { return e.LanguageOptionLabels }) {
		lex.languageOptionLabels[stableText(label)] = struct{}{}
	}

	lex.adRewardMarkers = collect(func(e LexiconLocaleEntry) []string { return e.AdRewardMarkers })
	lex.adPlayableMarkers = collect(func(e LexiconLocaleEntry) []string { return e.AdPlayableMarkers })
	lex.adAppOpenMarkers = collect(func(e LexiconLocaleEntry) []string { return e.AdAppOpenMarkers })
	lex.adConfirmMarkers = collect(func(e LexiconLocaleEntry) []string { return e.AdConfirmMarkers })
	lex.adEndCardMarkers = collect(func(e LexiconLocaleEntry) []string { return e.AdEndCardMarkers })
	lex.adExitTargets = collect(func(e LexiconLocaleEntry) []string { return e.AdExitTargets })
	lex.adConfirmExitLabels = collect(func(e LexiconLocaleEntry) []string { return e.AdConfirmExitLabels })
	lex.adConfirmStayLabels = collect(func(e LexiconLocaleEntry) []string { return e.AdConfirmStayLabels })
	adDismissExtra := collect(func(e LexiconLocaleEntry) []string { return e.AdDismissExtra })
	lex.adDismissText = dedupNormalized(append(append([]string(nil), lex.dismissTargets...), adDismissExtra...))

	// Populate script-partitioned matchers & O(1) lookup maps for hot paths.
	lex.defaultDeniedMatcher = compileTermMatcher(lex.defaultDeniedText)
	lex.sensitiveInputMatcher = compileTermMatcher(lex.sensitiveInputs)
	lex.accountRemovalMatcher = compileTermMatcher(lex.accountRemovalMarkers)
	lex.irreversibleWarningMatcher = compileTermMatcher(lex.irreversibleWarningMarkers)
	lex.subscriptionOfferMatcher = compileTermMatcher(lex.subscriptionOfferMarkers)
	lex.purchaseMatcher = compileTermMatcher(lex.purchaseMarkers)
	lex.targetPurchaseConfirmationMatcher = compileTermMatcher(lex.targetPurchaseConfirmationMarkers)
	lex.externalRiskMatcher = compileTermMatcher(lex.externalRiskMarkers)
	lex.consentMatcher = compileTermMatcher(lex.consentMarkers)
	lex.consentIntentMatcher = compileTermMatcher(lex.consentIntentMarkers)
	lex.paywallMatcher = compileTermMatcher(lex.paywallMarkers)
	lex.premiumFeatureMatcher = compileTermMatcher(lex.premiumFeatureMarkers)
	lex.billingPeriodMatcher = compileTermMatcher(lex.billingPeriodMarkers)
	lex.updateDialogMatcher = compileTermMatcher(lex.updateDialogMarkers)
	lex.authWallMatcher = compileTermMatcher(lex.authWallMarkers)
	lex.authContextMatcher = compileTermMatcher(lex.authContextSignals)
	lex.reviewMatcher = compileTermMatcher(lex.reviewMarkers)
	lex.purchaseFailureMatcher = compileTermMatcher(lex.purchaseFailureMarkers)
	lex.billingErrorMatcher = compileTermMatcher(lex.billingErrorMarkers)
	lex.resolverMatcher = compileTermMatcher(lex.resolverMarkers)
	lex.loadFailureMatcher = compileTermMatcher(lex.loadFailureMarkers)
	lex.dismissTargetMatcher = compileTermMatcher(lex.dismissTargets)
	lex.adDismissMatcher = compileTermMatcher(lex.adDismissText)
	lex.permissionAllowMatcher = compileTermMatcher(lex.permissionAllowTargets)
	lex.permissionDenyMatcher = compileTermMatcher(lex.permissionDenyTargets)
	lex.permissionAllowIDSet = toNormalizedSet(doc.Packages.PermissionAllowIDs)

	lex.defaultRecoverySet = make(map[string]struct{}, len(lex.defaultRecoveryText))
	for _, value := range lex.defaultRecoveryText {
		if norm := stableText(value); norm != "" {
			lex.defaultRecoverySet[norm] = struct{}{}
		}
	}
	lex.confirmationLabelSet = toNormalizedSet(lex.confirmationLabels)
	lex.paymentOutcomeSets = [2]map[string]struct{}{
		toNormalizedSet(lex.paymentOutcomeLabels[0]),
		toNormalizedSet(lex.paymentOutcomeLabels[1]),
	}
	lex.subscriptionSubmitSet = toExactSet(lex.subscriptionSubmitLabels)
	lex.consentAcceptSet = toNormalizedSet(lex.consentAcceptLabels)
	lex.consentDeclineSet = toNormalizedSet(lex.consentDeclineLabels)
	lex.onboardingForwardSet = toNormalizedSet(lex.onboardingForwardMarkers)
	lex.onboardingSkipSet = toNormalizedSet(lex.onboardingSkipMarkers)
	lex.wizardBackSet = toNormalizedSet(lex.wizardBackLabels)
	lex.visibleBackSet = toNormalizedSet(lex.visibleBackLabels)
	lex.handoffSet = toNormalizedSet(lex.handoffLabels)
	lex.homeActivitySet = toNormalizedSet(lex.homeActivityNames)
	return lex
}

func toExactSet(items []string) map[string]struct{} {
	set := make(map[string]struct{}, len(items))
	for _, item := range items {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			set[trimmed] = struct{}{}
		}
	}
	return set
}

func toNormalizedSet(items []string) map[string]struct{} {
	set := make(map[string]struct{}, len(items))
	for _, item := range items {
		if norm := normalizeSpecial(item); norm != "" {
			set[norm] = struct{}{}
		}
	}
	return set
}

func dedupLower(items []string) []string {
	return dedupNormalized(items)
}

func dedupNormalized(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		norm := normalizeSpecial(item)
		if norm == "" {
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out
}

func compileBillingSubmitLabels(items []string) []string {
	seen := make(map[string]struct{}, len(items)*2)
	out := make([]string, 0, len(items)*2)
	add := func(s string) {
		if s == "" {
			return
		}
		if _, dup := seen[s]; dup {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	for _, item := range items {
		norm := strings.ToLower(strings.TrimSpace(item))
		add(norm)
		add(normalizeBillingSubmitLabel(norm))
	}
	return out
}
