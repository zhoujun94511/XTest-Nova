package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestEventTimingRequiresSingleIdentifiedJavaRun(t *testing.T) {
	start := eventRecord{State: "started", RequestID: "r1", Package: "example.app", Time: 1000}
	end := eventRecord{State: "completed", RequestID: "r1", Package: "example.app", Time: 40486}
	other, reversed := end, end
	other.RequestID = "r2"
	reversed.Time = 999
	for _, tc := range []struct {
		name   string
		events []eventRecord
		valid  bool
	}{
		{"matching pair", []eventRecord{start, end}, true},
		{"no start", []eventRecord{end}, false},
		{"foreign terminal", []eventRecord{start, other}, false},
		{"reversed timestamps", []eventRecord{start, reversed}, false},
		{"duplicate start", []eventRecord{start, start, end}, false},
		{"duplicate terminal", []eventRecord{start, end, end}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "events.jsonl")
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			encoder := json.NewEncoder(f)
			for _, event := range tc.events {
				if err := encoder.Encode(event); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			_, _, measured, _, err := parseEventLog(path)
			if err != nil || (measured.EventTiming != nil) != tc.valid {
				t.Fatalf("timing %+v, err %v", measured.EventTiming, err)
			}
			if tc.valid && measured.EventTiming.EndedMillis-measured.EventTiming.StartedMillis != 39486 {
				t.Fatalf("wrong Java duration %+v", measured.EventTiming)
			}
		})
	}
}

func TestContinuityDoesNotFinalizeOnRecoverableSpecialDiagnostic(t *testing.T) {
	const records = `{"state":"started","time":100,"navigationVersion":1,"windowRecoveryVersion":1}
{"state":"special_unhandled","activity":"target/.Entry","time":200}
{"state":"node_tap","time":300}
{"state":"completed","time":400,"navigationVersion":1,"windowRecoveryVersion":1}
`
	path := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(path, []byte(records), 0600); err != nil {
		t.Fatal(err)
	}
	summary, _, metrics, _, err := parseEventLog(path)
	c := metrics.Continuity
	if err != nil || summary.State != "completed" || c == nil || c.Status != "passed" || c.LastActionLine != 3 || c.TerminalLine != 4 {
		t.Fatalf("summary=%s continuity=%+v err=%v", summary.State, c, err)
	}
}

func TestContinuityCountsShortRecoveryWindowsAcrossActions(t *testing.T) {
	start := eventRecord{State: "started", Time: 1000, NavigationVersion: 1, WindowRecoveryVersion: 1}
	events := []eventRecord{start, {State: "node_tap", Time: 1100},
		{State: "relaunch_requested", Time: 2000}, {State: "relaunch_completed", Time: 3000},
		{State: "relaunch_requested", Time: 11000}, {State: "relaunch_completed", Time: 12000},
		{State: "relaunch_requested", Time: 21000}, {State: "relaunch_completed", Time: 22000},
		{State: "fallback_action", Time: 33000}, {State: "dfs_backtrack", Time: 34000},
		{State: "relaunch_requested", Time: 52000}, {State: "relaunch_completed", Time: 53000},
		{State: "completed", Time: 54000}}
	var tracker continuityTracker
	for i, e := range events {
		tracker.observe(e, i+1)
	}
	m := tracker.finish(events[len(events)-1], len(events))
	if m == nil || m.Status != "failed" || m.FirstLoopLine != 9 || m.TrailingRelaunches != 1 ||
		m.MaxConsecutiveRelaunches != 3 || m.NoActionRelaunchIntervals != 2 || m.InterruptedWindows != 2 ||
		m.TerminalPartialWindows != 1 || m.LastActionLine != 10 || *m.TerminalActionGapMillis != 20000 {
		t.Fatal(m)
	}
}

func TestContinuityLongWaitAndIncompleteEvidence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		version  int
		terminal string
		at       int64
		verified bool
		want     string
	}{
		{"long wait without relaunch", 1, "completed", 60100, false, "passed"},
		{"silent final acceptance window", 1, "completed", 300170, false, "failed"},
		{"unverified exhaustion", 1, "graph_exhausted", 200, false, "not_tested"},
		{"verified exhaustion", 1, "graph_exhausted", 200, true, "passed"},
		{"known work stalled", 1, "exploration_stalled", 200, false, "failed"},
		{"missing capabilities", 0, "completed", 200, false, ""},
		{"clock moved backwards", 1, "completed", 150, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c continuityTracker
			c.observe(eventRecord{State: "started", Time: 100, NavigationVersion: tc.version, WindowRecoveryVersion: tc.version}, 1)
			c.observe(eventRecord{State: "coordinate_action", Time: 170}, 2)
			e := eventRecord{State: tc.terminal, Time: tc.at, FrontierVerified: tc.verified}
			c.observe(e, 3)
			m := c.finish(e, 3)
			if tc.want == "" {
				if m != nil {
					t.Fatal(m)
				}
				return
			}
			if m == nil || m.Status != tc.want || m.FrontierVerified != tc.verified {
				t.Fatal(m)
			}
		})
	}
}
