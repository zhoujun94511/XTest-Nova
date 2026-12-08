package exploration

import (
	"context"
	"strings"
	"testing"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func TestChildDispatchRebindsBeforeInput(t *testing.T) {
	const pkg = "org.example"
	const raw = `<hierarchy><node package="org.example" class="android.view.View" content-desc="Details" bounds="[0,0][120,250]" clickable="true" visible-to-user="true"/></hierarchy>`
	for _, tc := range []struct {
		name, flag, change, mode string
		choice                   string
		allow                    bool
	}{
		{"same clean control", "", "", freshnessFast, "child", true},
		{"became checkable", "", ` checkable="true"`, freshnessFast, "child", false},
		{"became disabled", "", ` enabled="false"`, freshnessStrict, "child", false},
		{"became sensitive", "", ` password="true"`, freshnessFast, "child", false},
		{"container became range", ` scrollable="true" scroll-collection="true"`, ` range-domain="opaque"`, freshnessStrict, "child", false},
		{"ordinary fast action unchanged", "", ` enabled="false"`, freshnessFast, "ordinary", true},
		{"recovery family alternative still safe", "", "", freshnessFast, "family", true},
		{"recovery family alternative became checkable", "", ` checkable="true"`, freshnessFast, "family", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			initial := strings.Replace(raw, "/>", tc.flag+"/>", 1)
			fresh := strings.Replace(initial, "/>", tc.change+"/>", 1)
			before, err := Analyze(initial, pkg, Rules{})
			if err != nil {
				t.Fatal(err)
			}
			after, err := Analyze(fresh, pkg, Rules{})
			if err != nil || before.Fingerprint != after.Fingerprint {
				t.Fatalf("test requires same page fingerprint: %v", err)
			}
			device := &fakeDevice{foreground: pkg, hierarchy: fresh}
			manager := New(device, device, device)
			ctx := context.Background()
			activity, _ := device.ForegroundActivity(ctx)
			before.Fingerprint = scopedFingerprint(before.Fingerprint, activity)
			node := &graphNode{semantic: "inner", analysis: before, activity: activity, tried: map[string]bool{}, actionAttempts: map[string]int{}}
			a := before.Actions[0]
			if tc.flag != "" {
				for _, v := range before.Actions {
					if v.Type == "swipe" {
						a = v
						break
					}
				}
				if a.Type != "swipe" {
					t.Fatal("missing container swipe")
				}
			}
			loop := &runLoop{}
			switch tc.choice {
			case "child":
				loop.plannedLanding = &ReplayLanding{SourceSemantic: node.semantic, actionID: a.ID, ParentRoute: &ParentRouteDecision{Selection: "child", ChildActivitySearch: "child_preferred"}}
			case "family":
				loop.familyReturnChoice = &FamilyReturnChoice{CooledCandidates: 2, RecoveryCandidates: 1, Selection: "alternative"}
			}
			manager.mu.Lock()
			result := manager.executeChosen(ctx, Config{Package: pkg, RequestID: "fresh", FreshnessMode: tc.mode}, loop, node, before, activity, a)
			if result != loopContinue {
				t.Fatalf("unexpected signal %v", result)
			}
			rs := manager.receipts.All()
			if len(rs) != 1 {
				t.Fatalf("receipts: %v", rs)
			}
			if tc.allow {
				if rs[0].Status != execution.ReceiptExecuted || len(device.commands) == 0 {
					t.Fatalf("input missing: %+v", rs[0])
				}
				if tc.choice == "family" && (len(manager.steps) != 1 || manager.steps[0].FamilyReturnChoice == nil || manager.steps[0].FamilyReturnChoice.RecoveryCandidates != 1) {
					t.Fatalf("executed alternative missing its recovery evidence: %+v", manager.steps)
				}
			} else if rs[0].Status != execution.ReceiptRejected || rs[0].ErrorCode != "stale_observation" || len(device.commands) != 0 || manager.state.StaleActions != 1 {
				t.Fatalf("changed candidate was not refused prior to input: %+v, commands %v", rs[0], device.commands)
			}
		})
	}
}

func TestChildDispatchRequiresAContinuousObservedPlan(t *testing.T) {
	m := New(nil, nil, nil)
	first := Step{Number: 1, Destination: "raw-middle", directLanding: true,
		ReplayLanding: &ReplayLanding{Outcome: "matched", ActualSemantic: "middle", TargetSemantic: "target", TargetActionID: "goal",
			ParentRoute: &ParentRouteDecision{Selection: "child", ChildActivitySearch: "child_preferred", ChildRouteHops: 2}}}
	nextPlan := ReplayLanding{ExpectedSemantic: "target", SourceSemantic: "middle", TargetSemantic: "target", TargetActionID: "goal", ActualSemantic: "target"}
	m.steps = []Step{first}
	middle := &graphNode{semantic: "middle", analysis: Analysis{Fingerprint: "raw-middle"}}
	loop := &runLoop{actionAttemptNumber: 1}
	if m.childDispatchCheck(middle, loop, Action{ID: "second-hop"}, &nextPlan, true) != childDispatchHop {
		t.Fatal("lost replanned second hop")
	}
	unrelated := nextPlan
	unrelated.TargetActionID = "unrelated"
	if m.childDispatchCheck(middle, loop, Action{ID: "second-hop"}, &unrelated, true) != childDispatchNone {
		t.Fatal("adopted unrelated plan")
	}
	m.steps = append(m.steps, Step{Number: 2, From: "raw-middle", Destination: "raw-target", directLanding: true, ReplayLanding: &nextPlan})
	loop.actionAttemptNumber = 2
	target := &graphNode{semantic: "target", analysis: Analysis{Fingerprint: "raw-target"}}
	check := func() childDispatch { return m.childDispatchCheck(target, loop, Action{ID: "goal"}, nil, false) }
	if check() != childDispatchGoal {
		t.Fatal("lost observed two-hop goal")
	}
	m.steps[0].Interruption = &StepInterruption{}
	if check() != childDispatchNone {
		t.Fatal("adopted interrupted plan")
	}
	one := first
	landing := *one.ReplayLanding
	landing.ActualSemantic = "target"
	one.Destination, one.ReplayLanding = "raw-target", &landing
	m.steps = []Step{one}
	loop.actionAttemptNumber = 1
	if check() != childDispatchGoal {
		t.Fatal("lost observed goal after first hop")
	}
	choice := Action{ID: "other", Type: "tap", Text: "Other"}
	goal := Action{ID: "goal", Type: "tap", Text: "Open"}
	target.analysis.Actions = []Action{choice, goal}
	if got, ok := m.reachedReplayWork(Config{}, target, loop, choice); !ok || got.ID != goal.ID {
		t.Fatal("known child route did not take its fresh goal before another new local choice")
	}
	loop.actionAttemptNumber++
	if check() != childDispatchNone {
		t.Fatal("adopted goal across failed attempt")
	}
	if _, ok := m.reachedReplayWork(Config{}, target, loop, choice); ok {
		t.Fatal("stale child plan displaced new local work")
	}
}

func TestDisplacedUnresolvedEntryRecordsActualDispatch(t *testing.T) {
	const pkg = "example"
	// Two passive children identify the row visually but cannot establish
	// which child owns the row's tap. The separate labelled button is clean.
	const raw = `<hierarchy><node package="example" class="android.widget.LinearLayout" bounds="[0,0][300,600]" visible-to-user="true">
<node package="example" class="android.view.View" bounds="[0,0][300,100]" clickable="true" visible-to-user="true">
<node package="example" class="android.widget.TextView" text="Alpha" bounds="[0,0][120,40]" visible-to-user="true"/>
<node package="example" class="android.widget.TextView" text="Item" bounds="[0,40][120,80]" visible-to-user="true"/>
</node><node package="example" class="android.widget.Button" text="Inspect" bounds="[0,100][200,160]" clickable="true" visible-to-user="true"/>
</node></hierarchy>`
	device := &fakeDevice{foreground: pkg, hierarchy: raw}
	m := New(device, device, device)
	ctx := context.Background()
	activity, _ := device.ForegroundActivity(ctx)
	a, err := Analyze(raw, pkg, Rules{})
	if err != nil || len(a.Actions) != 2 {
		t.Fatalf("expected two visible taps, got %+v, %v", a.Actions, err)
	}
	var entry, work Action
	for _, item := range a.Actions {
		if risk, _ := actionPolicyRisk(item, nil); risk == "unknown" {
			entry = item
		} else {
			work = item
		}
	}
	if entry.familyShape == "" || work.Text != "Inspect" {
		t.Fatalf("missing unresolved list entry or clean work: %+v %+v", entry, work)
	}
	cfg := Config{Package: pkg, RequestID: "paired"}
	a.Fingerprint = scopedFingerprint(a.Fingerprint, activity)
	node := &graphNode{semantic: "list", activity: activity, analysis: a, tried: map[string]bool{}, actionAttempts: map[string]int{}}
	loop := &runLoop{pending: -1}
	// Find a reproducible seed which actually picks the entry without
	// return evidence. Keep the same seed and same UI for the comparison.
	for ; cfg.Seed < 32; cfg.Seed++ {
		ordinary := m.chooseActionLocked(cfg, node, a, activity, loop)
		m.releaseSemanticAction(activity, node.semantic, ordinary.action)
		if ordinary.action.ID == entry.ID {
			break
		}
	}
	if cfg.Seed == 32 {
		t.Fatal("entry was never selected in the control run")
	}
	family := familyVisit{source: node.semantic, destination: "detail", exactControl: exactEntryKey(entry), key: [2]string{activity, entry.familyShape}, escapeBack: 1}
	m.navigationYield.noteLocalLanding(&family, 0)
	m.navigationYield.noteImmediateChildReturn(&family, 0)
	m.navigationYield.noteImmediateChildReturn(&family, 0)
	family.exactControl = "second previously sampled item"
	m.navigationYield.noteImmediateChildReturn(&family, 0)
	choice := m.chooseActionLocked(cfg, node, a, activity, loop)
	if choice.signal != loopNext || choice.action.ID != work.ID {
		t.Fatalf("returned entry won with clean local alternative: %+v", choice)
	}
	m.mu.Lock()
	m.executeChosen(ctx, cfg, loop, node, a, activity, choice.action)
	steps, receipts := m.Steps(), m.receipts.All()
	if len(steps) != 1 || steps[0].Action.ID != work.ID || steps[0].FamilyReturnChoice == nil ||
		steps[0].FamilyReturnChoice.DisplacedActionID != entry.ID || len(receipts) != 1 ||
		receipts[0].Status != execution.ReceiptExecuted || receipts[0].PolicyRisk != "clean" || receipts[0].StepID != steps[0].StepID {
		t.Fatalf("missing verified executed displacement: %+v %+v", steps, receipts)
	}
}
