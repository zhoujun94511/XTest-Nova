package runner

import (
	"strings"
	"testing"
	"time"
)

func TestDeviceNativeCrashSignalsProduceOneOccurrence(t *testing.T) {
	const pkg = "com.xtest.nova.fixture"
	const fatal = "1795512806.506 23134 23134 F libc    : Fatal signal 11 (SIGSEGV), code 0 (SI_USER) in tid 23134 (st.nova.fixture), pid 23134 (st.nova.fixture)"
	const debug = "1795512806.811  8213  8213 F DEBUG   : pid: 23134, tid: 23134, name: st.nova.fixture  >>> com.xtest.nova.fixture <<<"
	const event = "1795512806.837  3446  8222 I am_crash: [3446,0,com.xtest.nova.fixture,814235204,Native crash,Segmentation fault,unknown,0,0]"
	const exit = "ApplicationExitInfo #0:\n timestamp=2026-11-24 09:33:26.838 pid=23134 realUid=10001 reason=5 (APP CRASH(NATIVE)) subreason=0 (UNKNOWN) status=11\nprocess=com.xtest.nova.fixture"
	logs := strings.Join([]string{fatal, debug, event}, "\n")
	result := analyzeDiagnostics(diagnosticCapture{Logcat: logs, IncidentLog: logs, ExitInfo: exit, ExitTimezone: "+0000"}, pkg, time.Unix(1795512800, 0))
	_, at := logcatHeader(fatal)
	live := []IncidentScreenshot{{Kind: "native_crash", Signal: "libc", PID: 23134, IncidentAt: at, SourceLine: fatal, Status: "disabled"}}
	if added := mergeLiveIncidents(&result, live); added {
		t.Fatalf("live report duplicated the classified SIGSEGV: %+v", result.NativeCrashes)
	}
	if len(result.NativeCrashes) != 1 || totalIncidentOccurrences(result.NativeCrashes) != 1 || len(result.NativeCrashes[0].Members) != 1 {
		t.Fatalf("wrong native groups: %+v", result.NativeCrashes)
	}
	got := result.NativeCrashes[0]
	if got.PID != 23134 || got.FirstSeenAt != "2026-11-24T09:33:26.506Z" || got.LastSeenAt != "2026-11-24T09:33:26.838Z" || len(got.Sources) != 3 {
		t.Fatalf("wrong native evidence: %+v", got)
	}
	dir := t.TempDir()
	paths, err := ArchiveIncidents(dir, result, live)
	if err != nil {
		t.Fatal(err)
	}
	docs := readArchivedDocuments(t, dir, paths)
	if len(docs) != 1 || docs[0].Screenshot.Signal != "libc" {
		t.Fatalf("wrong archives: %+v", docs)
	}
}

func TestNativeIndependentSignalsRemainSeparate(t *testing.T) {
	const pkg = "com.example.app"
	const first = "1795512806.506 23134 23134 F libc    : Fatal signal 11 (SIGSEGV)"
	const second = "1795512806.550 23134 23134 F libc    : Fatal signal 11 (SIGSEGV)"
	const other = "1795512806.560 29101 29101 F libc    : Fatal signal 11 (SIGSEGV)"
	const debug = "1795512806.570 8213 8213 F DEBUG   : pid: 29101, tid: 29101, name: app >>> com.example.app <<<"
	const debug2 = "1795512806.575 8214 8214 F DEBUG   : pid: 23134, tid: 23134, name: app >>> com.example.app <<<"
	const vendor = "1795512806.577 3446 8222 I am_crash: [3446,0,com.example.app,0,Native crash,Segmentation fault,unknown,0,0]"
	logs := strings.Join([]string{first, second, other, debug, debug2, vendor}, "\n")
	result := analyzeDiagnostics(diagnosticCapture{Logcat: logs, IncidentLog: logs}, pkg, time.Unix(1795512800, 0))
	pids := map[int]int{}
	for _, e := range archiveOccurrences(result) {
		pids[e.PID]++
	}
	if pids[23134] != 2 || pids[29101] != 1 || pids[0] != 1 {
		t.Fatalf("independent events or ambiguous system PID merged: %v", pids)
	}
}
