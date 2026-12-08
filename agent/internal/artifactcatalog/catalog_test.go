package artifactcatalog

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestListReturnsOnlyValidatedSessions(t *testing.T) {
	root := t.TempDir()
	valid := filepath.Join(root, "com.example.app", "Monkey", "20260911_120000")
	if err := os.MkdirAll(valid, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(valid, "run.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "bad", "Monkey", "not-a-session"), 0o755); err != nil {
		t.Fatal(err)
	}
	sessions, err := New(root).List("", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || len(sessions[0].Files) != 1 || sessions[0].Files[0].Name != "run.json" {
		t.Fatalf("unexpected catalog: %+v", sessions)
	}
}

func TestListFindsNewestBeyondFiveThousand(t *testing.T) {
	root := t.TempDir()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for index := 0; index < 5002; index++ {
		stamp := base.Add(time.Duration(index) * time.Second)
		pkg := "com.example.a"
		if index == 5001 {
			pkg = "com.example.z"
		}
		dir := filepath.Join(root, pkg, "Monkey", stamp.Format("20060102_150405"))
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(dir, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	for pkg, index := range map[string]int{"com.example.a": 5000, "": 5001} {
		sessions, err := New(root).List(pkg, "Monkey", 1)
		want := base.Add(time.Duration(index) * time.Second).Format("20060102_150405")
		if err != nil || len(sessions) != 1 || sessions[0].Name != want {
			t.Fatalf("filter=%q want=%s sessions=%+v err=%v", pkg, want, sessions, err)
		}
	}
}

func TestListRejectsTraversalFilters(t *testing.T) {
	catalog := New(t.TempDir())
	if _, err := catalog.List("../tmp", "", 20); err == nil {
		t.Fatal("expected package validation error")
	}
	if _, err := catalog.List("", "../Monkey", 20); err == nil {
		t.Fatal("expected kind validation error")
	}
}
