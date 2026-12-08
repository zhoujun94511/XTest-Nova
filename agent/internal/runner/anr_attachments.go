package runner

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The budget includes waiting for Android's single dumpstate service.
const anrAttachmentTimeout = 3 * time.Minute

var bugreportSlot = make(chan struct{}, 1)

type anrCommand func(context.Context, string, ...string) *exec.Cmd

type anrAttachmentReport struct {
	SDK            int    `json:"sdk,omitempty"`
	PID            int    `json:"pid,omitempty"`
	Meminfo        string `json:"meminfo,omitempty"`
	MeminfoError   string `json:"meminfoError,omitempty"`
	Bugreport      string `json:"bugreport,omitempty"`
	BugreportError string `json:"bugreportError,omitempty"`
}

func collectANRAttachments(ctx context.Context, directory string, pid int) error {
	return collectANRWith(ctx, directory, pid, exec.CommandContext)
}

func collectANRWith(ctx context.Context, directory string, pid int, command anrCommand) error {
	ctx, cancel := context.WithTimeout(ctx, anrAttachmentTimeout)
	defer cancel()
	report := anrAttachmentReport{PID: pid}
	memCtx, cancelMem := context.WithTimeout(ctx, 10*time.Second)
	memErr := writeANRFile(directory, "meminfo.txt", func(f *os.File) error {
		cmd := command(memCtx, "dumpsys", "meminfo")
		cmd.Stdout = f
		if err := cmd.Run(); err != nil {
			return err
		}
		// Some vendor dumpsys implementations return a textual denial with
		// a successful exit status.
		var header [512]byte
		n, err := f.ReadAt(header[:], 0)
		if err != nil && err != io.EOF {
			return err
		}
		if n == 0 || strings.Contains(strings.ToLower(string(header[:n])), "permission denial") {
			return errors.New("dumpsys meminfo returned no accessible memory report")
		}
		return nil
	})
	cancelMem()
	if memErr != nil {
		report.MeminfoError = memErr.Error()
	} else {
		report.Meminfo = "meminfo.txt"
	}
	sdk, name, bugErr := captureANRBugreport(ctx, directory, pid, command)
	report.SDK, report.Bugreport = sdk, name
	if bugErr != nil {
		report.BugreportError = bugErr.Error()
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err == nil {
		err = writeAtomic(filepath.Join(directory, "anr_attachments.json"), append(data, '\n'), 0600)
	}
	return errors.Join(memErr, bugErr, err)
}

func captureANRBugreport(ctx context.Context, dir string, pid int, command anrCommand) (int, string, error) {
	value, err := command(ctx, "getprop", "ro.build.version.sdk").Output()
	if err != nil {
		return 0, "", fmt.Errorf("get Android SDK: %w", err)
	}
	sdk, err := strconv.Atoi(strings.TrimSpace(string(value)))
	if err != nil || sdk < 1 {
		return 0, "", fmt.Errorf("invalid Android SDK %q", strings.TrimSpace(string(value)))
	}
	if sdk < 29 && pid <= 0 {
		return sdk, "", errors.New("legacy ANR trace requires a confirmed process ID")
	}
	select {
	case bugreportSlot <- struct{}{}:
		defer func() { <-bugreportSlot }()
	case <-ctx.Done():
		return sdk, "", ctx.Err()
	}
	name := "anr_bugreport.zip"
	if sdk < 29 {
		name = "anr_bugreport.txt"
	}
	err = writeANRFile(dir, name, func(f *os.File) error {
		if sdk < 29 {
			return captureLegacyTrace(ctx, command, pid, f)
		}
		out, err := command(ctx, "bugreportz").Output()
		if err != nil {
			return fmt.Errorf("bugreportz: %w", err)
		}
		for _, line := range strings.Split(string(out), "\n") {
			path, ok := strings.CutPrefix(strings.TrimSpace(line), "OK:")
			if ok && filepath.IsAbs(path) && strings.EqualFold(filepath.Ext(path), ".zip") {
				return copyBugreportZip(ctx, path, f)
			}
		}
		return fmt.Errorf("bugreportz did not return a ZIP: %.256s", strings.TrimSpace(string(out)))
	})
	if err != nil {
		return sdk, "", err
	}
	return sdk, name, nil
}

func copyBugreportZip(ctx context.Context, path string, dest *os.File) error {
	source, err := os.Open(path)
	if err != nil {
		return err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("bugreportz output is not a regular file")
	}
	if _, err := zip.NewReader(source, info.Size()); err != nil {
		return fmt.Errorf("invalid bugreport ZIP: %w", err)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := io.CopyN(dest, source, 1<<20); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func captureLegacyTrace(ctx context.Context, command anrCommand, pid int, dest io.Writer) error {
	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := command(cmdCtx, "bugreport")
	r, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	err = extractANRTrace(r, dest, pid)
	cancel() // The remainder of the full report is outside the target trace.
	_ = r.Close()
	_ = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func extractANRTrace(source io.Reader, dest io.Writer, pid int) error {
	begin := fmt.Sprintf("----- pid %d at ", pid)
	end := fmt.Sprintf("----- end %d -----", pid)
	scanner := bufio.NewScanner(source)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	inTrace := false
	for scanner.Scan() {
		line := scanner.Text()
		header := strings.TrimSpace(line)
		if strings.HasPrefix(header, "----- pid ") {
			if inTrace {
				break
			}
			inTrace = strings.HasPrefix(header, begin)
		}
		if inTrace {
			if _, err := fmt.Fprintln(dest, line); err != nil {
				return err
			}
			if header == end {
				return nil
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return fmt.Errorf("bugreport contains no complete trace for PID %d", pid)
}

func writeANRFile(directory, name string, fill func(*os.File) error) error {
	f, err := os.CreateTemp(directory, ".anr-part-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = fill(f)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	return os.Rename(f.Name(), filepath.Join(directory, name))
}

func archivedANRAttachments(dir string) []string {
	var files []string
	for _, name := range []string{"meminfo.txt", "anr_bugreport.txt", "anr_bugreport.zip", "anr_attachments.json"} {
		if info, err := os.Lstat(filepath.Join(dir, name)); err == nil && info.Mode().IsRegular() {
			files = append(files, name)
		}
	}
	return files
}
