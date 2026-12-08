package runner

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// IncidentScreenshot records the disposition of each confirmed event, including
// cases where the session disabled screenshots or the device failed to capture.
type IncidentScreenshot struct {
	SourceLine   string    `json:"-"`
	StackKey     string    `json:"-"`
	Stack        string    `json:"-"`
	ArchiveDir   string    `json:"-"`
	ArchiveError string    `json:"archiveError,omitempty"`
	FrameSource  string    `json:"frameSource,omitempty"`
	Kind         string    `json:"kind"`
	Signal       string    `json:"signal"`
	PID          int       `json:"pid,omitempty"`
	IncidentAt   time.Time `json:"incidentAt"`
	CapturedAt   time.Time `json:"capturedAt,omitzero"`
	Path         string    `json:"path,omitempty"`
	Status       string    `json:"status"`
	Error        string    `json:"error,omitempty"`
	thread       string
	process      string
}

type liveIncidentCapture struct {
	signals        appLogCollector
	lastDependency DependencySignal
	slowFrame      slowANRFrame
	packageName    string
	started        time.Time
	source         ScreenshotSource
	directory      string
	pids           map[int]bool
	pendingFatal   map[int]time.Time
	slots          chan struct{}
	wait           sync.WaitGroup
	mu             sync.Mutex
	records        []IncidentScreenshot
	sources        []map[string]time.Time
	// Only confirmed Java crash records can receive AndroidRuntime stack lines.
	stackRecords map[int]int
	nextCrash    int
	collectANR   func(context.Context, string, int) error
}

func newLiveIncidentCapture(pkg string, started time.Time, directory string, source ScreenshotSource, pids []int) *liveIncidentCapture {
	l := &liveIncidentCapture{packageName: pkg, started: started, source: source, directory: directory, pids: map[int]bool{}, pendingFatal: map[int]time.Time{}, slots: make(chan struct{}, 2), stackRecords: map[int]int{}}
	for _, pid := range pids {
		l.pids[pid] = true
	}
	return l
}

func (s *IncidentLog) Screenshots() []IncidentScreenshot {
	if s == nil || s.writer.incidents == nil {
		return nil
	}
	l := s.writer.incidents
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]IncidentScreenshot(nil), l.records...)
}

var (
	liveLogPrefix = regexp.MustCompile(`^\S+\s+\d+\s+\d+\s+[VDIWEFAS]\s+([^\s:]+)\s*:\s*(.*)$`)
	liveProcess   = regexp.MustCompile(`^Process:\s*([^,]+),\s*PID:\s*(\d+)\b`)
	liveStart     = regexp.MustCompile(`^Start proc\s+(\d+):([^/\s]+)`)
	liveDeath     = regexp.MustCompile(`^Process\s+\S+\s+\(pid\s+(\d+)\)\s+has died`)
	liveNative    = regexp.MustCompile(`\bpid:\s*(\d+)\b.*?>>>\s*(\S+)\s+<<<`)
)

func (l *liveIncidentCapture) target(process string) bool {
	return isTargetProcess(l.packageName, process)
}

func isTargetProcess(pkg, process string) bool {
	return pkg != "" && (process == pkg || strings.HasPrefix(process, pkg+":"))
}

func eventFields(message string, processIndex int) []string {
	payload, ok := strings.CutPrefix(message, "[")
	if !ok {
		return nil
	}
	fields := strings.SplitN(strings.TrimSuffix(payload, "]"), ",", processIndex+2)
	if len(fields) <= processIndex {
		return nil
	}
	return fields
}

func eventProcess(message string, processIndex int) (int, string) {
	fields := eventFields(message, processIndex)
	if fields == nil {
		return 0, ""
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(fields[1]))
	return pid, strings.TrimSpace(fields[processIndex])
}

// am_crash and am_anr normally start with [user, pid, process]. Devices
// also emit [pid, 0, process], sometimes substituting the system logger's PID.
// The process name still confirms the incident when its PID is unknown.
func incidentEventProcess(message string, emitterPID int) (int, string) {
	fields := eventFields(message, 2)
	if fields == nil {
		return 0, ""
	}
	process := strings.TrimSpace(fields[2])
	pid, err := strconv.Atoi(strings.TrimSpace(fields[1]))
	if err == nil && pid == 0 {
		pid, err = strconv.Atoi(strings.TrimSpace(fields[0]))
	}
	if err != nil || pid <= 0 || pid == emitterPID {
		return 0, process
	}
	return pid, process
}

// filterPackageMention accepts package tokens and Android private process names.
// A substring of a longer app ID does not establish ownership of a log line.
func filterPackageMention(text, pkg string) bool {
	if pkg == "" {
		return false
	}
	for offset := 0; offset < len(text); {
		n := strings.Index(text[offset:], pkg)
		if n < 0 {
			return false
		}
		start := offset + n
		end := start + len(pkg)
		if (start == 0 || !packageNameByte(text[start-1])) && (end == len(text) || !packageNameByte(text[end])) {
			return true
		}
		offset = end
	}
	return false
}

func packageNameByte(c byte) bool {
	return c == '.' || c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func foreignLogSubject(line, pkg string) bool {
	// Event payloads name the process before the exception text. A foreign
	// process can mention the target inside its exception message.
	_, proc := diagnosticEventSubject(line)
	return proc != "" && !isTargetProcess(pkg, proc)
}

// observe is called by the serialized logcat writer. Only log signals with
// process ownership evidence may dispatch a capture of the current screen.
func (l *liveIncidentCapture) observe(line string) {
	pid, when := logcatHeader(line)
	if pid <= 0 || when.IsZero() || when.Before(l.started) {
		return
	}
	header := liveLogPrefix.FindStringSubmatch(line)
	if len(header) == 0 {
		return
	}
	tag, message := header[1], header[2]
	if l.pids[pid] {
		l.signals.observe(pid, message, when)
	}
	if l.pids[pid] && !when.Before(l.lastDependency.At) {
		if exception := dependencyException.FindString(message); exception != "" {
			l.lastDependency = DependencySignal{At: when, PID: pid, Exception: exception}
		}
	}
	ev := IncidentScreenshot{IncidentAt: when, PID: pid, Signal: tag}
	switch tag {
	case "am_proc_start", "am_proc_died":
		// Events buffers encode [user, pid, process, ...]; am_proc_start
		// includes a uid between the pid and the process name.
		proc := 2
		if tag == "am_proc_start" {
			proc++
		}
		pid, process := eventProcess(message, proc)
		if process == "" {
			return
		}
		delete(l.pids, pid)
		delete(l.pendingFatal, pid)
		if tag == "am_proc_start" && pid > 0 && l.target(process) {
			l.pids[pid] = true
		}
		return
	case "am_crash", "am_anr":
		pid, process := incidentEventProcess(message, pid)
		if !l.target(process) {
			return
		}
		ev.PID = pid
		ev.process = process
		ev.Kind = "anr"
		if tag == "am_crash" {
			ev.Kind = "java_crash"
			lower := strings.ToLower(message)
			if strings.Contains(lower, ",native crash,") || strings.Contains(lower, "segmentation fault") {
				ev.Kind = "native_crash"
			}
		}
	case "ActivityManager":
		if m := liveStart.FindStringSubmatch(message); len(m) > 0 {
			child, _ := strconv.Atoi(m[1])
			delete(l.pids, child)
			delete(l.pendingFatal, child)
			if l.target(m[2]) {
				l.pids[child] = true
			}
			return
		}
		if m := liveDeath.FindStringSubmatch(message); len(m) > 0 {
			dead, _ := strconv.Atoi(m[1])
			delete(l.pids, dead)
			delete(l.pendingFatal, dead)
			return
		}
		text, ok := strings.CutPrefix(message, "ANR in ")
		if !ok {
			return
		}
		process := strings.FieldsFunc(text, func(r rune) bool { return r == ' ' || r == '(' || r == '/' })
		if len(process) == 0 || !l.target(process[0]) {
			return
		}
		ev.Kind, ev.PID = "anr", 0
		ev.process = process[0]
	case "AndroidRuntime":
		ev.thread = strings.Fields(line)[2]
		ev.Kind = "java_crash"
		if strings.HasPrefix(message, "FATAL EXCEPTION:") {
			if !l.pids[pid] {
				for key, t := range l.pendingFatal {
					if when.Sub(t) > 2*time.Second {
						delete(l.pendingFatal, key)
					}
				}
				l.pendingFatal[pid] = when
				return
			}
		} else {
			m := liveProcess.FindStringSubmatch(message)
			if len(m) == 0 {
				l.observeStack(pid, ev.thread, when, message)
				return
			}
			reported, _ := strconv.Atoi(m[2])
			at, ok := l.pendingFatal[pid]
			delete(l.pendingFatal, pid)
			if pid != reported || !l.target(m[1]) {
				delete(l.pids, pid)
				return
			}
			l.pids[pid] = true
			if !ok || when.Before(at) || when.Sub(at) > 2*time.Second {
				l.mu.Lock()
				if i, exists := l.stackRecords[pid]; exists && l.records[i].thread == ev.thread && when.Sub(l.records[i].IncidentAt) >= 0 && when.Sub(l.records[i].IncidentAt) <= 2*time.Second {
					l.records[i].process = m[1]
				}
				l.mu.Unlock()
				return
			}
			ev.process = m[1]
			ev.IncidentAt = at
		}
	case "libc":
		if !l.pids[pid] || !strings.HasPrefix(message, "Fatal signal ") {
			return
		}
		ev.Kind = "native_crash"
	case "DEBUG":
		m := liveNative.FindStringSubmatch(message)
		if len(m) == 0 || !l.target(m[2]) {
			return
		}
		ev.Kind = "native_crash"
		ev.PID, _ = strconv.Atoi(m[1])
		ev.process = m[2]
	default:
		return
	}
	ev.SourceLine = trimDiagnosticLine(redactDiagnosticLine(line))
	l.register(ev)
}

// Independent system tags may describe the same occurrence. Keep separate
// events from the same authoritative signal unless timestamp and PID coincide.
func (l *liveIncidentCapture) register(ev IncidentScreenshot) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.records) - 1; i >= 0; i-- {
		prev := &l.records[i]
		delta := ev.IncidentAt.Sub(prev.IncidentAt)
		if delta > 3*time.Second {
			break
		}
		if delta < -3*time.Second || prev.Kind != ev.Kind || (prev.PID != 0 && ev.PID != 0 && prev.PID != ev.PID) {
			continue
		}
		if seen, ok := l.sources[i][ev.Signal]; ok {
			if seen.Equal(ev.IncidentAt) {
				// A new fatal header after the previous block's stack starts
				// another candidate, even at the same clock tick.
				if ev.Signal == "AndroidRuntime" && prev.Stack != "" {
					break
				}
				return
			}
			break
		}
		if prev.PID == 0 {
			prev.PID = ev.PID
		}
		if ev.process != "" {
			prev.process = ev.process
		}
		if ev.thread != "" {
			prev.thread = ev.thread
			l.stackRecords[ev.PID] = i
		}
		l.sources[i][ev.Signal] = ev.IncidentAt
		return
	}
	index := len(l.records)
	ev.Status = "disabled"
	l.records = append(l.records, ev)
	l.sources = append(l.sources, map[string]time.Time{ev.Signal: ev.IncidentAt})
	if l.directory == "" {
		return
	}
	if ev.Kind == "java_crash" {
		l.stackRecords[ev.PID] = index
		// AndroidRuntime emits the exception and frames immediately after
		// FATAL / Process. Allow the adjoining lines to form the stack key.
		l.wait.Add(1)
		time.AfterFunc(100*time.Millisecond, func() {
			defer l.wait.Done()
			l.mu.Lock()
			defer l.mu.Unlock()
			// Timers may wake in a different order when logcat supplies several
			// occurrences in a burst. Allocate same-second names in event order.
			for j := l.nextCrash; j <= index; j++ {
				if l.records[j].Kind == "java_crash" {
					l.publishLocked(j)
				}
			}
			l.nextCrash = max(l.nextCrash, index+1)
		})
		return
	}
	l.publishLocked(index)
}

func (l *liveIncidentCapture) observeStack(pid int, thread string, at time.Time, message string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	i, ok := l.stackRecords[pid]
	if !ok {
		return
	}
	r := &l.records[i]
	if r.thread != thread || r.IncidentAt.After(at) || at.Sub(r.IncidentAt) > 2*time.Second || len(r.Stack)+len(message) >= 128<<10 {
		return
	}
	if r.Stack == "" {
		if message == "" || message == "Shutting down VM" {
			return
		}
	} else if !strings.HasPrefix(message, "at ") && !strings.HasPrefix(message, "Caused by:") && !strings.HasPrefix(message, "Suppressed:") && !strings.HasPrefix(message, "... ") {
		return
	}
	if strings.HasPrefix(message, "at ") {
		message = "\t" + message
	}
	line := redactDiagnosticLine(message) + "\n"
	r.Stack += line
	if r.ArchiveDir != "" {
		if r.StackKey == "" {
			r.StackKey = crashStackKey(strings.Split(r.Stack, "\n"))
		}
		if err := appendIncidentText(filepath.Join(l.directory, r.ArchiveDir, "crash.log"), line); err != nil {
			r.ArchiveError = err.Error()
		}
	}
}

func (l *liveIncidentCapture) publishLocked(index int) {
	record := &l.records[index]
	local := incidentLocalTime(record.IncidentAt)
	stamp := local.Format("2006-01-02 15:04:05")
	if record.Kind == "java_crash" {
		record.StackKey = crashStackKey(strings.Split(record.Stack, "\n"))

	}
	name, err := reserveIncidentDirectory(l.directory, record.Kind, local)
	if err != nil {
		record.ArchiveError, record.Status = err.Error(), "archive_failed"
		return
	}
	record.ArchiveDir = name

	kind, text := "crash", "CRASH"
	msg := record.Stack
	if msg == "" {
		msg = record.SourceLine
	}
	detail := "Long Msg: " + msg
	process := record.process
	if process == "" {
		process = l.packageName
	}
	if record.Kind == "anr" {
		kind, text = "anr", "ANR"
		detail = fmt.Sprintf("NOT RESPONDING: %s (pid %d) (stat %s)", process, record.PID, msg)
	}
	content := fmt.Sprintf("%s: %s (pid %d) (dump time: %s)\n%s%s\n", text, process, record.PID, stamp, incidentBuildInfo(), detail)
	path := filepath.Join(l.directory, name)
	if err := writeAtomic(filepath.Join(path, kind+".log"), []byte(content), 0644); err != nil {
		record.ArchiveError = err.Error()
	}
	if record.Kind == "anr" && l.collectANR != nil {
		pid := record.PID
		l.wait.Add(1)
		go func() {
			defer l.wait.Done()
			ctx, cancel := context.WithTimeout(context.Background(), anrAttachmentTimeout)
			defer cancel()
			if err := l.collectANR(ctx, path, pid); err != nil {
				l.mu.Lock()
				l.records[index].ArchiveError = strings.TrimSpace(l.records[index].ArchiveError + " " + err.Error())
				l.mu.Unlock()
			}
		}()
	}
	if l.source == nil {
		return
	}
	select {
	case l.slots <- struct{}{}:
		l.records[index].Status = "pending"
		l.wait.Add(1)
		go l.capture(index, *record)
	default:
		l.records[index].Status = "busy"
	}
}

func (l *liveIncidentCapture) capture(index int, ev IncidentScreenshot) {
	defer l.wait.Done()
	defer func() { <-l.slots }()
	ctx, cancel := context.WithTimeout(context.Background(), finalScreenshotTimeout)
	data, at, from, err := l.incidentFrame(ctx, ev)
	cancel()
	if err == nil && from == "expired_cache" {
		l.mu.Lock()
		l.records[index].Status, l.records[index].FrameSource = from, from
		l.mu.Unlock()
		return
	}
	filename := "crash.png"
	if ev.Kind == "anr" {
		filename = "anr.png"
	}
	path := filepath.Join(l.directory, ev.ArchiveDir, filename)
	if err == nil && !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		err = fmt.Errorf("screenshot is not PNG")
	}
	if err == nil {
		err = writeAtomic(path, data, 0644)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	record := &l.records[index]
	record.FrameSource = from
	if err != nil {
		record.Status, record.Error = "failed", err.Error()
		return
	}
	record.Status, record.Path, record.CapturedAt = "captured", path, at
}

func appendIncidentText(path, text string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// Android launches the static agent without TZ. Query the device's UTC
// offset for the incident's instant, including applicable daylight saving.
func incidentLocalTime(at time.Time) time.Time {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "/system/bin/date", "-d", "@"+strconv.FormatInt(at.Unix(), 10), "+%z").Output()
	if err == nil {
		if t, err := time.Parse("-0700", strings.TrimSpace(string(raw))); err == nil {
			return at.In(t.Location())
		}
	}
	return at.In(time.Local)
}

func reserveIncidentDirectory(root, kind string, at time.Time) (string, error) {
	prefix := "crash_"
	if kind == "anr" {
		prefix = "anr_"
	}
	base := prefix + incidentLocalTime(at).Format("20060102_150405")
	// Keep the historical seconds-only name for the first occurrence. A
	// collision uses the actual event milliseconds, with an ordinal only if
	// multiple independent events also share that millisecond.
	precise := fmt.Sprintf("%s_%03d", base, at.Nanosecond()/1e6)
	for n := 0; ; n++ {
		name := base
		if n == 1 {
			name = precise
		} else if n > 1 {
			name = fmt.Sprintf("%s_%d", precise, n)
		}
		err := os.Mkdir(filepath.Join(root, name), 0755)
		if !os.IsExist(err) {
			return name, err
		}
	}
}

var incidentBuildInfo = sync.OnceValue(func() string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var b strings.Builder
	for _, p := range [][2]string{{"ro.build.fingerprint", "Build Label"}, {"ro.build.date.utc", "Build Time"}} {
		out, err := exec.CommandContext(ctx, "/system/bin/getprop", p[0]).Output()
		if value := strings.TrimSpace(string(out)); err == nil && value != "" {
			if p[1] == "Build Time" {
				if secs, e := strconv.ParseInt(value, 10, 64); e == nil {
					value = strconv.FormatInt(secs*1000, 10)
				}
			}
			fmt.Fprintf(&b, "%s: %s\n", p[1], value)
		}
	}
	return b.String()
})
