package exploration

import (
	"context"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

type DependencyEvent struct {
	FirstSeenAt     time.Time                `json:"firstSeenAt"`
	ObservedAt      time.Time                `json:"observedAt"`
	Activity        string                   `json:"activity"`
	Fingerprint     string                   `json:"fingerprint"`
	LastForeground  string                   `json:"lastForeground,omitempty"`
	LastActivity    string                   `json:"lastActivity,omitempty"`
	FocusChangedAt  time.Time                `json:"focusChangedAt,omitzero"`
	Outcome         string                   `json:"outcome"`
	Reason          string                   `json:"reason"`
	RetryCount      int                      `json:"retryCount"`
	EscapeStep      int                      `json:"escapeStep,omitempty"`
	ResumedStep     int                      `json:"resumedStep,omitempty"`
	RemainingMillis int64                    `json:"remainingMillis"`
	TargetLog       *runner.DependencySignal `json:"targetLog,omitempty"`
}

type dependencyEncounter struct {
	event          DependencyEvent
	nextAction     time.Time
	lastActionStep int
}

func (m *Manager) publishDependencyLocked(config Config, d *dependencyEncounter, outcome, reason string, now time.Time) {
	d.event.ObservedAt, d.event.Outcome, d.event.Reason = now, outcome, reason
	if m.state.StartedAt != nil {
		d.event.RemainingMillis = max(0, m.state.StartedAt.Add(time.Duration(config.DurationSeconds)*time.Second).Sub(now).Milliseconds())
	}
	event := d.event
	m.state.LastDependency = &event
}

func (m *Manager) prepareDependencyLocked(ctx context.Context, config Config, loop *runLoop, special *SpecialEvent, activity, hierarchy string) time.Duration {
	now := time.Now().UTC()
	if loop.dependency == nil {
		loop.dependency = &dependencyEncounter{event: DependencyEvent{FirstSeenAt: now, LastForeground: special.Foreground, LastActivity: activity, FocusChangedAt: now}}
	}
	d := loop.dependency
	changed := d.event.Fingerprint != special.Fingerprint || d.event.Activity != activity
	d.event.Activity, d.event.Fingerprint = activity, special.Fingerprint
	if source, ok := m.activeIncidentLog.(interface {
		RecentDependencySignal(time.Time) *runner.DependencySignal
	}); ok {
		if signal := source.RecentDependencySignal(now); signal != nil {
			d.event.TargetLog = signal
		}
	}
	var delay time.Duration
	switch {
	case now.Before(d.nextAction) && (!changed || d.event.EscapeStep > 0):
		special.Outcome, special.Reason = "wait", "waiting for the retry or escape to change the page"
		delay = min(d.nextAction.Sub(now), time.Duration(config.IntervalMillis)*time.Millisecond)
	case d.event.EscapeStep > 0:
		special.Outcome, special.Reason = "dependency_blocked", "load error is still visible after the escape action"
	case d.event.RetryCount >= config.SpecialHandling.MaxAttempts || onPage(ctx).blocks(*special.Action):
		special.Action = special.FallbackAction
		special.Outcome, special.Reason = "fallback_action", "leaving the load error page using Back"
		if analysis, err := AnalyzeWithInputStrategy(hierarchy, config.Package, config.Rules, config.Seed, config.InputStrategy); err == nil && activityAllowed(config, activity) {
			page := &graphNode{analysis: analysis, activity: activity, semantic: semanticStateKey(analysis, activity)}
			if hop, ok := m.dependencyRoute(ctx, config, loop, page); ok {
				hop.Recovery, hop.SpecialKind, hop.Policy = true, "load_failure", policyDismiss
				special.Action = &hop
				special.Reason = "following an observed route to an unexplored control"
			}
		}
	}
	m.publishDependencyLocked(config, d, special.Outcome, special.Reason, now)
	last := *special
	m.state.LastSpecial = &last
	return delay
}

func (m *Manager) dependencyRoute(ctx context.Context, config Config, loop *runLoop, current *graphNode) (Action, bool) {
	safe := func(a Action) bool {
		return !onPage(ctx).blocks(a) && !matchesSpecialTarget(normalizeSpecial(firstNonEmpty(a.Text, a.Description)), activeLexicon().loadRetryTargets)
	}
	if hop, ok := m.findFrontierHop(config, current, loop, false); ok && safe(hop) {
		return hop, true
	}
	// An inline retry panel changes the page semantic even when a navigation
	// tab remains. Require a unique resource ID on this activity whose
	// previously observed destination still has work.
	for _, edge := range m.edges {
		src, dest := m.nodes[edge.From], m.nodes[edge.To]
		if !edge.DirectNavigation || src == nil || dest == nil || src.activity != current.activity || src.semantic != edge.fromSemantic || dest.semantic != edge.toSemantic || !activityAllowed(config, dest.activity) || !m.hasFrontier(config, dest, loop) {
			continue
		}
		hop, ok := frontierControl(src, current, edge.ActionID)
		uniqueResource := func(node *graphNode) bool {
			count := 0
			for _, a := range node.analysis.Actions {
				if a.ResourceID == hop.ResourceID && a.Type == hop.Type {
					count++
				}
			}
			return count == 1
		}
		if ok && hop.ResourceID != "" && uniqueResource(src) && uniqueResource(current) && safe(hop) && m.safeFrontierAction(config, current, hop, loop, false) && m.safeFrontierAction(config, src, hop, loop, false) {
			return hop, true
		}
	}
	// If no previously recorded frontier hop exists (for example, a single tab
	// failed to load on a multi-tab root Activity where Back exits or no-ops),
	// switch to another unselected, safe navigation control on the same screen.
	for _, candidate := range current.analysis.Actions {
		if candidate.Type != "tap" || candidate.selected || candidate.Recovery || candidate.Backtrack ||
			isVisibleBackControl(candidate) || isExternalRisk(candidate) || isPurchaseControl(candidate) ||
			!navigationControl(candidate) || !safe(candidate) {
			continue
		}
		if m.seenSemanticAction(current.activity, current.semantic, semanticActionKey(candidate)) ||
			m.blockedEdges[explorationEdgeKey(current.semantic, semanticActionKey(candidate))] {
			continue
		}
		if candidate.ResourceID != "" && cleanChildRouteAction(candidate, onPage(ctx), false) {
			count := 0
			for _, a := range current.analysis.Actions {
				if a.ResourceID == candidate.ResourceID && a.Type == candidate.Type {
					count++
				}
			}
			if count == 1 {
				return candidate, true
			}
		}
	}
	return Action{}, false
}

func (m *Manager) observeDependencyFocus(config Config, loop *runLoop, foreground, activity string) {
	d := loop.dependency
	if d == nil || (d.event.LastForeground == foreground && d.event.LastActivity == activity) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	d.event.LastForeground, d.event.LastActivity, d.event.FocusChangedAt = foreground, activity, now
	m.publishDependencyLocked(config, d, d.event.Outcome, d.event.Reason, now)
}

func (m *Manager) dependencyActionLocked(config Config, loop *runLoop, special SpecialEvent, step Step) {
	d := loop.dependency
	d.lastActionStep = step.Number
	if special.Outcome == "fallback_action" {
		d.event.EscapeStep = step.Number
		d.nextAction = step.At.Add(transitionSettleDuration)
		m.blockPendingTapLocked(loop)
	} else {
		d.event.RetryCount++
		d.nextAction = step.At.Add(loadFailureBackoff(d.event.RetryCount, config.IntervalMillis))
	}
	m.publishDependencyLocked(config, d, special.Outcome, special.Reason, step.At)
}
