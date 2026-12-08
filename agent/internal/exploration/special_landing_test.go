package exploration

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

func TestSpecialLandingSuppressesEarlyDuplicateAndRetainsBoundedRetry(t *testing.T) {
	const pkg = "com.example"
	ctx := context.Background()
	d := &fakeDevice{foreground: pkg, hierarchy: termsHierarchy}
	m := New(d, d, d)
	activity, _ := d.ForegroundActivity(ctx)
	cfg := Config{RequestID: "special-retry", Package: pkg, SpecialHandling: SpecialHandling{MaxAttempts: 2}}
	if err := cfg.SpecialHandling.normalize(); err != nil {
		t.Fatal(err)
	}
	loop := &runLoop{pending: -1, specialAttempts: map[string]int{}}
	handle := func(window, body string) loopSignal {
		return m.handleSpecialScene(ctx, cfg, loop, pkg, activity, window, body)
	}
	handle("window-1", termsHierarchy)
	first := m.Receipts()[0]
	if handle("window-1", termsHierarchy) != loopContinue || len(d.commands) != 1 || m.steps[0].SpecialLanding != nil {
		t.Fatalf("early duplicate or premature landing: %+v", m.steps)
	}
	loop.settleUntil = time.Now()
	if handle("window-1", termsHierarchy) != loopContinue || len(d.commands) != 2 || m.state.LastSpecialLanding.Outcome != "unchanged" {
		t.Fatalf("missing bounded retry or unchanged observation: %+v", m.steps)
	}
	for _, r := range m.Receipts() {
		if r.StepID == first.StepID && (r.SpecialLanding == nil || *r.SpecialLanding != *m.steps[0].SpecialLanding ||
			r.SettledFingerprint != m.steps[0].From || r.SettledObservation != m.steps[1].ObservationID || !r.FinishedAt.Equal(*first.FinishedAt)) {
			t.Fatalf("receipt does not refer to the same observation: %+v", r)
		}
	}
	loop.settleUntil = time.Now()
	if handle("window-1", termsHierarchy) != loopRestart || len(d.commands) != 2 {
		t.Fatalf("exceeded configured attempts: %+v", m.steps)
	}
}

func TestSpecialLandingAdvancesOnObservedChanges(t *testing.T) {
	for _, tc := range []struct{ name, window, body string }{
		{"new window", "new", termsHierarchy},
		{"new scene", "start", strings.Replace(termsHierarchy, "By tapping", "Before tapping", 1)},
		{"relocated control", "start", strings.Replace(termsHierarchy, "[100,1600][980,1740]", "[100,1500][980,1640]", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			d := &fakeDevice{foreground: "com.example", hierarchy: termsHierarchy}
			m := New(d, d, d)
			activity, _ := d.ForegroundActivity(ctx)
			cfg := Config{RequestID: "changed", Package: "com.example"}
			if err := cfg.SpecialHandling.normalize(); err != nil {
				t.Fatal(err)
			}
			loop := &runLoop{pending: -1, specialAttempts: map[string]int{}}
			m.handleSpecialScene(ctx, cfg, loop, cfg.Package, activity, "start", termsHierarchy)
			m.handleSpecialScene(ctx, cfg, loop, cfg.Package, activity, tc.window, tc.body)
			if len(m.steps) != 2 || m.steps[0].SpecialLanding == nil || m.steps[0].SpecialLanding.Outcome != "changed" ||
				m.steps[0].Destination != m.steps[1].From || m.steps[0].SpecialLanding.WindowChanged != (tc.window != "start") {
				t.Fatalf("distinct observation was held or misattributed: %+v", m.steps)
			}
		})
	}
}

func TestSpecialLandingOnExternalAndSessionEnd(t *testing.T) {
	for _, outcome := range []string{"external", "interrupted", "no_observation", "unsettled"} {
		t.Run(outcome, func(t *testing.T) {
			ctx := context.Background()
			d := &fakeDevice{foreground: "com.example", hierarchy: termsHierarchy}
			m := New(d, d, d)
			activity, _ := d.ForegroundActivity(ctx)
			cfg := Config{RequestID: "special-end", Package: "com.example"}
			if err := cfg.SpecialHandling.normalize(); err != nil {
				t.Fatal(err)
			}
			loop := &runLoop{pending: -1, specialAttempts: map[string]int{}}
			m.handleSpecialScene(ctx, cfg, loop, cfg.Package, activity, "", termsHierarchy)
			switch outcome {
			case "external":
				m.handleSpecialScene(ctx, cfg, loop, "app.reader", "app.reader/.Main", "", "<hierarchy/>")
			case "interrupted":
				m.stopRequested = true
			case "unsettled":
				m.handleSpecialScene(ctx, cfg, loop, cfg.Package, activity, "", termsHierarchy)
			}
			m.finishUnobservedSpecial(cfg, loop)
			s, r := m.steps[0], m.Receipts()[0]
			if s.SpecialLanding == nil || s.SpecialLanding.Outcome != outcome || r.SpecialLanding == nil || *s.SpecialLanding != *r.SpecialLanding ||
				(s.Destination != "") != (outcome == "external") || s.Destination != r.SettledFingerprint {
				t.Fatalf("step=%+v receipt=%+v", s, r)
			}
		})
	}
}

func TestSpecialLandingLateCrashUsesDispatchWindow(t *testing.T) {
	for _, sample := range []string{"pending", "already_observed"} {
		t.Run(sample, func(t *testing.T) {
			ctx := context.Background()
			d := &fakeDevice{foreground: "com.example", hierarchy: termsHierarchy}
			m := New(d, d, d)
			activity, _ := d.ForegroundActivity(ctx)
			cfg := Config{RequestID: "late-crash", Package: "com.example"}
			if err := cfg.SpecialHandling.normalize(); err != nil {
				t.Fatal(err)
			}
			loop := &runLoop{pending: -1, specialAttempts: map[string]int{}}
			m.handleSpecialScene(ctx, cfg, loop, cfg.Package, activity, "", termsHierarchy)
			step := m.steps[0]
			if step.DispatchedAt.IsZero() || step.DispatchedAt.After(step.At) {
				t.Fatalf("invalid dispatch window: %+v", step)
			}
			if sample == "already_observed" {
				m.settleSpecial(cfg, loop, "changed", cfg.Package, activity, "", "next-page")
			}
			m.mu.Lock()
			m.interruptNavigationLocked(loop, runner.NavigationIncident{Kind: "java_crash", At: step.DispatchedAt})
			m.mu.Unlock()
			s, r := m.Steps()[0], m.Receipts()[0]
			if loop.pendingSpecial != nil || s.SpecialLanding == nil || s.SpecialLanding.Outcome != "interrupted" || r.InterruptedBy != "java_crash" ||
				r.SpecialLanding == nil || *s.SpecialLanding != *r.SpecialLanding || r.SettledFingerprint != "" || r.SettledObservation != "" || s.Destination != "" {
				t.Fatalf("crash overwritten or attributed to a late observation: step=%+v receipt=%+v", s, r)
			}
			if last := m.State().LastSpecialLanding; last == nil || *last != *s.SpecialLanding {
				t.Fatalf("stale state after crash: %+v", last)
			}
		})
	}
}
