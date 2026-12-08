package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// IncidentTap records point dispatch in device screen coordinates. Legacy
// producers with no Result recorded only successful completion in Time.
// A replay with unobserved inputs invalidates an older point.
type IncidentTap struct {
	Time           time.Time
	FinishedAt     time.Time
	StepID, Result string
	Activity, Type string
	X, Y           int
}

// IncidentSummary keeps observed occurrences separate from why exploration ended.
type IncidentSummary struct {
	NavigationInterruptions []NavigationIncident             `json:"navigationInterruptions,omitempty"`
	DistinctJavaCrashes     *int                             `json:"distinctJavaCrashes,omitempty"`
	CrashCount              int                              `json:"crashCount"`
	ANRCount                int                              `json:"anrCount"`
	NativeCrashCount        int                              `json:"nativeCrashCount"`
	AbnormalExitCount       int                              `json:"abnormalExitCount"`
	Available               bool                             `json:"available"`
	Complete                bool                             `json:"complete"`
	Truncated               bool                             `json:"truncated,omitempty"`
	Sources                 map[string]DiagnosticSourceState `json:"sources,omitempty"`
	Errors                  []string                         `json:"errors,omitempty"`
}

// NavigationIncident records an occurrence on the target timeline. Its point
// identifies a dispatched input without asserting the cause of the incident.
type NavigationIncident struct {
	Kind         string    `json:"kind"`
	At           time.Time `json:"at"`
	StepID       string    `json:"stepId,omitempty"`
	DispatchedAt time.Time `json:"dispatchedAt,omitzero"`
}

func navigationIncidents(item diagnosticIncident) []NavigationIncident {
	if len(item.OccurrenceDetails) > 0 {
		var events []NavigationIncident
		for _, occurrence := range item.OccurrenceDetails {
			events = append(events, navigationIncidents(occurrence)...)
		}
		return events
	}
	if item.Kind != "java_crash" && item.Kind != "native_crash" && item.Kind != "anr" {
		return nil
	}
	at, err := time.Parse(time.RFC3339Nano, item.Time)
	if err != nil {
		return nil
	}
	event := NavigationIncident{Kind: item.Kind, At: at}
	point := item.InFlightTap
	if point == nil {
		point = item.LastTap
	}
	if point != nil && point.StepID != "" {
		event.StepID = point.StepID
		event.DispatchedAt, _ = time.Parse(time.RFC3339Nano, point.DispatchedAt)
	}
	return []NavigationIncident{event}
}

func (s IncidentSummary) HasIncidents() bool {
	return s.CrashCount+s.ANRCount+s.NativeCrashCount+s.AbnormalExitCount > 0
}

type ExplorationIncidentCapture struct {
	EndedAt         time.Time
	Logs            string
	StreamAvailable bool
	Truncated       bool
	Pictures        []IncidentScreenshot
	Taps            []IncidentTap
	Relaunches      []RelaunchWindow
}

// FinalizeExplorationIncidents supplements the live stream with Android's
// retained sources even when the stream could not start or ended early.
func FinalizeExplorationIncidents(directory, pkg string, startedAt time.Time, input ExplorationIncidentCapture, collectDevice bool) (IncidentSummary, []string, error) {
	var capture diagnosticCapture
	if collectDevice {
		ctx, cancel := context.WithTimeout(context.Background(), diagnosticsCollectionTimeout)
		defer cancel()
		capture = (osDiagnosticSource{}).collect(ctx, pkg, startedAt, !input.StreamAvailable)
	}
	if capture.Sources == nil {
		capture.Sources = map[string]DiagnosticSourceState{}
	}
	if input.StreamAvailable || (!capture.LogcatAvailable && input.Logs != "") {
		capture.Logcat, capture.LogcatAvailable = input.Logs, true
		capture.Sources["general_log"] = DiagnosticSourceState{Available: true, Truncated: input.Truncated || !input.StreamAvailable}
	} else if input.Logs != "" {
		// Keep earlier live evidence if the replacement snapshot has rotated.
		capture.IncidentLog += "\n" + input.Logs
	}
	capture.Truncated = capture.Truncated || input.Truncated
	capture.EndedAt = input.EndedAt
	result := analyzeDiagnostics(capture, pkg, startedAt)
	applyRelaunchExitCorrelation(&result, input.Relaunches)
	pictures, taps := incidentPicturesThrough(input.Pictures, input.EndedAt), input.Taps
	mergeLiveIncidents(&result, pictures)
	var actions []timedAction
	for _, t := range taps {
		if t.Time.IsZero() || t.Time.Before(startedAt) {
			continue
		}
		entry := precedingAction{Time: t.Time.UTC().Format(time.RFC3339Nano), Activity: t.Activity, Type: t.Type, Action: t.Type}
		switch t.Type {
		case "tap", "long_press":
			if t.X >= 0 && t.Y >= 0 {
				entry.X, entry.Y = &t.X, &t.Y
			}
		case "unobserved_replay":
			entry.Type = "tap"
		case "pinch", "rotate":
			// Complex actions supersede an earlier tap without a single point.
		default:
			continue
		}
		entry.StepID, entry.CommandResult = t.StepID, t.Result
		if t.Result != "" {
			entry.DispatchedAt = entry.Time
		}
		if !t.FinishedAt.IsZero() {
			entry.FinishedAt = t.FinishedAt.UTC().Format(time.RFC3339Nano)
		}
		actions = append(actions, timedAction{at: t.Time, finishedAt: t.FinishedAt, precedingAction: entry})
	}
	sort.SliceStable(actions, func(i, j int) bool { return actions[i].at.Before(actions[j].at) })
	for _, group := range [][]diagnosticIncident{result.Crashes, result.NativeCrashes, result.ANRs} {
		attachIncidentActions(group, actions)
	}
	summary := IncidentSummary{
		CrashCount: totalIncidentOccurrences(result.Crashes), ANRCount: totalIncidentOccurrences(result.ANRs),
		NativeCrashCount: totalIncidentOccurrences(result.NativeCrashes), AbnormalExitCount: result.AbnormalExits,
		Available: result.LogcatAvailable || result.Sources["crash_buffer"].Available || result.Sources["event_buffer"].Available || result.Sources["exit_info"].Available || len(result.Crashes)+len(result.NativeCrashes)+len(result.ANRs) > 0,
		Complete:  result.Complete, Truncated: result.Truncated, Sources: result.Sources, Errors: result.Errors,
	}
	paths, issues, err := writeSessionIncidents(directory, result, pictures, pkg)
	for _, item := range archiveOccurrences(result) {
		summary.NavigationInterruptions = append(summary.NavigationInterruptions, navigationIncidents(item.diagnosticIncident)...)
	}
	summary.DistinctJavaCrashes = distinctJavaCrashCount(issues, summary.Available)
	return summary, paths, err
}

func incidentPicturesThrough(pictures []IncidentScreenshot, endedAt time.Time) []IncidentScreenshot {
	if endedAt.IsZero() {
		return pictures
	}
	result := make([]IncidentScreenshot, 0, len(pictures))
	for _, pic := range pictures {
		if !pic.IncidentAt.After(endedAt) {
			result = append(result, pic)
		}
	}
	return result
}

// ArchiveExplorationIncidents archives supplied offline evidence.
func ArchiveExplorationIncidents(directory, pkg string, startedAt time.Time, logs string, pictures []IncidentScreenshot, taps []IncidentTap) ([]string, error) {
	_, paths, err := FinalizeExplorationIncidents(directory, pkg, startedAt, ExplorationIncidentCapture{Logs: logs, StreamAvailable: logs != "", Pictures: pictures, Taps: taps}, false)
	return paths, err
}

// ArchiveIncidents returns the files actually published, relative to directory.
func ArchiveIncidents(directory string, result diagnosticResult, pictures []IncidentScreenshot, packageNames ...string) ([]string, error) {
	pkg := ""
	if len(packageNames) > 0 {
		pkg = packageNames[0]
	}
	paths, _, err := writeSessionIncidents(directory, result, pictures, pkg)
	return paths, err
}

func writeSessionIncidents(directory string, result diagnosticResult, pictures []IncidentScreenshot, pkg string) ([]string, []diagnosticIncident, error) {
	if mergeLiveIncidents(&result, pictures) {
		actions, _ := readActionTrail(filepath.Join(directory, "events.jsonl"))
		if len(actions) != 0 {
			for _, group := range [][]diagnosticIncident{result.Crashes, result.NativeCrashes, result.ANRs} {
				attachIncidentActions(group, actions)
			}
		}
	}
	items := archiveOccurrences(result)
	for i := range pictures {
		p := &pictures[i]
		if match := matchArchivePicture(items, *p); match >= 0 {
			items[match].picture = p
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		return archiveTime(items[i].diagnosticIncident).Before(archiveTime(items[j].diagnosticIncident))
	})
	lines := strings.Split(result.ScopedLogcat, "\n")
	var paths []string
	usedDirs := make(map[string]bool)
	var failures []error
	for i := range items {
		item := &items[i]
		item.prepare(lines)
		name := ""
		if p := item.picture; p != nil && !usedDirs[p.ArchiveDir] && (strings.HasPrefix(p.ArchiveDir, "crash_") || strings.HasPrefix(p.ArchiveDir, "anr_")) && filepath.IsLocal(p.ArchiveDir) && filepath.Base(p.ArchiveDir) == p.ArchiveDir {
			name = p.ArchiveDir
		}
		if name == "" {
			name = finalizedIncidentDirectory(directory, item.diagnosticIncident, usedDirs)
		}
		if name == "" {
			var err error
			name, err = reserveIncidentDirectory(directory, item.Kind, archiveTime(item.diagnosticIncident))
			if err != nil {
				failures = append(failures, err)
				continue
			}
		}
		item.EvidenceDirectory = name
		usedDirs[name] = true
		files, err := writeArchivedIncident(directory, name, *item, lines, pkg)
		paths = append(paths, files...)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
		}
	}
	return paths, javaIssues(items), errors.Join(failures...)
}

func javaIssues(items []archivedOccurrence) []diagnosticIncident {
	var issues []diagnosticIncident
	byFingerprint := make(map[string]int)
	for _, occurrence := range items {
		item := occurrence.diagnosticIncident
		if item.Kind != "java_crash" {
			continue
		}
		index, found := byFingerprint[item.Fingerprint]
		if !found || item.FingerprintVersion == "" {
			byFingerprint[item.Fingerprint] = len(issues)
			issues = append(issues, item)
			continue
		}
		first := &issues[index]
		if first.Occurrences == 1 {
			first.OccurrenceDetails = []diagnosticIncident{*first}
		}
		first.OccurrenceDetails = append(first.OccurrenceDetails, item)
		first.Occurrences++
		first.LastSeenAt = item.LastSeenAt
		first.Sources = appendUnique(first.Sources, item.Sources...)
		first.RepeatSummary = fmt.Sprintf("same %s observed %d times", incidentDisplayName(first.Kind), first.Occurrences)
	}
	return issues
}

// A finalization retry may encounter previously archived retrospective events
// with no live directory reference. Identify them from persisted metadata.
func finalizedIncidentDirectory(root string, incident diagnosticIncident, used map[string]bool) string {
	prefix := "crash_"
	if incident.Kind == "anr" {
		prefix = "anr_"
	}
	base := prefix + incidentLocalTime(archiveTime(incident)).Format("20060102_150405")
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		name := entry.Name()
		if used[name] || !entry.IsDir() || (name != base && !strings.HasPrefix(name, base+"_")) {
			continue
		}
		dir := filepath.Join(root, name)
		raw, err := os.ReadFile(filepath.Join(dir, "incident.json"))
		var doc archivedEvidence
		if err == nil && json.Unmarshal(raw, &doc) == nil && doc.Fingerprint == incident.Fingerprint && doc.Kind == incident.Kind && doc.FirstSeenAt == incident.FirstSeenAt && doc.PID == incident.PID && doc.Summary == incident.Summary {
			return name
		}
	}
	return ""
}

// ReadArchivedIncidentSummary recovers observed counts from pre-summary Go
// sessions. With no incident metadata, historical observability is unknown.
func ReadArchivedIncidentSummary(directory string) (*IncidentSummary, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	var summary *IncidentSummary
	issueKeys := make(map[string]bool)
	allJavaStacksKnown := true
	for _, entry := range entries {
		if !entry.IsDir() || !(strings.HasPrefix(entry.Name(), "crash_") || strings.HasPrefix(entry.Name(), "anr_")) {
			continue
		}
		path := filepath.Join(entry.Name(), "incident.json")
		raw, err := root.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var item archivedEvidence
		if err = json.Unmarshal(raw, &item); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		count := max(1, item.Occurrences)
		if summary == nil {
			summary = &IncidentSummary{Available: true}
		}
		summary.NavigationInterruptions = append(summary.NavigationInterruptions, navigationIncidents(item.diagnosticIncident)...)
		switch item.Kind {
		case "anr":
			summary.ANRCount += count
		case "java_crash":
			summary.CrashCount += count
			fp := item.Fingerprint
			if item.FingerprintVersion != javaFingerprintVersion {
				fp = ""
				if item.Log == "crash.log" {
					log, err := root.ReadFile(filepath.Join(entry.Name(), item.Log))
					if err != nil && !errors.Is(err, os.ErrNotExist) {
						return nil, err
					}
					fp = fingerprintArchivedJavaLog(string(log))
				}
				// In a grouped legacy archive only the first stack was kept.
				// Other occurrences cannot be reclassified under the new rule.
				if count > 1 {
					allJavaStacksKnown = false
				}
			}
			if fp == "" {
				allJavaStacksKnown = false
			} else {
				issueKeys[fp] = true
			}
		case "native_crash":
			summary.NativeCrashCount += count
		default:
			return nil, fmt.Errorf("%s: unknown incident kind %q", path, item.Kind)
		}
	}
	if summary != nil && allJavaStacksKnown {
		count := len(issueKeys)
		summary.DistinctJavaCrashes = &count
	}
	return summary, nil
}

type archivedOccurrence struct {
	diagnosticIncident
	picture *IncidentScreenshot
}

// The raw stack key correlates independent evidence sources for one occurrence.
// The issue fingerprint is computed after the most complete stack is available.
func (item *archivedOccurrence) prepare(lines []string) {
	if item.Kind != "java_crash" {
		return
	}
	if len(item.javaStack) == 0 {
		item.javaStack = archivedJavaStack(lines, *item)
	}
	if p := item.picture; p != nil && p.Stack != "" {
		stack := strings.Split(strings.TrimRight(p.Stack, "\n"), "\n")
		if len(stack) > len(item.javaStack) {
			item.javaStack = stack
		}
	}
	item.Occurrences = 1
	if fp := javaIssueFingerprint(item.javaStack); fp != "" {
		item.Fingerprint, item.FingerprintVersion = fp, javaFingerprintVersion
	} else {
		// Rotated or missing stacks cannot establish that two failures match.
		key := fmt.Sprintf("occurrence\n%s\n%d\n%s\n%s", item.Time, item.PID, item.Summary, item.Fingerprint)
		sum := sha256.Sum256([]byte(key))
		item.Fingerprint = fmt.Sprintf("%x", sum[:12])
	}
}

func distinctJavaCrashCount(issues []diagnosticIncident, available bool) *int {
	if !available {
		return nil
	}
	for _, issue := range issues {
		if issue.FingerprintVersion != javaFingerprintVersion {
			return nil
		}
	}
	n := len(issues)
	return &n
}

type archivedEvidence struct {
	diagnosticIncident
	SchemaVersion     string             `json:"schemaVersion"`
	Log               string             `json:"log"`
	Screenshot        IncidentScreenshot `json:"screenshot"`
	Annotation        string             `json:"annotation,omitempty"`
	AnnotationStatus  string             `json:"annotationStatus"`
	FrameOffsetMillis *int64             `json:"frameOffsetMillis,omitempty"`
}

func archiveOccurrences(result diagnosticResult) []archivedOccurrence {
	var items []archivedOccurrence
	for _, group := range [][]diagnosticIncident{result.Crashes, result.NativeCrashes, result.ANRs} {
		for _, incident := range group {
			if len(incident.Members) == 0 {
				items = append(items, archivedOccurrence{diagnosticIncident: incident})
			} else {
				for _, member := range incident.Members {
					items = append(items, archivedOccurrence{diagnosticIncident: member})
				}
			}
		}
	}
	return items
}

// Complete bounded end-of-run diagnostics with target-confirmed live signals
// before computing session counts and attributing actions to each occurrence.
func mergeLiveIncidents(result *diagnosticResult, pictures []IncidentScreenshot) bool {
	if len(pictures) == 0 {
		return false
	}
	items := archiveOccurrences(*result)
	added := false
	for i := range pictures {
		p := &pictures[i]
		if p.IncidentAt.IsZero() {
			continue
		}
		var group *[]diagnosticIncident
		switch p.Kind {
		case "java_crash":
			group = &result.Crashes
		case "native_crash":
			group = &result.NativeCrashes
		case "anr":
			group = &result.ANRs
		default:
			continue
		}
		match := matchArchivePicture(items, *p)
		if match >= 0 {
			items[match].picture = p
			continue
		}
		if match == ambiguousPicture {
			continue
		}
		at := p.IncidentAt.UTC().Format(time.RFC3339Nano)
		summary := p.SourceLine
		if summary == "" {
			summary = "Live target incident signal: " + p.Signal
		}
		member := diagnosticIncident{Kind: p.Kind, PID: p.PID, Time: at, FirstSeenAt: at, LastSeenAt: at, Occurrences: 1,
			Summary: summary, Fingerprint: incidentFingerprint(p.Kind, summary), Sources: []string{"live_logcat"}, parsedTime: p.IncidentAt}
		member.javaStackKey = p.StackKey
		if p.Stack != "" {
			member.javaStack = strings.Split(p.Stack, "\n")
		}
		addLiveOccurrence(group, member)
		added = true
	}
	return added
}

func addLiveOccurrence(group *[]diagnosticIncident, member diagnosticIncident) {
	for i := range *group {
		g := &(*group)[i]
		if g.Fingerprint != member.Fingerprint {
			continue
		}
		if len(g.Members) == 0 {
			g.Members = []diagnosticIncident{*g}
		}
		g.Members = append(g.Members, member)
		sort.SliceStable(g.Members, func(i, j int) bool { return archiveTime(g.Members[i]).Before(archiveTime(g.Members[j])) })
		g.Occurrences++
		first := g.Members[0]
		g.PID, g.Summary = first.PID, first.Summary
		g.FirstSeenAt, g.Time, g.parsedTime = first.FirstSeenAt, first.Time, archiveTime(first)
		g.LastSeenAt = g.Members[len(g.Members)-1].LastSeenAt
		g.Sources = appendUnique(g.Sources, "live_logcat")
		g.RepeatSummary = fmt.Sprintf("same %s observed %d times (%d repeats after first detail)", incidentDisplayName(g.Kind), g.Occurrences, g.Occurrences-1)
		return
	}
	member.Members = []diagnosticIncident{member}
	*group = append(*group, member)
}

func archiveTime(d diagnosticIncident) time.Time {
	for _, stamp := range []string{d.FirstSeenAt, d.Time} {
		if at, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
			return at
		}
	}
	return d.parsedTime
}

// The first and last signals of a single occurrence delimit its observations.
// Refuse ambiguous intervals, mismatched PIDs, and speculative nearest-time
// associations, even when two crashes have the same fingerprint.
const ambiguousPicture = -2

func matchArchivePicture(items []archivedOccurrence, p IncidentScreenshot) int {
	candidate := -1
	best, ambiguous := 0, false
	var stack []string
	if p.Stack != "" {
		stack = strings.Split(strings.TrimRight(p.Stack, "\n"), "\n")
	}
	for i, item := range items {
		if item.picture != nil || item.Kind != p.Kind || (item.PID != p.PID && item.PID != 0 && p.PID != 0) {
			continue
		}
		start := archiveTime(item.diagnosticIncident)
		if start.IsZero() {
			continue
		}
		end := start
		if item.Occurrences <= 1 && item.LastSeenAt != "" {
			if t, err := time.Parse(time.RFC3339Nano, item.LastSeenAt); err == nil {
				end = t
			}
		}
		if p.IncidentAt.Before(start) || p.IncidentAt.After(end) {
			continue
		}
		if (item.PID == 0 || p.PID == 0) && !p.IncidentAt.Equal(start) {
			continue
		}
		quality := 1
		if len(stack) != 0 && len(item.javaStack) != 0 {
			if !compatibleJavaStacks(stack, item.javaStack) {
				continue
			}
			quality += 4
		} else if p.StackKey != "" && item.javaStackKey != "" {
			if p.StackKey != item.javaStackKey {
				continue
			}
			quality += 4
		}
		if p.IncidentAt.Equal(start) {
			quality++
		}
		if p.PID != 0 && item.PID == p.PID {
			quality++
		}
		if quality > best {
			candidate, best, ambiguous = i, quality, false
		} else if quality == best {
			ambiguous = true
		}
	}
	if ambiguous {
		return ambiguousPicture
	}
	return candidate
}

func writeArchivedIncident(directory, name string, item archivedOccurrence, lines []string, pkg string) ([]string, error) {
	dir := filepath.Join(directory, name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	report := "crash"
	if item.Kind == "anr" {
		report = "anr"
	}
	doc := archivedEvidence{diagnosticIncident: item.diagnosticIncident, SchemaVersion: "xtest-incident/v1", Log: report + ".log",
		Screenshot:       IncidentScreenshot{Kind: item.Kind, PID: item.PID, IncidentAt: archiveTime(item.diagnosticIncident), Status: "no_live_capture"},
		AnnotationStatus: "no_captured_image"}
	var paths []string
	add := func(file string, data []byte) error {
		if err := writeAtomic(filepath.Join(dir, file), data, 0644); err != nil {
			return err
		}
		paths = append(paths, filepath.Join(name, file))
		return nil
	}
	var problems []error
	excerpt := archiveExcerpt(lines, item.diagnosticIncident, len(item.javaStack) > 0)
	logContent := formatArchivedLog(filepath.Join(dir, doc.Log), pkg, item, excerpt)
	if err := add(doc.Log, []byte(logContent)); err != nil {
		problems = append(problems, err)
		doc.Log = ""
	}
	if p := item.picture; p != nil {
		doc.Screenshot = *p
		doc.Screenshot.Path = ""
		if p.Status == "captured" {
			if when := archiveTime(item.diagnosticIncident); !when.IsZero() && !p.CapturedAt.IsZero() {
				delta := p.CapturedAt.Sub(when).Milliseconds()
				doc.FrameOffsetMillis = &delta
			}
			raw, err := os.ReadFile(p.Path)
			imageName := report + ".png"
			if err == nil {
				if filepath.Clean(p.Path) == filepath.Join(dir, imageName) {
					paths = append(paths, filepath.Join(name, imageName))
				} else {
					err = add(imageName, raw)
				}
			}
			if err != nil {
				doc.Screenshot.Status, doc.Screenshot.Error = "archive_failed", err.Error()
				problems = append(problems, err)
			} else {
				doc.Screenshot.Path = imageName
				var marked []byte
				var status string
				if item.LastTap == nil && item.InFlightTap != nil {
					status = "in_flight_tap_unconfirmed"
				} else if p.FrameSource == "slow_observation_cache" && tapAfterCapture(item.LastTap, p.CapturedAt) {
					status = "frame_precedes_last_tap"
				} else {
					marked, status, err = projectLastTap(raw, item.LastTap)
				}
				if err == nil && len(marked) != 0 {
					err = add("last_tap.png", marked)
					if err == nil {
						doc.Annotation = "last_tap.png"
					}
				}
				doc.AnnotationStatus = status
				if err != nil {
					doc.AnnotationStatus = "annotation_failed"
					problems = append(problems, err)
				}
			}
		}
	}
	if item.Kind == "anr" {
		for _, file := range archivedANRAttachments(dir) {
			paths = append(paths, filepath.Join(name, file))
		}
	}
	content, err := json.MarshalIndent(doc, "", "  ")
	if err == nil {
		err = add("incident.json", append(content, '\n'))
	}
	problems = append(problems, err)
	return paths, errors.Join(problems...)
}

func tapAfterCapture(tap *precedingAction, at time.Time) bool {
	if tap == nil || at.IsZero() {
		return false
	}
	when, err := time.Parse(time.RFC3339Nano, tap.Time)
	return err == nil && when.After(at)
}

// Rebuild the individual occurrence log from the confirmed stack and scoped excerpt.
func formatArchivedLog(path, pkg string, item archivedOccurrence, excerpt string) string {
	label := "CRASH"
	if item.Kind == "anr" {
		label = "ANR"
	}
	format := func(t time.Time) string { return incidentLocalTime(t).Format("2006-01-02 15:04:05") }
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s (pid %d) (dump time: %s)\n", label, pkg, item.PID, format(archiveTime(item.diagnosticIncident)))
	var build strings.Builder
	if existing, err := os.ReadFile(path); err == nil {
		for _, line := range strings.Split(string(existing), "\n") {
			if strings.HasPrefix(line, "Build Label: ") || strings.HasPrefix(line, "Build Time: ") {
				build.WriteString(line + "\n")
			}
			if strings.HasPrefix(line, "Long Msg:") || strings.HasPrefix(line, "NOT RESPONDING:") {
				break
			}
		}
	}
	if build.Len() == 0 {
		b.WriteString(incidentBuildInfo())
	} else {
		b.WriteString(build.String())
	}
	if len(item.javaStack) != 0 {
		b.WriteString("Long Msg: " + strings.Join(item.javaStack, "\n") + "\n\n")
	}
	if item.Kind == "anr" {
		b.WriteString("NOT RESPONDING: " + pkg + "\n")
	}
	b.WriteString(excerpt)
	return b.String()
}

// Retain only scoped PID lines surrounding this occurrence. The classified
// diagnostic detail remains available for exit-info-only and unknown-PID cases.
func archiveExcerpt(lines []string, incident diagnosticIncident, hasJavaStack bool) string {
	at := archiveTime(incident)
	var body strings.Builder
	seen := map[string]bool{}
	for _, line := range lines {
		// The selected Java stack already appears in Long Msg. A PID/time
		// excerpt alone also includes sibling fatal blocks at the same tick.
		if hasJavaStack {
			if match := liveLogPrefix.FindStringSubmatch(line); len(match) > 0 && match[1] == "AndroidRuntime" {
				continue
			}
		}
		headerPID, t := logcatHeader(line)
		if t.IsZero() || at.IsZero() || t.Sub(at).Abs() > 5*time.Second {
			continue
		}
		anrContext := incident.Kind == "anr" && (incident.anrReportKey != "" && anrRecordKey(line) == incident.anrReportKey || incident.anrProcess != "" && filterPackageMention(line, incident.anrProcess) && !foreignLogSubject(line, incident.anrProcess))
		if line != incident.Summary && !anrContext && (incident.PID <= 0 || diagnosticPID(line, headerPID) != incident.PID) {
			continue
		}
		if !seen[line] {
			seen[line] = true
			body.WriteString(line + "\n")
		}
	}
	if !seen[incident.Summary] && incident.Summary != "" {
		body.WriteString(incident.Summary + "\n")
	}
	return body.String()
}

func projectLastTap(raw []byte, tap *precedingAction) ([]byte, string, error) {
	if tap == nil || tap.X == nil || tap.Y == nil {
		return nil, "no_confirmed_tap", nil
	}
	config, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, "annotation_failed", err
	}
	const maxAnnotationPixels = 20_000_000
	if config.Height <= 0 || config.Width <= 0 || config.Width > maxAnnotationPixels/config.Height {
		return nil, "image_exceeds_annotation_limit", nil
	}
	point := image.Pt(*tap.X, *tap.Y)
	if !point.In(image.Rect(0, 0, config.Width, config.Height)) {
		return nil, "point_outside_image", nil
	}
	source, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "annotation_failed", err
	}
	marked := image.NewRGBA(source.Bounds())
	draw.Draw(marked, marked.Bounds(), source, source.Bounds().Min, draw.Src)
	// A ring leaves the widget visible and the cross identifies the exact pixel.
	radius := max(8, min(marked.Rect.Dx(), marked.Rect.Dy())/65)
	red, white := color.RGBA{R: 255, A: 255}, color.RGBA{R: 255, G: 255, B: 255, A: 255}
	for y := -radius - 1; y <= radius+1; y++ {
		for x := -radius - 1; x <= radius+1; x++ {
			d := x*x + y*y
			switch {
			case d <= radius*radius && d >= (radius-2)*(radius-2), (x == 0 || y == 0) && d <= radius*radius/4:
				marked.SetRGBA(point.X+x, point.Y+y, red)
			case d <= (radius+1)*(radius+1) && d > radius*radius:
				marked.SetRGBA(point.X+x, point.Y+y, white)
			}
		}
	}
	var buf bytes.Buffer
	err = png.Encode(&buf, marked)
	status := "last_tap_projected_on_incident_capture"
	if tap.StateAtIncident == "in_flight" {
		status = "in_flight_tap_projected_on_incident_capture"
	}
	return buf.Bytes(), status, err
}
