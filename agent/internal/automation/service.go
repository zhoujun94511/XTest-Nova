package automation

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/platform"
)

type Manager struct {
	executor             platform.Executor
	timeout              time.Duration
	providers            []HierarchyProvider
	baseProviders        []HierarchyProvider
	shadowProvider       HierarchyProvider
	shadowSlot           chan struct{}
	novaMode                 string
	novaAddress              string
	novaToken                string
	lexiconPath              string
	novaActionUnsupportedGen uint64
	novaVisionUnsupportedGen uint64
	legacyEnabled        bool
	ownedPackage         string
	metricsMu            sync.RWMutex
	metrics              HierarchyDiagnostics
	mu                   sync.Mutex
	captureSlot          chan struct{}
	lifecycleMu          sync.Mutex
	hierarchyMu          sync.Mutex
	commandContext       context.CancelFunc
	running              bool
	owned                bool
	idleTimeout          time.Duration
	idleTimer            *time.Timer
	generation           uint64
	systemDumpUnreliable bool
	novaRetryAfter       time.Time
	bridgeRetry          bridgeBackoff
}

type bridgeBackoff struct {
	retryAt time.Time
	delay   time.Duration
}

func (b *bridgeBackoff) failed(now time.Time) {
	// Allow one immediate reacquisition, then space attempts across requests.
	b.retryAt = now.Add(b.delay)
	b.delay = min(8*time.Second, max(time.Second, 2*b.delay))
}

func (b *bridgeBackoff) pending(now time.Time) error {
	if remaining := b.retryAt.Sub(now); remaining > 0 {
		return fmt.Errorf("%w (next acquisition in %s)", ErrUiAutomationDisconnected, remaining.Round(time.Millisecond))
	}
	return nil
}

const (
	novaHostPackage     = "com.openatx.xtest.nova.uiautomator"
	novaTestPackage     = "com.openatx.xtest.nova.uiautomator.test"
	novaInstrumentation = novaTestPackage + "/.NovaInstrumentation"
)

func New(executor platform.Executor, timeout time.Duration, legacy ...bool) *Manager {
	client := &http.Client{Timeout: timeout}
	providers := []HierarchyProvider{newSystemDumpProvider(executor)}
	enabled := len(legacy) > 0 && legacy[0]
	if enabled {
		providers = append(providers, newLegacyRPCProvider(client))
	}
	manager := NewWithProviders(executor, timeout, providers...)
	manager.legacyEnabled = enabled
	return manager
}

func NewWithProviders(executor platform.Executor, timeout time.Duration, providers ...HierarchyProvider) *Manager {
	base := append([]HierarchyProvider(nil), providers...)
	return &Manager{executor: executor, timeout: timeout, providers: append([]HierarchyProvider(nil), base...), baseProviders: base, shadowSlot: make(chan struct{}, 1), captureSlot: make(chan struct{}, 1), novaMode: "system", novaAddress: "127.0.0.1:9009", idleTimeout: 3 * time.Hour, metrics: HierarchyDiagnostics{Providers: map[string]ProviderMetrics{}}}
}

type ProviderMetrics struct {
	Attempts            uint64          `json:"attempts"`
	Successes           uint64          `json:"successes"`
	Failures            uint64          `json:"failures"`
	EmptyTrees          uint64          `json:"emptyTrees"`
	ConsecutiveFailures uint64          `json:"consecutiveFailures"`
	LastDurationMillis  int64           `json:"lastDurationMillis"`
	TotalDurationMillis int64           `json:"totalDurationMillis"`
	LastBytes           int             `json:"lastBytes"`
	LastNodes           int             `json:"lastNodes"`
	LastError           string          `json:"lastError,omitempty"`
	LastCapturedAt      time.Time       `json:"lastCapturedAt,omitempty"`
	FingerprintSamples  uint64          `json:"fingerprintSamples"`
	FingerprintChanges  uint64          `json:"fingerprintChanges"`
	LastFingerprint     string          `json:"lastFingerprint,omitempty"`
	DurationBuckets     DurationBuckets `json:"durationBuckets"`
}

type DurationBuckets struct {
	UpTo100Millis  uint64 `json:"le100ms"`
	UpTo250Millis  uint64 `json:"le250ms"`
	UpTo500Millis  uint64 `json:"le500ms"`
	UpTo1000Millis uint64 `json:"le1000ms"`
	UpTo3000Millis uint64 `json:"le3000ms"`
	Over3000Millis uint64 `json:"gt3000ms"`
}

type HierarchyDiagnostics struct {
	LastSource                              string                     `json:"lastSource,omitempty"`
	Fallbacks                               uint64                     `json:"fallbacks"`
	ShadowComparisons                       uint64                     `json:"shadowComparisons"`
	ShadowExactMatches                      uint64                     `json:"shadowExactMatches"`
	ShadowStructureMatches                  uint64                     `json:"shadowStructureMatches"`
	ShadowFingerprintMatches                uint64                     `json:"shadowFingerprintMatches"`
	ShadowSkippedBusy                       uint64                     `json:"shadowSkippedBusy"`
	LastShadowNodeDelta                     int                        `json:"lastShadowNodeDelta"`
	LastShadowByteDelta                     int                        `json:"lastShadowByteDelta"`
	LastShadowStructureMatch                bool                       `json:"lastShadowStructureMatch"`
	LastShadowFingerprintMatch              bool                       `json:"lastShadowFingerprintMatch"`
	LastShadowAttributeMatches              map[string]bool            `json:"lastShadowAttributeMatches,omitempty"`
	LastShadowMatchedNodes                  int                        `json:"lastShadowMatchedNodes"`
	LastShadowUnmatchedPrimaryNodes         int                        `json:"lastShadowUnmatchedPrimaryNodes"`
	LastShadowUnmatchedShadowNodes          int                        `json:"lastShadowUnmatchedShadowNodes"`
	LastShadowAttributeMismatches           map[string]int             `json:"lastShadowAttributeMismatches,omitempty"`
	LastShadowPackageNodeDeltas             map[string]int             `json:"lastShadowPackageNodeDeltas,omitempty"`
	LastShadowUnmatchedPrimaryPackageCounts map[string]int             `json:"lastShadowUnmatchedPrimaryPackageCounts,omitempty"`
	LastShadowUnmatchedShadowPackageCounts  map[string]int             `json:"lastShadowUnmatchedShadowPackageCounts,omitempty"`
	Providers                               map[string]ProviderMetrics `json:"providers"`
}

func (m *Manager) ConfigureNova(mode, address string) error {
	if mode != "system" && mode != "shadow" && mode != "nova" {
		return fmt.Errorf("hierarchy provider must be system, shadow, or nova")
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil || port == "" {
		return fmt.Errorf("invalid nova UiAutomator address %q", address)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("nova UiAutomator address must use a loopback IP")
	}
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return fmt.Errorf("cannot change hierarchy provider while UiAutomator is running")
	}
	m.novaMode = mode
	m.novaAddress = address
	return nil
}

func (m *Manager) SetLexiconPath(path string) {
	m.mu.Lock()
	m.lexiconPath = strings.TrimSpace(path)
	m.mu.Unlock()
}

func (m *Manager) hierarchyDiagnostics() HierarchyDiagnostics {
	m.metricsMu.RLock()
	defer m.metricsMu.RUnlock()
	result := m.metrics
	result.Providers = make(map[string]ProviderMetrics, len(m.metrics.Providers))
	for name, value := range m.metrics.Providers {
		result.Providers[name] = value
	}
	result.LastShadowAttributeMatches = cloneBoolMap(m.metrics.LastShadowAttributeMatches)
	result.LastShadowAttributeMismatches = cloneIntMap(m.metrics.LastShadowAttributeMismatches)
	result.LastShadowPackageNodeDeltas = cloneIntMap(m.metrics.LastShadowPackageNodeDeltas)
	result.LastShadowUnmatchedPrimaryPackageCounts = cloneIntMap(m.metrics.LastShadowUnmatchedPrimaryPackageCounts)
	result.LastShadowUnmatchedShadowPackageCounts = cloneIntMap(m.metrics.LastShadowUnmatchedShadowPackageCounts)
	return result
}

// Diagnostics is intentionally returned as any so the HTTP layer can expose
// observability without importing automation's internal metric types.
func (m *Manager) Diagnostics() any { return m.hierarchyDiagnostics() }
func (m *Manager) Screenshot(ctx context.Context) ([]byte, error) {
	c, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	data, err := m.executor.RunBytes(c, "screencap", "-p")
	if err != nil {
		return nil, err
	}
	if len(data) < 8 {
		return nil, fmt.Errorf("empty screenshot")
	}
	return data, nil
}
func (m *Manager) Hierarchy(ctx context.Context) (string, error) {
	return m.capture(false, ctx)
}

// HierarchyCancelable lets lifecycle-owned polling abandon a queued capture.
// An already-started capture still runs to its bounded device timeout.
func (m *Manager) HierarchyCancelable(ctx context.Context) (string, error) {
	return m.capture(true, ctx)
}

// CheckHierarchyReady exercises the configured provider chain before a new exploration session.
func (m *Manager) CheckHierarchyReady(ctx context.Context) error {
	_, err := m.HierarchyCancelable(ctx)
	return err
}

func (m *Manager) capture(honorContext bool, ctx context.Context) (string, error) {
	if !honorContext {
		m.captureSlot <- struct{}{}
	} else {
		select {
		case m.captureSlot <- struct{}{}:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if honorContext && ctx.Err() != nil {
		<-m.captureSlot
		return "", ctx.Err()
	}
	type result struct {
		xml string
		err error
	}
	finished := make(chan result, 1)
	// Keep a started dump alive for its own bounded lifetime. Canceling the
	// caller's wait must not kill the Android UIAutomation owner mid-capture.
	go func() {
		defer func() { <-m.captureSlot }()
		xml, err := m.captureHierarchy(context.WithoutCancel(ctx))
		finished <- result{xml, err}
	}()
	select {
	case value := <-finished:
		return value.xml, value.err
	case <-ctx.Done():
		if !honorContext {
			value := <-finished
			return value.xml, value.err
		}
		return "", ctx.Err()
	}
}

func (m *Manager) captureHierarchy(ctx context.Context) (string, error) {
	work, cancel := m.dumpContext(ctx)
	defer cancel()
	xml, err := m.collectHierarchy(work)
	if errors.Is(err, errNovaHealthTimeout) && work.Err() == nil {
		return m.collectHierarchy(work)
	}
	if err == nil || !shouldPromoteNova(m.novaPrimaryReady(), err) {
		return xml, err
	}
	m.markSystemDumpUnreliable()
	if promoteErr := m.promoteNovaPrimary(work); promoteErr != nil {
		return "", fmt.Errorf("%w; nova promote: %w", err, promoteErr)
	}
	for attempt := 0; attempt < 3; attempt++ {
		xml, err = m.collectHierarchy(work)
		if metrics := captureMetrics(work); err == nil && metrics != nil {
			metrics.Fallback = true
		}
		if err == nil || errors.Is(err, ErrUiAutomationDisconnected) {
			return xml, err
		}
		timer := time.NewTimer(400 * time.Millisecond)
		select {
		case <-work.Done():
			timer.Stop()
			return xml, err
		case <-timer.C:
		}
	}
	return xml, err
}

func (m *Manager) dumpContext(parent context.Context) (context.Context, context.CancelFunc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	timeout := m.timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if timeout < 30*time.Second && (m.novaMode == "nova" || m.systemDumpUnreliable) {
		timeout = 30 * time.Second
	}
	return context.WithTimeout(parent, timeout)
}

func (m *Manager) deviceSDK(ctx context.Context) int {
	if m.executor == nil {
		return 0
	}
	output, err := m.executor.Run(ctx, "getprop", "ro.build.version.sdk")
	if err != nil {
		return 0
	}
	sdk := 0
	for _, r := range strings.TrimSpace(output) {
		if r < '0' || r > '9' {
			return 0
		}
		sdk = sdk*10 + int(r-'0')
	}
	return sdk
}

// PrepareHierarchy selects a dump backend that this Android build can finish.
// API 34+ kills or hangs platform `uiautomator dump`; start Nova first and do
// not run that command. API 29-33 also prefer Nova at startup for multi-window
// metadata, fast input injection, and waitForIdle-free hierarchy capture, while
// falling back cleanly to platform dump if Nova is unavailable.
func (m *Manager) PrepareHierarchy(ctx context.Context) error {
	sdk := m.deviceSDK(ctx)
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	m.mu.Lock()
	autoPreferred := false
	if sdk >= 34 {
		m.systemDumpUnreliable = true
		m.novaMode = "nova"
	} else if sdk >= 29 && m.novaMode == "system" {
		m.novaMode = "nova"
		autoPreferred = true
	}
	mode := m.novaMode
	m.mu.Unlock()
	if mode != "nova" {
		return nil
	}
	err := m.startNova(ctx)
	if err != nil && autoPreferred {
		m.mu.Lock()
		m.novaMode = "system"
		m.mu.Unlock()
	}
	return err
}

func (m *Manager) ensureNovaPrimary(ctx context.Context) error {
	m.mu.Lock()
	if !m.novaRetryAfter.IsZero() && time.Now().Before(m.novaRetryAfter) {
		m.mu.Unlock()
		return nil
	}
	need := m.novaMode == "nova" || m.systemDumpUnreliable
	m.mu.Unlock()
	if !need {
		return nil
	}
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	return m.startNova(ctx)
}

func (m *Manager) novaPrimaryReady() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.novaMode == "nova" && m.running
}

func shouldPromoteNova(novaReady bool, err error) bool {
	if novaReady || err == nil || errors.Is(err, ErrUiAutomationDisconnected) {
		return false
	}
	return isUnreliableSystemDump(err)
}

func isUnreliableSystemDump(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.Contains(message, "system-dump") && (strings.Contains(message, "killed") || strings.Contains(message, "did not create readable output"))
}

func isTransientNovaDump(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.Contains(message, "without nodes") || strings.Contains(message, "EOF") || strings.Contains(message, "connection refused") || strings.Contains(message, "not connected") || strings.Contains(message, "returned 503")
}

func isNovaPrimingError(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return strings.Contains(message, "without nodes") || strings.Contains(message, "EOF")
}

func (m *Manager) promoteNovaPrimary(ctx context.Context) error {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	m.mu.Lock()
	m.novaMode = "nova"
	m.mu.Unlock()
	return m.startNova(ctx)
}

var errNovaHealthTimeout = errors.New("Nova UiAutomator health probe timed out")

func (m *Manager) collectHierarchy(ctx context.Context) (string, error) {
	var failures []error
	started := time.Now()
	startErr := m.ensureNovaPrimary(ctx)
	if startErr != nil {
		failures = append(failures, fmt.Errorf("start nova-provider: %w", startErr))
		m.observe("nova-provider", Snapshot{}, time.Since(started), startErr, true)
	}
	retryViaFallback := isTransientNovaDump(startErr) && !errors.Is(startErr, ErrUiAutomationDisconnected)
	suppressed := m.novaSuppressed()
	if err := m.waitForShadow(ctx); err != nil {
		return "", err
	}
	m.resetIdleTimer()
	m.mu.Lock()
	generation := m.generation
	m.hierarchyMu.Lock()
	providers := append([]HierarchyProvider(nil), m.providers...)
	m.hierarchyMu.Unlock()
	m.mu.Unlock()
	for index, provider := range providers {
		if provider.Name() == "nova-provider" && suppressed {
			continue
		}
		if provider.Name() == "system-dump" && m.isSystemDumpUnreliable() {
			continue
		}
		started := time.Now()
		readyCtx := ctx
		cancelReady := func() {}
		if provider.Name() == "nova-provider" {
			readyCtx, cancelReady = context.WithTimeout(ctx, 3*time.Second)
		}
		readyErr := provider.Ready(readyCtx)
		cancelReady()
		if provider.Name() == "nova-provider" && errors.Is(readyErr, context.DeadlineExceeded) && ctx.Err() == nil {
			readyErr = errors.Join(errNovaHealthTimeout, readyErr)
		}
		var value Snapshot
		var err error
		if readyErr == nil {
			value, err = provider.Hierarchy(ctx)
		} else {
			err = readyErr
		}
		duration := time.Since(started)
		recordEmptyTree(ctx, err)
		m.observe(provider.Name(), value, duration, err, true)
		if err != nil && provider.Name() == "system-dump" && isUnreliableSystemDump(fmt.Errorf("system-dump: %w", err)) {
			m.markSystemDumpUnreliable()
		}
		if err != nil && provider.Name() == "nova-provider" && isNovaPrimingError(err) {
			// On some Android 15/16 builds the first accessibility query after
			// instrumentation startup only primes the active-window cache. Retry on
			// the same owner before tearing it down; a separate system dump cannot
			// run until this instrumentation is released.
			select {
			case <-ctx.Done():
				err = ctx.Err()
			case <-time.After(400 * time.Millisecond):
				retryStarted := time.Now()
				retryContext, retryCancel := context.WithTimeout(ctx, m.timeout)
				if readyErr = provider.Ready(retryContext); readyErr == nil {
					value, err = provider.Hierarchy(retryContext)
				} else {
					err = readyErr
				}
				retryCancel()
				recordEmptyTree(ctx, err)
				m.observe(provider.Name(), value, time.Since(retryStarted), err, true)
			}
		}
		if err == nil {
			if provider.Name() == "nova-provider" {
				m.mu.Lock()
				if m.generation == generation {
					m.novaRetryAfter = time.Time{}
					m.bridgeRetry = bridgeBackoff{}
				}
				m.mu.Unlock()
			} else if retryViaFallback {
				m.suppressNovaForFallback()
			}
			if index > 0 || startErr != nil || suppressed {
				if metrics := captureMetrics(ctx); metrics != nil {
					metrics.Fallback = true
				}
				m.metricsMu.Lock()
				m.metrics.Fallbacks++
				m.metricsMu.Unlock()
			}
			m.startShadow(value)
			return value.XML, nil
		}
		failures = append(failures, fmt.Errorf("%s: %w", provider.Name(), err))
		// A live UiAutomation instrumentation and the platform `uiautomator dump`
		// command cannot own the accessibility bridge at the same time. Release a
		// failed Nova primary before attempting the system provider, otherwise the
		// fallback is predictably killed and is not a real fallback at all.
		if provider.Name() == "nova-provider" {
			// A silent health endpoint can leave the instrumentation process
			// alive. Release the owned generation before the next capture.
			disconnected := errors.Is(err, ErrUiAutomationDisconnected)
			retryViaFallback = isTransientNovaDump(err) && !disconnected
			if disconnected || errors.Is(err, context.DeadlineExceeded) || m.hasViableFallback(providers, index) {
				if stopErr := m.stopNovaForFallback(context.Background(), generation, disconnected); stopErr != nil {
					failures = append(failures, fmt.Errorf("release nova provider: %w", stopErr))
					break
				}
			}
		}
	}
	m.clearNovaSuppression()
	if len(failures) == 0 {
		return "", errors.New("no hierarchy providers configured")
	}
	return "", fmt.Errorf("hierarchy collection failed: %w", errors.Join(failures...))
}

func (m *Manager) hasViableFallback(providers []HierarchyProvider, failedIndex int) bool {
	for index := failedIndex + 1; index < len(providers); index++ {
		if providers[index].Name() == "system-dump" && m.isSystemDumpUnreliable() {
			continue
		}
		return true
	}
	return false
}

func (m *Manager) suppressNovaForFallback() {
	m.mu.Lock()
	m.novaRetryAfter = time.Now().Add(30 * time.Second)
	m.mu.Unlock()
}

func (m *Manager) novaSuppressed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.novaRetryAfter.IsZero() && time.Now().Before(m.novaRetryAfter)
}

func (m *Manager) clearNovaSuppression() {
	m.mu.Lock()
	m.novaRetryAfter = time.Time{}
	m.mu.Unlock()
}

func (m *Manager) isSystemDumpUnreliable() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.systemDumpUnreliable
}

func (m *Manager) markSystemDumpUnreliable() {
	m.mu.Lock()
	m.systemDumpUnreliable = true
	m.mu.Unlock()
}

func (m *Manager) stopNovaForFallback(ctx context.Context, generation uint64, disconnected bool) error {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	m.mu.Lock()
	active := m.generation == generation && m.novaMode == "nova" && m.running && m.owned && m.ownedPackage == novaHostPackage
	if disconnected && m.generation == generation {
		m.bridgeRetry.failed(time.Now())
	}
	m.mu.Unlock()
	if !active {
		return nil
	}
	return m.stop(ctx)
}

func (m *Manager) waitForShadow(ctx context.Context) error {
	m.mu.Lock()
	shadowMode := m.novaMode == "shadow" && m.running
	m.mu.Unlock()
	if !shadowMode {
		return nil
	}
	select {
	case m.shadowSlot <- struct{}{}:
		<-m.shadowSlot
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for previous hierarchy shadow: %w", ctx.Err())
	}
}

func (m *Manager) observe(name string, value Snapshot, duration time.Duration, err error, selected bool) {
	m.metricsMu.Lock()
	defer m.metricsMu.Unlock()
	metric := m.metrics.Providers[name]
	metric.Attempts++
	metric.LastDurationMillis = duration.Milliseconds()
	metric.TotalDurationMillis += duration.Milliseconds()
	switch millis := duration.Milliseconds(); {
	case millis <= 100:
		metric.DurationBuckets.UpTo100Millis++
	case millis <= 250:
		metric.DurationBuckets.UpTo250Millis++
	case millis <= 500:
		metric.DurationBuckets.UpTo500Millis++
	case millis <= 1000:
		metric.DurationBuckets.UpTo1000Millis++
	case millis <= 3000:
		metric.DurationBuckets.UpTo3000Millis++
	default:
		metric.DurationBuckets.Over3000Millis++
	}
	if err != nil {
		metric.Failures++
		metric.ConsecutiveFailures++
		metric.LastError = err.Error()
		if strings.Contains(err.Error(), "empty hierarchy") || strings.Contains(err.Error(), "without nodes") {
			metric.EmptyTrees++
		}
	} else {
		if value.Fingerprint == "" {
			value = ensureSnapshotFingerprints(value)
		}
		metric.Successes++
		metric.ConsecutiveFailures = 0
		metric.LastError = ""
		metric.LastBytes = value.Bytes
		metric.LastNodes = value.Nodes
		metric.LastCapturedAt = value.CapturedAt
		metric.FingerprintSamples++
		if metric.LastFingerprint != "" && metric.LastFingerprint != value.Fingerprint {
			metric.FingerprintChanges++
		}
		metric.LastFingerprint = value.Fingerprint
		if selected {
			m.metrics.LastSource = value.Source
		}
	}
	m.metrics.Providers[name] = metric
}

func (m *Manager) startShadow(primary Snapshot) {
	m.mu.Lock()
	generation := m.generation
	m.hierarchyMu.Lock()
	provider := m.shadowProvider
	m.hierarchyMu.Unlock()
	m.mu.Unlock()
	if provider == nil {
		return
	}
	select {
	case m.shadowSlot <- struct{}{}:
	default:
		m.metricsMu.Lock()
		m.metrics.ShadowSkippedBusy++
		m.metricsMu.Unlock()
		return
	}
	go func() {
		defer func() { <-m.shadowSlot }()
		// A transient instrumentation must finish releasing its host before a
		// concurrent Stop/Start can replace it with a new owner.
		m.lifecycleMu.Lock()
		defer m.lifecycleMu.Unlock()
		m.mu.Lock()
		stale := m.generation != generation
		retryPending := m.bridgeRetry.pending(time.Now()) != nil
		m.mu.Unlock()
		if stale || retryPending {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), m.timeout)
		defer cancel()
		started := time.Now()
		err := provider.Ready(ctx)
		var value Snapshot
		if err == nil {
			value, err = provider.Hierarchy(ctx)
		}
		m.observe(provider.Name(), value, time.Since(started), err, false)
		m.mu.Lock()
		if err == nil {
			m.bridgeRetry = bridgeBackoff{}
		} else if errors.Is(err, ErrUiAutomationDisconnected) {
			m.bridgeRetry.failed(time.Now())
		}
		m.mu.Unlock()
		if err != nil {
			return
		}
		primary = ensureSnapshotFingerprints(primary)
		value = ensureSnapshotFingerprints(value)
		m.metricsMu.Lock()
		m.metrics.ShadowComparisons++
		if primary.XML == value.XML {
			m.metrics.ShadowExactMatches++
		}
		m.metrics.LastShadowNodeDelta = value.Nodes - primary.Nodes
		m.metrics.LastShadowByteDelta = value.Bytes - primary.Bytes
		m.metrics.LastShadowStructureMatch = primary.StructureFingerprint == value.StructureFingerprint
		m.metrics.LastShadowFingerprintMatch = primary.Fingerprint == value.Fingerprint
		if m.metrics.LastShadowStructureMatch {
			m.metrics.ShadowStructureMatches++
		}
		if m.metrics.LastShadowFingerprintMatch {
			m.metrics.ShadowFingerprintMatches++
		}
		matches := make(map[string]bool, len(hierarchyAttributes))
		for _, name := range hierarchyAttributes {
			matches[name] = primary.AttributeFingerprints[name] == value.AttributeFingerprints[name]
		}
		m.metrics.LastShadowAttributeMatches = matches
		if difference, differenceErr := compareHierarchyDocuments(primary.XML, value.XML); differenceErr == nil {
			m.metrics.LastShadowMatchedNodes = difference.MatchedNodes
			m.metrics.LastShadowUnmatchedPrimaryNodes = difference.UnmatchedPrimaryNodes
			m.metrics.LastShadowUnmatchedShadowNodes = difference.UnmatchedShadowNodes
			m.metrics.LastShadowAttributeMismatches = difference.AttributeMismatchCounts
			m.metrics.LastShadowPackageNodeDeltas = difference.PackageNodeDeltas
			m.metrics.LastShadowUnmatchedPrimaryPackageCounts = difference.UnmatchedPrimaryPackageCounts
			m.metrics.LastShadowUnmatchedShadowPackageCounts = difference.UnmatchedShadowPackageCounts
		}
		m.metricsMu.Unlock()
	}()
}

func ensureSnapshotFingerprints(value Snapshot) Snapshot {
	if value.StructureFingerprint != "" || value.XML == "" {
		return value
	}
	nodes, structure, attributes, fingerprint, err := analyzeHierarchy(value.XML)
	if err != nil {
		return value
	}
	value.Nodes = nodes
	value.Bytes = len(value.XML)
	value.StructureFingerprint = structure
	value.AttributeFingerprints = attributes
	value.Fingerprint = fingerprint
	return value
}

func cloneBoolMap(source map[string]bool) map[string]bool {
	if source == nil {
		return nil
	}
	result := make(map[string]bool, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func cloneIntMap(source map[string]int) map[string]int {
	if source == nil {
		return nil
	}
	result := make(map[string]int, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}
func (m *Manager) HierarchyWithScreenshot(ctx context.Context) (map[string]any, error) {
	xml, err := m.Hierarchy(ctx)
	if err != nil {
		return nil, err
	}
	png, err := m.Screenshot(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"hierarchy": xml, "screenshot": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}, nil
}
func (m *Manager) Running() bool {
	m.mu.Lock()
	legacyEnabled := m.legacyEnabled
	running := m.running
	m.mu.Unlock()
	if legacyEnabled {
		client := http.Client{Timeout: 500 * time.Millisecond}
		if response, err := client.Get("http://127.0.0.1:9008/ping"); err == nil {
			_ = response.Body.Close()
			if response.StatusCode/100 == 2 {
				return true
			}
		}
	}
	return running
}
func (m *Manager) Start() error {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	m.mu.Lock()
	mode := m.novaMode
	legacyEnabled := m.legacyEnabled
	m.mu.Unlock()
	if mode == "shadow" {
		return m.startNovaShadow()
	}
	if mode == "nova" {
		return m.startNova(context.Background())
	}
	if !legacyEnabled {
		return errors.New("legacy UiAutomator is disabled; select the nova provider or pass --legacy-uiautomator")
	}
	if m.Running() {
		return nil
	}
	checkContext, checkCancel := context.WithTimeout(context.Background(), m.timeout)
	defer checkCancel()
	packagePath, err := m.executor.Run(checkContext, "pm", "path", "com.github.uiautomator.test")
	if err != nil || !strings.Contains(packagePath, "package:") {
		return fmt.Errorf("uiautomator server package is not installed")
	}
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.generation++
	generation := m.generation
	m.commandContext = cancel
	m.running = true
	m.owned = true
	m.ownedPackage = "com.github.uiautomator"
	m.mu.Unlock()
	m.resetIdleTimer()
	go func() {
		_, _ = m.executor.Run(ctx, "am", "instrument", "-w", "-r", "-e", "debug", "false", "-e", "class", "com.github.uiautomator.stub.Stub", "com.github.uiautomator.test/androidx.test.runner.AndroidJUnitRunner")
		m.instrumentationExited(generation)
	}()
	return nil
}

func (m *Manager) startNovaShadow() error {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return nil
	}
	address, idleTimeout := m.novaAddress, m.idleTimeout
	m.mu.Unlock()
	checkContext, checkCancel := context.WithTimeout(context.Background(), m.timeout)
	defer checkCancel()
	if err := checkNovaPackages(checkContext, m.executor); err != nil {
		return err
	}
	provider := &transientNovaProvider{executor: m.executor, timeout: m.timeout, address: address, idleTimeout: idleTimeout}
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return nil
	}
	m.generation++
	m.running = true
	m.owned = true
	m.ownedPackage = novaHostPackage
	m.mu.Unlock()
	m.hierarchyMu.Lock()
	m.shadowProvider = provider
	m.hierarchyMu.Unlock()
	m.resetIdleTimer()
	return nil
}

func (m *Manager) startNova(caller context.Context) error {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return nil
	}
	if err := m.bridgeRetry.pending(time.Now()); err != nil {
		m.mu.Unlock()
		return err
	}
	mode, address, idleTimeout, lexiconPath := m.novaMode, m.novaAddress, m.idleTimeout, m.lexiconPath
	m.mu.Unlock()
	checkContext, checkCancel := context.WithTimeout(context.Background(), m.timeout)
	defer checkCancel()
	if err := checkNovaPackages(checkContext, m.executor); err != nil {
		return err
	}
	token, err := generateNovaToken()
	if err != nil {
		return err
	}
	host, port, _ := net.SplitHostPort(address)
	baseURL := "http://" + net.JoinHostPort(host, port)
	provider := NewNovaProvider(baseURL+"/v1/hierarchy", baseURL+"/health", token, &http.Client{Timeout: 30 * time.Second})
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.generation++
	generation := m.generation
	m.commandContext = cancel
	m.owned = true
	// Instrumentation code is supplied by the test APK but executes inside the
	// target host process, so lifecycle cleanup must stop the host package.
	m.ownedPackage = novaHostPackage
	m.mu.Unlock()
	go func() {
		args := []string{"instrument", "-w", "-r", "-e", "token", token, "-e", "port", port, "-e", "idleTimeoutMillis", fmt.Sprint(idleTimeout.Milliseconds())}
		if lexiconPath != "" {
			args = append(args, "-e", "lexiconPath", lexiconPath)
		}
		args = append(args, novaInstrumentation)
		_, _ = m.executor.Run(ctx, "am", args...)
		m.instrumentationExited(generation)
	}()
	health, cancelHealth := context.WithTimeout(ctx, m.timeout)
	defer cancelHealth()
	if metrics := captureMetrics(caller); metrics != nil {
		health = context.WithValue(health, captureMetricsKey{}, metrics)
	}
	var readyErr error
	for health.Err() == nil {
		readyErr = provider.Ready(health)
		if readyErr == nil {
			m.mu.Lock()
			if !m.owned || m.generation != generation {
				m.mu.Unlock()
				return errors.New("nova UiAutomator exited during startup")
			}
			m.hierarchyMu.Lock()
			if mode == "nova" {
				m.providers = append([]HierarchyProvider{provider}, m.baseProviders...)
			} else {
				m.shadowProvider = provider
			}
			m.hierarchyMu.Unlock()
			m.novaToken = token
			m.running = true
			m.mu.Unlock()
			m.resetIdleTimer()
			return nil
		}
		if errors.Is(readyErr, ErrUiAutomationDisconnected) {
			m.mu.Lock()
			m.bridgeRetry.failed(time.Now())
			m.mu.Unlock()
			break
		}
		select {
		case <-health.Done():
		case <-time.After(50 * time.Millisecond):
		}
	}
	if readyErr == nil {
		readyErr = health.Err()
	}
	if stopErr := m.stop(context.Background()); stopErr != nil {
		readyErr = errors.Join(readyErr, fmt.Errorf("release nova provider: %w", stopErr))
	}
	return fmt.Errorf("nova UiAutomator did not become ready: %w", readyErr)
}

func checkNovaPackages(ctx context.Context, executor platform.Executor) error {
	for _, packageName := range []string{novaHostPackage, novaTestPackage} {
		packagePath, err := executor.Run(ctx, "pm", "path", packageName)
		if err != nil || !strings.Contains(packagePath, "package:") {
			return fmt.Errorf("nova UiAutomator package %s is not installed", packageName)
		}
	}
	return nil
}

func generateNovaToken() (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("generate UiAutomator token: %w", err)
	}
	return hex.EncodeToString(random), nil
}

func (m *Manager) instrumentationExited(generation uint64) {
	m.mu.Lock()
	if m.generation != generation {
		m.mu.Unlock()
		return
	}
	m.running = false
	m.owned = false
	m.ownedPackage = ""
	m.novaToken = ""
	m.commandContext = nil
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	m.resetProviderSelection()
	m.mu.Unlock()
}

func (m *Manager) Stop(ctx context.Context) error {
	m.lifecycleMu.Lock()
	defer m.lifecycleMu.Unlock()
	return m.stop(ctx)
}

func (m *Manager) stop(ctx context.Context) error {
	m.mu.Lock()
	cancel := m.commandContext
	owned := m.owned
	ownedPackage := m.ownedPackage
	shadowStandby := m.novaMode == "shadow" && ownedPackage == novaHostPackage && cancel == nil
	if owned {
		m.generation++
	}
	m.commandContext = nil
	m.running = false
	m.owned = false
	m.ownedPackage = ""
	m.novaToken = ""
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	m.mu.Unlock()
	if !owned {
		return nil
	}
	if cancel != nil {
		cancel()
	}
	m.resetProviderSelection()
	if shadowStandby {
		return nil
	}
	c, done := context.WithTimeout(ctx, m.timeout)
	defer done()
	_, err := m.executor.Run(c, "am", "force-stop", ownedPackage)
	return err
}

func (m *Manager) resetProviderSelection() {
	m.hierarchyMu.Lock()
	m.providers = append([]HierarchyProvider(nil), m.baseProviders...)
	m.shadowProvider = nil
	m.hierarchyMu.Unlock()
}

func (m *Manager) SetCommandTimeout(value time.Duration) error {
	if value < time.Second || value > 24*time.Hour {
		return fmt.Errorf("command timeout must be between 1 second and 24 hours")
	}
	m.mu.Lock()
	m.idleTimeout = value
	running := m.running && m.owned
	m.mu.Unlock()
	if running {
		m.resetIdleTimer()
	}
	return nil
}

func (m *Manager) resetIdleTimer() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.running || !m.owned {
		return
	}
	if m.idleTimer != nil {
		m.idleTimer.Stop()
	}
	var idleTimer *time.Timer
	idleTimer = time.AfterFunc(m.idleTimeout, func() {
		m.lifecycleMu.Lock()
		defer m.lifecycleMu.Unlock()
		m.mu.Lock()
		current := m.idleTimer == idleTimer
		m.mu.Unlock()
		if current {
			_ = m.stop(context.Background())
		}
	})
	m.idleTimer = idleTimer
}
func (m *Manager) ResetCommandTimeout() { m.resetIdleTimer() }
