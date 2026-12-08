package screenrecord

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestFinishedRecordingRequiresSuccessfulExitAndVideo(t *testing.T) {
	for _, item := range []struct {
		name, contents string
		exitErr        error
		wantError      bool
	}{
		{"no video", "", nil, true},
		{"empty video", "", nil, true},
		{"failed with partial file", "partial", errors.New("exit status 1"), true},
		{"successful recording", "video", nil, false},
	} {
		t.Run(item.name, func(t *testing.T) {
			manager := New(t.TempDir())
			done := make(chan struct{})
			close(done)
			manager.current = &recording{session: manager.root, done: done, waitErr: item.exitErr}
			if item.name != "no video" {
				if err := os.WriteFile(filepath.Join(manager.root, "0.mp4"), []byte(item.contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			files, err := manager.Stop()
			if (err != nil) != item.wantError || (!item.wantError && len(files) != 1) {
				t.Fatalf("files=%v err=%v", files, err)
			}
			if err := manager.StopForShutdown(); err != nil {
				t.Fatalf("completed process blocked shutdown: %v", err)
			}
		})
	}
}

func TestStartFailureRemovesSessionDirectory(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	manager := New(root)
	if err := manager.Start(); err == nil {
		t.Fatal("expected screenrecord start failure")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 || manager.Running() {
		t.Fatalf("failed start left state behind: entries=%d running=%v", len(entries), manager.Running())
	}
}

func TestIdleStopIsIdempotent(t *testing.T) {
	files, err := New(t.TempDir()).Stop()
	if err != nil || len(files) != 0 {
		t.Fatalf("idle stop returned files=%v err=%v", files, err)
	}
}

func TestConcurrentStopAndShutdownAreRaceFree(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "0.mp4"), []byte("video"), 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	close(done)
	manager := New(dir)
	manager.current = &recording{session: dir, done: done}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if files, err := manager.Stop(); err != nil || len(files) != 1 {
				t.Errorf("Stop() files=%v err=%v", files, err)
			}
		}()
		go func() {
			defer wg.Done()
			if err := manager.StopForShutdown(); err != nil {
				t.Errorf("StopForShutdown() err=%v", err)
			}
		}()
	}
	wg.Wait()
}
