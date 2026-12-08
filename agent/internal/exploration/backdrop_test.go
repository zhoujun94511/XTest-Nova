package exploration

import (
	"context"
	"strings"
	"testing"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func TestBackdropUsesExposedPoint(t *testing.T) {
	const backdrop = `<node package="sample" class="Surface" resource-id="sample:id/surface" clickable="true" long-clickable="true" bounds="[0,120][1000,1920]"/>`
	const panel = `<node package="sample" class="Panel" bounds="[0,420][1000,1920]"><node package="sample" class="Button" text="Option" clickable="true" bounds="[450,900][900,1200]"/></node>`
	const parent = `<hierarchy><node package="sample" class="Container" bounds="[0,120][1000,1920]">`
	analyze := func(xml string) Analysis {
		t.Helper()
		a, err := Analyze(parent+xml+"</node></hierarchy>", "sample", Rules{})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	original := analyze(backdrop)
	withPanel := analyze(backdrop + panel)
	reversed := analyze(panel + backdrop)
	if withPanel.Fingerprint != reversed.Fingerprint || withPanel.SemanticFingerprint != reversed.SemanticFingerprint {
		t.Fatal("sibling order changed the page identity")
	}
	for _, tc := range []struct {
		name string
		xml  string
		x, y int
	}{
		{"panel", backdrop + panel, 500, 270},
		{"reversed", panel + backdrop, 500, 270},
		{"hidden", backdrop + strings.Replace(panel, `class="Panel"`, `class="Panel" visible-to-user="false"`, 1), 500, 1020},
		{"disjoint", backdrop + strings.Replace(panel, "[0,420][1000,1920]", "[0,120][300,1920]", 1), 500, 1020},
		{"second panel", backdrop + panel + `<node clickable="true" text="Other" bounds="[0,120][1000,220]"/>`, 0, 0},
		{"covered", backdrop + strings.Replace(panel, "[0,420][1000,1920]", "[0,120][1000,1920]", 1), 0, 0},
		{"ambiguous", backdrop + strings.Replace(backdrop, "sample:id/surface", "sample:id/other", 1), 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := analyze(tc.xml)
			count := 0
			for _, action := range a.Actions {
				if action.ResourceID != "sample:id/surface" {
					continue
				}
				count++
				if action.X != tc.x || action.Y != tc.y || action.Bounds != (Bounds{0, 120, 1000, 1920}) {
					t.Fatalf("unexpected action geometry: %+v", action)
				}
				for _, prior := range original.Actions {
					if action.Type == prior.Type && action.ID != prior.ID {
						t.Fatalf("moving the tap changed action identity: %s => %s", prior.ID, action.ID)
					}
				}
			}
			if tc.x == 0 {
				if count != 0 || a.FilteredReasons["occluded_control"] == 0 {
					t.Fatalf("covered background retained: %+v", a)
				}
			} else if count != 2 {
				t.Fatalf("wanted both tap and long press, got %d", count)
			}
		})
	}
}

func TestBackdropDispatchUsesVerifiedPoint(t *testing.T) {
	const raw = `<hierarchy><node package="example" class="Container" bounds="[0,100][400,900]">
	<node package="example" class="Surface" resource-id="example:id/background_button" clickable="true" bounds="[0,100][400,900]"/>
	<node package="example" class="Panel" clickable="true" text="Detail" bounds="[0,300][400,900]"/>
	</node></hierarchy>`
	for _, mode := range []string{freshnessFast, freshnessStrict} {
		for _, changed := range []bool{false, true} {
			fresh := raw
			if changed {
				fresh = strings.Replace(raw, `class="Surface"`, `class="Surface" enabled="false"`, 1)
			}
			before, err := Analyze(raw, "example", Rules{})
			if err != nil {
				t.Fatal(err)
			}
			action := before.Actions[0]
			device := &fakeDevice{foreground: "example", hierarchy: fresh}
			manager := New(device, device, device)
			ctx := context.Background()
			activity, _ := device.ForegroundActivity(ctx)
			before.Fingerprint = scopedFingerprint(before.Fingerprint, activity)
			node := &graphNode{semantic: "scene", analysis: before, activity: activity, tried: map[string]bool{}, actionAttempts: map[string]int{}}
			manager.mu.Lock()
			manager.executeChosen(ctx, Config{Package: "example", FreshnessMode: mode, RequestID: "backdrop"}, &runLoop{}, node, before, activity, action)
			rs := manager.receipts.All()
			if len(rs) != 1 || rs[0].ActionFingerprint != actionFingerprint(action) {
				t.Fatalf("%s changed=%v receipts=%v", mode, changed, rs)
			}
			if changed {
				if len(device.commands) != 0 || rs[0].Status != execution.ReceiptRejected {
					t.Fatalf("%s dispatched changed backdrop: %v %+v", mode, device.commands, rs)
				}
				continue
			}
			if len(device.commands) != 1 || strings.Join(device.commands[0], " ") != "input tap 200 200" ||
				rs[0].Status != execution.ReceiptExecuted || len(manager.steps) != 1 || actionFingerprint(manager.steps[0].Action) != rs[0].ActionFingerprint {
				t.Fatalf("%s commands=%v steps=%v receipts=%v", mode, device.commands, manager.steps, rs)
			}
		}
	}
}
