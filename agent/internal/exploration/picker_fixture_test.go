package exploration

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

const fixtureTestSHA = "929fd2791305de9e87fac21749ec2356b09eea0be1c16b4aff3d6f2fc78ca184"
const fixtureTestPackage = "com.google.android.photopicker"

type fixtureTestDevice struct {
	fakeDevice
	sum, rows       string
	launcher        string
	pickerResources string
}

func (d *fixtureTestDevice) Run(ctx context.Context, name string, args ...string) (string, error) {
	switch name {
	case "sh":
		return d.pickerResources, nil
	case "sha256sum":
		return d.sum + "  " + args[0], nil
	case "content":
		return d.rows, nil
	case "cmd":
		if len(args) >= 2 && args[0] == "package" && args[1] == "resolve-activity" {
			d.fakeDevice.Run(ctx, name, args...)
			return d.launcher, nil
		}
		return d.fakeDevice.Run(ctx, name, args...)
	default:
		return d.fakeDevice.Run(ctx, name, args...)
	}
}

func TestLocalizedSystemPickerUsesInstalledResourceFormats(t *testing.T) {
	album, name := fixtureNames(fixtureTestSHA)
	dev := &fixtureTestDevice{sum: fixtureTestSHA, rows: "Row: 0 _display_name=" + name + ", relative_path=Pictures/" + album + "/",
		pickerResources: "albums_nav_button_label\tAlben\ndevice\tAuf diesem Gerät\nphoto\tFoto\nitem_content_desc\tAm %2$s aufgenommenes %1$s\nselected_item_content_desc\tAusgewähltes %1$s vom %2$s\nselection_size_description\t%1$s Elemente ausgewählt\ndone_button_label\tFertig"}
	m := New(dev, dev, dev)
	label := func(text, desc string) string { return pickerTestNode(text, desc, true, "") }
	title := pickerTestNode(album, "", false, "")
	item := label("", "Am Montag aufgenommenes Foto")
	selected := label("", "Ausgewähltes Foto vom Montag")
	for _, tc := range []struct{ from, ui, want string }{
		{"", label("Alben", ""), "collections"},
		{"collections", label("Auf diesem Gerät", ""), "device"},
		{"device", label(album, ""), "album"},
		{"album", title + item, "select"},
		{"album", title + item + label("", "2 Elemente ausgewählt"), "dismiss"},
		{"album", title + item + item, "dismiss"},
		{"select", title + selected + label("", "١ Elemente ausgewählt") + label("Fertig", ""), "confirm"},
		{"select", title + selected + label("", "11 Elemente ausgewählt") + label("Fertig", ""), "dismiss"},
		{"select", title + selected + label("Fertig", ""), "dismiss"},
	} {
		_, next := m.preparePicker(context.Background(), fixtureTestPackage, ".Picker", "<hierarchy>"+tc.ui+"</hierarchy>", tc.from, Config{PickerFixtureSHA256: fixtureTestSHA})
		if next != tc.want {
			t.Fatalf("%s with %s: got %s, want %s", tc.from, tc.ui, next, tc.want)
		}
	}
}

func pickerTestNode(text, description string, clickable bool, child string) string {
	return fmt.Sprintf("<node package=%q text=%q content-desc=%q clickable=%q bounds=\"[10,10][90,90]\">%s</node>",
		fixtureTestPackage, text, description, fmt.Sprint(clickable), child)
}

func TestPickerFixtureRequiresIsolatedVerifiedAlbumBeforeSelectingOrConfirming(t *testing.T) {
	album, name := fixtureNames(fixtureTestSHA)
	dev := &fixtureTestDevice{sum: fixtureTestSHA, rows: "Row: 0 _display_name=" + name + ", relative_path=Pictures/" + album + "/"}
	m := New(dev, dev, dev)
	label := func(text, desc string) string {
		return pickerTestNode("", "", true, pickerTestNode(text, desc, false, ""))
	}
	title := pickerTestNode(album, "", false, "")
	tile := label("", "照片拍摄于 2026年11月25日 18:37")
	selected := label("", "所选照片拍摄于 2026年11月25日 18:37")
	one := label("1", "已选择 1 个照片或视频")
	for _, tc := range []struct{ previous, ui, want string }{
		{"", tile + label("", "合集"), "collections"},
		{"collections", label("来自此设备", ""), "device"},
		{"device", label(album, ""), "album"},
		{"album", title + tile, "select"},
		{"select", title + selected + one + label("完成", ""), "confirm"},
		// Recent, duplicate tiles, a clickable album card masquerading as the
		// header, other selections, and confirm outside the verified album.
		{"", tile, "dismiss"},
		{"album", title + tile + tile, "dismiss"},
		{"album", label(album, "") + tile, "dismiss"},
		{"album", title + tile + one, "dismiss"},
		{"select", title + selected + label("2", "已选择 2 个照片或视频") + label("完成", ""), "dismiss"},
		{"select", selected + one + label("完成", ""), "dismiss"},
	} {
		event, next := m.preparePicker(context.Background(), fixtureTestPackage, fixtureTestPackage+"/.Picker", "<hierarchy>"+tc.ui+"</hierarchy>", tc.previous, Config{PickerFixtureSHA256: fixtureTestSHA})
		if next != tc.want || (next == "dismiss") != (event.Action.Type == "back") {
			t.Fatalf("phase %q got %q action %+v want %q", tc.previous, next, event.Action, tc.want)
		}
	}
	originalRows := dev.rows
	for _, bad := range []struct{ hash, rows string }{
		{fixtureTestSHA, originalRows + "\nRow: 1 _display_name=another.jpg"},
		{strings.Repeat("0", 64), originalRows},
	} {
		dev.sum, dev.rows = bad.hash, bad.rows
		if m.fixtureVerified(context.Background(), fixtureTestSHA) {
			t.Fatal("mismatched or ambiguous media allowed")
		}
	}
}

func TestExcludedPickerControlDismissesInsteadOfRetryingStaleInput(t *testing.T) {
	album, name := fixtureNames(fixtureTestSHA)
	dev := &fixtureTestDevice{sum: fixtureTestSHA, rows: "Row: 0 _display_name=" + name + ", relative_path=Pictures/" + album + "/"}
	dev.foreground = fixtureTestPackage
	dev.hierarchy = "<hierarchy>" + pickerTestNode("", "合集", true, "") + "</hierarchy>"
	m := New(dev, dev, dev)
	activity, _ := dev.ForegroundActivity(context.Background())
	config := Config{Package: "com.example", PickerFixtureSHA256: fixtureTestSHA, ControlBlacklist: []string{"合集"}}
	event, next := m.preparePicker(context.Background(), fixtureTestPackage, activity, dev.hierarchy, "", config)
	if next != "dismiss" || event.Action.Type != "back" || event.Reason != "fixture control excluded by session policy" {
		t.Fatalf("excluded picker control produced %+v", event)
	}
	if err := m.validatePicker(context.Background(), event, activity, "", "", config); err != nil {
		t.Fatalf("unchanged excluded control resulted in stale input: %v", err)
	}
}

func TestPickerUnavailableUnwindsSourceWithoutForceStop(t *testing.T) {
	dev := &fixtureTestDevice{launcher: "priority=0 match=0x108000\ncom.example/.SplashActivity\n"}
	m := New(dev, dev, dev)
	loop := &runLoop{pickerExitActivity: "com.example/.Capture"}
	config := Config{Package: "com.example"}
	for i := 0; i < 2; i++ {
		cold, err := m.restartExhaustedTarget(context.Background(), config, loop, loop.pickerExitActivity)
		if err != nil || cold {
			t.Fatalf("attempt %d cold=%v err=%v", i, cold, err)
		}
	}
	if len(dev.commands) != 3 || strings.Join(dev.commands[0], " ") != "input keyevent BACK" ||
		!strings.Contains(strings.Join(dev.commands[1], " "), "resolve-activity") ||
		!strings.Contains(strings.Join(dev.commands[2], " "), "--activity-clear-top") ||
		!strings.Contains(strings.Join(dev.commands[2], " "), "-n com.example/.SplashActivity") {
		t.Fatalf("unexpected picker recovery: %v", dev.commands)
	}
	dev.launcher = "different.package/.SplashActivity"
	if err := m.reopenTargetLauncher(context.Background(), "com.example"); err == nil || len(dev.commands) != 4 {
		t.Fatalf("accepted foreign launcher: %v %v", dev.commands, err)
	}
}
