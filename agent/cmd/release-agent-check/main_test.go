package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zhoujun94511/xtest-nova/agent/internal/runtimebundle"
)

// Exercise the same reader as the release gate against a freshly linked Agent.
// All mutations are in memory and cannot modify deliverables in dist.
func TestLinkedAgent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent")
	cmd := exec.Command("go", "build", "-mod=vendor", "-trimpath", "-buildvcs=false", "-o", path, "../xtest-nova-agent")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=arm64")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %s: %v", out, err)
	}
	image, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	bundle := runtimebundle.Embedded{}
	payload, err := bundle.Data("xtest-nova-companion.apk")
	if err != nil {
		t.Fatal(err)
	}
	assets := map[string][]byte{"companion": payload}
	if err := verify(image, "arm64", assets); err != nil {
		t.Fatal(err)
	}
	if err := verify(image, "arm", assets); err == nil || !strings.Contains(err.Error(), "ELF target") {
		t.Fatalf("mislabeled architecture: %v", err)
	}
	if err := verify(image[:8], "arm64", assets); err == nil {
		t.Fatal("accepted truncated image")
	}
	offset := bytes.Index(image, payload)
	if offset < 0 {
		t.Fatal("fixture has no embedded Companion")
	}
	image[offset+len(payload)/2] ^= 1
	// Appending the correct payload outside the load segments must not pass.
	image = append(image, payload...)
	if err := verify(image, "arm64", assets); err == nil || !strings.Contains(err.Error(), "embedded bytes") {
		t.Fatalf("corrupted component: %v", err)
	}
}

func TestARMv7BuildKeepsAndroidAlignmentAndDebugInfo(t *testing.T) {
	for _, tc := range []struct{ flags, wantErr string }{
		{"-R=16384", ""},
		{"-R=4096", "PT_LOAD alignment"},
		{"-R=16384 -w", "debug information"},
	} {
		t.Run(tc.flags, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "agent")
			cmd := exec.Command("go", "build", "-mod=vendor", "-trimpath", "-buildvcs=false", "-ldflags="+tc.flags, "-o", path, "../xtest-nova-agent")
			cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=arm", "GOARM=7")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("build fixture: %s: %v", out, err)
			}
			image, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			err = verify(image, "arm", nil)
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}
