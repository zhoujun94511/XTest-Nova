package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func artifact(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestImportGoNativeAndLegacy(t *testing.T) {
	dir := t.TempDir()
	state := artifact(t, t.TempDir(), "snapshot.json", `{"package":"org.example","startedAt":"2026-01-01T00:00:00Z","endedAt":"2026-01-01T00:01:00Z","stopReason":"frontier_exhausted"}`)
	artifact(t, dir, "graph.json", `{"states":[{"fingerprint":"r","semantic":"a"}],"edges":null}`)
	if _, err := importGoRun(dir, state, "s", "v"); err == nil {
		t.Fatal("missing steps accepted")
	}
	artifact(t, dir, "steps.json", "null")
	report, err := importGoRun(dir, state, "s", "v")
	if err != nil || report.GoQuality == nil || *report.GoQuality.ExecutedActions != 0 || *report.GoQuality.UniqueSemanticTransitions != 0 {
		t.Fatalf("legacy import: %+v, %v", report, err)
	}
	if _, err := importGoRun(dir, "", "s", "v"); err == nil {
		t.Fatal("missing default state accepted")
	}
	if err := os.Rename(state, filepath.Join(dir, "state.json")); err != nil {
		t.Fatal(err)
	}
	artifact(t, dir, "receipts.json", "[]")
	if _, err := importGoRun(dir, "", "s", "v"); err != nil {
		t.Fatal(err)
	}
	artifact(t, dir, "receipts.json", "{broken")
	if _, err := importGoRun(dir, "", "s", "v"); err == nil {
		t.Fatal("malformed optional receipts accepted")
	}
}

func TestImportRunnerOptionalCoverage(t *testing.T) {
	dir := t.TempDir()
	manifest := artifact(t, dir, "run.json", `{"config":{"package":"org.example"},"state":{"events":7}}`)
	report, err := importRunner(manifest, "case", "test")
	if err != nil || report.RunnerQuality == nil || report.RunnerQuality.Actions != 7 || report.RunnerQuality.ActivityCoverage != nil {
		t.Fatalf("manifest=%+v err=%v", report, err)
	}
	artifact(t, dir, "activity_coverage.json", `{"package":"org.example","observed":2,"declared":3,"covered":["a","b"],"coverageBasis":"android-package-manager","coveragePercent":66.7}`)
	report, err = importRunner(manifest, "case", "test")
	if err != nil || report.RunnerQuality.ActivityCoverage == nil || report.RunnerQuality.ActivityCoverage.Declared != 3 {
		t.Fatalf("coverage=%+v err=%v", report, err)
	}
}

func TestImportRunnerJudgesSidecarCoverageAgainstFinalState(t *testing.T) {
	dir := t.TempDir()
	manifest := artifact(t, dir, "run.json", `{"config":{"package":"org.example","businessActivities":["org.example/.B"]},"state":{"stopReason":"completed","manifestPath":"run.json"}}`)
	report, err := importRunner(manifest, "case", "test")
	if err != nil || report.Verdict.Status != "not_tested" {
		t.Fatalf("missing configured business measurements: %+v, %v", report.Verdict, err)
	}
	artifact(t, dir, "business_coverage.json", `{"package":"org.example","coverageBasis":"business-activities","declared":1,"covered":["org.example/.B"]}`)
	artifact(t, dir, "activity_coverage.json", `{"package":"org.example","coverageBasis":"requested-subset","declared":1,"uncovered":["org.example/.A"]}`)
	report, err = importRunner(manifest, "case", "test")
	if err != nil || report.Verdict.Status != "failed" || len(report.Verdict.Checkpoints) != 3 || report.Verdict.Checkpoints[1].Passed || !report.Verdict.Checkpoints[2].Passed {
		t.Fatalf("sidecar checkpoints: %+v, %v", report.Verdict, err)
	}
	artifact(t, dir, "business_coverage.json", `{"package":"other.app"}`)
	if _, err := importRunner(manifest, "case", "test"); err == nil {
		t.Fatal("accepted another package's business coverage")
	}
}

func TestImportRunnerBackfillsSemanticPageReturns(t *testing.T) {
	dir := t.TempDir()
	manifest := artifact(t, dir, "run.json", `{"config":{"package":"example"},"state":{"exploration":{"navigation":{"immediateReturns":7}}}}`)
	artifact(t, dir, "events.jsonl", `{"state":"navigation_sample","fromActivity":"Main","activity":"Main","from":"a","to":"b","fromSemantic":"A","toSemantic":"B","action":"open"}
{"state":"navigation_sample","fromActivity":"Main","activity":"Main","from":"b","to":"a","fromSemantic":"B","toSemantic":"A","action":"return","knownPathReplay":true}
{"state":"navigation_sample","fromActivity":"Main","activity":"Main","from":"a","to":"b","fromSemantic":"A","toSemantic":"B","action":"open","first":true}
{"state":"action_failed"}
{"state":"navigation_sample","fromActivity":"Main","activity":"Main","from":"b","to":"a","fromSemantic":"B","toSemantic":"A","action":"return"}`)
	r, err := importRunner(manifest, "case", "version")
	if err != nil {
		t.Fatal(err)
	}
	q := r.RunnerQuality.Navigation
	if q == nil || q.ImmediateReturns != 7 || q.SameActivityPages == nil ||
		q.SameActivityPages.ObservedNextActions != 1 || q.SameActivityPages.ImmediateReplayReturns != 1 {
		t.Fatalf("backfilled navigation %+v", q)
	}
}

func TestImportRunnerTruncatesProgressOnMissingObservationTime(t *testing.T) {
	dir := t.TempDir()
	manifest := artifact(t, dir, "run.json", `{"config":{"package":"example"},"state":{"startedAt":"1970-01-01T00:01:40Z"}}`)
	for _, tc := range []struct{ line, reason string }{
		{`{"state":"navigation_sample","fromSemantic":"C","toSemantic":"D"}`, "missing_navigation_time"},
		{`{"state":"navigation_sample"`, "malformed_event_record"},
	} {
		artifact(t, dir, "events.jsonl", `{"state":"navigation_sample","fromSemantic":"A","toSemantic":"B","fromActivity":"Main","time":101000}
{"state":"navigation_sample","fromSemantic":"B","toSemantic":"C","fromActivity":"Main","time":111000}
`+tc.line+`
{"state":"navigation_sample","fromSemantic":"D","toSemantic":"E","fromActivity":"Main","time":131000}
{"state":"completed","time":160000}`)
		r, err := importRunner(manifest, "case", "version")
		if err != nil {
			t.Fatal(err)
		}
		p := r.RunnerQuality.Progress
		if p == nil || p.TruncatedReason != tc.reason || p.ThroughMillis != 11000 || len(p.Checkpoints) != 1 || p.Checkpoints[0].SemanticStates != 2 {
			t.Fatalf("%s yielded %+v", tc.reason, p)
		}
	}
}

func TestImportRunnerRestoresSessionEndFromOwnedEvents(t *testing.T) {
	dir := t.TempDir()
	manifest := artifact(t, dir, "run.json", `{"config":{"package":"org.example"},"state":{"requestId":"run","stopReason":"app_crash","crashCount":2}}`)
	artifact(t, dir, "events.jsonl", `{"state":"completed","package":"org.example","requestId":"run","time":1000}`)
	report, err := importRunner(manifest, "trial", "")
	if err != nil || !report.Completed || report.Outcome.Target != "incident_observed" || report.Outcome.Engine != "no_error_observed" {
		t.Fatalf("archived session: %+v, %v", report.Outcome, err)
	}
	artifact(t, dir, "events.jsonl", `{"state":"completed","package":"another.app","requestId":"run","time":1000}`)
	if _, err := importRunner(manifest, "trial", ""); err == nil {
		t.Fatal("borrowed terminal reason from unrelated events")
	}
}

func TestImportHealthEndTimeAndFormats(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Minute)
	if h, err := importHealth("", "", dir, &start, &end, 90*time.Second); err != nil || h != nil {
		t.Fatalf("missing: %v %v", h, err)
	}
	first := `{"utc":"2026-01-01T00:00:00Z","attempts":0,"successes":0,"states":1,"steps":0}`
	last := `{"timestamp":"2026-01-01T00:01:00Z","attempts":3,"successes":2,"states":1,"steps":0}`
	artifact(t, dir, "health-samples.json", "["+first+","+last+"]")
	h, err := importHealth("", "", dir, &start, &end, 90*time.Second)
	if err != nil || h == nil || h.SuccessRate == nil || *h.SuccessRate != 2.0/3 || h.LongestStepAndStatePlateau == nil {
		t.Fatalf("auto health=%+v err=%v", h, err)
	}
	samples := artifact(t, dir, "samples.jsonl", first+"\n"+last+"\n")
	lateEnd := end.Add(time.Second)
	h, err = importHealth(samples, "", dir, &start, &lateEnd, 30*time.Second)
	if err != nil || h == nil || h.Totals.Steps != nil || h.LongestStepAndStatePlateau != nil {
		t.Fatalf("partial totals/gap: %+v %v", h, err)
	}
	totals := artifact(t, dir, "totals.json", `{"utc":"2026-01-01T00:01:01Z","attempts":5,"successes":4,"http503":1}`)
	h, err = importHealth(samples, totals, "", &start, &lateEnd, 90*time.Second)
	if err != nil || h == nil || h.Totals.HTTP503 == nil || *h.Totals.HTTP503 != 1 || *h.SuccessRate != 0.8 {
		t.Fatalf("explicit totals: %+v %v", h, err)
	}
	h, err = importHealth("", totals, "", &start, &end, 90*time.Second)
	if h != nil || err != nil {
		t.Fatalf("accepted mismatched snapshot: %+v %v", h, err)
	}
}
