package runner

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readArchivedDocuments(t *testing.T, dir string, paths []string) []archivedEvidence {
	t.Helper()
	var docs []archivedEvidence
	for _, path := range paths {
		if !filepath.IsLocal(path) {
			t.Fatalf("nonlocal archive path %q", path)
		}
		data, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(path) != "incident.json" {
			continue
		}
		var doc archivedEvidence
		if err := json.Unmarshal(data, &doc); err != nil {
			t.Fatal(err)
		}
		docs = append(docs, doc)
	}
	return docs
}

func TestArchiveExplorationRepeatsAndTemporalTap(t *testing.T) {
	dir := t.TempDir()
	rawFile := filepath.Join(t.TempDir(), "live.png")
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 32, 32))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rawFile, raw.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	logs := strings.Join([]string{
		"101.000 81 81 E AndroidRuntime: FATAL EXCEPTION: main",
		"101.000 81 81 E AndroidRuntime: Process: example.target, PID: 81",
		"101.000 55 55 I Other: example.target unrelated PID line",
		"110.000 82 82 E AndroidRuntime: FATAL EXCEPTION: main",
		"110.000 82 82 E AndroidRuntime: Process: example.target, PID: 82",
	}, "\n")
	pictures := []IncidentScreenshot{
		{Kind: "java_crash", Signal: "AndroidRuntime", PID: 81, IncidentAt: time.Unix(101, 0), CapturedAt: time.Unix(102, 0), Path: rawFile, Status: "captured"},
		{Kind: "java_crash", Signal: "AndroidRuntime", PID: 82, IncidentAt: time.Unix(110, 0), Status: "disabled"},
	}
	taps := []IncidentTap{
		{Time: time.Unix(100, 0), Activity: "First", Type: "tap", X: 0, Y: 8},
		{Time: time.Unix(101, 1), Activity: "Future", Type: "tap", X: 3, Y: 7},
		{Time: time.Unix(109, 0), Type: "unobserved_replay"},
	}
	paths, err := ArchiveExplorationIncidents(dir, "example.target", time.Unix(99, 0), logs, pictures, taps)
	if err != nil {
		t.Fatal(err)
	}
	docs := readArchivedDocuments(t, dir, paths)
	if len(docs) != 2 {
		t.Fatalf("got %d incidents: %+v", len(docs), docs)
	}
	first, second := docs[0], docs[1]
	if first.LastTap == nil || first.LastTap.Activity != "First" || first.AnnotationStatus != "last_tap_projected_on_incident_capture" || first.Screenshot.Path != "crash.png" {
		t.Fatalf("first occurrence: %+v", first)
	}
	if second.PID != 82 || second.LastTap != nil || second.Screenshot.Status != "disabled" || second.Annotation != "" {
		t.Fatalf("second occurrence: %+v", second)
	}
	folder := filepath.Join(dir, filepath.Dir(paths[0]))
	data, err := os.ReadFile(filepath.Join(folder, first.Screenshot.Path))
	if err != nil || !bytes.Equal(data, raw.Bytes()) {
		t.Fatalf("raw pixels were not preserved: %v", err)
	}
	data, err = os.ReadFile(filepath.Join(folder, first.Annotation))
	if err != nil {
		t.Fatal(err)
	}
	marked, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if c := color.RGBAModel.Convert(marked.At(0, 8)); c != (color.RGBA{R: 255, A: 255}) {
		t.Fatalf("missing red touch center: %v", c)
	}
	data, err = os.ReadFile(filepath.Join(folder, first.Log))
	if err != nil || !bytes.Contains(data, []byte("PID: 81")) || bytes.Contains(data, []byte("unrelated PID")) || bytes.Contains(data, []byte("PID: 82")) {
		t.Fatalf("wrong scoped excerpt: %q, %v", data, err)
	}
}

func TestArchiveCrashDuringInputUsesDispatchedPoint(t *testing.T) {
	at := time.UnixMilli(101507).UTC()
	dir := t.TempDir()
	file := filepath.Join(t.TempDir(), "frame.png")
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 112, 2752))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	taps := []IncidentTap{
		{Time: at.Add(-time.Second), StepID: "step-1523", Activity: "Main", Type: "tap", X: 1575, Y: 2578,
			FinishedAt: at.Add(-500 * time.Millisecond), Result: "succeeded"},
		{Time: at.Add(-26 * time.Millisecond), StepID: "step-1524", Activity: "FoodCapture", Type: "tap", X: 103, Y: 2740,
			FinishedAt: at.Add(171 * time.Millisecond), Result: "succeeded"},
	}
	picture := IncidentScreenshot{Kind: "java_crash", PID: 81, IncidentAt: at, CapturedAt: at.Add(1662 * time.Millisecond), Signal: "AndroidRuntime", Path: file, Status: "captured"}
	logs := "101.507 81 81 E AndroidRuntime: FATAL EXCEPTION: main\n101.507 81 81 E AndroidRuntime: Process: example.target, PID: 81"
	paths, err := ArchiveExplorationIncidents(dir, "example.target", at.Add(-2*time.Second), logs, []IncidentScreenshot{picture}, taps)
	if err != nil {
		t.Fatal(err)
	}
	docs := readArchivedDocuments(t, dir, paths)
	if len(docs) != 1 {
		t.Fatalf("got %d incidents", len(docs))
	}
	doc := docs[0]
	if doc.LastCompletedTap == nil || doc.LastCompletedTap.StepID != "step-1523" || doc.InFlightTap == nil || doc.InFlightTap.StepID != "step-1524" ||
		doc.LastTap == nil || doc.LastTap.StepID != "step-1524" || doc.LastTap.StateAtIncident != "in_flight" || doc.LastTap.CommandResult != "succeeded" ||
		doc.AnnotationStatus != "in_flight_tap_projected_on_incident_capture" || doc.FrameOffsetMillis == nil || *doc.FrameOffsetMillis != 1662 {
		t.Fatalf("wrong crash correlation: %+v", doc)
	}
	data, err := os.ReadFile(filepath.Join(dir, filepath.Dir(paths[0]), doc.Annotation))
	if err != nil {
		t.Fatal(err)
	}
	marked, err := png.Decode(bytes.NewReader(data))
	if err != nil || color.RGBAModel.Convert(marked.At(103, 2740)) != (color.RGBA{R: 255, A: 255}) {
		t.Fatalf("wrong marked coordinate: %v", err)
	}
}

func TestArchiveRetrospectiveAndLiveOnly(t *testing.T) {
	dir := t.TempDir()
	live := IncidentScreenshot{Kind: "java_crash", PID: 75, Signal: "am_crash", IncidentAt: time.Unix(150, 0), Status: "failed", Error: "source unavailable", SourceLine: "150.000 30 30 I am_crash: [0,75,example.target,0,Exception]"}
	logs := "155.000 30 30 I am_anr: [0,75,example.target,0,Input timeout]"
	paths, err := ArchiveExplorationIncidents(dir, "example.target", time.Unix(100, 0), logs, []IncidentScreenshot{live}, nil)
	if err != nil {
		t.Fatal(err)
	}
	docs := readArchivedDocuments(t, dir, paths)
	if len(docs) != 2 || docs[0].Screenshot.Status != "failed" || docs[0].Screenshot.Error != live.Error || docs[0].Summary != live.SourceLine || docs[1].Screenshot.Status != "no_live_capture" {
		t.Fatalf("evidence statuses: %+v", docs)
	}
	if len(paths) != 4 {
		t.Fatalf("unexpected image or missing file: %v", paths)
	}
}

func TestArchiveRejectsMismatchedImage(t *testing.T) {
	at := time.Unix(120, 0)
	items := []archivedOccurrence{{diagnosticIncident: diagnosticIncident{Kind: "anr", PID: 70, parsedTime: at}}}
	for _, p := range []IncidentScreenshot{
		{Kind: "java_crash", PID: 70, IncidentAt: at},
		{Kind: "anr", PID: 71, IncidentAt: at},
		{Kind: "anr", PID: 70, IncidentAt: at.Add(time.Millisecond)},
	} {
		if matchArchivePicture(items, p) >= 0 {
			t.Fatalf("mismatched evidence attached: %+v", p)
		}
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	x, y := 4, 2
	if data, status, err := projectLastTap(raw.Bytes(), &precedingAction{X: &x, Y: &y}); len(data) != 0 || status != "point_outside_image" || err != nil {
		t.Fatalf("out-of-bounds point was rendered: %q, %v", status, err)
	}
	// Change just the PNG header to exercise the pre-allocation dimension
	// check without allocating a full oversized screenshot in the test.
	header := append([]byte(nil), raw.Bytes()...)
	binary.BigEndian.PutUint32(header[16:20], 5000)
	binary.BigEndian.PutUint32(header[20:24], 5000)
	binary.BigEndian.PutUint32(header[29:33], crc32.ChecksumIEEE(header[12:29]))
	if data, status, err := projectLastTap(header, &precedingAction{X: &x, Y: &y}); len(data) != 0 || status != "image_exceeds_annotation_limit" || err != nil {
		t.Fatalf("oversized image reached decoder: %q, %v", status, err)
	}
}

func TestArchiveKeepsEachCrashAndSummarizesRepeatedIssue(t *testing.T) {
	dir := t.TempDir()
	var log strings.Builder
	appendStack := func(at string, pid int, frame string) {
		for _, line := range []string{"FATAL EXCEPTION: main", fmt.Sprintf("Process: example.target, PID: %d", pid), fmt.Sprintf("java.lang.RuntimeException: handle app.Handle@%x", pid), "\tat androidx.example.Bridge.run(Bridge.kt:1)", "\tat " + frame, "\tat example.Helper.main(Helper.java:11)"} {
			fmt.Fprintf(&log, "%s %d %d E AndroidRuntime: %s\n", at, pid, pid, line)
		}
	}
	appendStack("101.000", 81, "example.A.run(A.java:1)")
	appendStack("101.500", 82, "example.B.run(B.java:1)")
	appendStack("111.000", 83, "example.A.run(A.java:1)")
	paths, err := ArchiveExplorationIncidents(dir, "example.target", time.Unix(99, 0), log.String(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	docs := readArchivedDocuments(t, dir, paths)
	if len(docs) != 3 || docs[0].Occurrences != 1 || docs[2].Occurrences != 1 || docs[0].PID != 81 || docs[2].PID != 83 || docs[0].Fingerprint != docs[2].Fingerprint || docs[0].FingerprintVersion != javaFingerprintVersion {
		t.Fatalf("stack grouping: %+v", docs)
	}
	capture := diagnosticCapture{Logcat: log.String(), LogcatAvailable: true}
	result := analyzeDiagnostics(capture, "example.target", time.Unix(99, 0))
	_, summary, err := writeSessionIncidents(dir, result, nil, "example.target")
	if err != nil || len(summary) != 2 || summary[0].Fingerprint != docs[0].Fingerprint || summary[1].Fingerprint != docs[1].Fingerprint || summary[0].Fingerprint == summary[1].Fingerprint || len(summary[0].OccurrenceDetails) != 2 || summary[0].OccurrenceDetails[1].PID != 83 || totalIncidentOccurrences(summary) != 3 {
		t.Fatalf("archive and session summary diverged: %+v, %v", summary, err)
	}
	firstDir := filepath.Dir(paths[0])
	secondDir := filepath.Dir(paths[2])
	if !strings.HasPrefix(firstDir, "crash_"+incidentLocalTime(time.Unix(101, 0)).Format("20060102_150405")) || firstDir == secondDir {
		t.Fatalf("same-second dirs: %s %s", firstDir, secondDir)
	}
	report, err := os.ReadFile(filepath.Join(dir, firstDir, "crash.log"))
	if err != nil || !strings.Contains(string(report), "Long Msg: java.lang.RuntimeException: handle app.Handle@51") || strings.Contains(string(report), "app.Handle@53") {
		t.Fatalf("report=%s err=%v", report, err)
	}
	count, err := ReadArchivedIncidentSummary(dir)
	if err != nil || count.CrashCount != 3 || count.DistinctJavaCrashes == nil || *count.DistinctJavaCrashes != 2 {
		t.Fatalf("counts=%+v err=%v", count, err)
	}
	retried, err := ArchiveExplorationIncidents(dir, "example.target", time.Unix(99, 0), log.String(), nil, nil)
	if err != nil || strings.Join(paths, "\n") != strings.Join(retried, "\n") {
		t.Fatalf("retry produced new incident directories: %v %v %v", paths, retried, err)
	}
}

func TestNexusStackKeyUsesFrameworkBoundary(t *testing.T) {
	for _, tc := range []struct {
		lines []string
		want  string
	}{
		{[]string{"java.lang.A", "org.foo.Error", "\tat x.Y.do(Y.java:9)", "at other.Frame"}, "org.foo.Errorat x.Y.do(Y.java:9)"},
		{[]string{"application.Exception: test", "at ignored.Frame"}, "application.Exception: test"},
		{[]string{"java.lang.Exception"}, ""},
		{nil, ""},
	} {
		if got := crashStackKey(tc.lines); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

func TestReadLegacyJavaIssuesKeepsCauseAndCallSite(t *testing.T) {
	root := t.TempDir()
	for i, tc := range []struct{ handle, cause, frame string }{
		{"alpha.Widget$Child@9af7", "app.Failure: status 401", "app.Login.open(Login.java:8)"},
		{"alpha.Widget$Child@23cc", "app.Failure: status 401", "app.Login.open(Login.java:8)"},
		{"alpha.Widget$Child@2fab", "app.Failure: status 403", "app.Login.open(Login.java:8)"},
		{"alpha.Widget$Child@3acd", "app.Failure: status 401", "app.Login.open(Login.java:18)"},
	} {
		dir := filepath.Join(root, fmt.Sprintf("crash_%d", i))
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		log := fmt.Sprintf("CRASH: sample\nLong Msg: java.lang.RuntimeException: handle %s\n\tat android.os.Looper.loop(Looper.java:2)\nCaused by: %s\n\tat androidx.util.Stub.fail(Stub.java:2)\n\tat %s\n\n", tc.handle, tc.cause, tc.frame)
		if err := os.WriteFile(filepath.Join(dir, "crash.log"), []byte(log), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "incident.json"), []byte(`{"kind":"java_crash","occurrences":1,"log":"crash.log"}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	summary, err := ReadArchivedIncidentSummary(root)
	if err != nil || summary == nil || summary.CrashCount != 4 || summary.DistinctJavaCrashes == nil || *summary.DistinctJavaCrashes != 3 {
		t.Fatalf("legacy summary %+v, err=%v", summary, err)
	}
	// Partial archives still report all occurrences, with the issue count unknown.
	if err := os.Remove(filepath.Join(root, "crash_3", "crash.log")); err != nil {
		t.Fatal(err)
	}
	if summary, err = ReadArchivedIncidentSummary(root); err != nil || summary.CrashCount != 4 || summary.DistinctJavaCrashes != nil {
		t.Fatalf("partial legacy summary %+v, err=%v", summary, err)
	}
}

func TestCachedANRBeforeTapPreservesPointWithoutProjection(t *testing.T) {
	dir := t.TempDir()
	var raw bytes.Buffer
	if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 32, 32))); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "anr.png")
	if err := os.WriteFile(file, raw.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(140, 0)
	p := IncidentScreenshot{Kind: "anr", Signal: "am_anr", PID: 70, IncidentAt: at, CapturedAt: at.Add(-2 * time.Second), FrameSource: "slow_observation_cache", Status: "captured", Path: file}
	tap := IncidentTap{Time: at.Add(-time.Second), Type: "tap", X: 14, Y: 9}
	paths, err := ArchiveExplorationIncidents(dir, "example.target", at.Add(-10*time.Second), "", []IncidentScreenshot{p}, []IncidentTap{tap})
	if err != nil {
		t.Fatal(err)
	}
	docs := readArchivedDocuments(t, dir, paths)
	if len(docs) != 1 || docs[0].AnnotationStatus != "frame_precedes_last_tap" || docs[0].LastTap == nil || docs[0].Annotation != "" {
		t.Fatalf("bad projection: %+v", docs)
	}
}

func TestCollisionNamesKeepIndependentOccurrencesAndReadLegacyMetadata(t *testing.T) {
	root := t.TempDir()
	ts := time.Unix(155, 311*time.Millisecond.Nanoseconds())
	const parallel = 5
	names := make(chan string, parallel)
	for i := 0; i < parallel; i++ {
		go func() {
			name, err := reserveIncidentDirectory(root, "anr", ts)
			if err != nil {
				t.Errorf("reserve: %v", err)
			}
			names <- name
		}()
	}
	got := map[string]bool{}
	for i := 0; i < parallel; i++ {
		got[<-names] = true
	}
	base := "anr_" + incidentLocalTime(ts).Format("20060102_150405")
	for _, suffix := range []string{"", "_311", "_311_2", "_311_3", "_311_4"} {
		if !got[base+suffix] {
			t.Fatalf("missing %s from %v", suffix, got)
		}
	}
	// Old numeric suffixes remain discoverable even after neighboring
	// directories have been pruned, and retry preserves their metadata.
	name := base + "_7"
	if err := os.Mkdir(filepath.Join(root, name), 0755); err != nil {
		t.Fatal(err)
	}
	incident := diagnosticIncident{Kind: "anr", PID: 54, Time: ts.Format(time.RFC3339Nano), FirstSeenAt: ts.Format(time.RFC3339Nano), Summary: "old report", Occurrences: 2}
	raw, err := json.Marshal(archivedEvidence{diagnosticIncident: incident})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, name, "incident.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if actual := finalizedIncidentDirectory(root, incident, nil); actual != name {
		t.Fatalf("retry directory %q want %q", actual, name)
	}
	sum, err := ReadArchivedIncidentSummary(root)
	if err != nil || sum == nil || sum.ANRCount != 2 || sum.Complete {
		t.Fatalf("historical summary %+v, %v", sum, err)
	}
}

func TestSameMillisecondSameProcessFatalBlocksRemainIndependentAcrossRetries(t *testing.T) {
	start := time.Unix(100, 0)
	at := start.Add(1250 * time.Millisecond)
	root := t.TempDir()
	live := newLiveIncidentCapture("example.target", start, root, nil, []int{81})
	var log strings.Builder
	for _, frame := range []string{"example.First.open(First.java:10)", "example.Second.open(Second.java:10)"} {
		for _, msg := range []string{"FATAL EXCEPTION: main", "Process: example.target, PID: 81", "java.lang.IllegalStateException: same", "at androidx.util.Shared.raise(Shared.kt:1)", "at " + frame} {
			line := epochLine(at, 0, 81, "E", "AndroidRuntime", msg)
			log.WriteString(line + "\n")
			live.observe(line)
		}
	}
	live.wait.Wait()
	if len(live.records) != 2 || live.records[0].ArchiveDir == live.records[1].ArchiveDir {
		t.Fatalf("live records %+v", live.records)
	}
	// Both physical sources contain the same two blocks. They describe two
	// independent failures, not four. Reverse the picture order so matching
	// cannot accidentally rely on log position or millisecond equality.
	raw := log.String()
	result := analyzeDiagnostics(diagnosticCapture{Logcat: raw, IncidentLog: raw, LogcatAvailable: true}, "example.target", start)
	if got := totalIncidentOccurrences(result.Crashes); got != 2 {
		t.Fatalf("observed %d occurrences", got)
	}
	pictures := []IncidentScreenshot{live.records[1], live.records[0]}
	for _, test := range []struct {
		name, root string
		pictures   []IncidentScreenshot
	}{
		{"live", root, pictures}, {"retrospective", t.TempDir(), nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			var previous map[string]string
			for attempt := 0; attempt < 2; attempt++ {
				paths, reports, err := writeSessionIncidents(test.root, result, test.pictures, "example.target")
				if err != nil || len(reports) != 2 || reports[0].Fingerprint == reports[1].Fingerprint {
					t.Fatalf("reports=%+v err=%v", reports, err)
				}
				dirs := map[string]string{}
				for _, path := range paths {
					if filepath.Base(path) != "incident.json" {
						continue
					}
					bytes, err := os.ReadFile(filepath.Join(test.root, path))
					if err != nil {
						t.Fatal(err)
					}
					var doc archivedEvidence
					if err = json.Unmarshal(bytes, &doc); err != nil {
						t.Fatal(err)
					}
					name := filepath.Dir(path)
					contents, err := os.ReadFile(filepath.Join(test.root, name, "crash.log"))
					if err != nil {
						t.Fatal(err)
					}
					first, second := strings.Contains(string(contents), "example.First.open"), strings.Contains(string(contents), "example.Second.open")
					if doc.Occurrences != 1 || first == second {
						t.Fatalf("mixed crash logs or count: %s %d %s", name, doc.Occurrences, contents)
					}
					if first && test.pictures != nil && name != live.records[0].ArchiveDir {
						t.Fatalf("first stack assigned to %s", name)
					}
					dirs[name] = doc.Fingerprint
				}
				if len(dirs) != 2 {
					t.Fatalf("expected two physical archives; paths %v", paths)
				}
				if previous != nil {
					for dir, fp := range previous {
						if dirs[dir] != fp {
							t.Fatalf("retry changed archive %v -> %v", previous, dirs)
						}
					}
				}
				previous = dirs
			}
			entries, err := os.ReadDir(test.root)
			if err != nil || len(entries) != 2 {
				t.Fatalf("unexpected archives %v, %v", entries, err)
			}
		})
	}
}
