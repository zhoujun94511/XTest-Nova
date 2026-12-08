package exploration

import (
	"strings"
	"unicode"
)

// These account-level intents also occur in accessibility labels, resource
// entry names and Activity names. Separators differ between those sources.
func accountRemovalIntent(value string) bool {
	if value == "" {
		return false
	}
	compact := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, value)
	return activeLexicon().accountRemovalMatcher.contains(compact)
}

func removalControl(text, description, resource string) bool {
	return accountRemovalIntent(text) || accountRemovalIntent(description) || accountRemovalIntent(resourceEntry(resource))
}

func irreversibleWarning(s string) bool {
	if s == "" {
		return false
	}
	return activeLexicon().irreversibleWarningMatcher.contains(strings.ToLower(s))
}

func confirmationControl(label string) bool {
	if label == "" {
		return false
	}
	_, ok := activeLexicon().confirmationLabelSet[normalizeSpecial(label)]
	return ok
}

type removalProtection struct {
	areas  []Bounds
	reason string
}

type paymentReport struct {
	question, ambiguous bool
	answers             [2]Bounds
}

func (r *paymentReport) recordAnswer(label string, clickable Bounds) {
	if label == "" {
		return
	}
	for i, terms := range activeLexicon().paymentOutcomeSets {
		if _, ok := terms[label]; ok {
			previous := r.answers[i]
			if previous.Valid() && previous != clickable {
				r.ambiguous = true
			}
			r.answers[i] = clickable
		}
	}
}

// Match the nearest clickable parent as well as the label itself. A custom
// row can place its label and the point where a tap is dispatched far apart.
func (p *pageExclusions) readAutomatic(nodes []xmlNode, pkg, activity string) {
	var account, warning, confirm bool
	var report paymentReport
	var reportAnswers []Bounds
	offer := strings.Contains(activitySimpleName(activity), "paywall")
	var visit func(*xmlNode, Bounds)
	visit = func(n *xmlNode, clickable Bounds) {
		if n.Visible == "false" || (n.Package != "" && n.Package != pkg) {
			return
		}
		bounds, valid := parseBounds(firstNonEmpty(n.VisibleBounds, n.Bounds))
		if valid && (n.Clickable == "true" || declaresAction(n.ActionIDs, "16")) {
			clickable = bounds
		}
		if valid {
			if n.Enabled != "false" && clickable.Valid() && verificationCodeRequest(n.Text, n.Description) {
				p.codeRequests = append(p.codeRequests, clickable)
			}
			for _, value := range []string{n.Text, n.Description} {
				if value == "" {
					continue
				}
				label := normalizeSpecial(value)
				report.question = report.question || containsAny(label, paymentResultQuestions)
				if !offer && (hasCurrencyPrice(label) || activeLexicon().subscriptionOfferMatcher.contains(label)) {
					offer = true
				}
				if n.Enabled != "false" && clickable.Valid() {
					report.recordAnswer(label, clickable)
					pricedSubmit := pricedPurchaseSubmit.MatchString(label)
					offer = offer || pricedSubmit
					if pricedSubmit || subscriptionSubmitLabel(label) {
						p.payment = append(p.payment, clickable)
					}
				}
			}
		}
		if removalControl(n.Text, n.Description, n.ResourceID) {
			account = true
			if clickable.Valid() {
				p.removal.areas = append(p.removal.areas, clickable)
			}
			if valid {
				p.removal.areas = append(p.removal.areas, bounds)
			}
		}
		nodeWarning := irreversibleWarning(n.Text) || irreversibleWarning(n.Description)
		warning = warning || nodeWarning
		confirm = confirm || (nodeWarning && n.Checkable == "true") || (clickable.Valid() && (confirmationControl(n.Text) || confirmationControl(n.Description) || confirmationControl(resourceEntry(n.ResourceID))))
		for i := range n.Children {
			visit(&n.Children[i], clickable)
		}
	}
	for i := range nodes {
		report = paymentReport{}
		visit(&nodes[i], Bounds{})
		// A returned checkout may ask the user to attest to its outcome.
		// Protect both answer regions while leaving a neutral dismissal usable.
		if report.question && !report.ambiguous && report.answers[0].Valid() && report.answers[1].Valid() && report.answers[0] != report.answers[1] {
			reportAnswers = append(reportAnswers, report.answers[:]...)
		}
	}
	// A bare Subscribe can be a free content follow.
	if !offer {
		p.payment = p.payment[:0]
	}
	p.payment = append(p.payment, reportAnswers...)
	switch {
	case accountRemovalIntent(activitySimpleName(activity)):
		p.removal.reason = "account_removal_activity"
	case warning && account:
		p.removal.reason = "account_removal_warning"
	case warning && confirm:
		p.removal.reason = "irreversible_confirmation"
	}
}

var paymentResultQuestions = []string{
	"was your payment successful", "was the payment successful", "was the payment processed successfully", "did you complete the payment",
	"have you completed the payment", "是否支付成功", "是否付款成功", "是否已支付", "是否已付款",
}
