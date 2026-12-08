package exploration

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Only a content-addressed JPEG in a dedicated MediaStore album can be supplied.
var pickerDigest = regexp.MustCompile("^[a-f0-9]{64}$")

func fixtureNames(sha string) (string, string) {
	return "NovaFixture-" + sha[:16], "nova-" + sha[:16] + ".jpg"
}

func (m *Manager) fixtureVerified(ctx context.Context, sha string) bool {
	if !pickerDigest.MatchString(sha) {
		return false
	}
	album, name := fixtureNames(sha)
	path := "/sdcard/Pictures/" + album + "/" + name
	check, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	hash, err := m.executor.Run(check, "sha256sum", path)
	if err != nil || strings.TrimSpace(hash) != sha+"  "+path {
		return false
	}
	// Query across volumes. Two identically named albums or a second image
	// disqualify anonymous thumbnails, even when only one tile is visible.
	out, err := m.executor.Run(check, "content", "query", "--uri", "content://media/external/file",
		"--projection", "_display_name:relative_path", "--where",
		"bucket_display_name='"+album+"' AND media_type IN (1,3)")
	return err == nil && strings.TrimSpace(out) == "Row: 0 _display_name="+name+", relative_path=Pictures/"+album+"/"
}

type pickerLabel struct {
	text, description string
	bounds            Bounds
	actionable        bool
}

func pickerLabels(document, foreground string) []pickerLabel {
	var tree specialDocument
	if xml.Unmarshal([]byte(document), &tree) != nil {
		return nil
	}
	var labels []pickerLabel
	var visit func(specialNode, bool)
	visit = func(node specialNode, actionable bool) {
		if node.Package != foreground || node.Visible == "false" || node.Enabled == "false" {
			return
		}
		actionable = actionable || node.Clickable == "true"
		if bounds, ok := parseBounds(firstNonEmpty(node.VisibleBounds, node.Bounds)); ok && (node.Text != "" || node.Description != "") {
			labels = append(labels, pickerLabel{node.Text, node.Description, bounds, actionable})
		}
		for _, child := range node.Children {
			visit(child, actionable)
		}
	}
	for _, root := range tree.inputRoots() {
		visit(root, false)
	}
	return labels
}

// Do not synthesize labels from descendants. For Compose the label rectangle
// lies inside a clickable ancestor and is more precise than its list container.
func uniquePickerLabel(labels []pickerLabel, match func(pickerLabel) bool) (pickerLabel, bool) {
	var result pickerLabel
	count := 0
	for _, label := range labels {
		if match(label) {
			result = label
			count++
		}
	}
	return result, count == 1
}

func pickerNamed(names ...string) func(pickerLabel) bool {
	return func(label pickerLabel) bool {
		for _, name := range names {
			if strings.EqualFold(label.text, name) || strings.EqualFold(label.description, name) {
				return true
			}
		}
		return false
	}
}

func fixturePhoto(selected bool) func(pickerLabel) bool {
	return func(label pickerLabel) bool {
		desc := strings.ToLower(label.description)
		if selected {
			return strings.HasPrefix(desc, "所选照片拍摄于 ") || strings.HasPrefix(desc, "selected photo taken on ") || strings.HasPrefix(desc, "selected photo taken at ")
		}
		return strings.HasPrefix(desc, "照片拍摄于 ") || strings.HasPrefix(desc, "photo taken on ") || strings.HasPrefix(desc, "photo taken at ")
	}
}

func pickerSelectionCount(label pickerLabel) bool {
	desc := strings.ToLower(label.description)
	return strings.HasPrefix(desc, "已选择 ") || strings.Contains(desc, " selected")
}

// Each phase is the last action actually issued. Confirmation requires both the
// selected fixture tile and the system's explicit total of exactly one selection.
func fixturePickerAction(labels []pickerLabel, sha, previous string) (Action, string, bool) {
	album, _ := fixtureNames(sha)
	var match func(pickerLabel) bool
	var phase string
	title, albumTitle := uniquePickerLabel(labels, pickerNamed(album))
	_, countOne := uniquePickerLabel(labels, pickerNamed("已选择 1 个照片或视频", "1 photo or video selected", "1 item selected", "1 selected"))
	if previous != "select" {
		for _, label := range labels {
			if pickerSelectionCount(label) {
				return Action{}, "", false
			}
		}
	}
	switch previous {
	case "":
		phase, match = "collections", pickerNamed("Collections", "Albums", "合集", "相册")
	case "collections", "device":
		if albumTitle {
			phase, match = "album", pickerNamed(album)
		} else if previous == "collections" {
			phase, match = "device", pickerNamed("On this device", "From this device", "来自此设备", "此设备上的照片")
		}
	case "album":
		if albumTitle && !title.actionable {
			phase, match = "select", fixturePhoto(false)
		}
	case "select":
		_, selected := uniquePickerLabel(labels, fixturePhoto(true))
		if albumTitle && !title.actionable && selected && countOne {
			phase, match = "confirm", pickerNamed("Done", "Add", "完成", "添加")
		}
	}
	if match == nil {
		return Action{}, "", false
	}
	node, ok := uniquePickerLabel(labels, match)
	if !ok || !node.actionable {
		return Action{}, "", false
	}
	x, y := node.bounds.Center()
	return Action{ID: "picker-fixture-" + phase, Type: "tap", X: x, Y: y, Bounds: node.bounds,
		SpecialKind: "system_picker", Policy: "fixture", Recovery: true, Description: "picker fixture " + phase}, phase, true
}

func (m *Manager) preparePicker(ctx context.Context, fg, activity, hierarchy, previous string, policy Config) (SpecialEvent, string) {
	back := specialBackAction("system_picker", fg, "")
	back.Description = "dismiss system picker: fixture unavailable or not uniquely identifiable"
	event := SpecialEvent{Kind: "system_picker", Foreground: fg, Outcome: "action", Policy: policyDismiss,
		Reason: "fixture not configured, unavailable, or not uniquely identifiable", Action: &back}
	phase := "dismiss"
	if previous != "dismiss" && previous != "confirm" && m.fixtureVerified(ctx, policy.PickerFixtureSHA256) {
		labels := pickerLabels(hierarchy, fg)
		words := m.pickerWords(ctx, fg)
		for i := range labels {
			labels[i].text = canonicalPickerLabel(labels[i].text, words)
			labels[i].description = canonicalPickerLabel(labels[i].description, words)
		}
		if action, next, ok := fixturePickerAction(labels, policy.PickerFixtureSHA256, previous); ok {
			if len(policy.BlockedRegions)+len(policy.ControlBlacklist) > 0 {
				var excluded pageExclusions
				policy.Package = fg
				if err := excluded.update(policy, activity, hierarchy); err != nil || excluded.blocks(action) {
					event.Reason = "fixture control excluded by session policy"
					back.Description = "dismiss system picker: " + event.Reason
					ok = false
				}
			}
			if ok {
				event.Action, event.Policy, event.Reason = &action, "fixture", "verified fixture "+next
				phase = next
			}
		}
	}
	event.Fingerprint = specialFingerprint("system_picker", fg, actionFingerprint(*event.Action))
	return event, phase
}

func (m *Manager) validatePicker(ctx context.Context, expected SpecialEvent, activity, window, phase string, policy Config) error {
	fg, actualActivity, token, tree, err := m.capture(ctx)
	if err != nil {
		return err
	}
	if fg != expected.Foreground || actualActivity != activity || changedWindowToken(window, token) {
		return errors.New("picker foreground changed")
	}
	actual, _ := m.preparePicker(ctx, fg, activity, tree, phase, policy)
	if actual.Fingerprint != expected.Fingerprint {
		return errors.New("picker fixture control changed")
	}
	return nil
}

// RunHostedPicker supplies the identical action policy to the token-authorized
// Java runner. Only the known system picker may receive an input.
func (m *Manager) RunHostedPicker(ctx context.Context, target, activity, sha, phase string, policy Config) (string, error) {
	if !pickerDigest.MatchString(sha) {
		return "", errors.New("invalid picker fixture digest")
	}
	fg, current, window, tree, err := m.capture(ctx)
	if err != nil {
		return "", err
	}
	if current != activity || fg == target || !isSystemPicker(fg) {
		return "", errors.New("system picker is not foreground")
	}
	policy.PickerFixtureSHA256 = sha
	event, next := m.preparePicker(ctx, fg, activity, tree, phase, policy)
	if err := m.validatePicker(ctx, event, activity, window, phase, policy); err != nil {
		return "", err
	}
	if policy.StopOnScreenOff && m.ScreenOff(ctx) {
		return "", errors.New("screen is off")
	}
	if err := m.executeAction(ctx, activity, *event.Action); err != nil {
		return "", fmt.Errorf("system picker action: %w", err)
	}
	return next, nil
}
