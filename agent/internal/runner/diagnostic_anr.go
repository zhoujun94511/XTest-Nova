package runner

import (
	"strconv"
	"strings"
	"time"
)

func anrReportProcess(message string) string {
	text, ok := strings.CutPrefix(message, "ANR in ")
	if !ok {
		return ""
	}
	if end := strings.IndexAny(text, " (/\t"); end >= 0 {
		text = text[:end]
	}
	return text
}

// logcat renders lines from one multiline ActivityManager report with the
// same timestamp, PID, TID and tag. Keep its diagnostic body without admitting
// unrelated system_server output.
func anrRecordKey(line string) string {
	prefix, _, ok := strings.Cut(line, "ActivityManager:")
	if !ok {
		return ""
	}
	return prefix
}

type anrLogBlock struct{ key string }

func (b *anrLogBlock) observe(line, pkg string) (string, int) {
	key := anrRecordKey(line)
	if key == "" {
		return "", 0
	}
	header := liveLogPrefix.FindStringSubmatch(line)
	if len(header) == 0 || header[1] != "ActivityManager" {
		return "", 0
	}
	message := header[2]
	if target := anrReportProcess(message); target != "" {
		b.key = ""
		if isTargetProcess(pkg, target) {
			b.key = key
		}
	}
	if key != b.key {
		return "", 0
	}
	pidText, _ := strings.CutPrefix(message, "PID: ")
	pid := 0
	if pidText != message {
		pid, _ = strconv.Atoi(strings.TrimSpace(pidText))
	}
	return key, pid
}

// Pair the event-buffer notification with its separately emitted system
// report. This can take seconds while ActivityManager collects traces. Two
// event-buffer notifications are distinct occurrences, even for the same PID.
func mergeANRReports(observations []diagnosticIncident, reportPIDs map[string]int) []diagnosticIncident {
	unique := make([]diagnosticIncident, 0, len(observations))
	seen := map[string]int{}
	for _, obs := range observations {
		if obs.anrReportKey != "" {
			obs.PID = reportPIDs[obs.anrReportKey]
		}
		if obs.anrProcess != "" {
			if i, ok := seen[obs.Summary]; ok {
				unique[i].Sources = appendUnique(unique[i].Sources, obs.source)
				continue
			}
			seen[obs.Summary] = len(unique)
		}
		unique = append(unique, obs)
	}
	matches := make(map[int]int)
	eventsMatched := make(map[int]int)
	for r, report := range unique {
		if report.anrReportKey == "" {
			continue
		}
		match, count := -1, 0
		for i, event := range unique {
			if event.anrProcess != report.anrProcess || event.anrReportKey != "" || event.parsedTime.IsZero() || report.parsedTime.IsZero() {
				continue
			}
			if event.PID > 0 && report.PID > 0 && event.PID != report.PID {
				continue
			}
			if event.parsedTime.Sub(report.parsedTime).Abs() <= 3*time.Second {
				match, count = i, count+1
				eventsMatched[i]++
			}
		}
		if count == 1 {
			matches[r] = match
		}
	}
	merged := map[int]bool{}
	for r, i := range matches {
		if eventsMatched[i] != 1 {
			continue
		}
		report, event := unique[r], &unique[i]
		event.anrReportKey = report.anrReportKey
		event.Sources = appendUnique(event.Sources, report.source)
		event.Sources = appendUnique(event.Sources, report.Sources...)
		if event.PID == 0 {
			event.PID = report.PID
		}
		if report.parsedTime.Before(event.parsedTime) {
			event.Time, event.FirstSeenAt, event.parsedTime = report.Time, report.Time, report.parsedTime
		} else {
			event.LastSeenAt = report.Time
		}
		merged[r] = true
	}
	out := unique[:0]
	for i, obs := range unique {
		if !merged[i] {
			out = append(out, obs)
		}
	}
	return out
}
