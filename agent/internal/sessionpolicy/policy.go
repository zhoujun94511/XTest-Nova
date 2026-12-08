// Package sessionpolicy defines page-scoped policies shared by both explorers.
package sessionpolicy

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

var androidPackage = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(?:\.[A-Za-z][A-Za-z0-9_]*)+$`)
var component = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+/[.A-Za-z_$][.A-Za-z0-9_$]*$`)
var rectangle = regexp.MustCompile(`^\[(-?[0-9]+),(-?[0-9]+)\]\[(-?[0-9]+),(-?[0-9]+)\]$`)
var displaySizeLine = regexp.MustCompile(`^(Override|Physical) size:\s*(\d+)x(\d+)$`)

// ValidPackage reports whether name is a valid Android application package name.
func ValidPackage(name string) bool {
	return androidPackage.MatchString(name)
}

// ParseDisplaySize parses the output of `wm size`, preferring the last
// "Override size" entry when present and falling back to "Physical size".
func ParseDisplaySize(output string) (width, height int, ok bool) {
	var physW, physH int
	var hasPhys bool
	var overW, overH int
	var hasOver bool
	for _, line := range strings.Split(output, "\n") {
		match := displaySizeLine.FindStringSubmatch(strings.TrimSpace(line))
		if len(match) != 4 {
			continue
		}
		w, wErr := strconv.Atoi(match[2])
		h, hErr := strconv.Atoi(match[3])
		if wErr != nil || hErr != nil || w < 1 || h < 1 {
			continue
		}
		if match[1] == "Override" {
			overW, overH, hasOver = w, h, true
		} else {
			physW, physH, hasPhys = w, h, true
		}
	}
	if hasOver {
		return overW, overH, true
	}
	if hasPhys {
		return physW, physH, true
	}
	return 0, 0, false
}

// ParseBounds parses an Android UiAutomator bounds string ("[l,t][r,b]") and
// reports whether the parsed rectangle has positive width and height.
func ParseBounds(value string) (left, top, right, bottom int, ok bool) {
	match := rectangle.FindStringSubmatch(strings.TrimSpace(value))
	if len(match) != 5 {
		return 0, 0, 0, 0, false
	}
	var values [4]int
	for i := range values {
		parsed, err := strconv.Atoi(match[i+1])
		if err != nil {
			return 0, 0, 0, 0, false
		}
		values[i] = parsed
	}
	if values[2] <= values[0] || values[3] <= values[1] {
		return 0, 0, 0, 0, false
	}
	return values[0], values[1], values[2], values[3], true
}

type ControlRegion struct {
	Activity  string `json:"activity"`
	Attribute string `json:"attribute"`
	Value     string `json:"value"`
}

func Canonical(name string) string {
	pkg, class, ok := strings.Cut(name, "/")
	if ok && strings.HasPrefix(class, ".") {
		return pkg + "/" + pkg + class
	}
	return name
}

func Validate(pkg string, handoffs []string, regions []ControlRegion) error {
	if len(handoffs) > 32 || len(regions) > 64 {
		return errors.New("too many handoff components or blocked regions")
	}
	for _, name := range handoffs {
		if !component.MatchString(name) || strings.HasPrefix(name, pkg+"/") {
			return errors.New("handoff component must identify an external package/activity")
		}
	}
	for _, rule := range regions {
		if !component.MatchString(rule.Activity) || !strings.HasPrefix(rule.Activity, pkg+"/") || strings.TrimSpace(rule.Value) == "" || len(rule.Value) > 1024 || strings.ContainsRune(rule.Value, 0) {
			return errors.New("invalid page-scoped control rule")
		}
		switch rule.Attribute {
		case "resource-id", "content-desc", "text":
		case "bounds":
			if !rectangle.MatchString(rule.Value) {
				return errors.New("invalid control bounds")
			}
		default:
			return errors.New("unsupported blocked control attribute")
		}
	}
	return nil
}

func Handoff(configured []string, actual string) bool {
	for _, name := range configured {
		if Canonical(name) == Canonical(actual) {
			return true
		}
	}
	return false
}
