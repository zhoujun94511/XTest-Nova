package system

import (
	"context"
	"testing"
	"time"
)

func TestNetworkRecoveryUsesLastSuccessfulCounters(t *testing.T) {
	const uid = "package:com.example.app uid:10473"
	const counters = "UID stats:\n  ident=[{type=1}] uid=10473 set=DEFAULT tag=0x0\n    NetworkStatsHistory: bucketDuration=7200\n      st=1 rb=100000000 rp=1 tb=400000 tp=1 op=0"
	exec := &fixedExecutor{outputs: []string{uid, counters}}
	clock := time.Unix(100, 0)
	service := New(exec, time.Second)
	service.now = func() time.Time { return clock }
	session := &performanceSession{service: service}
	read := func() (NetInfo, error) { return session.networkForPackage(context.Background(), "com.example.app") }
	if _, err := read(); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(5 * time.Second)
	if _, err := read(); err == nil {
		t.Fatal("expected failed reading")
	}
	clock = clock.Add(5 * time.Second)
	exec.outputs = []string{uid, counters}
	result, err := read()
	if err != nil || result.RxBytesPerSecond == nil || *result.RxBytesPerSecond != 0 || result.RateWindowMillis != 10000 {
		t.Fatalf("recovered sample=%+v error=%v", result, err)
	}
}

func TestWithNetworkRateUsesCounterDeltaAndElapsedTime(t *testing.T) {
	result := withNetworkRate(NetInfo{Rx: 1000, Tx: 500}, NetInfo{Rx: 7000, Tx: 2500}, 5*time.Second)
	if result.RxBytesPerSecond == nil || *result.RxBytesPerSecond != 1200 {
		t.Fatalf("rx rate=%v", result.RxBytesPerSecond)
	}
	if result.TxBytesPerSecond == nil || *result.TxBytesPerSecond != 400 || result.RateWindowMillis != 5000 {
		t.Fatalf("result=%+v", result)
	}
}

func TestWithNetworkRateRejectsCounterReset(t *testing.T) {
	result := withNetworkRate(NetInfo{Rx: 1000, Tx: 500}, NetInfo{Rx: 10, Tx: 5}, 5*time.Second)
	if result.RxBytesPerSecond != nil || result.TxBytesPerSecond != nil || result.RateWindowMillis != 0 {
		t.Fatalf("counter reset produced a rate: %+v", result)
	}
}
