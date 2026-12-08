package runner

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowRecoveryEventsSeparateRelaunchRequestsAndConfirmations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "events.jsonl")
	write := func(events string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(events), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"state":"started","windowRecoveryVersion":1}
{"state":"relaunch_requested"}
{"state":"relaunch_foreground_pending"}
{"state":"target_window_missing"}
{"state":"target_window_missing"}
{"state":"target_window_recovered","elapsedMillis":1250}
{"state":"completed","windowRecoveryVersion":1}`)
	_, _, live, _, err := parseEventLog(path)
	if err != nil {
		t.Fatal(err)
	}
	if live.RelaunchRequests != 1 || *live.CompletedRelaunches != 0 || *live.TargetWindowMisses != 2 || *live.TargetWindowRecoveries != 1 || *live.TargetWindowRecoveryMillis != 1250 {
		t.Fatalf("live: %+v", live)
	}

	write(`{"state":"started","package":"com.app","requestId":"old"}
{"state":"relaunch_requested"}
{"state":"relaunch_completed"}
{"state":"completed"}`)
	old, err := ReadArchivedWindowRecovery(dir, "com.app", "old")
	if err != nil || old.CompletedRelaunches == nil || *old.CompletedRelaunches != 1 || old.TargetWindowMisses != nil || old.TargetWindowRecoveries != nil || old.TargetWindowRecoveryMillis != nil {
		t.Fatalf("archive: %+v, %v", old, err)
	}
	if _, err := ReadArchivedWindowRecovery(dir, "another.app", "old"); err == nil {
		t.Fatal("accepted evidence from a different target")
	}
	write(`{"state":"relaunch_requested"}
{"state":"relaunch_foreground_pending"}`)
	old, err = ReadArchivedWindowRecovery(dir, "com.app", "old")
	if err != nil || old.CompletedRelaunches != nil {
		t.Fatalf("legacy request recorded as a restart: %+v, %v", old, err)
	}
}
