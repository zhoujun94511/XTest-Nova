package runner

import (
	"testing"
	"time"
)

func TestDependencySignalRequiresRecentTargetProcess(t *testing.T) {
	start := time.Unix(100, 0).UTC()
	writer := newScopedLogWriter("com.example", []int{41})
	writer.incidents = newLiveIncidentCapture("com.example", start, "", nil, []int{41})
	stream := &IncidentLog{writer: writer}
	writer.Write([]byte("101.000 42 1 E Network: java.net.UnknownHostException mentions com.example\n"))
	if signal := stream.RecentDependencySignal(start.Add(time.Second)); signal != nil {
		t.Fatalf("foreign PID matched: %+v", signal)
	}
	writer.Write([]byte("102.000 41 1 E Network: java.net.UnknownHostException: internal.example\n"))
	signal := stream.RecentDependencySignal(start.Add(3 * time.Second))
	if signal == nil || signal.Exception != "UnknownHostException" || signal.PID != 41 || !signal.At.Equal(start.Add(2*time.Second)) {
		t.Fatalf("target signal = %+v", signal)
	}
	writer.Write([]byte("103.000 99 1 I am_proc_start: [0,41,10000,com.other,activity]\n104.000 41 1 E Network: java.net.ConnectException\n"))
	if got := stream.RecentDependencySignal(start.Add(5 * time.Second)); got == nil || got.Exception != signal.Exception {
		t.Fatalf("reused PID updated target signal: %+v", got)
	}
	if stream.RecentDependencySignal(start.Add(13*time.Second)) != nil {
		t.Fatal("expired signal was associated with the UI")
	}
}
