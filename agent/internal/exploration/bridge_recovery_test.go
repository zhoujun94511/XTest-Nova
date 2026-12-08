package exploration

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/automation"
	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

type bridgeHierarchy struct {
	preflightErr error
	preflights   int
	captures     atomic.Int64
	disconnects  int
}

func (h *bridgeHierarchy) CheckHierarchyReady(context.Context) error {
	h.preflights++
	return h.preflightErr
}

func (h *bridgeHierarchy) Hierarchy(context.Context) (string, error) {
	if h.captures.Add(1) <= int64(h.disconnects) {
		return "", fmt.Errorf("read hierarchy: %w", automation.ErrUiAutomationDisconnected)
	}
	return sampleHierarchy, nil
}

func TestBridgePreflightRejectsBeforeTakingOwnership(t *testing.T) {
	h := &bridgeHierarchy{preflightErr: automation.ErrUiAutomationDisconnected}
	device := &fakeDevice{foreground: "com.example"}
	manager := New(h, device, device)
	coordinator := execution.NewCoordinator()
	manager.SetExecutionCoordinator(coordinator)
	config := Config{RequestID: "preflight", Package: "com.example", Execute: true}
	state, err := manager.Start(config)
	if !errors.Is(err, automation.ErrUiAutomationDisconnected) || state.Running || state.StartedAt != nil {
		t.Fatalf("start state=%+v err=%v", state, err)
	}
	if h.preflights != 1 || h.captures.Load() != 0 || len(device.commands) != 0 || len(manager.Receipts()) != 0 {
		t.Fatalf("preflights=%d captures=%d commands=%v receipts=%v", h.preflights, h.captures.Load(), device.commands, manager.Receipts())
	}
	if _, err := coordinator.Acquire("other", "other"); err != nil {
		t.Fatalf("rejected exploration retained ownership: %v", err)
	}
}

func TestBridgeRetriesResumeExploration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &bridgeHierarchy{disconnects: 6}
		device := &fakeDevice{foreground: "com.example"}
		manager := New(h, device, device)
		started := mustStartExploration(t, manager, Config{RequestID: "brief-disconnect", Package: "com.example", IntervalMillis: 100, Execute: true})
		defer manager.Stop(context.Background())
		time.Sleep(5500 * time.Millisecond)
		synctest.Wait()
		device.mu.Lock()
		commands := flattenCommands(device.commands)
		device.mu.Unlock()
		if !manager.State().Running || h.captures.Load() != 6 || len(commands) != 0 {
			t.Fatalf("disconnected state=%+v captures=%d commands=%v", manager.State(), h.captures.Load(), commands)
		}
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		resumed := manager.State()
		if !resumed.Running || resumed.Identity != started.Identity || resumed.Steps != 1 || resumed.LastAction == nil || resumed.LastAction.Type != "tap" {
			t.Fatalf("resumed state=%+v", resumed)
		}
		device.mu.Lock()
		commands = flattenCommands(device.commands)
		device.mu.Unlock()
		if len(commands) != 1 || commands[0] != "input tap 110 70" {
			t.Fatalf("commands=%v", commands)
		}
	})
}

func TestBridgePersistentDisconnectStopsWithoutRecoveryActions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := &bridgeHierarchy{disconnects: 100}
		device := &fakeDevice{foreground: "com.example"}
		manager := New(h, device, device)
		mustStartExploration(t, manager, Config{RequestID: "long-disconnect", Package: "com.example", Execute: true})
		defer manager.Stop(context.Background())
		time.Sleep(14 * time.Second)
		synctest.Wait()
		if !manager.State().Running {
			t.Fatalf("stopped before bridge retry deadline: %+v", manager.State())
		}
		time.Sleep(time.Second)
		synctest.Wait()
		state := manager.State()
		if state.Running || state.StopReason != automation.CodeUiAutomationDisconnected || state.Steps != 0 || len(device.commands) != 0 {
			t.Fatalf("state=%+v commands=%v", state, device.commands)
		}
	})
}
