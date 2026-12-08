package screenrecord

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/artifacts"
	"github.com/zhoujun94511/xtest-nova/agent/internal/sessionpolicy"
)

type Manager struct {
	mu      sync.Mutex
	root    string
	current *recording
}

type recording struct {
	session     string
	command     *exec.Cmd
	done        chan struct{}
	waitErr     error // published by closing done
	stopMu      sync.Mutex
	interrupted bool
}

func (r *recording) running() bool {
	if r == nil {
		return false
	}
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}

func New(root string) *Manager  { return &Manager{root: root} }
func (m *Manager) Start() error { return m.StartForPackage("") }
func (m *Manager) StartForPackage(packageName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current.running() {
		return errors.New("screenrecord not closed")
	}
	if packageName == "" {
		packageName = "device.unknown"
	}
	if !sessionpolicy.ValidPackage(packageName) {
		return errors.New("invalid screenrecord package")
	}
	session, err := artifacts.NewDeviceSession(m.root, packageName, "ScreenRecord")
	if err != nil {
		return err
	}
	cmd := exec.Command("screenrecord", filepath.Join(session, "0.mp4"))
	if err := cmd.Start(); err != nil {
		_ = os.Remove(session)
		removeEmptyParents(filepath.Dir(session), m.root)
		return err
	}
	run := &recording{session: session, command: cmd, done: make(chan struct{})}
	m.current = run
	go func() {
		run.waitErr = cmd.Wait()
		close(run.done)
	}()
	return nil
}
func (run *recording) stopProcess() error {
	if run == nil {
		return nil
	}
	run.stopMu.Lock()
	defer run.stopMu.Unlock()
	if run.running() {
		run.interrupted = run.command.Process.Signal(os.Interrupt) == nil
		select {
		case <-run.done:
		case <-time.After(5 * time.Second):
			_ = run.command.Process.Kill()
			select {
			case <-run.done:
			case <-time.After(time.Second):
				return errors.New("screenrecord stop timed out")
			}
		}
	}
	return nil
}

// StopForShutdown only waits for the device process to stop. A recording's
// evidence can still be inspected through Stop after the process has exited.
func (m *Manager) StopForShutdown() error {
	m.mu.Lock()
	run := m.current
	m.mu.Unlock()
	return run.stopProcess()
}

func (m *Manager) Stop() ([]string, error) {
	m.mu.Lock()
	run := m.current
	m.mu.Unlock()
	if run == nil {
		return []string{}, nil
	}
	if err := run.stopProcess(); err != nil {
		return nil, err
	}
	if run.waitErr != nil && !run.expectedInterrupt() {
		return nil, fmt.Errorf("screenrecord process: %w", run.waitErr)
	}
	entries, err := os.ReadDir(run.session)
	if err != nil {
		return nil, err
	}
	files := make([]string, 0)
	for _, entry := range entries {
		if entry.Type().IsRegular() && filepath.Ext(entry.Name()) == ".mp4" {
			info, err := entry.Info()
			if err != nil {
				return nil, err
			}
			if info.Size() > 0 {
				files = append(files, filepath.Join(run.session, entry.Name()))
			}
		}
	}
	if len(files) == 0 {
		return nil, errors.New("screenrecord produced no nonempty MP4")
	}
	return files, nil
}

func (r *recording) expectedInterrupt() bool {
	r.stopMu.Lock()
	interrupted := r.interrupted
	r.stopMu.Unlock()
	var exited *exec.ExitError
	if !interrupted || !errors.As(r.waitErr, &exited) {
		return false
	}
	status, ok := exited.Sys().(syscall.WaitStatus)
	return ok && status.Signaled() && status.Signal() == os.Interrupt
}
func (m *Manager) Running() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.current.running() }

func removeEmptyParents(directory, root string) {
	root = filepath.Clean(root)
	for current := filepath.Clean(directory); current != root && current != filepath.Dir(current); current = filepath.Dir(current) {
		if err := os.Remove(current); err != nil {
			return
		}
	}
}
