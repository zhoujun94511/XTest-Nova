package recordreplay

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/zhoujun94511/xtest-nova/agent/internal/perflog"
	"io"
	"os"
	"time"
)

func (m *Manager) startReplayPerf(ctx context.Context, pkg string) {
	m.mu.Lock()
	collector := m.perfCollector
	m.mu.Unlock()
	var err error
	if collector == nil {
		err = fmt.Errorf("performance collector unavailable")
	} else {
		var temp string
		if err = os.MkdirAll(m.root, 0755); err == nil {
			temp, err = os.MkdirTemp(m.root, ".replay-perf-")
		}
		if err == nil {
			m.replayPerfTemp = temp
			// Replay already owns the foreground. Use passive sampling so starting
			// collection cannot relaunch the app and discard the selected page.
			if factory, ok := collector.(perflog.SessionFactory); ok {
				collector = factory.NewPerformanceSession()
			}
			service := perflog.New(temp, struct{ perflog.Collector }{collector})
			m.replayPerf = service
			bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
			_, err = service.Start(bounded, pkg)
			cancel()
		}
	}
	if err != nil {
		m.mu.Lock()
		m.replay.PerformanceError = err.Error()
		m.mu.Unlock()
	}
}

func (m *Manager) stopReplayPerf() {
	if m.replayPerf == nil {
		return
	}
	bounded, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	state, err := m.replayPerf.Stop(bounded)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.replay.PerformanceError = err.Error()
		return
	}
	if state.Error != "" {
		m.replay.PerformanceError = state.Error
	}
	m.replay.PerformancePath = state.Path
	if state.SummaryPath != "" {
		data, readErr := os.ReadFile(state.SummaryPath)
		var summary perflog.Summary
		if readErr == nil {
			readErr = json.Unmarshal(data, &summary)
		}
		if readErr != nil {
			m.replay.PerformanceError = readErr.Error()
		} else {
			m.replay.PerformanceSummary = &summary
		}
	}
}

func copyReplayCSV(source, dest string) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, err = io.Copy(output, input)
	closeErr := output.Close()
	if err != nil {
		_ = os.Remove(dest)
		return err
	}
	return closeErr
}
