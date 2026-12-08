package runner

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/sessionpolicy"
)

func rotateLegacyLog(path string) error {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || info.Size() < maxLegacyLogBytes {
		return err
	}
	backup := path + ".1"
	if err = os.Remove(backup); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.Rename(path, backup)
}

type eventRecord struct {
	KnownFrontier         *bool  `json:"knownFrontier"`
	KnownFrontierScene    string `json:"knownFrontierScene"`
	KnownFrontierAction   string `json:"knownFrontierAction"`
	FrontierVerified      bool   `json:"frontierVerified"`
	NavigationVersion     int    `json:"navigationVersion"`
	SemanticScene         string `json:"semanticScene"`
	FromActivity          string `json:"fromActivity"`
	FromSemantic          string `json:"fromSemantic"`
	ToSemantic            string `json:"toSemantic"`
	First                 bool   `json:"first"`
	Back                  bool   `json:"back"`
	KnownPathReplay       *bool  `json:"knownPathReplay"`
	WindowRecoveryVersion int    `json:"windowRecoveryVersion"`
	ElapsedMillis         *int64 `json:"elapsedMillis"`
	State                 string `json:"state"`
	RequestID             string `json:"requestId"`
	Package               string `json:"package"`
	Activity              string `json:"activity"`
	Events                int64  `json:"events"`
	Scene                 string `json:"scene"`
	From                  string `json:"from"`
	Action                string `json:"action"`
	Gesture               string `json:"gesture"`
	PointID               string `json:"pointId"`
	X                     *int   `json:"x"`
	Y                     *int   `json:"y"`
	To                    string `json:"to"`
	Node                  string `json:"node"`
	Outcome               string `json:"outcome"`
	SpecialKind           string `json:"specialKind"`
	RecoveryMillis        int64  `json:"recoveryMillis"`
	Recovered             bool   `json:"recovered"`
	Reason                string `json:"reason"`
	Time                  int64  `json:"time"`
}

type liveState struct {
	FirstObservedAt map[string]time.Time
	Events          int64
	LastEventAt     *time.Time
	CurrentActivity string
	CurrentScene    string
	LastAction      string
	ExternalPackage string
}

// EventTiming measures the Java execution loop from its own session records.
// The outer process lifetime also includes startup and teardown.
type EventTiming struct {
	RequestID     string `json:"requestId"`
	Package       string `json:"package"`
	StartedMillis int64  `json:"startedMillis"`
	EndedMillis   int64  `json:"endedMillis"`
	StopReason    string `json:"stopReason"`
}

func parseEventLog(path string) (eventRecord, []string, ExplorationMetrics, liveState, error) {
	return parseRunEventLog(path, "", "", nil)
}

// ReadArchivedWindowRecovery recovers counters recorded by older Runners whose
// manifests only summarized requests. Events without such evidence stay unknown.
func ReadArchivedWindowRecovery(dir, packageName, requestID string) (execution.WindowRecoveryMetrics, error) {
	metrics, _, err := ReadArchivedExplorationMetrics(dir, packageName, requestID)
	return metrics.WindowRecoveryMetrics, err
}

func ReadArchivedExplorationMetrics(dir, packageName, requestID string) (ExplorationMetrics, string, error) {
	return ReadArchivedExplorationMetricsSince(dir, packageName, requestID, nil)
}

func ReadArchivedExplorationMetricsSince(dir, packageName, requestID string, start *time.Time) (ExplorationMetrics, string, error) {
	summary, _, metrics, _, err := parseRunEventLog(filepath.Join(dir, "events.jsonl"), packageName, requestID, start)
	return metrics, summary.State, err
}

var terminalEventStates = []string{
	"target_foreground_unavailable", "permission_controls_unavailable", "target_window_unavailable",
	"completed", "stopped", "low_battery", "screen_off", "target_case_failed", "graph_exhausted",
	"exploration_stalled", "hierarchy_fallback_exhausted", "ui_automation_disconnected", "onboarding_exhausted",
	"special_handling_failed", "special_unhandled", "policy_required", "external_package",
}

func parseRunEventLog(path, packageName, requestID string, start *time.Time) (eventRecord, []string, ExplorationMetrics, liveState, error) {
	file, err := os.Open(path)
	if err != nil {
		return eventRecord{}, nil, ExplorationMetrics{}, liveState{}, err
	}
	defer func() { _ = file.Close() }()
	activities := map[string]bool{}
	scenes := map[string]bool{}
	edges := map[string]bool{}
	var summary eventRecord
	var started eventRecord
	var timingAmbiguous bool
	var metrics ExplorationMetrics
	var navigation execution.NavigationTracker
	var progress execution.ProgressTracker
	if start != nil {
		progress.Start = *start
	}
	var semanticEdges map[[2]string]bool
	semanticStates := map[string]bool{}
	var relaunches runnerRelaunchYield
	var continuity continuityTracker
	line := 0
	var live liveState
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		line++
		var event eventRecord
		if json.Unmarshal(scanner.Bytes(), &event) != nil {
			timingAmbiguous = true
			continuity.invalid = true
			navigation.Break()
			progress.Truncate("malformed_event_record")
			continue
		}
		if (packageName != "" && event.Package != "" && event.Package != packageName) ||
			(requestID != "" && event.RequestID != "" && event.RequestID != requestID) {
			return eventRecord{}, nil, ExplorationMetrics{}, liveState{}, errors.New("event log belongs to a different runner session")
		}
		if event.Activity != "" {
			activities[event.Activity] = true
			live.CurrentActivity = event.Activity
			if slash := strings.IndexByte(event.Activity, '/'); slash > 0 {
				if strings.HasPrefix(event.Activity, event.Package+"/") {
					live.ExternalPackage = ""
				} else {
					live.ExternalPackage = event.Activity[:slash]
				}
			}
		}
		if event.Time > 0 {
			value := time.UnixMilli(event.Time).UTC()
			live.LastEventAt = &value
			if event.Activity != "" {
				if live.FirstObservedAt == nil {
					live.FirstObservedAt = make(map[string]time.Time)
				}
				if previous := live.FirstObservedAt[event.Activity]; previous.IsZero() || value.Before(previous) {
					live.FirstObservedAt[event.Activity] = value
				}
			}
		}
		if event.WindowRecoveryVersion >= 1 && metrics.WindowRecoveryMetrics == (execution.WindowRecoveryMetrics{}) {
			metrics.WindowRecoveryMetrics = execution.MeasuredWindowRecovery()
		}
		if event.NavigationVersion >= 1 && semanticEdges == nil {
			semanticEdges = make(map[[2]string]bool)
		}
		relaunches.observe(event, len(semanticStates), len(semanticEdges))
		continuity.observe(event, line)
		switch event.State {
		case "started":
			if started.State != "" || summary.State != "" {
				timingAmbiguous = true
			}
			started = event
		case "navigation_sample":
			if event.Time <= 0 {
				progress.Truncate("missing_navigation_time")
			} else if event.FromSemantic == "" || event.ToSemantic == "" {
				progress.Truncate("missing_semantic_endpoint")
			} else {
				progress.BeginStep("observed_navigation_actions")
				progress.Observe(time.UnixMilli(event.Time), event.FromSemantic, event.ToSemantic, event.FromActivity)
			}
			if event.FromSemantic == "" || event.ToSemantic == "" {
				navigation.Break()
				continue
			}
			if event.First {
				navigation.Break()
			}
			navigation.Observe(execution.NavigationSample{From: event.From, To: event.To, FromActivity: event.FromActivity, ToActivity: event.Activity,
				FromSemantic: event.FromSemantic, ToSemantic: event.ToSemantic, ActionID: event.Action, Back: event.Back, KnownPathReplay: event.KnownPathReplay})
			if semanticEdges == nil {
				semanticEdges = make(map[[2]string]bool)
			}
			if event.FromSemantic != event.ToSemantic {
				semanticEdges[[2]string{event.FromSemantic, event.ToSemantic}] = true
			}
			semanticStates[event.FromSemantic] = true
			semanticStates[event.ToSemantic] = true
		case "relaunch_completed":
			navigation.Break()
			metrics.RecordCompletedRelaunch()
		case "target_window_missing":
			navigation.Break()
			metrics.RecordMissingWindow()
		case "action_failed":
			navigation.Break()
		case "target_window_recovered":
			if event.ElapsedMillis != nil && *event.ElapsedMillis >= 0 {
				metrics.RecordWindowRecovery(*event.ElapsedMillis)
			}
		case "scene":
			progress.SetInitialPage(event.Activity, event.SemanticScene)
			if event.SemanticScene != "" {
				semanticStates[event.SemanticScene] = true
			}
			if event.Scene != "" {
				scenes[event.Scene] = true
				live.CurrentScene = event.Scene
			}
		case "scene_transition":
			if event.From != "" && event.Action != "" && event.To != "" {
				edges[event.From+"|"+event.Action+"|"+event.To] = true
			}
		case "node_tap":
			metrics.Taps++
			live.Events++
			live.LastAction = "tap|" + event.Node
		case "node_long_click":
			metrics.LongClicks++
			live.Events++
			live.LastAction = "long|" + event.Node
		case "node_scroll":
			metrics.Scrolls++
			metrics.ScrollAttempts++
			live.Events++
			live.LastAction = "scroll|" + event.Node
		case "scroll_progress":
			metrics.ScrollProgress++
		case "scroll_stall":
			metrics.ScrollStalls++
		case "node_input":
			metrics.Inputs++
			live.Events++
			live.LastAction = "input|" + event.Node
		case "dfs_backtrack":
			metrics.Backtracks++
			live.Events++
			live.LastAction = "back"
		case "graph_path":
			metrics.KnownPathReplays++
		case "hierarchy_fallback":
			metrics.HierarchyFallback++
		case "fallback_action":
			metrics.FallbackActions++
			live.Events++
			live.LastAction = "fallback"
		case "coordinate_action":
			metrics.CoordinateActions++
			live.LastAction = "coordinate"
		case "coordinate_action_result":
			metrics.CoordinateResults++
			if event.Outcome == "target" {
				metrics.CoordinateTarget++
			} else if event.Outcome == "external" {
				metrics.CoordinateExternal++
			} else if event.Outcome == "special" {
				metrics.CoordinateSpecial++
			} else if event.Outcome == "unobserved" {
				metrics.CoordinateUnobserved++
			}
		case "coordinate_zone_blocked":
			metrics.CoordinateZoneBlocks++
		case "render_fallback_downgraded":
			metrics.RenderFallbackDowngrades++
		case "coordinate_fallback_suppressed":
			metrics.CoordinateFallbackSuppressed++
		case "generation_pingpong_blocked":
			metrics.GenerationPingPongBlocks++
		case "generation_pingpong_wait":
			metrics.GenerationPingPongWaits++
		case "exploration_cycle_refreshed":
			metrics.GenerationSoftRefreshes++
		case "render_context_quarantine":
			metrics.RenderContextQuarantines++
		case "relaunch_requested":
			navigation.Break()
			metrics.RelaunchRequests++
		case "onboarding_exhaustion_guard":
			metrics.OnboardingExhaustions++
		case "coordinate_action_recovery":
			if event.Recovered {
				metrics.CoordinateRecoveries++
				metrics.CoordinateRecoveryMillis += event.RecoveryMillis
				if event.RecoveryMillis > metrics.CoordinateRecoveryMaxMillis {
					metrics.CoordinateRecoveryMaxMillis = event.RecoveryMillis
				}
			}
		case "cycle_detected":
			metrics.CycleDetections++
		case "edge_blocked":
			metrics.BlockedEdges++
		case "unstable_snapshot":
			metrics.UnstableSnapshots++
		default:
			if !slices.Contains(terminalEventStates, event.State) {
				continue
			}
			// SpecialHandler can emit a diagnostic with a terminal state's name
			// before recovering. Main's terminal record carries the run versions.
			if continuity.started && event.State == "special_unhandled" && event.Activity != "" && event.NavigationVersion == 0 {
				continue
			}
			relaunches.requestedAt, relaunches.deadline = 0, 0
			metrics.Continuity = continuity.finish(event, line)
			if summary.State != "" {
				timingAmbiguous = true
			}
			summary = event
		}
	}
	metrics.States = len(scenes)
	if !timingAmbiguous && started.Time > 0 && summary.Time >= started.Time &&
		started.RequestID != "" && started.RequestID == summary.RequestID && started.Package != "" && started.Package == summary.Package {
		metrics.EventTiming = &EventTiming{RequestID: started.RequestID, Package: started.Package, StartedMillis: started.Time, EndedMillis: summary.Time, StopReason: summary.State}
	}
	if summary.Time > 0 {
		metrics.Progress = progress.Series(time.UnixMilli(summary.Time))
	}
	if semanticEdges != nil {
		if relaunches.started {
			metrics.RelaunchYield = &relaunches.total
		}
		metrics.Navigation = navigation.Summary()
		count := len(semanticEdges)
		metrics.ObservedSemanticTransitions = &count
	}
	metrics.Edges = len(edges)
	values := make([]string, 0, len(activities))
	for activity := range activities {
		values = append(values, activity)
	}
	sort.Strings(values)
	return summary, values, metrics, live, scanner.Err()
}

func writeExplorationSummary(path, packageName string, metrics ExplorationMetrics) error {
	value := struct {
		SchemaVersion string             `json:"schemaVersion"`
		Package       string             `json:"package"`
		Metrics       ExplorationMetrics `json:"metrics"`
	}{"xtest-monkey-graph/v1", packageName, metrics}
	content, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(content, '\n'), 0o644)
}

func (m *Manager) captureScreenshot(directory, name string) (string, error) {
	if m.screenshot == nil {
		return "", errors.New("screenshot source unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), finalScreenshotTimeout)
	defer cancel()
	data, err := m.screenshot.Screenshot(ctx)
	if err != nil {
		return "", err
	}
	if len(data) < 8 || string(data[1:4]) != "PNG" {
		return "", errors.New("screenshot is not PNG")
	}
	path := filepath.Join(directory, name)
	return path, writeAtomic(path, data, 0o644)
}

type ActivitySource interface {
	Activities(context.Context, string) ([]string, error)
}

// ActivityMetadataSource is an optional extension of ActivitySource. The
// metadata is read from PackageManager so coverage reports can distinguish
// declared components from those that were actually reached without using
// package-specific rules.
type ActivityMetadataSource interface {
	ActivityMetadata(context.Context, string) ([]ActivityMetadata, error)
}

type ActivityMetadata struct {
	Name       string `json:"name"`
	Exported   bool   `json:"exported"`
	Enabled    bool   `json:"enabled"`
	Permission string `json:"permission,omitempty"`
}

type ActivityClassification struct {
	Declared  []string `json:"declared,omitempty"`
	Exported  []string `json:"exported,omitempty"`
	Reachable []string `json:"reachable,omitempty"`
	Library   []string `json:"library,omitempty"`
	Review    []string `json:"review,omitempty"`
	System    []string `json:"system,omitempty"`
}

type ActivityCoverage struct {
	SchemaVersion         string                  `json:"schemaVersion"`
	Package               string                  `json:"package"`
	Observed              int                     `json:"observed"`
	Activities            []string                `json:"activities"`
	ExternalObserved      []string                `json:"externalObserved,omitempty"`
	CoverageBasis         string                  `json:"coverageBasis"`
	Declared              int                     `json:"declared,omitempty"`
	Covered               []string                `json:"covered,omitempty"`
	Uncovered             []string                `json:"uncovered,omitempty"`
	UnexpectedObserved    []string                `json:"unexpectedObserved,omitempty"`
	CoveragePercent       *float64                `json:"coveragePercent,omitempty"`
	Prerequisites         map[string]string       `json:"prerequisites,omitempty"`
	FirstObservedAt       map[string]time.Time    `json:"firstObservedAt,omitempty"`
	UncoveredAtStopReason string                  `json:"uncoveredAtStopReason,omitempty"`
	Classification        *ActivityClassification `json:"classification,omitempty"`
}

// BuildActivityCoverage uses identical denominator and component normalization
// for Java and Go. Explicit subsets take precedence over device discovery.
func BuildActivityCoverage(packageName string, activities, expected []string, source ActivitySource) ActivityCoverage {
	targetActivities, externalActivities := make([]string, 0, len(activities)), make([]string, 0)
	for _, activity := range activities {
		if strings.HasPrefix(activity, packageName+"/") {
			targetActivities = append(targetActivities, coverageComponent(packageName, activity))
		} else if activity != "" {
			externalActivities = append(externalActivities, activity)
		}
	}
	targetActivities = mergeKnownActivities(targetActivities, nil)
	externalActivities = mergeKnownActivities(externalActivities, nil)
	declared := expected
	basis := "requested-subset"
	if len(expected) == 0 {
		basis = "android-package-manager"
		var discoveryErr error
		if source != nil {
			ctx, cancel := context.WithTimeout(context.Background(), coverageDiscoveryTimeout)
			declared, discoveryErr = source.Activities(ctx, packageName)
			cancel()
		}
		if discoveryErr != nil || len(declared) == 0 {
			declared = parseDeclaredActivities(packageName, packageDump(packageName))
			declared = mergeKnownActivities(declared, targetActivities)
			basis = "package-resolver-plus-observed-lower-bound"
		}
	}
	canonical := make([]string, 0, len(declared))
	for _, activity := range declared {
		canonical = append(canonical, coverageComponent(packageName, activity))
	}
	declared = mergeKnownActivities(canonical, nil)
	observedSet := make(map[string]struct{}, len(targetActivities))
	for _, activity := range targetActivities {
		observedSet[activity] = struct{}{}
	}
	covered, uncovered := make([]string, 0), make([]string, 0)
	for _, activity := range declared {
		if _, ok := observedSet[activity]; ok {
			covered = append(covered, activity)
		} else {
			uncovered = append(uncovered, activity)
		}
	}
	var percent *float64
	var coverageValue float64
	if len(declared) > 0 {
		coverageValue = float64(len(covered)) * 100 / float64(len(declared))
		percent = &coverageValue
	}
	unexpected := make([]string, 0)
	declaredSet := make(map[string]struct{}, len(declared))
	for _, activity := range declared {
		declaredSet[activity] = struct{}{}
	}
	for _, activity := range targetActivities {
		if _, ok := declaredSet[activity]; !ok {
			unexpected = append(unexpected, activity)
		}
	}
	result := ActivityCoverage{SchemaVersion: "xtest-monkey-coverage/v4", Package: packageName, Observed: len(targetActivities),
		Activities: targetActivities, ExternalObserved: externalActivities, CoverageBasis: basis, Declared: len(declared),
		Covered: covered, Uncovered: uncovered, UnexpectedObserved: unexpected, CoveragePercent: percent}
	if metadataSource, ok := source.(ActivityMetadataSource); ok {
		if metadata, err := metadataSource.ActivityMetadata(context.Background(), packageName); err == nil {
			classification := classifyActivityCoverage(packageName, metadata, targetActivities, externalActivities)
			result.Classification = &classification
		}
	}
	return result
}

func classifyActivityCoverage(packageName string, metadata []ActivityMetadata, reachable, external []string) ActivityClassification {
	result := ActivityClassification{}
	reachableSet := make(map[string]struct{}, len(reachable))
	for _, name := range reachable {
		reachableSet[coverageComponent(packageName, name)] = struct{}{}
	}
	for _, item := range metadata {
		name := coverageComponent(packageName, item.Name)
		result.Declared = append(result.Declared, name)
		if item.Exported {
			result.Exported = append(result.Exported, name)
		}
		if strings.Contains(strings.ToLower(name), "review") || strings.Contains(strings.ToLower(name), "preview") || strings.Contains(strings.ToLower(name), "debug") || strings.Contains(strings.ToLower(name), "sample") || strings.Contains(strings.ToLower(name), "demo") {
			result.Review = append(result.Review, name)
		}
		className := name
		if _, value, found := strings.Cut(name, "/"); found {
			className = value
		}
		if isLibraryClass(className) {
			result.Library = append(result.Library, name)
		}
		if isSystemClass(className) {
			result.System = append(result.System, name)
		}
		if _, ok := reachableSet[name]; ok {
			result.Reachable = append(result.Reachable, name)
		}
	}
	for _, name := range external {
		if isSystemActivity(name) {
			result.System = append(result.System, name)
		}
	}
	for _, values := range [][]string{result.Declared, result.Exported, result.Reachable, result.Library, result.Review, result.System} {
		sort.Strings(values)
	}
	return result
}

func isLibraryClass(name string) bool {
	name = strings.TrimPrefix(name, ".")
	for _, prefix := range []string{"androidx.", "com.google.", "com.android.", "com.facebook.", "com.sensorsdata.", "com.adjust.", "com.firebase.", "io.", "kotlin."} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func isSystemActivity(name string) bool {
	owner, _, found := strings.Cut(name, "/")
	if !found {
		return false
	}
	return owner == "android" || strings.HasPrefix(owner, "com.android.") || strings.HasPrefix(owner, "com.google.android.") || strings.HasPrefix(owner, "com.hihonor.") || strings.HasPrefix(owner, "com.samsung.") || strings.HasPrefix(owner, "com.xiaomi.")
}

func isSystemClass(name string) bool {
	name = strings.TrimPrefix(name, ".")
	return strings.HasPrefix(name, "android.") || strings.HasPrefix(name, "com.android.") || strings.HasPrefix(name, "com.google.android.") || strings.HasPrefix(name, "com.hihonor.") || strings.HasPrefix(name, "com.samsung.") || strings.HasPrefix(name, "com.xiaomi.")
}

func coverageComponent(pkg, name string) string {
	name = strings.TrimSpace(name)
	if component, found := strings.CutPrefix(name, pkg+"/"); found {
		name = component
	}
	if strings.Contains(name, "/") {
		return name
	}
	return normalizeActivity(pkg, name)
}

func writeCoverage(path, packageName string, activities []string, source ActivitySource) error {
	return BuildActivityCoverage(packageName, activities, nil, source).Write(path)
}

func (value ActivityCoverage) Write(path string) error {
	content, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err = writeAtomic(path, append(content, '\n'), 0o644); err != nil {
		return err
	}
	textPath := strings.TrimSuffix(path, filepath.Ext(path)) + ".txt"
	lines := []string{fmt.Sprintf("package=%s", value.Package), fmt.Sprintf("observed=%d", value.Observed)}
	lines = append(lines, "coverageBasis="+value.CoverageBasis)
	if value.CoveragePercent != nil {
		lines = append(lines, fmt.Sprintf("covered=%d/%d", len(value.Covered), value.Declared), fmt.Sprintf("coverage=%.6f%%", *value.CoveragePercent))
		for _, activity := range value.Covered {
			if at, ok := value.FirstObservedAt[activity]; ok {
				lines = append(lines, "firstObservedAt="+activity+" "+at.Format(time.RFC3339Nano))
			}
		}
		if value.UncoveredAtStopReason != "" {
			lines = append(lines, "uncoveredAtStopReason="+value.UncoveredAtStopReason)
		}
		for _, activity := range value.Uncovered {
			lines = append(lines, "uncovered="+activity)
			if note := value.Prerequisites[activity]; note != "" {
				lines = append(lines, "prerequisite="+activity+" "+note)
			}
		}
	}
	for _, activity := range value.ExternalObserved {
		lines = append(lines, "externalObserved="+activity)
	}
	if value.Classification != nil {
		lines = append(lines,
			fmt.Sprintf("classification.declared=%d", len(value.Classification.Declared)),
			fmt.Sprintf("classification.exported=%d", len(value.Classification.Exported)),
			fmt.Sprintf("classification.reachable=%d", len(value.Classification.Reachable)),
			fmt.Sprintf("classification.library=%d", len(value.Classification.Library)),
			fmt.Sprintf("classification.review=%d", len(value.Classification.Review)),
			fmt.Sprintf("classification.system=%d", len(value.Classification.System)))
	}
	lines = append(lines, value.Activities...)
	return writeAtomic(textPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func normalizeActivity(packageName, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if strings.HasPrefix(name, ".") {
		return packageName + "/" + name
	}
	if !strings.Contains(name, ".") {
		name = packageName + "." + name
	}
	if strings.HasPrefix(name, packageName+".") {
		return packageName + "/." + strings.TrimPrefix(name, packageName+".")
	}
	return packageName + "/" + name
}

func mergeKnownActivities(resolved, observed []string) []string {
	seen := make(map[string]struct{}, len(resolved)+len(observed))
	for _, values := range [][]string{resolved, observed} {
		for _, activity := range values {
			if strings.TrimSpace(activity) != "" {
				seen[activity] = struct{}{}
			}
		}
	}
	result := make([]string, 0, len(seen))
	for activity := range seen {
		result = append(result, activity)
	}
	sort.Strings(result)
	return result
}

func packageDump(packageName string) string {
	ctx, cancel := context.WithTimeout(context.Background(), coverageFallbackTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, "dumpsys", "package", packageName).Output()
	if err != nil {
		return ""
	}
	return string(output)
}

func parseDeclaredActivities(packageName, dump string) []string {
	if !sessionpolicy.ValidPackage(packageName) || dump == "" {
		return nil
	}
	pattern := regexp.MustCompile(regexp.QuoteMeta(packageName) + `/[A-Za-z0-9_.$]+`)
	seen := map[string]struct{}{}
	for _, activity := range pattern.FindAllString(dump, -1) {
		seen[activity] = struct{}{}
	}
	values := make([]string, 0, len(seen))
	for activity := range seen {
		values = append(values, activity)
	}
	sort.Strings(values)
	return values
}

func writeManifest(path string, config RunConfig, state State) error {
	if path == "" {
		return nil
	}
	hashes := map[string]string{}
	paths := append([]string{state.LogPath, state.CoveragePath, state.GraphPath, state.LogcatPath,
		state.CrashPath, state.ANRPath, state.NativeCrashPath, state.DiagnosticsPath,
		state.ExitInfoPath,
		filepath.Join(state.ArtifactDir, "activity_coverage.txt")}, state.Screenshots...)
	if state.BusinessCoverage != nil {
		paths = append(paths, filepath.Join(state.ArtifactDir, "business_coverage.json"), filepath.Join(state.ArtifactDir, "business_coverage.txt"))
	}
	for _, artifactPath := range paths {
		if artifactPath == "" {
			continue
		}
		data, err := os.ReadFile(artifactPath)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(data)
		name, err := filepath.Rel(state.ArtifactDir, artifactPath)
		if err == nil {
			hashes[filepath.ToSlash(name)] = strings.ToUpper(hex.EncodeToString(sum[:]))
		}
	}
	state.Identity.OwnerToken = ""
	value := struct {
		SchemaVersion string            `json:"schemaVersion"`
		Config        RunConfig         `json:"config"`
		State         State             `json:"state"`
		SHA256        map[string]string `json:"sha256,omitempty"`
	}{"xtest-monkey-run/v1", config, state, hashes}
	content, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(content, '\n'), 0o644)
}

func writeAtomic(path string, content []byte, mode os.FileMode) error {
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, content, mode); err != nil {
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}
