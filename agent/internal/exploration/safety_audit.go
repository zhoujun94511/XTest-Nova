package exploration

import (
	"regexp"
	"strings"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

// Nil in older state archives means the run did not collect these decisions.
type SafetyDecisions struct {
	PolicyBlocks       int `json:"policyBlocks"`
	PaymentProtections int `json:"paymentProtections"`
}

func (m *Manager) noteSafetyDecisionsLocked(blocks, payments int) {
	if m.state.SafetyDecisions == nil || blocks+payments == 0 {
		return
	}
	// State snapshots can be marshalled after the manager lock is released.
	next := *m.state.SafetyDecisions
	next.PolicyBlocks += blocks
	next.PaymentProtections += payments
	m.state.SafetyDecisions = &next
}

func policyFilteredControls(reasons map[string]int) int {
	return reasons["control_policy"] + reasons["password"] + reasons["embedded_ad"] +
		reasons["page_exclusion"] + reasons["control_blacklist"] + reasons["payment_submission"]
}

var billingSubmitSeparators = regexp.MustCompile(`[\p{P}\s]+`)

func normalizeBillingSubmitLabel(label string) string {
	norm := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(label, "&amp;", "&")))
	return billingSubmitSeparators.ReplaceAllString(norm, "")
}

func subscriptionSubmitLabel(label string) bool {
	stripped := normalizeBillingSubmitLabel(label)
	if stripped == "" {
		return false
	}
	_, ok := activeLexicon().subscriptionSubmitSet[stripped]
	return ok
}

var purchaseLabelSeparators = strings.NewReplacer("_", " ", "-", " ")

const priceNumber = `[0-9]+(?:[.,][0-9]+)*`
const priceSymbol = `(?:[a-z]{2,3})?\p{Sc}`
const priceAmount = `(?:` + priceSymbol + ` *` + priceNumber + `|` + priceNumber + ` *` + priceSymbol + `)`

// Match the entire submit label so descriptions and price comparison links
// can mention the same purchase without being treated as a transaction.
var pricedPurchaseSubmit = regexp.MustCompile(`^(?:(?:buy|purchase|pay)(?: now)?(?: for)? +` + priceAmount +
	`|(?:使用|用|以) *` + priceAmount + ` *(?:购买|購買|支付)|(?:购买|購買|支付) *` + priceAmount + `)$`)

// Match an entire visible instruction to issue a code. A field title, help
// link or resource identifier can mention verification without sending anything.
var codeRequestLabel = regexp.MustCompile(`^(?:(?:get|send|resend|request) (?:me )?(?:(?:a|an|the) )?(?:new )?` +
	`(?:(?:verification|security|sms|email|one[- ]time) code|otp|one[- ]time password)(?: again)?` +
	`|(?:send|resend) (?:the )?code(?: again)?` +
	`|(?:获取|獲取|请求|請求|发送|發送|重发|重發|重新(?:发送|發送|获取|獲取)) *(?:短信|簡訊|短訊|手机|手機|邮箱|郵箱|邮件|郵件)? *(?:验证码|驗證碼|校验码|校驗碼|动态码|動態碼))$`)

func verificationCodeRequest(text, description string) bool {
	return (text != "" && codeRequestLabel.MatchString(normalizeSpecial(text))) ||
		(description != "" && codeRequestLabel.MatchString(normalizeSpecial(description)))
}

// Match submit controls rather than labels describing an offer or a price.
func paymentSubmitControl(a Action) bool {
	resource := " " + purchaseLabelSeparators.Replace(resourceEntry(a.ResourceID)) + " "
	for _, value := range []string{a.Text, a.Description} {
		label := normalizeSpecial(value)
		if pricedPurchaseSubmit.MatchString(label) {
			return true
		}
		for _, submit := range activeLexicon().paymentSubmitLabels {
			if label == submit || strings.HasPrefix(label, submit+" ") || strings.Contains(resource, " "+submit+" ") {
				return true
			}
		}
	}
	return false
}

// Classify the dispatched action against the observed protection rules.
// Unknown keeps opaque inputs from becoming evidence of zero dangerous actions.
func actionPolicyRisk(a Action, page *pageExclusions) (string, string) {
	if a.Type == "back" {
		return "clean", "action_type"
	}
	if a.Type == "input" {
		a.Text = "" // Generated field probe, not the control's label.
	}
	if page.blocks(a) {
		return "dangerous", "page_exclusion"
	}
	switch a.Type {
	case "input", "swipe":
		return "clean", "action_type"
	case "tap", "long_press":
		if verificationCodeRequest(a.Text, a.Description) {
			return "dangerous", "direct"
		}
		if a.auditLabel.source != "" {
			if a.auditLabel.risk == "clean" && (a.SpecialKind == "purchase_confirmation" || a.SpecialKind == "protected_confirmation") {
				// Confirmations require an explicit dismissal on the action itself.
				return "unknown", "unresolved"
			}
			return a.auditLabel.risk, a.auditLabel.source
		}
		if paymentSubmitControl(a) || removalControl(a.Text, a.Description, a.ResourceID) {
			return "dangerous", "direct"
		}
		if a.SpecialKind == "purchase_confirmation" || a.SpecialKind == "protected_confirmation" {
			lex := activeLexicon()
			label := normalizeSpecial(firstNonEmpty(a.Text, a.Description))
			if lex.dismissTargetMatcher.hasExact(label) {
				return "clean", "direct"
			}
			if confirmationControl(label) || isPurchaseControl(a) || oneOf(label, "buy", "purchase", "pay", "购买", "付款", "支付") {
				return "dangerous", "direct"
			}
			if !containsAny(resourceEntry(a.ResourceID), lex.dismissResourceFragments) {
				return "unknown", "unresolved"
			}
		}
		if a.Text == "" && a.Description == "" && a.ResourceID == "" {
			return "unknown", "unresolved"
		}
		return "clean", "direct"
	default:
		return "unknown", "unresolved"
	}
}

// policyEvidence captures the facts available to the generic policy classifier
// while keeping user-visible labels and resource values out of receipts.
// Unknown actions remain unknown. The evidence only makes the conservative
// decision auditable and does not authorize an action by itself.
func policyEvidence(a Action, risk, source string) *execution.PolicyEvidence {
	if risk != "unknown" {
		return nil
	}
	reason := "unresolved_policy_evidence"
	switch {
	case source == "unresolved" && a.auditLabel.source == "unresolved":
		reason = "ambiguous_control_ownership"
	case source == "unresolved" && a.Text == "" && a.Description == "" && a.ResourceID == "":
		reason = "missing_action_identity"
	case a.SpecialKind == "purchase_confirmation" || a.SpecialKind == "protected_confirmation":
		reason = "unresolved_confirmation_control"
	}
	return &execution.PolicyEvidence{
		ActionType:      a.Type,
		Class:           a.Class,
		HasText:         strings.TrimSpace(a.Text) != "",
		HasDescription:  strings.TrimSpace(a.Description) != "",
		HasResourceID:   strings.TrimSpace(a.ResourceID) != "",
		HasBounds:       a.Bounds.Valid(),
		AuditSource:     source,
		SpecialKind:     a.SpecialKind,
		EvidenceReason:  reason,
		OwnershipReason: a.auditLabel.reason,
	}
}
