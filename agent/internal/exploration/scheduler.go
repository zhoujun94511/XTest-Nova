package exploration

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
)

const (
	maxNonScrollSelectionsBeforeScroll = 2
	maxStableScrollAttempts            = 3
	childReturnCooldownSteps           = 64
)

// Record incremental coverage at the instant the destination is observed. The
// semantic page is the primary scope. On a new page variant, use the history
// of the same control in this Activity until that variant has its own sample.
type navigationYield struct {
	byPage, byActivity    map[[2]string]navigationOutcomes
	families              map[[2]string]*familyOutcomes
	entryReturns          map[[2]string]*entryReturnHistory
	returnControls        map[[3]string]entryReturnHistory
	localLandings         map[[3]string]localLanding
	childReturns          map[[3]string]childReturns
	dismissedEntries      map[[2]string]dismissedEntry
	listRows              map[[3]string]listRowVisit
	recoveryParents       map[string]bool
	exhaustedDestinations map[string]int
}

type localLanding struct {
	destination       string
	lastStep          int
	mixed             bool
	repeatedAfterExit int
	lastRepeatedExit  int
	parentVariantWork bool
	visibleExit       bool
	childWork         bool
}

// Prefer evidence from this source page. Share across layout variants only
// when the observed item and its surrounding control structure agree.
func (y *navigationYield) noteLocalLanding(v *familyVisit, step int) {
	if y.localLandings == nil {
		y.localLandings = make(map[[3]string]localLanding)
	}
	y.updateLocalRoute(v, func(route *localLanding) {
		if route.destination != "" && route.destination != v.destination {
			route.mixed = true
		}
		route.destination, route.lastStep = v.destination, step
	})
}

func (y *navigationYield) updateLocalRoute(v *familyVisit, update func(*localLanding)) {
	note := func(source string) {
		key := [3]string{source, v.key[1], v.exactControl}
		route := y.localLandings[key]
		update(&route)
		y.localLandings[key] = route
	}
	note(v.source)
	if v.key[1] != "" {
		note(v.key[0])
	}
}

func (y navigationYield) localLandingFor(node *graphNode, a Action) (localLanding, bool) {
	key := [3]string{node.semantic, a.familyShape, exactEntryKey(a)}
	route, found := y.localLandings[key]
	if !found && a.familyShape != "" {
		key[0] = node.activity
		route, found = y.localLandings[key]
	}
	return route, found
}

func (y navigationYield) localEntryPriority(node *graphNode, a Action, step int) (deferred, measured bool) {
	if a.Type != "tap" || !navigationControl(a) || isVisibleBackControl(a) {
		return false, false
	}
	route, found := y.localLandingFor(node, a)
	if !found {
		return false, false
	}
	if route.mixed || route.childWork || route.parentVariantWork {
		return false, true
	}
	if route.repeatedAfterExit >= 2 && step-route.lastRepeatedExit < entryResampleInterval(route.repeatedAfterExit) {
		return true, true
	}
	count, confirmed := y.exhaustedDestinations[route.destination]
	return count >= 2 && step-route.lastStep < entryResampleInterval(count), confirmed || route.visibleExit
}

type childReturns struct {
	firstControl    string
	severalControls bool
	count, retryAt  int
	recoveryReturns int
}

// Several labelled rows can lead to the same already sampled child. A
// consecutive, repeated first tap returning to the source provides evidence
// about the child independently of any work subsequently found in the parent.
func (y *navigationYield) noteImmediateChildReturn(v *familyVisit, step int) {
	if v.escapeBack > 0 && v.key[0] != "" {
		if y.recoveryParents == nil {
			y.recoveryParents = make(map[string]bool)
		}
		y.recoveryParents[v.key[0]] = true
	}
	if v.key[1] == "" || v.newDestination {
		return
	}
	if y.childReturns == nil {
		y.childReturns = make(map[[3]string]childReturns)
	}
	key := [3]string{v.key[0], v.key[1], v.destination}
	h := y.childReturns[key]
	if h.retryAt > step {
		if v.escapeBack > 0 {
			h.recoveryReturns++
			y.childReturns[key] = h
		}
		return // A fallback visit cannot extend an active cooldown.
	}
	if h.retryAt != 0 {
		h = childReturns{}
	}
	if h.count == 0 {
		h.firstControl = v.exactControl
	} else if v.exactControl != h.firstControl {
		h.severalControls = true
	}
	h.count++
	if v.escapeBack > 0 {
		h.recoveryReturns++
	}
	if h.count >= 3 && h.severalControls {
		h.retryAt = step + childReturnCooldownSteps
	}
	y.childReturns[key] = h
}

func (y navigationYield) familyReturnCooldown(node *graphNode, a Action, step int) bool {
	_, active := y.familyReturnEvidence(node, a, step)
	return active
}

func (y navigationYield) familyReturnEvidence(node *graphNode, a Action, step int) (childReturns, bool) {
	h, reason := y.familyReturnStatus(node, a, step)
	return h, reason == "cooled_recovery" || reason == "cooled_ordinary"
}

func (y navigationYield) familyReturnStatus(node *graphNode, a Action, step int) (childReturns, string) {
	if a.familyShape == "" || a.Type != "tap" || !navigationControl(a) || isVisibleBackControl(a) {
		return childReturns{}, "no_family"
	}
	route, found := y.localLandingFor(node, a)
	if !found {
		return childReturns{}, "unsampled_entry"
	}
	h := y.childReturns[[3]string{node.activity, a.familyShape, route.destination}]
	if route.mixed {
		return h, "mixed_landing"
	}
	if route.childWork {
		return h, "child_work"
	}
	if route.parentVariantWork {
		return h, "parent_variant_work"
	}
	if h.recoveryReturns > 0 {
		shared := y.localLandings[[3]string{node.activity, a.familyShape, exactEntryKey(a)}]
		if shared.mixed {
			return h, "mixed_landing"
		}
		if shared.childWork {
			return h, "child_work"
		}
	}
	switch {
	case h.count == 0:
		return h, "no_matching_return"
	case h.count < 3:
		return h, "insufficient_returns"
	case !h.severalControls:
		return h, "single_entry"
	case step >= h.retryAt:
		return h, "resample_due"
	case h.recoveryReturns > 0:
		return h, "cooled_recovery"
	default:
		return h, "cooled_ordinary"
	}
}

type entryReturnHistory struct {
	destination, productiveDestination string
	count, lastReturn                  int
	exactParentReturns                 int
	replaySpent                        bool
}

// Keep confirmed repeated exits on the named control across list layouts.
// Re-sample each control on its own increasing interval, without reopening
// the entire family every time the most recent sibling's cooldown expires.
func (h *entryReturnHistory) deferred(step int) bool {
	if h == nil || h.count < 2 || (h.productiveDestination != "" && h.productiveDestination != h.destination) {
		return false
	}
	return step-h.lastReturn < entryResampleInterval(h.count)
}

func entryResampleInterval(count int) int {
	return 64 << min(count-2, 3)
}

func (y navigationYield) deferEntry(node *graphNode, action Action, step int) bool {
	if action.Type != "tap" || !navigationControl(action) {
		return false
	}
	return y.entryHistory(node, action).deferred(step)
}

func (y navigationYield) entryHistory(node *graphNode, action Action) *entryReturnHistory {
	scope := entryScope(node.activity, node.semantic, action.familyShape)
	return y.entryReturns[[2]string{scope, exactEntryKey(action)}]
}

func entryScope(activity, semantic, family string) string {
	if family != "" {
		return activity
	}
	return semantic
}

// Retain numbers in the item label so distinct named rows keep their own budget.
func exactEntryKey(a Action) string {
	label := strings.ToLower(strings.Join(strings.Fields(firstNonEmpty(a.Text, a.Description)), " "))
	if label == "" && a.ResourceID == "" {
		return a.ID
	}
	return strings.Join([]string{a.ResourceID, a.Class, label}, "|")
}

type familyVisit struct {
	key                                               [2]string
	source, destination, destinationActivity, control string
	exactControl                                      string
	entryStep                                         int
	newDestination                                    bool
	exitThrough                                       int // last consecutive, settled step after a visible return
	escapeBack                                        int // one-based recovery event, pending a matching source observation
	entryRecoveries                                   int
	returnFingerprint                                 string // observed landing on a different layout in the parent Activity
}

func (v *familyVisit) returnKey(action Action) [3]string {
	source := v.source
	if v.key[0] != "" && v.key[0] != v.destinationActivity {
		source = v.key[0]
	}
	return [3]string{source, v.destination, exactEntryKey(action)}
}

func (y navigationYield) deferReturn(v *familyVisit, action Action, step int) bool {
	if v == nil || action.Type != "tap" {
		return false
	}
	h := y.returnControls[v.returnKey(action)]
	return h.deferred(step)
}

func (y *navigationYield) observeReturnControl(v *familyVisit, action Action, returned, exactParent bool, step int) {
	key := v.returnKey(action)
	if !returned {
		delete(y.returnControls, key)
		return
	}
	if y.returnControls == nil {
		y.returnControls = make(map[[3]string]entryReturnHistory)
	}
	history := y.returnControls[key]
	history.count++
	if exactParent {
		history.exactParentReturns++
	}
	history.lastReturn = step
	y.returnControls[key] = history
}

type familyOutcomes struct {
	routes     map[string]*familyReturns
	controls   map[string]string
	productive map[string]bool
}

type familyReturns struct {
	count, lastSample int
	controls          map[string]bool
}

// Use full (unclipped) geometry and the enclosing container to recognize
// repeated accessibility controls without depending on their changing title.
func listControlShape(node *xmlNode, label string) string {
	if node.parent == nil || label == "" || node.Class == "" {
		return ""
	}
	b, ok := parseBounds(node.Bounds)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%s|%s|%s|%s|%d|%d", node.parent.Class, node.parent.ResourceID, node.Class, node.ResourceID,
		(b.Right-b.Left+16)/32, (b.Bottom-b.Top+16)/32)
}

// A visit earns a shared penalty only after a direct return to its source,
// without an intervening business action. Entries that led onward stay exempt.
func (y *navigationYield) finishFamilyVisit(v *familyVisit, returned bool, step int) {
	if y.entryReturns == nil {
		y.entryReturns = make(map[[2]string]*entryReturnHistory)
	}
	controlKey := [2]string{entryScope(v.key[0], v.source, v.key[1]), v.exactControl}
	h := y.entryReturns[controlKey]
	if h == nil {
		h = &entryReturnHistory{}
		y.entryReturns[controlKey] = h
	}
	if returned {
		if h.destination != v.destination {
			h.destination, h.count = v.destination, 0
		}
		h.count++
		h.lastReturn = step
	} else {
		if h.productiveDestination != "" && h.productiveDestination != v.destination {
			h.productiveDestination = "*"
		} else {
			h.productiveDestination = v.destination
		}
		if h.destination == v.destination {
			h.count = 0
		}
	}
	if v.key[1] == "" {
		return
	}
	if y.families == nil {
		y.families = make(map[[2]string]*familyOutcomes)
	}
	f := y.families[v.key]
	if f == nil {
		f = &familyOutcomes{routes: map[string]*familyReturns{}, controls: map[string]string{}, productive: map[string]bool{}}
		y.families[v.key] = f
	}
	f.controls[v.control] = v.destination
	if !returned {
		f.productive[v.control] = true
		return
	}
	r := f.routes[v.destination]
	if r == nil {
		r = &familyReturns{controls: map[string]bool{}}
		f.routes[v.destination] = r
	}
	r.count++
	r.controls[v.control] = true
	r.lastSample = step
}

func (y navigationYield) deferFamily(node *graphNode, action Action, step int) bool {
	if action.familyShape == "" || !navigationControl(action) || isVisibleBackControl(action) {
		return false
	}
	f := y.families[[2]string{node.activity, action.familyShape}]
	control := semanticActionKey(action)
	if f == nil || f.productive[control] {
		return false
	}
	destination := f.controls[control]
	for target, r := range f.routes {
		if destination == "" && y.exhaustedDestinations[target] > 0 {
			continue
		}
		// In a family with productive siblings, prioritize untried rows.
		if destination != target && (destination != "" || len(f.routes) != 1 || len(f.productive) != 0) {
			continue
		}
		if r.count >= 3 && len(r.controls) >= 2 && step-r.lastSample < 12 {
			return true
		}
	}
	return false
}

type navigationOutcomes struct {
	attempts, newPages, newEdges, exhaustedEntries int
}

// A direct entry to a previously visited page is assessed when the scheduler
// confirms that the destination has exhausted its ordinary choices.
type navigationEntry struct {
	activity, page, control, destination string
}

func (y *navigationYield) noteExhaustedEntry(entry navigationEntry) {
	pageKey := [2]string{entry.page, entry.control}
	page := y.byPage[pageKey]
	page.exhaustedEntries++
	y.byPage[pageKey] = page
	if entry.activity != "" {
		activityKey := [2]string{entry.activity, entry.control}
		activity := y.byActivity[activityKey]
		activity.exhaustedEntries++
		y.byActivity[activityKey] = activity
	}
}

func (outcomes navigationOutcomes) note(newPage, newEdge bool) navigationOutcomes {
	outcomes.attempts++
	if newPage {
		outcomes.newPages++
	}
	if newEdge {
		outcomes.newEdges++
	}
	return outcomes
}

func (y *navigationYield) note(activity, page, control string, newPage, newEdge bool) {
	if y.byPage == nil {
		y.byPage = make(map[[2]string]navigationOutcomes)
		y.byActivity = make(map[[2]string]navigationOutcomes)
	}
	pageKey := [2]string{page, control}
	y.byPage[pageKey] = y.byPage[pageKey].note(newPage, newEdge)
	if activity != "" {
		activityKey := [2]string{activity, control}
		y.byActivity[activityKey] = y.byActivity[activityKey].note(newPage, newEdge)
	}
}

func (y navigationYield) factor(node *graphNode, action Action) float64 {
	if y.byPage == nil || !navigationControl(action) {
		return 1
	}
	control := semanticActionKey(action)
	outcomes, ok := y.byPage[[2]string{node.semantic, control}]
	if !ok {
		outcomes = y.byActivity[[2]string{node.activity, control}]
	}
	// Two neutral prior observations keep the first result from dominating.
	// A first visit counts more than a new way into an already visited page.
	return (2 + float64(outcomes.newPages) + 0.5*float64(outcomes.newEdges)) / (2 + float64(outcomes.attempts+outcomes.exhaustedEntries))
}

func isPurchaseControl(action Action) bool {
	resource := resourceEntry(action.ResourceID)
	for _, fragment := range []string{"sku", "billing", "purchase", "subscribe", "recharge", "cashier"} {
		if strings.Contains(resource, fragment) {
			return true
		}
	}
	label := strings.ToLower(strings.Join([]string{action.Text, action.Description}, " "))
	return activeLexicon().purchaseMatcher.contains(label) || containsAny(label, []string{"充值", "recharge", "top up", "top-up"})
}

func isExternalRisk(action Action) bool {
	label := strings.ToLower(strings.Join([]string{action.Description, resourceEntry(action.ResourceID), action.Text}, " "))
	return activeLexicon().externalRiskMatcher.contains(label)
}

func activitySimpleName(activity string) string {
	name := strings.TrimSpace(activity)
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	return classSimpleName(name)
}

func classSimpleName(name string) string {
	if i := strings.LastIndex(name, "."); i >= 0 {
		return strings.ToLower(name[i+1:])
	}
	return strings.ToLower(name)
}

func resourceEntry(resourceID string) string {
	value := strings.ToLower(strings.TrimSpace(resourceID))
	if i := strings.LastIndex(value, "/"); i >= 0 {
		return value[i+1:]
	}
	if i := strings.LastIndex(value, ":"); i >= 0 {
		return value[i+1:]
	}
	return value
}

func isLanguageSettingsActivity(activity string) bool {
	name := activitySimpleName(activity)
	if strings.Contains(name, "launcher") {
		return false
	}
	return containsFragment(name, "language", "locale")
}

func isLanguageSettingLabel(value string) bool {
	normalized := stableText(value)
	if normalized == "" {
		return false
	}
	_, ok := activeLexicon().languageSettingLabels[normalized]
	return ok
}

func isLanguageOptionLabel(value string) bool {
	normalized := stableText(value)
	if normalized == "" {
		return false
	}
	_, ok := activeLexicon().languageOptionLabels[normalized]
	return ok
}

func isLanguageSwitch(action Action) bool {
	if action.Type == "swipe" || action.Type == "back" || isVisibleBackControl(action) {
		return false
	}
	if isLanguageOptionLabel(action.Text) || isLanguageOptionLabel(action.Description) {
		return false
	}
	if isLanguageSettingLabel(action.Text) || isLanguageSettingLabel(action.Description) {
		return true
	}
	if !hasLanguageResource(action) {
		return false
	}
	// An unlabelled language control needs conservative handling. A named
	// content row needs separate evidence that it changes the locale.
	if firstNonEmpty(action.Text, action.Description) == "" {
		return true
	}
	entry := strings.ReplaceAll(resourceEntry(action.ResourceID), "_", "")
	for _, name := range []string{"language", "locale", "lang", "i18n"} {
		if entry == name {
			return true
		}
		for _, qualifier := range []string{"app", "system", "display", "change", "switch", "select", "pick", "setting", "preference"} {
			if strings.Contains(entry, qualifier+name) || strings.Contains(entry, name+qualifier) {
				return true
			}
		}
	}
	return false
}

func isLanguageChoice(activity string, action Action) bool {
	if action.Type == "swipe" || action.Type == "back" || isVisibleBackControl(action) {
		return false
	}
	name := activitySimpleName(activity)
	if !strings.Contains(name, "setting") && !strings.Contains(name, "language") && !strings.Contains(name, "locale") {
		return false
	}
	return isLanguageOptionLabel(action.Text) || isLanguageOptionLabel(action.Description)
}

func isLanguagePickerNeutral(action Action) bool {
	if isVisibleBackControl(action) {
		return true
	}
	if strings.TrimSpace(action.Text) == "" && strings.TrimSpace(action.Description) == "" {
		return true
	}
	return isLanguageSettingLabel(action.Text) || isLanguageSettingLabel(action.Description) ||
		isAppLanguagePrompt(action.Text) || isAppLanguagePrompt(action.Description)
}

func isAppLanguagePrompt(text string) bool {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "choose your app language", "choose app language", "select app language", "select your app language",
		"langue de l’application", "langue de l'application", "app-sprache", "选择应用语言", "選擇應用語言":
		return true
	}
	return false
}

func unrelatedPickerHeading(label string) bool {
	return label != "" && !isLanguageOptionLabel(label) && !isLanguageSettingLabel(label) && !isAppLanguagePrompt(label) &&
		!isLanguagePickerConfirm(label) && !oneOf(stableText(label), "welcome", "bienvenue", "欢迎", "choose language", "choose your language")
}

// A general-purpose Activity requires an explicit app-language prompt. A
// dedicated first-run Activity can supply that context through its own role.
func startupPicker(analysis *Analysis, activity string) (choice, confirm Action, recognized bool) {
	name := activitySimpleName(activity)
	host, _, _ := strings.Cut(activity, "/")
	firstRun := isWizardActivity(activity) || strings.Contains(name, "welcome")
	if isSystemSettings(host) || containsFragment(name, "setting", "launcher") ||
		!analysis.appLanguagePrompt && (!firstRun || analysis.otherPickerHeading) || !isLanguagePickerPage(analysis.Actions) {
		return
	}
	var firstLabel string
	var marked Action
	var markedCount int
	for _, a := range analysis.Actions {
		if a.Type != "tap" || a.Policy != "" || a.Recovery || a.Backtrack {
			continue
		}
		label := a.Text
		if !isLanguageOptionLabel(label) {
			label = a.Description
		}
		if !isLanguageOptionLabel(label) {
			continue
		}
		name := stableText(label)
		if firstLabel == "" {
			firstLabel = name
		} else if name != firstLabel {
			recognized = true
		}
		if a.selected {
			marked, markedCount = a, markedCount+1
		}
		if choice.ID == "" || a.Bounds.Top < choice.Bounds.Top || (a.Bounds.Top == choice.Bounds.Top && a.Bounds.Left < choice.Bounds.Left) {
			choice = a
		}
	}
	if !recognized || markedCount > 1 {
		return Action{}, Action{}, recognized
	}
	if markedCount == 1 {
		choice = marked
	}
	confirm, _ = startupLanguageConfirm(analysis.Actions)
	return
}

func hasLanguageResource(action Action) bool {
	entry := resourceEntry(action.ResourceID)
	for _, fragment := range []string{"language", "locale", "i18n", "lang_", "_lang"} {
		if strings.Contains(entry, fragment) {
			return true
		}
	}
	return entry == "lang"
}

func blocksNamedLanguageResource(activity string, actions []Action, action Action) bool {
	if action.Type == "swipe" || action.Type == "back" || isVisibleBackControl(action) {
		return false
	}
	if !isLanguageOptionLabel(action.Text) && !isLanguageOptionLabel(action.Description) {
		return false
	}
	if !hasLanguageResource(action) {
		return false
	}

	return true
}

func languageConfirmRank(label string) int {
	lex := activeLexicon()
	if label == "start exploring" || oneOf(label, lex.onboardingForwardMarkers...) {
		return 2
	}
	if oneOf(label, lex.languageConfirmLabels...) {
		return 1
	}
	return 0
}

func isLanguagePickerConfirm(value string) bool {
	label := stableText(value)
	if _, ok := activeLexicon().onboardingSkipSet[label]; ok {
		return true
	}
	return languageConfirmRank(label) > 0
}

// languagePageCensus separates a first-launch language list from a page that
// merely shows one language name. Two exact language names, with every other
// tap being a confirm or skip, is the picker. A content control keeps the page ordinary.
func languagePageCensus(actions []Action) (options, other int) {
	for _, action := range actions {
		if action.Type == "swipe" || action.Type == "back" || action.Type == "scroll" || isVisibleBackControl(action) {
			continue
		}
		if isLanguageOptionLabel(action.Text) || isLanguageOptionLabel(action.Description) {
			options++
			continue
		}
		if isLanguagePickerNeutral(action) || isLanguagePickerConfirm(action.Text) || isLanguagePickerConfirm(action.Description) {
			continue
		}
		other++
	}
	return options, other
}

func isLanguagePickerPage(actions []Action) bool {
	options, other := languagePageCensus(actions)
	return options >= 2 && other == 0
}

func isStartupLanguageSurface(activity string) bool {
	name := activitySimpleName(activity)
	host, _, _ := strings.Cut(activity, "/")
	return !isSystemSettings(host) && !containsFragment(name, "launcher", "setting", "language", "locale")
}

func startupLanguageConfirm(actions []Action) (Action, bool) {
	var selected Action
	rank := 0
	for _, action := range actions {
		if action.Type != "tap" || action.Policy != "" || action.Recovery || action.Backtrack || isVisibleBackControl(action) {
			continue
		}
		next := max(languageConfirmRank(stableText(action.Text)), languageConfirmRank(stableText(action.Description)))
		if next > rank {
			rank = next
			selected = action
		} else if next != 0 && next == rank {
			selected = Action{}
		}
	}
	return selected, selected.ID != ""
}

func blocksLanguagePickerTap(activity string, actions []Action, action Action) bool {
	if action.Type == "swipe" || action.Type == "back" || isVisibleBackControl(action) {
		return false
	}
	options, other := languagePageCensus(actions)
	if options < 2 {
		return false
	}
	if other == 0 {
		return true
	}
	if isStartupLanguageSurface(activity) && (isLanguagePickerConfirm(action.Text) || isLanguagePickerConfirm(action.Description)) {
		return true
	}
	return isLanguageOptionLabel(action.Text) || isLanguageOptionLabel(action.Description)
}

func selectAction(node *graphNode, seed int64, enableScroll, recoverPopups bool) (Action, bool) {
	return (&Manager{}).selectActionBlocked(node, Config{Seed: seed, EnableScroll: enableScroll, RecoverPopups: recoverPopups}, nil)
}

func (m *Manager) selectActionBlocked(node *graphNode, config Config, blocked func(Action) bool) (Action, bool) {
	candidates := make([]Action, 0, len(node.analysis.Actions))
	for _, action := range node.analysis.Actions {
		if !node.tried[action.ID] && (action.Type != "swipe" || config.EnableScroll) && (blocked == nil || !blocked(action)) {
			candidates = append(candidates, action)
		}
	}
	if config.RecoverPopups {
		recovery := make([]Action, 0, len(candidates))
		for _, action := range candidates {
			if action.Recovery {
				recovery = append(recovery, action)
			}
		}
		if len(recovery) > 0 {
			candidates = recovery
		}
	}
	if node.nonScrollSelections >= maxNonScrollSelectionsBeforeScroll {
		scrolls := make([]Action, 0, len(candidates))
		for _, action := range candidates {
			if action.Type == "swipe" {
				scrolls = append(scrolls, action)
			}
		}
		if len(scrolls) > 0 {
			candidates = scrolls
		}
	}
	if m.widgetCooldown != nil && len(candidates) > 1 {
		stepNow := len(m.steps)
		fresh := make([]Action, 0, len(candidates))
		for _, a := range candidates {
			if !m.widgetCooldown.hardCooled(node.activity, a, node.analysis.screenWidth, node.analysis.screenHeight, stepNow) {
				fresh = append(fresh, a)
			}
		}
		if len(fresh) > 0 {
			candidates = fresh
		}
	}
	var selected Action
	bestRank := math.Inf(1)
	for _, a := range candidates {
		weight := actionWeight(node, a, config.RecoverPopups, m.activityMemory, m.activities) *
			m.navigationYield.factor(node, a) *
			m.qTable.multiplier(node.structural, structuralActionKey(a)) *
			m.widgetCooldown.factor(node.activity, a, node.analysis.screenWidth, node.analysis.screenHeight)
		if rank := weightedActionRank(config.Seed+int64(len(node.tried)), a.ID, weight); rank < bestRank {
			selected, bestRank = a, rank
		}
	}
	return selected, len(candidates) > 0
}

func actionWeightForNode(node *graphNode, action Action, recoverPopups bool) float64 {
	return actionWeight(node, action, recoverPopups, nil, nil)
}

func actionWeight(node *graphNode, action Action, recoverPopups bool, memory *activityMemory, visited map[string]struct{}) float64 {
	if recoverPopups && action.Recovery {
		return 1000
	}
	weight := 100.0
	switch action.Type {
	case "swipe":
		weight = 80
		if node.nonScrollSelections >= maxNonScrollSelectionsBeforeScroll {
			weight = 220
		}
	case "input":
		weight = 45
	case "back":
		weight = 25
	}
	if isExternalRisk(action) {
		weight *= 0.25
	}
	weight /= math.Sqrt(float64(node.actionAttempts[action.ID] + 1))
	return weight * rememberedActionFactor(memory, visited, action)
}

func rememberedActionFactor(memory *activityMemory, visited map[string]struct{}, action Action) float64 {
	if memory == nil || action.Backtrack || action.Type == "back" {
		return 1
	}
	known, unseen := memory.unseenFraction(semanticActionKey(action), visited)
	if !known {
		return 2.1
	}
	if unseen > 0 {
		return 1 + unseen
	}
	return 0.55
}

func weightedActionRank(seed int64, id string, weight float64) float64 {
	value := actionRank(seed, id)
	uniform := (float64(value>>11) + 1) / (float64(uint64(1)<<53) + 1)
	return -math.Log(uniform) / math.Max(weight, 0.001)
}

func actionRank(seed int64, id string) uint64 {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d:%s", seed, id)))
	return binary.BigEndian.Uint64(sum[:8])
}
