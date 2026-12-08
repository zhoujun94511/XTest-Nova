package runner

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestANRBugreportPaths(t *testing.T) {
	zpath := filepath.Join(t.TempDir(), "system report.zip")
	zfile, err := os.Create(zpath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zfile)
	entry, err := zw.Create("bugreport.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintln(entry, "device report"); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zfile.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		sdk, result string
		pid         int
		fail        bool
	}{
		{"28", "anr_bugreport.txt", 305, false},
		{"28", "", 999, true}, // no matching process block
		{"28", "", 0, true},
		{"29", "anr_bugreport.zip", 0, false},
		{"bad-sdk", "", 305, true},
	} {
		t.Run(fmt.Sprintf("%s_%d", tc.sdk, tc.pid), func(t *testing.T) {
			dir := t.TempDir()
			command := func(c context.Context, name string, args ...string) *exec.Cmd {
				cmd := exec.CommandContext(c, os.Args[0], "-test.run=^TestANRAttachmentSubprocess$")
				cmd.Env = append(os.Environ(), "NOVA_ANR_COMMAND="+strings.Join(append([]string{name}, args...), " "), "NOVA_ANR_SDK="+tc.sdk, "NOVA_ANR_ZIP="+zpath)
				return cmd
			}
			err := collectANRWith(context.Background(), dir, tc.pid, command)
			if (err != nil) != tc.fail {
				t.Fatalf("failure=%t err=%v", tc.fail, err)
			}
			var report anrAttachmentReport
			raw, err := os.ReadFile(filepath.Join(dir, "anr_attachments.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &report); err != nil {
				t.Fatal(err)
			}
			if report.Meminfo != "meminfo.txt" || report.Bugreport != tc.result || (report.BugreportError != "") != tc.fail {
				t.Fatalf("status=%+v", report)
			}
			files := []string{"meminfo.txt"}
			if tc.result != "" {
				files = append(files, tc.result)
			}
			files = append(files, "anr_attachments.json")
			if got := archivedANRAttachments(dir); !reflect.DeepEqual(got, files) {
				t.Fatalf("files=%v", got)
			}
			if tc.result == "" {
				return
			}
			data, err := os.ReadFile(filepath.Join(dir, tc.result))
			if err != nil {
				t.Fatal(err)
			}
			if tc.sdk == "28" {
				if string(data) != "----- pid 305 at 2026-11-24 -----\ntarget thread\n----- end 305 -----\n" {
					t.Fatalf("trace=%q", data)
				}
			} else {
				original, err := os.ReadFile(zpath)
				if err != nil || !bytes.Equal(data, original) {
					t.Fatal("published ZIP differs from bugreportz")
				}
			}
		})
	}
}

func TestANRAttachmentSubprocess(t *testing.T) {
	switch os.Getenv("NOVA_ANR_COMMAND") {
	case "":
		return
	case "dumpsys meminfo":
		fmt.Println("Applications Memory Usage")
	case "getprop ro.build.version.sdk":
		fmt.Println(os.Getenv("NOVA_ANR_SDK"))
	case "bugreportz":
		fmt.Println("OK:" + os.Getenv("NOVA_ANR_ZIP"))
	case "bugreport":
		fmt.Println("----- pid 3051 at x -----\nother thread\n----- end 3051 -----\n----- pid 305 at 2026-11-24 -----\ntarget thread\n----- end 305 -----\nother diagnostics")
	default:
		os.Exit(2)
	}
	os.Exit(0)
}
