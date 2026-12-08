package exploration

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

const (
	freshnessFast         = "fast"
	freshnessStrict       = "strict"
	maxControlDriftPixels = 24
)

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// matchTolerantControl finds a uniquely matching control in a freshly captured
// hierarchy when passive animations or timers changed the raw page fingerprint
// without altering the interactive semantic state.
func matchTolerantControl(actions []Action, target *Action, maxDrift int) (Action, bool) {
	if target == nil || target.ID == "" || target.Type == "back" {
		return Action{}, false
	}
	targetKey := semanticActionKey(*target)
	var matched Action
	found := false
	for _, candidate := range actions {
		if semanticActionKey(candidate) != targetKey {
			continue
		}
		if found {
			return Action{}, false
		}
		matched = candidate
		found = true
	}
	if !found {
		return Action{}, false
	}
	if absInt(matched.X-target.X) > maxDrift || absInt(matched.Y-target.Y) > maxDrift {
		return Action{}, false
	}
	return matched, true
}

func changedWindowToken(expected, actual string) bool {
	return expected != "" && actual != "" && expected != actual
}

type childDispatch uint8

const (
	childDispatchNone childDispatch = iota
	childDispatchHop
	childDispatchGoal
	parentDispatchRelocated
	ordinaryReplayGoal
	listPeerGoal
	forwardBeforeBackGoal
)

func preferredChildHop(l *ReplayLanding) bool {
	return l != nil && l.ParentRoute != nil && l.ParentRoute.ChildActivitySearch == "child_preferred" && l.ParentRoute.Selection == "child"
}

// The planner sends one observed hop at a time. Recognize the second hop or
// the goal only when consecutive, settled steps establish the original route.
func (m *Manager) childDispatchCheck(node *graphNode, loop *runLoop, a Action, plan *ReplayLanding, replay bool) childDispatch {
	if replay && preferredChildHop(plan) {
		return childDispatchHop
	}
	n := len(m.steps)
	if n == 0 {
		return childDispatchNone
	}
	last := m.steps[n-1]
	l := last.ReplayLanding
	if l == nil || l.TargetActionID == "" || last.Number != loop.actionAttemptNumber || !last.directLanding ||
		last.Interruption != nil || last.Destination != node.analysis.Fingerprint || l.ActualSemantic == "" ||
		l.ActualSemantic != node.semantic || m.navigationInterruptedSince(last.At) {
		return childDispatchNone
	}
	targetNow := !replay && a.ID == l.TargetActionID && node.semantic == l.TargetSemantic
	if preferredChildHop(l) {
		if targetNow {
			return childDispatchGoal
		}
		if replay && l.ParentRoute.ChildRouteHops == 2 && l.Outcome == "matched" && plan.ExpectedSemantic == l.TargetSemantic &&
			plan.TargetSemantic == l.TargetSemantic && plan.TargetActionID == l.TargetActionID {
			return childDispatchHop
		}
	} else if targetNow && n >= 2 {
		first := m.steps[n-2]
		f := first.ReplayLanding
		if preferredChildHop(f) && f.ParentRoute.ChildRouteHops == 2 && first.Number+1 == last.Number &&
			first.directLanding && first.Interruption == nil && first.Destination == last.From && f.Outcome == "matched" &&
			f.ActualSemantic == l.SourceSemantic && f.TargetSemantic == l.ExpectedSemantic && f.TargetSemantic == l.TargetSemantic &&
			f.TargetActionID == l.TargetActionID && !m.navigationInterruptedSince(first.At) {
			return childDispatchGoal
		}
	}
	return childDispatchNone
}

func (m *Manager) validateDispatch(ctx context.Context, config Config, expectedActivity, expectedWindow, expectedFingerprint string, action *Action, child childDispatch) (string, error) {
	return m.validateDispatchSemantic(ctx, config, expectedActivity, expectedWindow, expectedFingerprint, "", action, child)
}

func (m *Manager) validateDispatchSemantic(ctx context.Context, config Config, expectedActivity, expectedWindow, expectedFingerprint, expectedSemantic string, action *Action, child childDispatch) (string, error) {
	backdrop := action != nil && action.exposedBackdrop
	page := onPage(ctx)
	guarded := page != nil && page.touchGuard && action != nil && action.Type != "back"
	if config.FreshnessMode == freshnessStrict || child != childDispatchNone || backdrop || guarded {
		foreground, activity, token, hierarchy, err := m.capture(ctx)
		if err != nil {
			return "", err
		}
		if foreground != config.Package || activity != expectedActivity || changedWindowToken(expectedWindow, token) {
			return "", fmt.Errorf("foreground window changed before action execution: %s", activity)
		}
		analysis, err := AnalyzeWithInputStrategy(hierarchy, config.Package, config.Rules, config.Seed, config.InputStrategy)
		if err != nil {
			if errors.Is(err, errHierarchyNoNodes) && expectedFingerprint == scopedFingerprint("opaque-empty-hierarchy", expectedActivity) {
				return expectedFingerprint, nil
			}
			return "", err
		}
		fingerprint := scopedFingerprint(analysis.Fingerprint, activity)
		if fingerprint != expectedFingerprint {
			// Tolerate passive visual churn (countdown timers, progress bars,
			// animated banners) when the interactive semantic control set is
			// identical and the target control stayed within a small drift bound.
			if !backdrop && !guarded && child == childDispatchNone && expectedSemantic != "" &&
				semanticStateKey(analysis, activity) == expectedSemantic {
				if matched, ok := matchTolerantControl(analysis.Actions, action, maxControlDriftPixels); ok {
					action.ID = matched.ID
					action.X = matched.X
					action.Y = matched.Y
					action.Bounds = matched.Bounds
					return expectedFingerprint, nil
				}
			}
			return fingerprint, fmt.Errorf("page changed before action execution")
		}
		if guarded && !hasWindowTouch(analysis.Actions, action) {
			return fingerprint, fmt.Errorf("control lost its exposed touch path")
		}
		if backdrop {
			// Reparenting can change the exposed region without changing the
			// sorted node fingerprint, including between selection and dispatch.
			if !uniqueActionID(analysis.Actions, action.ID) || !slices.ContainsFunc(analysis.Actions, func(candidate Action) bool {
				return candidate.ID == action.ID && candidate.exposedBackdrop && candidate.X == action.X && candidate.Y == action.Y
			}) {
				return fingerprint, fmt.Errorf("backdrop touch point changed before execution")
			}
		}
		if child != childDispatchNone {
			if (child == ordinaryReplayGoal || child == listPeerGoal || child == forwardBeforeBackGoal) && !uniqueActionID(analysis.Actions, action.ID) {
				return fingerprint, fmt.Errorf("planned replay control lost its unique identity before execution")
			}
			page := pageExclusions{automatic: true}
			if err := page.update(config, activity, hierarchy); err != nil {
				return fingerprint, err
			}
			if child == parentDispatchRelocated {
				if _, unique := uniqueParentButton(analysis.Actions, *action); !unique {
					return fingerprint, fmt.Errorf("relocated parent control lost its unique identity before execution")
				}
			}
			for _, candidate := range analysis.Actions {
				if candidate.ID != action.ID || actionFingerprint(candidate) != actionFingerprint(*action) {
					continue
				}
				if child == forwardBeforeBackGoal && !forwardBeforeBack(candidate, &page) {
					break
				}
				if child == listPeerGoal && (candidate.listRow == nil || action.listRow == nil ||
					candidate.listRow.key(activity, candidate) != action.listRow.key(activity, *action) ||
					listRowCounts(analysis.Actions, candidate.listRow)[candidate.listRow.name] != 1 ||
					candidate.auditLabel.risk != action.auditLabel.risk) {
					continue
				}
				*action = candidate
				if !controlBlocked(candidate, config.ControlBlacklist) && (cleanChildRouteAction(candidate, &page, child == childDispatchHop) ||
					child == listPeerGoal && eligibleListRow(candidate, &page)) {
					return fingerprint, nil
				}
				break
			}
			return fingerprint, fmt.Errorf("child route control no longer eligible in the current observation")
		}
		return fingerprint, nil
	}

	foreground, activity, token, err := m.currentForeground(ctx)
	if err != nil {
		return "", err
	}
	if foreground != config.Package || activity != expectedActivity || changedWindowToken(expectedWindow, token) {
		return "", fmt.Errorf("foreground window changed before action execution: %s", activity)
	}
	return expectedFingerprint, nil
}

func sameWindowTouch(a, b *Action) bool {
	return a != nil && b != nil && a.ID == b.ID && a.Type == b.Type &&
		a.X == b.X && a.Y == b.Y && a.EndX == b.EndX && a.EndY == b.EndY
}

func hasWindowTouch(actions []Action, expected *Action) bool {
	for i := range actions {
		if sameWindowTouch(&actions[i], expected) {
			return true
		}
	}
	return false
}

func (m *Manager) validateSpecialObservation(ctx context.Context, config Config, expected SpecialEvent, expectedActivity, expectedWindow string, priorWizard bool, rejected []rejectedAdCandidate) (string, error) {
	page := onPage(ctx)
	guarded := page != nil && page.touchGuard && expected.Action != nil && expected.Action.Type != "back"
	if config.FreshnessMode == freshnessStrict || guarded {
		foreground, activity, token, hierarchy, err := m.capture(ctx)
		if err != nil {
			return "", err
		}
		actual, found, err := inspectSpecialWithWizard(hierarchy, config.Package, foreground, activity, config.SpecialHandling, &wizardObservation{prior: priorWizard}, rejected)
		if err != nil {
			return "", err
		}
		if foreground != expected.Foreground || activity != expectedActivity || changedWindowToken(expectedWindow, token) || !found || actual.Kind != expected.Kind || actual.Fingerprint != expected.Fingerprint {
			return actual.Fingerprint, fmt.Errorf("special scene changed before action execution")
		}
		if guarded && !sameWindowTouch(expected.Action, actual.Action) && !sameWindowTouch(expected.Action, actual.FallbackAction) &&
			!sameWindowTouch(expected.Action, actual.PostWaitAction) {
			// A load-failure escape may be an ordinary, previously observed route.
			if expected.Kind == "load_failure" {
				a, err := AnalyzeWithInputStrategy(hierarchy, config.Package, config.Rules, config.Seed, config.InputStrategy)
				if err == nil && hasWindowTouch(a.Actions, expected.Action) {
					return actual.Fingerprint, nil
				}
			}
			return actual.Fingerprint, fmt.Errorf("special control lost its exposed touch path")
		}
		return actual.Fingerprint, nil
	}

	foreground, activity, token, err := m.currentForeground(ctx)
	if err != nil {
		return "", err
	}
	if foreground != expected.Foreground || activity != expectedActivity || changedWindowToken(expectedWindow, token) {
		return "", fmt.Errorf("foreground window changed before special action execution: %s", activity)
	}
	return expected.Fingerprint, nil
}
