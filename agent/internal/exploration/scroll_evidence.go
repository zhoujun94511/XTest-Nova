package exploration

import (
	"slices"
	"strings"
)

const (
	ScrollRoleContainer = "container"
	ScrollRoleRange     = "range"
	ScrollRoleUnknown   = "unknown"
)

var scrollContainers = []string{
	"android.widget.ScrollView", "android.widget.HorizontalScrollView", "android.widget.ListView",
	"android.widget.ExpandableListView", "android.widget.GridView", "androidx.recyclerview.widget.RecyclerView",
	"android.support.v7.widget.RecyclerView", "androidx.core.widget.NestedScrollView", "android.support.v4.widget.NestedScrollView",
	"androidx.viewpager.widget.ViewPager", "android.support.v4.view.ViewPager", "androidx.viewpager2.widget.ViewPager2",
}

// ScrollRoleFromClass is also usable with older archives, which retained the
// class but did not retain Android collection and range descriptors.
func ScrollRoleFromClass(class string) string {
	switch class {
	case "android.widget.SeekBar", "android.widget.NumberPicker", "android.widget.RatingBar":
		return ScrollRoleRange
	}
	if slices.Contains(scrollContainers, class) {
		return ScrollRoleContainer
	}
	return ScrollRoleUnknown
}

// NewlyVisibleCandidates counts distinct ordinary action keys visible after the
// swipe but absent immediately before it. This is local exposure, not a global
// first visit. Optional fields distinguish measured zeroes from missing evidence.
type ScrollEvidence struct {
	Role                   string `json:"role"`
	NewlyVisibleCandidates *int   `json:"newlyVisibleCandidates,omitempty"`
	ValueChanged           *bool  `json:"valueChanged,omitempty"`
}

// Changing a range value earns scroll progress, but can leave all the same
// controls on screen. After three such observations let a fresh local control
// compete before continuing to sample this range.
func (m *Manager) repeatedRangeSample(node *graphNode, action Action, loop *runLoop) bool {
	const samples = 3
	if action.Type != "swipe" || action.swipeRole != ScrollRoleRange || len(m.steps) < samples ||
		loop.familyObservationGap || node.analysis.disabledBottomButton != "" || !uniqueActionID(node.analysis.Actions, action.ID) {
		return false
	}
	recent := m.steps[len(m.steps)-samples:]
	if m.navigationInterruptedSince(recent[0].At) {
		return false
	}
	for i := range recent {
		s := &recent[i]
		e := s.ScrollEvidence
		if s.Number != loop.actionAttemptNumber-(samples-1-i) || s.From != node.analysis.Fingerprint || s.Destination != s.From ||
			s.Action.ID != action.ID || s.Action.Type != "swipe" || s.Interruption != nil || !s.directLanding ||
			s.KnownPathReplay == nil || *s.KnownPathReplay || s.OnboardingRule != "" ||
			e == nil || e.Role != ScrollRoleRange || e.NewlyVisibleCandidates == nil || *e.NewlyVisibleCandidates != 0 {
			return false
		}
		r, ok := m.receipts.Lookup(s.StepID)
		if !ok || !settledReplayReceipt(*s, r) {
			return false
		}
	}
	return true
}

// scrollActionMadeProgress combines graph movement with local scroll evidence.
// A page fingerprint can remain stable while a range control changes value, so
// comparing only the source and destination fingerprints would misclassify
// those actions as stalls.
func scrollActionMadeProgress(step Step, destination string) bool {
	if step.From != "" && step.From != destination {
		return true
	}
	if step.ScrollEvidence == nil {
		return false
	}
	if step.ScrollEvidence.NewlyVisibleCandidates != nil && *step.ScrollEvidence.NewlyVisibleCandidates > 0 {
		return true
	}
	return step.ScrollEvidence.ValueChanged != nil && *step.ScrollEvidence.ValueChanged
}

type rangeControlKey struct {
	resource, class, description string
	bounds                       Bounds
}

type rangePosition struct {
	domain, position string
}

func (a *Analysis) observeRange(n *xmlNode, bounds Bounds) rangeControlKey {
	description := strings.TrimSpace(n.Description)
	if n.Editable == "true" || n.RangePosition == "" || !safeInputField(n, n.Text) ||
		(n.ResourceID == "" && (description == "" || numericPickerValue(description))) {
		return rangeControlKey{}
	}
	key := rangeControlKey{n.ResourceID, n.Class, description, bounds}
	if a.rangeControls == nil {
		a.rangeControls = make(map[rangeControlKey]rangePosition)
	}
	if _, found := a.rangeControls[key]; found {
		a.rangeControls[key] = rangePosition{} // ambiguous within this observation
	} else {
		a.rangeControls[key] = rangePosition{n.RangeDomain, n.RangePosition}
	}
	return key
}

func measureScroll(action Action, before, after Analysis, sameActivity bool) *ScrollEvidence {
	seen := make(map[string]bool, len(before.Actions))
	newCandidates := 0
	for i, actions := range [][]Action{before.Actions, after.Actions} {
		for _, candidate := range actions {
			if candidate.Backtrack || candidate.Recovery || candidate.SpecialKind != "" {
				continue
			}
			key := semanticActionKey(candidate)
			if i == 1 && !seen[key] {
				newCandidates++
			}
			seen[key] = true
		}
	}
	result := &ScrollEvidence{Role: action.swipeRole, NewlyVisibleCandidates: &newCandidates}
	if result.Role == "" {
		result.Role = ScrollRoleFromClass(action.Class)
	}
	if result.Role == ScrollRoleRange && sameActivity && action.rangeControl.class != "" {
		old := before.rangeControls[action.rangeControl]
		current := after.rangeControls[action.rangeControl]
		if old.domain != "" && old.domain == current.domain {
			changed := old.position != current.position
			result.ValueChanged = &changed
		}
	}
	return result
}
