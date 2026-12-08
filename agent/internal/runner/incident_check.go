package runner

import (
	"context"
	"strings"
	"time"
)

// IncidentCheckResult describes only the observed interval after the final
// verified input. A missing stack never establishes a signature match.
type IncidentCheckResult struct {
	Status              string    `json:"status"`
	From                time.Time `json:"from"`
	Through             time.Time `json:"through"`
	ObservedAt          time.Time `json:"observedAt,omitzero"`
	ExpectedFingerprint string    `json:"expectedFingerprint"`
	ObservedFingerprint string    `json:"observedFingerprint,omitempty"`
	Complete            bool      `json:"complete"`
}

func CheckJavaIncident(ctx context.Context, pkg, fingerprint string, from, through time.Time) IncidentCheckResult {
	ctx, cancel := context.WithTimeout(ctx, diagnosticsCollectionTimeout)
	defer cancel()
	capture := (osDiagnosticSource{}).Collect(ctx, pkg, from)
	return checkJavaCapture(capture, pkg, fingerprint, from, through)
}

func checkJavaCapture(capture diagnosticCapture, pkg, fingerprint string, from, through time.Time) IncidentCheckResult {
	capture.EndedAt = through
	d := analyzeDiagnostics(capture, pkg, from)
	result := IncidentCheckResult{Status: "insufficient_evidence", From: from, Through: through,
		ExpectedFingerprint: fingerprint, Complete: d.Complete}
	unidentified := false
	lines := strings.Split(d.ScopedLogcat, "\n")
	for _, occurrence := range archiveOccurrences(d) {
		at := archiveTime(occurrence.diagnosticIncident)
		if at.IsZero() || at.Before(from) || at.After(through) {
			unidentified = true
			continue
		}
		if occurrence.Kind == "java_crash" {
			occurrence.prepare(lines)
			if occurrence.FingerprintVersion != javaFingerprintVersion {
				unidentified = true
				continue
			}
			result.ObservedFingerprint = occurrence.Fingerprint
			if occurrence.Fingerprint == fingerprint {
				result.Status, result.ObservedAt = "same_signature", at
				return result
			}
		}
		result.Status, result.ObservedAt = "other_incident", at
	}
	if result.Status == "insufficient_evidence" && !unidentified && d.Complete && d.AbnormalExits == 0 {
		result.Status = "reached_without_observed_incident"
	}
	return result
}
