package runner

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestIncidentCheckUsesTargetWindowAndFullSignature(t *testing.T) {
	sources := map[string]DiagnosticSourceState{
		"crash_buffer": {Available: true}, "event_buffer": {Available: true}, "exit_info": {Available: true},
	}
	frame := "at example.Handler.run(Handler.java:42)"
	errText := "java.lang.IllegalStateException: unavailable"
	fingerprint := javaIssueFingerprint([]string{errText, frame})
	logs := func(pkg, at, frame string) string {
		var out strings.Builder
		for _, line := range []string{"FATAL EXCEPTION: main", "Process: " + pkg + ", PID: 100", errText, frame} {
			fmt.Fprintf(&out, "%s 100 100 E AndroidRuntime: %s\n", at, line)
		}
		return out.String()
	}
	for _, tc := range []struct {
		name, log, expected string
		complete            bool
	}{
		{"same", logs("example.target", "101.000", frame), "same_signature", true},
		{"different frame", logs("example.target", "101.000", "at example.Other.run(Other.java:1)"), "other_incident", true},
		{"earlier occurrence", logs("example.target", "95.000", frame), "reached_without_observed_incident", true},
		{"overlapping collector tolerance", logs("example.target", "99.000", frame), "insufficient_evidence", true},
		{"wrong package", logs("example.foreign", "101.000", frame), "reached_without_observed_incident", true},
		{"missing stack", logs("example.target", "101.000", ""), "insufficient_evidence", true},
		{"unavailable collectors", "", "insufficient_evidence", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capture := diagnosticCapture{IncidentLog: tc.log}
			if tc.complete {
				capture.Sources = sources
			}
			got := checkJavaCapture(capture, "example.target", fingerprint, time.Unix(100, 0), time.Unix(102, 0))
			if got.Status != tc.expected {
				t.Fatalf("got %+v, want %s", got, tc.expected)
			}
		})
	}
}
