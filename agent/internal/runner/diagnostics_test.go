package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func epochLine(timestamp time.Time, uid, pid int, priority, tag, message string) string {
	_ = uid // retained at call sites to document the emitting Android UID
	return fmt.Sprintf("%.3f %d %d %s %s: %s", float64(timestamp.UnixNano())/float64(time.Second), pid, pid+7, priority, tag, message)
}

func TestStoppedSessionAttributesLaterCollectedEventsByOccurrenceTime(t *testing.T) {
	start := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	end := start.Add(time.Second)
	late := end.Add(time.Millisecond)
	const pkg = "example.target"
	logs := strings.Join([]string{
		epochLine(end, 0, 23, "I", "am_anr", "[0,123,"+pkg+",within session]"),
		epochLine(late, 0, 23, "I", "am_crash", "[0,222,"+pkg+",after end]"),
	}, "\n")
	exit := func(at time.Time, pid int) string {
		return fmt.Sprintf("timestamp=%s pid=%d realUid=10001 packageUid=10001 reason=5 (APP CRASH(NATIVE)) subreason=0 (UNKNOWN) status=11\nprocess=%s", at.Format("2006-01-02 15:04:05.000"), pid, pkg)
	}
	capture := diagnosticCapture{EndedAt: end, Logcat: logs, IncidentLog: logs, ExitTimezone: "+0000", ExitInfo: exit(end, 123) + "\n" + exit(late, 222)}
	result := analyzeDiagnostics(capture, pkg, start)
	if len(result.Crashes) != 0 || len(result.ANRs) != 1 || len(result.NativeCrashes) != 1 || len(result.ExitRecords) != 1 || strings.Contains(result.ScopedLogcat, "after end") {
		t.Fatalf("out-of-window incident or dropped in-window event: %+v", result)
	}
	pictures := []IncidentScreenshot{{Kind: "anr", Signal: "am_anr", IncidentAt: end, CapturedAt: late}, {Kind: "java_crash", Signal: "am_crash", IncidentAt: late}}
	shots := incidentPicturesThrough(pictures, end)
	if len(shots) != 1 || shots[0].Kind != "anr" {
		t.Fatalf("picture cutoff used capture time: %+v", shots)
	}
	root := t.TempDir()
	summary, _, err := FinalizeExplorationIncidents(root, pkg, start, ExplorationIncidentCapture{EndedAt: end, Logs: logs, StreamAvailable: true, Pictures: pictures}, false)
	if err != nil || summary.ANRCount != 1 || summary.CrashCount != 0 {
		t.Fatalf("Go archive summary=%+v err=%v", summary, err)
	}
	crashes, err := filepath.Glob(filepath.Join(root, "crash_*"))
	if err != nil || len(crashes) != 0 {
		t.Fatalf("out-of-window archive=%v err=%v", crashes, err)
	}
}

func TestLiveIncidentWriterUsesSameEndAsSessionReport(t *testing.T) {
	const pkg = "example.target"
	writer := newScopedLogWriter(pkg, nil)
	writer.incidents = newLiveIncidentCapture(pkg, time.Now().Add(-time.Minute), "", nil, nil)
	stream := &IncidentLog{writer: writer}
	end := stream.EndSession()
	for _, at := range []time.Time{end.Add(-time.Second), end.Add(time.Second)} {
		_, err := writer.Write([]byte(epochLine(at, 0, 23, "I", "am_crash", "[0,222,"+pkg+",fault]") + "\n"))
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := stream.Screenshots(); len(got) != 1 || got[0].IncidentAt.After(end) || !stream.EndSession().Equal(end) {
		t.Fatalf("live archive crossed %s: %+v", end, got)
	}
}

func TestAnalyzeDiagnosticsScopesCrashANRAndNativeCrash(t *testing.T) {
	startedAt := time.Unix(1_789_000_000, 0).UTC()
	packageName := "com.example.app"
	lines := []string{
		epochLine(startedAt.Add(-time.Minute), 10001, 111, "E", "AndroidRuntime", "Process: "+packageName+", PID: 111"),
		epochLine(startedAt.Add(time.Second), 10002, 222, "E", "AndroidRuntime", "FATAL EXCEPTION: main"),
		epochLine(startedAt.Add(1100*time.Millisecond), 10002, 222, "E", "AndroidRuntime", "Process: "+packageName+", PID: 222"),
		epochLine(startedAt.Add(1200*time.Millisecond), 1000, 900, "I", "am_crash", "[0,222,"+packageName+",java.lang.IllegalStateException]"),
		epochLine(startedAt.Add(2*time.Second), 1000, 900, "I", "am_anr", "[0,333,"+packageName+",Input dispatching timed out]"),
		epochLine(startedAt.Add(3*time.Second), 10003, 444, "F", "libc", "Fatal signal 11 (SIGSEGV)"),
		epochLine(startedAt.Add(3100*time.Millisecond), 1000, 777, "F", "DEBUG", "pid: 444, tid: 444, name: worker  >>> "+packageName+" <<<"),
		epochLine(startedAt.Add(4*time.Second), 10004, 555, "E", "AndroidRuntime", "FATAL EXCEPTION: unrelated"),
		epochLine(startedAt.Add(4100*time.Millisecond), 10004, 555, "E", "AndroidRuntime", "Process: com.other.app, PID: 555"),
	}
	capture := diagnosticCapture{Logcat: strings.Join(lines, "\n"), LogcatAvailable: true}
	result := analyzeDiagnostics(capture, packageName, startedAt)
	if len(result.Crashes) != 1 || len(result.ANRs) != 1 || len(result.NativeCrashes) != 1 {
		t.Fatalf("diagnostic counts crash=%d anr=%d native=%d", len(result.Crashes), len(result.ANRs), len(result.NativeCrashes))
	}
	if result.Crashes[0].PID != 222 || result.ANRs[0].PID != 333 || result.NativeCrashes[0].PID != 444 {
		t.Fatalf("incident PIDs were not extracted from epoch/event records: crash=%d anr=%d native=%d", result.Crashes[0].PID, result.ANRs[0].PID, result.NativeCrashes[0].PID)
	}
	if strings.Contains(result.ScopedLogcat, "com.other.app") || strings.Contains(result.ScopedLogcat, "PID: 111") {
		t.Fatalf("scoped logcat retained unrelated or pre-session data:\n%s", result.ScopedLogcat)
	}
	if !strings.Contains(result.ScopedLogcat, "IllegalStateException") || !strings.Contains(result.NativeLog, "Fatal signal 11") {
		t.Fatalf("scoped evidence is incomplete:\n%s\n-- native --\n%s", result.ScopedLogcat, result.NativeLog)
	}
}

func TestAnalyzeDiagnosticsDoesNotDoubleClassifyNativeAMCrashAsJava(t *testing.T) {
	startedAt := time.Unix(1_789_000_000, 0).UTC()
	packageName := "com.example.app"
	nativeLine := epochLine(startedAt.Add(time.Second), 1000, 900, "I", "am_crash",
		"[900,0,"+packageName+",1,Native crash,Segmentation fault,unknown,0]")
	capture := diagnosticCapture{
		LogcatAvailable: true,
		Logcat:          nativeLine,
		IncidentLog:     nativeLine,
		ExitInfo: fmt.Sprintf("timestamp=%s pid=444 realUid=10001 packageUid=10001 reason=5 (APP CRASH(NATIVE)) subreason=0 (UNKNOWN) status=11\nprocess=%s",
			startedAt.Add(1100*time.Millisecond).Format("2006-01-02 15:04:05.000"), packageName),
		ExitTimezone: "+0000",
	}
	result := analyzeDiagnostics(capture, packageName, startedAt)
	if len(result.Crashes) != 0 || len(result.NativeCrashes) != 1 || result.NativeCrashes[0].Occurrences != 1 || result.NativeCrashes[0].PID != 444 {
		t.Fatalf("native am_crash was double classified: java=%#v native=%#v", result.Crashes, result.NativeCrashes)
	}
	if strings.Count(result.NativeLog, "am_crash:") != 1 {
		t.Fatalf("native text retained duplicate cross-source lines: %q", result.NativeLog)
	}
}

func TestAnalyzeDiagnosticsRetainsSeparateCrashesFromSameProcess(t *testing.T) {
	startedAt := time.Unix(1_789_000_000, 0).UTC()
	packageName := "com.example.app"
	capture := diagnosticCapture{LogcatAvailable: true, Logcat: strings.Join([]string{
		epochLine(startedAt.Add(time.Second), 1000, 900, "I", "am_crash", "[0,222,"+packageName+",first]"),
		epochLine(startedAt.Add(1200*time.Millisecond), 1000, 900, "I", "am_crash", "[0,222,"+packageName+",second]"),
	}, "\n")}
	result := analyzeDiagnostics(capture, packageName, startedAt)
	if len(result.Crashes) != 2 {
		t.Fatalf("separate same-process crashes were collapsed: %#v", result.Crashes)
	}
}

func TestAnalyzeDiagnosticsReportsUnavailableCollection(t *testing.T) {
	result := analyzeDiagnostics(diagnosticCapture{Errors: []string{"logcat unavailable"}}, "com.example.app", time.Now())
	if result.LogcatAvailable || len(result.Crashes) != 0 || len(result.ANRs) != 0 || len(result.Errors) != 1 {
		t.Fatalf("unexpected unavailable result: %+v", result)
	}
}

func TestAnalyzeDiagnosticsUsesDedicatedIncidentLogWhenGeneralLogIsTruncated(t *testing.T) {
	startedAt := time.Unix(1_789_000_000, 0).UTC()
	packageName := "com.example.app"
	capture := diagnosticCapture{
		LogcatAvailable: true,
		Truncated:       true,
		Logcat:          epochLine(startedAt.Add(time.Second), 10001, 111, "I", "Example", packageName+" ordinary output"),
		IncidentLog: strings.Join([]string{
			epochLine(startedAt.Add(9*time.Minute), 10002, 222, "E", "AndroidRuntime", "Process: "+packageName+", PID: 222"),
			epochLine(startedAt.Add(9*time.Minute+time.Second), 1000, 900, "I", "am_crash", "[0,222,"+packageName+",java.lang.IllegalStateException]"),
			epochLine(startedAt.Add(9*time.Minute+2*time.Second), 1000, 900, "I", "am_anr", "[0,222,"+packageName+",Input dispatching timed out]"),
		}, "\n"),
	}
	result := analyzeDiagnostics(capture, packageName, startedAt)
	if !result.Truncated || len(result.Crashes) != 1 || len(result.ANRs) != 1 {
		t.Fatalf("dedicated incident log was not classified: %+v", result)
	}
}

func TestAnalyzeDiagnosticsDoesNotClassifyStaleLastANR(t *testing.T) {
	startedAt := time.Unix(1_789_000_000, 0).UTC()
	packageName := "com.example.app"
	capture := diagnosticCapture{
		LogcatAvailable: true,
		LastANR: "ACTIVITY MANAGER LAST ANR\n  ANR time: Sep 11, 2026 10:55:53 AM\n" +
			"  ANR in " + packageName + "\n  Reason: Input dispatching timed out\n",
	}
	result := analyzeDiagnostics(capture, packageName, startedAt)
	if len(result.ANRs) != 0 {
		t.Fatalf("stale lastanr contaminated the current session: %+v", result.ANRs)
	}
	if !strings.Contains(result.Diagnostics, "[lastanr]") || !strings.Contains(result.Diagnostics, packageName) {
		t.Fatalf("lastanr supporting evidence was not preserved: %s", result.Diagnostics)
	}
}

func TestPrecedingActionsStopAtTheIncident(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "events.jsonl")
	crashAt := time.UnixMilli(2_000).UTC()
	body := "" +
		`{"state":"node_tap","activity":"com.example/.List","node":"open","time":1000}` + "\n" +
		`{"state":"node_input","activity":"com.example/.List","node":"query","time":1500}` + "\n" +
		`{"state":"scene","scene":"list","time":1600}` + "\n" +
		`{"state":"node_tap","activity":"com.example/.Detail","node":"after","time":2500}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	incidents := []diagnosticIncident{{Kind: "java_crash", parsedTime: crashAt}}
	attachPrecedingActions(incidents, path)
	actions := incidents[0].PrecedingActions
	if len(actions) != 2 || actions[0].Action != "tap|open" || actions[1].Action != "input|query" || actions[1].Activity != "com.example/.List" {
		t.Fatalf("preceding = %#v", actions)
	}
}

type crashDiagnosticSource struct{}

func lastTapBefore(actions []timedAction, at time.Time) *precedingAction {
	incident := diagnosticIncident{parsedTime: at}
	attachTapEvidence(&incident, actions)
	return incident.LastTap
}

func TestLastTapUsesConfirmedCoordinatesAtIncidentTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	entries := []string{
		`{"state":"node_tap","node":"button","x":0,"y":14,"time":1000}`,
		`{"state":"coordinate_action","gesture":"tap","x":5,"y":17,"time":1100}`,
		`{"state":"action_failed","action":"tap","x":32,"y":44,"time":1150}`,
		`{"state":"coordinate_action","gesture":"swipe","x":7,"y":8,"time":1160}`,
		`{"state":"fallback_action","action":"tap","x":46,"y":48,"time":1170}`,
		`{"state":"coordinate_action","gesture":"tap","x":91,"y":92}`,
		`{"state":"node_long_click","node":"entry","x":24,"y":12,"time":1200}`,
		`{"state":"special_action","gesture":"tap","node":"close","x":2,"y":4,"time":1300}`,
		`{"state":"input_focus_tap","node":"field","x":3,"y":4,"time":1400}`,
		`{"state":"node_tap","node":"legacy-no-coordinates","time":1500}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(entries, "\n")), 0600); err != nil {
		t.Fatal(err)
	}
	actions, err := readActionTrail(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		at   int64
		kind string
		x, y int
	}{{1000, "tap", 0, 14}, {1199, "tap", 5, 17}, {1200, "long_press", 24, 12}, {1300, "tap", 2, 4}, {1400, "tap", 3, 4}} {
		tap := lastTapBefore(actions, time.UnixMilli(tc.at))
		if tap == nil || tap.Type != tc.kind || tap.X == nil || tap.Y == nil || *tap.X != tc.x || *tap.Y != tc.y {
			t.Fatalf("at %d, got %+v", tc.at, tap)
		}
	}
	for _, at := range []time.Time{{}, time.UnixMilli(900), time.UnixMilli(1600)} {
		if tap := lastTapBefore(actions, at); tap != nil {
			t.Fatalf("unexpected coordinate match at %s: %+v", at, tap)
		}
	}
}

func (crashDiagnosticSource) Collect(_ context.Context, packageName string, startedAt time.Time) diagnosticCapture {
	return diagnosticCapture{LogcatAvailable: true, Logcat: strings.Join([]string{
		epochLine(startedAt.Truncate(time.Millisecond), 10002, 222, "E", "AndroidRuntime", "FATAL EXCEPTION: main"),
		epochLine(startedAt.Truncate(time.Millisecond), 10002, 222, "E", "AndroidRuntime", "Process: "+packageName+", PID: 222"),
		epochLine(startedAt.Add(time.Hour), 10002, 333, "I", "am_crash", "[0,333,"+packageName+",after session]"),
	}, "\n")}
}

func TestRunnerPointLifecycleAtIncident(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	events := []string{
		`{"state":"node_tap","node":"legacy","x":10,"y":20,"time":1000}`,
		`{"state":"point_dispatched","pointId":"a","gesture":"tap","x":0,"y":21,"time":1100}`,
		`{"state":"point_finished","pointId":"a","outcome":"succeeded","time":1200}`,
		`{"state":"input_focus_tap","pointId":"a","node":"field","x":0,"y":21,"time":1201}`,
		`{"state":"point_dispatched","pointId":"b","gesture":"long_press","x":3,"y":24,"time":1300}`,
		`{"state":"point_finished","pointId":"b","outcome":"failed","time":1400}`,
		`{"state":"point_dispatched","pointId":"c","gesture":"tap","x":5,"y":26,"time":1500}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(events, "\n")), 0600); err != nil {
		t.Fatal(err)
	}
	actions, err := readActionTrail(path)
	if err != nil || len(actions) != 4 {
		t.Fatalf("action count %d: %v", len(actions), err)
	}
	for _, tc := range []struct {
		at                             int64
		completed, inFlight, projected string
	}{{1050, "tap|legacy", "", "tap|legacy"}, {1100, "tap|legacy", "a", "a"}, {1200, "a", "", "a"}, {1350, "a", "b", ""}, {1450, "a", "", "a"}, {1550, "a", "c", ""}} {
		doc := diagnosticIncident{parsedTime: time.UnixMilli(tc.at)}
		attachTapEvidence(&doc, actions)
		key := func(a *precedingAction) string {
			if a == nil {
				return ""
			}
			if a.StepID == "" {
				return a.Action
			}
			return a.StepID
		}
		if key(doc.LastCompletedTap) != tc.completed || key(doc.InFlightTap) != tc.inFlight || key(doc.LastTap) != tc.projected {
			t.Fatalf("at %d: completed=%+v inFlight=%+v projected=%+v", tc.at, doc.LastCompletedTap, doc.InFlightTap, doc.LastTap)
		}
	}
}

func TestAdvancedGestureRequestClearsSingleTapAnnotation(t *testing.T) {
	x, y := 10, 20
	now := time.Now()
	for _, kind := range []string{"pinch", "rotate"} {
		event := eventRecord{State: "advanced_gesture_requested", Gesture: kind}
		typ, label := actionTrailEntry(event)
		if typ != kind || label != kind {
			t.Fatalf("missed gesture request %s", kind)
		}
		trail := []timedAction{{at: now, precedingAction: precedingAction{Type: "tap", X: &x, Y: &y}}, {at: now.Add(time.Millisecond), precedingAction: precedingAction{Type: typ}}}
		if lastTapBefore(trail, now.Add(2*time.Millisecond)) != nil || lastTapBefore(trail, now) == nil {
			t.Fatalf("invalid tap attribution across %s", kind)
		}
	}
}
