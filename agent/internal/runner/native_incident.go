package runner

import "time"

type diagnosticSignal struct {
	at   time.Time
	line string
}

func nativeSignalTag(d diagnosticIncident) string {
	if d.source == "exit_info" {
		return "exit_info"
	}
	if m := liveLogPrefix.FindStringSubmatch(d.Summary); len(m) > 0 {
		return m[1]
	}
	return ""
}

// Some event buffers replace the crashed PID with the reporting service's
// PID. A debuggerd process header or ApplicationExitInfo names both the
// process and the real PID. Use it only when all nearby named evidence agrees.
func resolveNativeEventPIDs(events []diagnosticIncident, exits []processExitRecord) {
	type identity struct {
		process string
		pid     int
		at      time.Time
		window  time.Duration
	}
	var candidates []identity
	for _, exit := range exits {
		if exit.ReasonCode == 5 && exit.PID > 0 {
			candidates = append(candidates, identity{exit.Process, exit.PID, exit.parsedTime, 2 * time.Second})
		}
	}
	for _, event := range events {
		if event.PID > 0 && nativeSignalTag(event) == "DEBUG" {
			if m := liveNative.FindStringSubmatch(event.Summary); len(m) > 0 {
				candidates = append(candidates, identity{m[2], event.PID, event.parsedTime, 500 * time.Millisecond})
			}
		}
	}
	for i := range events {
		e := &events[i]
		if e.PID > 0 || e.parsedTime.IsZero() {
			continue
		}
		h := liveLogPrefix.FindStringSubmatch(e.Summary)
		if len(h) == 0 || h[1] != "am_crash" {
			continue
		}
		_, process := eventProcess(h[2], 2)
		var pid int
		for _, c := range candidates {
			if process != c.process || e.parsedTime.Sub(c.at).Abs() > c.window {
				continue
			}
			if pid != 0 && pid != c.pid {
				pid = 0
				break
			}
			pid = c.pid
		}
		e.PID = pid
	}
}
