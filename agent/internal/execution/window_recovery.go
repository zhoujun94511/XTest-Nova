package execution

// WindowRecoveryMetrics keeps unmeasured counters absent in legacy archives.
// Each update replaces its pointer so previously returned live snapshots stay immutable.
type WindowRecoveryMetrics struct {
	TargetWindowMisses         *int   `json:"targetWindowMisses,omitempty"`
	TargetWindowRecoveries     *int   `json:"targetWindowRecoveries,omitempty"`
	TargetWindowRecoveryMillis *int64 `json:"targetWindowRecoveryMillis,omitempty"`
	CompletedRelaunches        *int   `json:"completedRelaunches,omitempty"`
}

func MeasuredWindowRecovery() WindowRecoveryMetrics {
	return WindowRecoveryMetrics{new(int), new(int), new(int64), new(int)}
}

func addObserved[T int | int64](previous *T, delta T) *T {
	if previous != nil {
		delta += *previous
	}
	return &delta
}

func (m *WindowRecoveryMetrics) RecordMissingWindow() {
	m.TargetWindowMisses = addObserved(m.TargetWindowMisses, 1)
}

func (m *WindowRecoveryMetrics) RecordWindowRecovery(elapsedMillis int64) {
	m.TargetWindowRecoveries = addObserved(m.TargetWindowRecoveries, 1)
	m.TargetWindowRecoveryMillis = addObserved(m.TargetWindowRecoveryMillis, elapsedMillis)
}

func (m *WindowRecoveryMetrics) RecordCompletedRelaunch() {
	m.CompletedRelaunches = addObserved(m.CompletedRelaunches, 1)
}
