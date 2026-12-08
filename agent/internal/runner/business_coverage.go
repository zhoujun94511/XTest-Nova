package runner

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// BusinessScope is supplied by the test scenario. Its activities are reporting
// targets and do not restrict which pages the engine may visit.
type BusinessScope struct {
	BusinessActivities    []string          `json:"businessActivities,omitempty"`
	BusinessPrerequisites map[string]string `json:"businessPrerequisites,omitempty"`
}

var componentClass = regexp.MustCompile(`^[.]?[A-Za-z_$][A-Za-z0-9_$]*(?:[.][A-Za-z_$][A-Za-z0-9_$]*)*$`)

func (s BusinessScope) Validate(pkg string) error {
	if len(s.BusinessActivities) > 500 || len(s.BusinessPrerequisites) > 500 {
		return fmt.Errorf("business coverage is limited to 500 activities")
	}
	targets := make(map[string]bool, len(s.BusinessActivities))
	for _, activity := range s.BusinessActivities {
		owner, class, _ := strings.Cut(activity, "/")
		if owner != pkg || !componentClass.MatchString(class) {
			return fmt.Errorf("businessActivities entries must be components of the target package")
		}
		targets[coverageComponent(pkg, activity)] = true
	}
	seen := map[string]bool{}
	for activity, note := range s.BusinessPrerequisites {
		owner, class, _ := strings.Cut(activity, "/")
		component := coverageComponent(pkg, activity)
		if owner != pkg || !componentClass.MatchString(class) || !targets[component] || seen[component] {
			return fmt.Errorf("businessPrerequisites must name distinct configured business activities")
		}
		if strings.TrimSpace(note) == "" || len(note) > 1024 || strings.ContainsAny(note, "\r\n\x00") {
			return fmt.Errorf("each business prerequisite must be a single line of 1 to 1024 bytes")
		}
		seen[component] = true
	}
	return nil
}

func (s BusinessScope) Coverage(pkg string, observed []string) ActivityCoverage {
	result := BuildActivityCoverage(pkg, observed, s.BusinessActivities, nil)
	result.CoverageBasis = "business-activities"
	if len(s.BusinessPrerequisites) > 0 {
		result.Prerequisites = make(map[string]string, len(s.BusinessPrerequisites))
		for activity, note := range s.BusinessPrerequisites {
			result.Prerequisites[coverageComponent(pkg, activity)] = strings.TrimSpace(note)
		}
	}
	return result
}

// ObservedCoverage keeps a scenario prerequisite separate from the measured
// session outcome. A missed target alone cannot establish why its entry failed.
func (s BusinessScope) ObservedCoverage(pkg string, observed []string, firstSeen map[string]time.Time, stopReason string) ActivityCoverage {
	result := s.Coverage(pkg, observed)
	seen := make(map[string]time.Time, len(firstSeen))
	for activity, at := range firstSeen {
		component := coverageComponent(pkg, activity)
		if previous := seen[component]; !at.IsZero() && (previous.IsZero() || at.Before(previous)) {
			seen[component] = at.UTC()
		}
	}
	result.FirstObservedAt = make(map[string]time.Time, len(result.Covered))
	for _, activity := range result.Covered {
		if at, ok := seen[activity]; ok {
			result.FirstObservedAt[activity] = at
		}
	}
	if len(result.Uncovered) > 0 {
		result.UncoveredAtStopReason = stopReason
	}
	return result
}
