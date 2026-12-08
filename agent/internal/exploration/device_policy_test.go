package exploration

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/sessionpolicy"
)

func TestExclusionsFollowPageAndGuardCoordinateInput(t *testing.T) {
	cfg := Config{Package: "example.target", BlockedRegions: []sessionpolicy.ControlRegion{{Activity: "example.target/.Main", Attribute: "text", Value: "Share"}}}
	xml := `<hierarchy><node package="example.target" text="Share" bounds="[20,10][40,50]"/></hierarchy>`
	var page pageExclusions
	if err := page.update(cfg, "example.target/example.target.Main", xml); err != nil {
		t.Fatal(err)
	}
	for _, a := range []Action{{Type: "tap", X: 21, Y: 11}, {Type: "long_press", X: 39, Y: 49}, {Type: "swipe", X: 0, Y: 12, EndX: 100, EndY: 12}} {
		if !page.blocks(a) {
			t.Fatalf("allowed protected gesture %+v", a)
		}
	}
	if page.blocks(Action{Type: "tap", X: 40, Y: 49}) {
		t.Fatal("right edge is outside bounds")
	}
	if err := page.update(cfg, "example.target/.Other", xml); err != nil || page.blocks(Action{Type: "tap", X: 21, Y: 11}) {
		t.Fatal("page-specific rule leaked across activities", err)
	}
}

func TestHandoffHasOneBudgetUntilTargetReturns(t *testing.T) {
	m := new(Manager)
	loop := new(runLoop)
	cfg := Config{Package: "example.target", HandoffActivities: []string{"example.partner/.Picker", "example.partner/.More"}}
	if !m.holdHandoff(cfg, loop, "example.partner/example.partner.Picker", "example.partner") {
		t.Fatal("canonical handoff missed")
	}
	loop.handoffUntil = time.Now().Add(-time.Second)
	if m.holdHandoff(cfg, loop, "example.partner/.More", "example.partner") {
		t.Fatal("switching external components reset the budget")
	}
	m.holdHandoff(cfg, loop, "example.target/.Main", cfg.Package)
	if !m.holdHandoff(cfg, loop, "example.partner/.Picker", "example.partner") || m.state.HandoffCount != 2 {
		t.Fatal("a new handoff was not recorded")
	}
}

type powerChangesDuringCapture struct {
	fakeDevice
	off    atomic.Bool
	probes atomic.Int32
}

func (d *powerChangesDuringCapture) Hierarchy(ctx context.Context) (string, error) {
	d.off.Store(true)
	return d.fakeDevice.Hierarchy(ctx)
}

func (d *powerChangesDuringCapture) Run(ctx context.Context, name string, args ...string) (string, error) {
	if name == "dumpsys" && strings.Join(args, " ") == "power" {
		d.probes.Add(1)
		if d.off.Load() {
			return "mWakefulness=Asleep", nil
		}
		return "mWakefulness=Awake", nil
	}
	return d.fakeDevice.Run(ctx, name, args...)
}

func TestScreenOffDuringCaptureStopsBeforeInjection(t *testing.T) {
	d := &powerChangesDuringCapture{fakeDevice: fakeDevice{foreground: "com.example", hierarchy: pageA}}
	m := New(d, d, d)
	_, err := m.Start(Config{RequestID: "power-transition", Package: "com.example", Execute: true, StopOnScreenOff: true, IntervalMillis: 100})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-m.done:
	case <-time.After(4 * time.Second):
		t.Fatal("session failed to stop")
	}
	if s := m.State(); s.StopReason != "screen_off" || s.Steps != 0 || d.probes.Load() < 2 || len(d.commands) != 0 {
		t.Fatalf("state=%+v probes=%d commands=%v", s, d.probes.Load(), d.commands)
	}
}

func TestScreenOffStopsOnlyOnPositiveEvidence(t *testing.T) {
	device := &commandExecutor{}
	m := &Manager{executor: device}
	for _, item := range []struct {
		power string
		off   bool
	}{{"mWakefulness=Asleep", true}, {"mWakefulness=Dozing", true}, {"mWakefulness=Awake", false}, {"", false}} {
		device.output = item.power
		if got := m.ScreenOff(context.Background()); got != item.off {
			t.Errorf("%q off=%t", item.power, got)
		}
	}
}

func TestControlPickerSeparatesRepeatedRowIDs(t *testing.T) {
	const pkg = "example.target"
	for _, test := range []struct {
		name, first, second, attribute string
		offered                        int
	}{
		{"row descriptions", "content-desc='Open first'", "content-desc='Open second'", "content-desc", 2},
		{"row text", "text='First'", "text='Second'", "text", 2},
		{"same labels", "text='Open'", "text='Open'", "bounds", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			document := "<hierarchy><node package='example.target' resource-id='row' " + test.first + " bounds='[10,10][90,40]'/><node package='example.target' resource-id='row' " + test.second + " bounds='[10,50][90,80]'/></hierarchy>"
			device := &fakeDevice{foreground: pkg, hierarchy: document}
			m := New(device, device, device)
			choices, err := m.ControlChoices(context.Background(), pkg)
			if err != nil || len(choices) != test.offered {
				t.Fatalf("choices=%v err=%v", choices, err)
			}
			if choices[0].Attribute != test.attribute || choices[0].Value == choices[1].Value {
				t.Fatal(choices)
			}
			cfg := Config{Package: pkg, BlockedRegions: []sessionpolicy.ControlRegion{choices[0].ControlRegion}}
			var page pageExclusions
			if err := page.update(cfg, choices[0].Activity, document); err != nil {
				t.Fatal(err)
			}
			if !page.blocks(Action{Type: "tap", X: 20, Y: 20}) || page.blocks(Action{Type: "tap", X: 20, Y: 60}) {
				t.Fatal("selection leaked across repeated row IDs")
			}
		})
	}
}
