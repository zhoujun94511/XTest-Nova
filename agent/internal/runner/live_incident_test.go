package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type liveTestCamera struct {
	calls   atomic.Int64
	enter   chan struct{}
	release chan struct{}
	fail    bool
}

func (c *liveTestCamera) Screenshot(ctx context.Context) ([]byte, error) {
	c.calls.Add(1)
	if c.enter != nil {
		c.enter <- struct{}{}
	}
	if c.release != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.release:
		}
	}
	if c.fail {
		return nil, errors.New("capture unavailable")
	}
	return []byte("\x89PNG\r\n\x1a\n" + "test data"), nil
}

func TestLiveIncidentCameraOwnershipAndDedup(t *testing.T) {
	pkg := "com.example.app"
	start := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Minute)
	camera := &liveTestCamera{}
	writer := newScopedLogWriter(pkg, nil)
	writer.incidents = newLiveIncidentCapture(pkg, start, t.TempDir(), camera, nil)
	log := &IncidentLog{writer: writer}
	emit := func(ms int, pid int, tag, message string) {
		line := epochLine(start.Add(time.Duration(ms)*time.Millisecond), 0, pid, "E", tag, message)
		_, _ = writer.Write([]byte(line + "\n"))
	}
	emit(-1000, 10, "am_crash", "[0,20,"+pkg+",Exception]")
	emit(50, 10, "am_crash", "[0,20,"+pkg+".beta,Exception in "+pkg+"]")
	emit(51, 55, "AndroidRuntime", "FATAL EXCEPTION: main")
	emit(55, 55, "AndroidRuntime", "Process: "+pkg+".other, PID: 55")
	emit(65, 10, "ActivityManager", "Start proc 99:"+pkg+"/u0a88 for activity")
	emit(70, 10, "am_proc_start", "[0,99,11000,com.other.app,service,Example]")
	emit(75, 99, "libc", "Fatal signal 11")
	emit(80, 10, "ActivityManager", "ANR in "+pkg+".other")
	emit(88, 10, "am_anr", "[0,55,"+pkg+".other,Reason "+pkg+"]")
	if len(log.Screenshots()) != 0 || camera.calls.Load() != 0 {
		t.Fatal("foreign or out-of-session event produced a capture")
	}
	emit(100, 22, "AndroidRuntime", "FATAL EXCEPTION: main")
	emit(105, 22, "AndroidRuntime", "Process: "+pkg+":remote, PID: 22")
	emit(111, 10, "am_crash", "[0,22,"+pkg+":remote,Exception]")
	writer.incidents.wait.Wait()
	emit(5000, 10, "ActivityManager", "ANR in "+pkg+" (unresponsive)")
	emit(5020, 10, "am_anr", "[0,65,"+pkg+",Input dispatching timed out]")
	writer.incidents.wait.Wait()
	emit(7000, 10, "ActivityManager", "Start proc 72:"+pkg+":native/u0a88 for service")
	emit(7100, 72, "libc", "Fatal signal 11 (SIGSEGV)")
	emit(7600, 70, "DEBUG", "pid: 72, tid: 72, name: worker >>> "+pkg+":native <<<")
	emit(8000, 10, "am_crash", "[10,0,"+pkg+":native,1,Native crash,Segmentation fault,unknown,0]")
	writer.incidents.wait.Wait()
	records := log.Screenshots()
	if len(records) != 3 || camera.calls.Load() != 3 {
		t.Fatalf("got %+v, camera calls %d", records, camera.calls.Load())
	}
	for i, kind := range []string{"java_crash", "anr", "native_crash"} {
		r := records[i]
		if r.Kind != kind || r.PID != []int{22, 65, 72}[i] || r.Status != "captured" || r.SourceLine == "" || r.CapturedAt.IsZero() {
			t.Fatalf("record %d: %+v", i, r)
		}
		data, err := os.ReadFile(r.Path)
		if err != nil || !bytes.Equal(data, []byte("\x89PNG\r\n\x1a\ntest data")) {
			t.Fatalf("capture %d doesn't preserve bytes: %v", i, err)
		}
	}
}

func TestLiveIncidentCameraBusyDisabledAndFailed(t *testing.T) {
	now := time.Now().UTC().Add(-time.Minute)
	c := &liveTestCamera{enter: make(chan struct{}, 3), release: make(chan struct{}), fail: true}
	l := newLiveIncidentCapture("com.example", now, t.TempDir(), c, nil)
	for i := 0; i < 3; i++ {
		tag := "am_anr"
		l.observe(epochLine(now.Add(time.Second+time.Duration(i)*time.Millisecond), 0, 9, "E", tag, fmt.Sprintf("[0,%d,com.example,example]", 33+i)))
	}
	for i := 0; i < 2; i++ {
		<-c.enter
	}
	close(c.release)
	l.wait.Wait()
	if len(l.records) != 3 || c.calls.Load() != 2 || l.records[0].Status != "failed" || l.records[1].Error == "" || l.records[2].Status != "busy" {
		t.Fatalf("busy/failed status %+v", l.records)
	}
	disabled := newLiveIncidentCapture("com.example", now, t.TempDir(), nil, nil)
	disabled.observe(epochLine(now.Add(time.Second), 0, 9, "E", "am_anr", "[0,33,com.example,example]"))
	if len(disabled.records) != 1 || disabled.records[0].Status != "disabled" || disabled.records[0].Path != "" {
		t.Fatalf("disabled %+v", disabled.records)
	}
	disabled.observe(epochLine(now.Add(time.Second+10*time.Millisecond), 0, 9, "E", "ActivityManager", "ANR in com.example"))
	disabled.observe(epochLine(now.Add(time.Second+80*time.Millisecond), 0, 9, "E", "ActivityManager", "ANR in com.example"))
	if len(disabled.records) != 2 {
		t.Fatalf("a second event from the same source was lost: %+v", disabled.records)
	}
}

func TestLiveSameStackPreservesEachOccurrenceBeforeFinalization(t *testing.T) {
	root := t.TempDir()
	camera := &liveTestCamera{}
	start := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	l := newLiveIncidentCapture("com.example", start, root, camera, nil)
	emitCrash := func(at time.Time, pid int, frame string) {
		for _, msg := range []string{"FATAL EXCEPTION: main", fmt.Sprintf("Process: com.example, PID: %d", pid), "java.lang.IllegalStateException: broken", "at " + frame, "at com.example.Caller.run(Caller.java:3)"} {
			l.observe(epochLine(at, 0, pid, "E", "AndroidRuntime", msg))
		}
	}
	emitCrash(start.Add(time.Second), 20, "com.example.Work.run(Work.java:8)")
	l.wait.Wait()
	emitCrash(start.Add(time.Second+time.Millisecond), 30, "com.example.Work.run(Work.java:8)")
	l.wait.Wait()
	emitCrash(start.Add(time.Second+2*time.Millisecond), 40, "com.example.Work.run(Work.java:10)")
	l.wait.Wait()
	if len(l.records) != 3 || camera.calls.Load() != 3 {
		t.Fatalf("three crashes should produce three captures: %+v", l.records)
	}
	first := l.records[0].ArchiveDir
	for i, name := range []string{first, first + "_001", first + "_002"} {
		if l.records[i].ArchiveDir != name || l.records[i].Status != "captured" {
			t.Fatalf("wrong occurrence archive: %+v", l.records[i])
		}
		log, err := os.ReadFile(filepath.Join(root, name, "crash.log"))
		if err != nil || !strings.Contains(string(log), "Caller.java:3") {
			t.Fatalf("missing live stack: %q error=%v", log, err)
		}
		if _, err := os.Stat(filepath.Join(root, name, "crash.png")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIncidentEventLayoutsMatchStreamingAndOfflinePID(t *testing.T) {
	const pkg = "com.xtest.nova.fixture"
	start := time.Unix(1795512780, 0)
	for _, tc := range []struct {
		line string
		pid  int
		kind string
	}{
		{"1795512786.663  3446  5479 I am_crash: [18251,0,com.xtest.nova.fixture,816332356,java.lang.IllegalStateException,fixture-controlled-java-crash,FaultScenarioActivity.java,75,0]", 18251, "java_crash"},
		{"1795512806.837  3446  8222 I am_crash: [3446,0,com.xtest.nova.fixture,814235204,Native crash,Segmentation fault,unknown,0,0]", 0, "native_crash"},
		{"1795512806.838  3446  8222 I am_anr  : [18251,0,com.xtest.nova.fixture,1,Input dispatching timed out]", 18251, "anr"},
		{"1795512806.839  3446  8222 I am_anr  : [10,18251,com.xtest.nova.fixture,1,Input dispatching timed out]", 18251, "anr"},
		{"1795512806.840  3446  8222 I am_crash: [0,0,com.xtest.nova.fixture,1,Native crash,unknown pid: 500]", 0, "native_crash"},
	} {
		emitter, _ := logcatHeader(tc.line)
		if got := diagnosticEventPID(tc.line); got != tc.pid {
			t.Fatalf("event PID %d, want %d for %s", got, tc.pid, tc.line)
		}
		if got := diagnosticPID(tc.line, emitter); got != tc.pid {
			t.Fatalf("offline PID %d, want %d for %s", got, tc.pid, tc.line)
		}
		writer := newScopedLogWriter(pkg, nil)
		writer.incidents = newLiveIncidentCapture(pkg, start, "", nil, nil)
		writer.Write([]byte(tc.line + "\n"))
		records := writer.incidents.records
		if len(records) != 1 || records[0].PID != tc.pid || records[0].Kind != tc.kind || records[0].Status != "disabled" {
			t.Fatalf("unexpected live record for %s: %+v", tc.line, records)
		}
		if writer.pids[emitter] || writer.pids[500] || (tc.pid != 0 && !writer.pids[tc.pid]) {
			t.Fatalf("incorrect scoped PIDs for %s: %v", tc.line, writer.pids)
		}
	}
}

func TestForeignPackagePrefixDoesNotCreateIncidentEvidence(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	pkg := "com.example.app"
	lines := []string{
		epochLine(now.Add(time.Second), 0, 23, "E", "AndroidRuntime", "FATAL EXCEPTION: main"),
		epochLine(now.Add(2*time.Second), 0, 23, "E", "AndroidRuntime", "Process: com.example.app.beta, PID: 23"),
		epochLine(now.Add(3*time.Second), 0, 23, "E", "App", "foreign process stack"),
		epochLine(now.Add(4*time.Second), 0, 20, "E", "am_crash", "[0,23,com.example.app.beta,exception mentioning "+pkg+"]"),
		epochLine(now.Add(5*time.Second), 0, 20, "E", "am_anr", "[0,23,com.example.app.beta,Reason]"),
	}
	value := strings.Join(lines, "\n")
	w := newScopedLogWriter(pkg, nil)
	_, _ = w.Write([]byte(value + "\n"))
	if log, _ := w.snapshot(); log != "" {
		t.Fatalf("foreign lines retained: %s", log)
	}
	result := analyzeDiagnostics(diagnosticCapture{Logcat: value, LogcatAvailable: true}, pkg, now)
	if len(result.Crashes)+len(result.ANRs)+len(result.NativeCrashes) != 0 || result.ScopedLogcat != "" {
		t.Fatalf("foreign incident retained: %+v", result)
	}
}
