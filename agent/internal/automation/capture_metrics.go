package automation

import (
	"context"
	"errors"
)

// CaptureMetrics describes one selected Hierarchy call, including retries in
// its provider chain. HTTP503 counts actual health or hierarchy RPC responses.
// EmptyTrees counts provider results, which may be retried in the same call.
type CaptureMetrics struct {
	Fallback   bool
	EmptyTrees int64
	HTTP503    int64
}

type captureMetricsKey struct{}

func captureMetrics(ctx context.Context) *CaptureMetrics {
	metrics, _ := ctx.Value(captureMetricsKey{}).(*CaptureMetrics)
	return metrics
}

var errEmptyHierarchy = errors.New("empty or nodeless hierarchy")

type emptyHierarchyError struct{ message string }

func (e emptyHierarchyError) Error() string { return e.message }
func (e emptyHierarchyError) Unwrap() error { return errEmptyHierarchy }

func recordEmptyTree(ctx context.Context, err error) {
	if metrics := captureMetrics(ctx); metrics != nil && errors.Is(err, errEmptyHierarchy) {
		metrics.EmptyTrees++
	}
}

func (m *Manager) HierarchyMeasured(ctx context.Context) (string, CaptureMetrics, error) {
	var metrics CaptureMetrics
	document, err := m.Hierarchy(context.WithValue(ctx, captureMetricsKey{}, &metrics))
	return document, metrics, err
}
