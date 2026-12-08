package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestANRSystemAndVendorReportsArchiveOnce(t *testing.T) {
	// Same logcat headers and report subjects as the physical-device fixture
	// session. Vendor JSON and SQL payloads are shortened to the quoted reason.
	const pkg = "com.xtest.nova.fixture"
	const event = "1795512986.165  3446 10909 I am_anr  : [0,7081,com.xtest.nova.fixture,816332356,Input dispatching timed out (bc69e34 com.xtest.nova.fixture/com.xtest.nova.fixture.FaultScenarioActivity is not responding. Waited 5000ms for MotionEvent(action=DOWN)).]"
	const prefix = "1795512987.855  3446 10909 E ActivityManager: "
	const report = prefix + "ANR in com.xtest.nova.fixture (com.xtest.nova.fixture/.FaultScenarioActivity)"
	const reason = prefix + "Reason: Input dispatching timed out (bc69e34 com.xtest.nova.fixture/com.xtest.nova.fixture.FaultScenarioActivity is not responding. Waited 5000ms for MotionEvent(action=DOWN))."
	const vendor = "1795512987.871  8909  9013 W AnrEventHandler: ####event summary:ANR in com.xtest.nova.fixture--com.xtest.nova.fixture/.FaultScenarioActivity--Input dispatching timed out"
	logs := strings.Join([]string{
		event, report, prefix + "PID: 7081", reason, prefix + "Parent: com.xtest.nova.fixture/.FaultScenarioActivity",
		prefix + "Load: 1.0 / 2.0 / 3.0", vendor,
		"1795512987.873  8909  9013 D MiEvent : flatten EventId 901003001 reason: ANR in " + pkg,
		"1795512987.873  8909  9013 D MiEvent : report:EventId 901003001 reason: ANR in " + pkg,
		"1795512987.874  2776  2860 D misight : Execute start execute sql select ... ANR in " + pkg,
		"1795512987.876  2776  2860 D misight : Execute start execute sql insert ... ANR in " + pkg,
		"1795512987.882  2776  2860 D misight : Execute start execute sql select ... ANR in " + pkg,
		"1795512987.882  2776  2860 D misight : Execute start execute sql insert ... ANR in " + pkg,
		"1795512987.884  3446 10909 E ActivityManager: Clean unrelated system message",
	}, "\n")
	writer := newScopedLogWriter(pkg, nil)
	_, _ = writer.Write([]byte(logs + "\n"))
	scoped, _ := writer.snapshot()
	capture := diagnosticCapture{Logcat: scoped, IncidentLog: event, LogcatAvailable: true}
	started := time.Unix(1795512900, 0).UTC()
	res := analyzeDiagnostics(capture, pkg, started)
	if len(res.ANRs) != 1 || res.ANRs[0].PID != 7081 || res.ANRs[0].Occurrences != 1 || res.ANRs[0].Summary != event {
		t.Fatalf("ANR reports = %+v", res.ANRs)
	}
	directory := t.TempDir()
	at := time.UnixMilli(1795512986165).UTC()
	paths, err := ArchiveIncidents(directory, res, []IncidentScreenshot{{Kind: "anr", Signal: "am_anr", IncidentAt: at, PID: 7081, Status: "disabled"}})
	if err != nil || len(paths) != 2 {
		t.Fatalf("archived files %v error %v", paths, err)
	}
	log, err := os.ReadFile(filepath.Join(directory, filepath.Dir(paths[0]), "anr.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{event, report, reason, "PID: 7081", "Load:", vendor} {
		if !strings.Contains(string(log), text) {
			t.Errorf("missing diagnostic context %q", text)
		}
	}
	if strings.Contains(string(log), "unrelated system message") {
		t.Fatal("archived unrelated system_server output")
	}
}

func TestANRTextAloneNeedsAuthoritativeTargetAndUnknownPIDIsPreserved(t *testing.T) {
	const pkg = "com.example"
	logs := strings.Join([]string{
		"100.000 15 16 E ActivityManager: ANR in com.example.beta (report references com.example)",
		"101.000 15 16 E InputDispatcher: Input dispatching timed out from com.example",
		"102.000 17 18 W Reporter: ANR in com.example",
		"103.000 15 16 I am_anr: [0,787,com.example.beta,Reason: com.example]",
		"104.000 15 16 E ActivityManager: ANR in com.example:worker",
	}, "\n")
	res := analyzeDiagnostics(diagnosticCapture{Logcat: logs}, pkg, time.Unix(99, 0))
	if len(res.ANRs) != 1 || res.ANRs[0].PID != 0 || !strings.Contains(res.ANRs[0].Summary, "com.example:worker") {
		t.Fatalf("unverified/foreign ANR classified or reporting PID used: %+v", res.ANRs)
	}
}
