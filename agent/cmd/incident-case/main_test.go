package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/evidence"
	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
)

func TestExportJoinsSemanticActionToIndexedIncident(t *testing.T) {
	for _, mode := range []string{"complete", "extra input", "tampered artifact", "no stable fingerprint", "wrong endpoint"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "crash_1"), 0700); err != nil {
				t.Fatal(err)
			}
			at := time.Unix(100, 0).UTC()
			end := at.Add(time.Second)
			s := exploration.Step{StepID: "r:step-1", ObservationID: "o", Number: 1, From: "source", DispatchedAt: at.Add(10 * time.Millisecond), At: at.Add(30 * time.Millisecond),
				Action: exploration.Action{ID: "control", Type: "tap", Description: "trigger", X: 5, Y: 8}}
			encoded, _ := json.Marshal(s.Action)
			receipts := []execution.ActionReceipt{{StepID: s.StepID, ObservationID: s.ObservationID, SourceFingerprint: s.From, AcceptedAt: at, FinishedAt: &end, Status: execution.ReceiptExecuted, ActionFingerprint: fmt.Sprintf("%x", sha256.Sum256(encoded))}}
			issue := incident{Kind: "java_crash", FingerprintVersion: "java-stack/v2", Fingerprint: "0123456789abcdef12345678", Time: at.Add(40 * time.Millisecond)}
			issue.LastTap.StepID, issue.LastTap.Type, issue.LastTap.CommandResult = s.StepID, "tap", "succeeded"
			issue.LastTap.Activity, issue.LastTap.DispatchedAt = "example.app/.Entry", s.DispatchedAt.Add(time.Microsecond)
			issue.LastTap.X, issue.LastTap.Y = s.Action.X, s.Action.Y
			if mode == "extra input" {
				receipts = append(receipts, execution.ActionReceipt{StepID: "other", AcceptedAt: s.At, Status: execution.ReceiptFailed})
			}
			if mode == "no stable fingerprint" {
				issue.FingerprintVersion = ""
			}
			if mode == "wrong endpoint" {
				issue.LastTap.Activity = "example.app/.Other"
			}
			state := exploration.State{Package: "example.app", StartedAt: &at, EndedAt: &end, Identity: execution.Identity{SessionID: "test"}}
			var paths []string
			for name, value := range map[string]any{"state.json": state, "steps.json": []exploration.Step{s}, "receipts.json": receipts,
				"graph.json": exploration.Graph{States: []exploration.GraphState{{Fingerprint: s.From, Activity: "example.app/.Entry"}}}, "crash_1/incident.json": issue} {
				p := filepath.Join(dir, name)
				data, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(p, data, 0600); err != nil {
					t.Fatal(err)
				}
				paths = append(paths, p)
			}
			idx := evidence.Build(dir, state.Package, "", state.Identity, paths)
			if err := evidence.Write(filepath.Join(dir, "evidence.json"), idx); err != nil {
				t.Fatal(err)
			}
			if mode == "tampered artifact" {
				if err := os.WriteFile(filepath.Join(dir, "steps.json"), []byte("[]"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := exportCase(dir, "crash_1", 32)
			if mode != "complete" {
				if err == nil {
					t.Fatal("accepted incomplete evidence")
				}
				return
			}
			if err != nil || got.Verify() != nil || len(got.Actions) != 1 || got.Actions[0].Target.ContentDescription != "trigger" || got.Incident.Fingerprint != issue.Fingerprint {
				t.Fatalf("case %+v: %v", got, err)
			}
		})
	}
}
