package exploration

import (
	"regexp"
	"strings"
	"unicode"
)

type ExternalAlternative struct {
	StepID            string `json:"stepId"`
	ActionID          string `json:"actionId"`
	DisplacedActionID string `json:"displacedActionId,omitempty"`
	AdSourceStepID    string `json:"adSourceStepId,omitempty"`
	Executed          bool   `json:"executed"`
	DirectLanding     bool   `json:"directLanding"`
	NewState          bool   `json:"newState,omitempty"`
	NewEdge           bool   `json:"newEdge,omitempty"`
}

type progressAdKey struct {
	activity, class, resource, label string
	total                            int
}

type progressAdHistory struct {
	lastSource                 string
	lastValue, count, lastStep int
}

// Read only a parenthesized counter at the end of a named control. Keep the
// complete name so that rows sharing a resource ID remain distinct.
func splitProgressLabel(label string) (string, int, int, bool) {
	label = strings.TrimSpace(label)
	open := "("
	if strings.HasSuffix(label, "）") {
		open = "（"
		label = strings.TrimSuffix(label, "）")
	} else if strings.HasSuffix(label, ")") {
		label = strings.TrimSuffix(label, ")")
	} else {
		return "", 0, 0, false
	}
	start := strings.LastIndex(label, open)
	if start < 0 || strings.IndexFunc(label[:start], unicode.IsLetter) < 0 {
		return "", 0, 0, false
	}
	counter := label[start+len(open):]
	left, right, found := strings.Cut(counter, "/")
	if !found {
		left, right, _ = strings.Cut(counter, "／")
	}
	numerator, numeratorOK := progressNumber(left)
	denominator, denominatorOK := progressNumber(right)
	return strings.TrimSpace(label[:start]), numerator, denominator, numeratorOK && denominatorOK && numerator < denominator
}

func progressNumber(s string) (int, bool) {
	value, length := 0, 0
	for _, digit := range strings.TrimSpace(s) {
		length++
		if length > 7 || !unicode.IsDigit(digit) {
			return 0, false
		}
		value = value*10 + decimalDigitValue(digit)
	}
	return value, length > 0
}

func progressAdIdentity(activity string, a Action) (progressAdKey, int, bool) {
	if activity == "" || a.ID == "" || a.Type != "tap" || a.Class == "" || a.ResourceID == "" || a.Policy != "" ||
		(a.Text != "" && a.Description != "" && a.Text != a.Description) {
		return progressAdKey{}, 0, false
	}
	name, value, total, ok := splitProgressLabel(firstNonEmpty(a.Text, a.Description))
	if !ok || !cleanChildRouteAction(a, nil, true) {
		return progressAdKey{}, 0, false
	}
	return progressAdKey{activity, a.Class, a.ResourceID, name, total}, value, true
}

func (m *Manager) noteProgressAd(l *runLoop, source string, s Step, step int) {
	key, value, ok := progressAdIdentity(source, s.Action)
	if !ok || s.KnownPathReplay == nil || *s.KnownPathReplay || m.receipts == nil {
		return
	}
	r, ok := m.receipts.Lookup(s.StepID)
	if !ok || !executedFrom(s, r) || r.InterruptedBy != "" || r.PolicyRisk != "clean" || r.ActionFingerprint != actionFingerprint(s.Action) {
		return
	}
	if l.progressAds == nil {
		l.progressAds = make(map[progressAdKey]progressAdHistory)
	}
	h := l.progressAds[key]
	if h.lastSource == s.StepID {
		return
	}
	if h.lastValue+1 != value {
		h.count = 0
	}
	l.progressAds[key] = progressAdHistory{s.StepID, value, h.count + 1, step}
}

func (l *runLoop) clearProgressAd(source string, s Step) {
	if len(l.progressAds) == 0 {
		return
	}
	key, _, ok := progressAdIdentity(source, s.Action)
	// Ad redirects and their eventual landing still belong to the original step.
	if h, found := l.progressAds[key]; ok && found && h.lastSource != s.StepID {
		delete(l.progressAds, key)
	}
}

func (l *runLoop) cooledProgressAd(activity string, a Action, step int) string {
	if len(l.progressAds) == 0 {
		return ""
	}
	key, value, ok := progressAdIdentity(activity, a)
	h := l.progressAds[key]
	// The last increment may unlock real work. Preserve it and periodically
	// sample longer tasks even when their ordinary controls have moved.
	if ok && h.count >= 2 && value == h.lastValue+1 && value < key.total-1 &&
		step-h.lastStep < 2*entryResampleInterval(h.count) {
		return h.lastSource
	}
	return ""
}

// A source Activity and observed control ID survive surrounding list churn.
// Only repeated consecutive landings on the same external component earn a cooldown.
type externalEntry struct {
	destination     [2]string
	count, lastStep int
}

func isStoreCheckout(pkg, activity string) bool {
	host, component, _ := strings.Cut(activity, "/")
	return host == pkg && isReviewController(pkg) && strings.Contains(component, ".billing.acquire.")
}

// Return the key actually learned so the interrupted step can record its identity.
func (m *Manager) noteExternalEntryLocked(l *runLoop, node *graphNode, action Action, pkg, activity string, step int) string {
	source := node.activity
	if source == "" || action.ID == "" || action.Type != "tap" || action.Recovery || action.Backtrack ||
		action.SpecialKind != "" || isVisibleBackControl(action) || activity == "" || isHomeSurface(pkg, activity) ||
		isPermissionController(pkg) || isSystemPicker(pkg) {
		return ""
	}
	if l.externalEntries == nil {
		l.externalEntries = make(map[[2]string]externalEntry)
	}
	key := [2]string{source, action.ID}
	e := l.externalEntries[key]
	dest := [2]string{pkg, activity}
	if e.destination != dest {
		e = externalEntry{destination: dest}
	}
	e.count++
	e.lastStep = step
	l.externalEntries[key] = e
	// Only an attributed handoff to a checkout establishes billing behavior.
	// A normal store listing uses the ordinary external-entry cooldown.
	if isStoreCheckout(pkg, activity) {
		entry := checkoutControlKey(node, action)
		if entry == "" {
			return ""
		}
		if m.billingEntries == nil {
			m.billingEntries = make(map[[2]string]bool)
		}
		m.billingEntries[[2]string{source, entry}] = true
		return entry
	}
	return ""
}

var checkoutPrice = regexp.MustCompile("^" + priceAmount + "$")

// A moved button without a resource ID needs independent evidence linking
// both observations to the same offer. An ordinary navigation label alone
// cannot establish that link on a single-Activity app.
func checkoutControlKey(node *graphNode, action Action) string {
	label := normalizeSpecial(firstNonEmpty(action.Text, action.Description))
	if action.Type != "tap" || label == "" {
		return ""
	}
	if action.ResourceID != "" {
		return exactEntryKey(action)
	}
	if node.onboarding || action.Class == "" || action.auditLabel.risk == "unknown" {
		return ""
	}
	if _, ok := activeLexicon().onboardingForwardSet[label]; !ok {
		return ""
	}
	matches, matchedID, restore, price := 0, false, false, ""
	for _, a := range node.analysis.Actions {
		if a.Type != "tap" {
			continue
		}
		name := normalizeSpecial(firstNonEmpty(a.Text, a.Description))
		switch {
		case name == label:
			matches++
			matchedID = a.ID == action.ID && a.Class == action.Class
		case oneOf(name, "restore purchases", "restore purchase", "恢复购买", "恢復購買"):
			restore = true
		case name == "restore" && strings.Contains(activitySimpleName(node.activity), "paywall"):
			restore = true
		case checkoutPrice.MatchString(name):
			if price != "" && price != name {
				return ""
			}
			price = name
		}
	}
	if matches == 1 && matchedID && restore && price != "" {
		return price + "\x00" + exactEntryKey(action)
	}
	return ""
}

func (m *Manager) opensKnownCheckout(node *graphNode, activity string, action Action) bool {
	return len(m.billingEntries) > 0 && m.billingEntries[[2]string{activity, checkoutControlKey(node, action)}]
}

func (l *runLoop) externalEntryCooling(activity string, a Action, step int) bool {
	e := l.externalEntries[[2]string{activity, a.ID}]
	return e.count >= 2 && step-e.lastStep < entryResampleInterval(e.count)
}
