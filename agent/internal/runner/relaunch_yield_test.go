package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
)

func TestArchivedJavaGuardTerminals(t *testing.T) {
	for _, reason := range []string{"target_foreground_unavailable", "permission_controls_unavailable", "policy_required"} {
		t.Run(reason, func(t *testing.T) {
			dir := t.TempDir()
			events := fmt.Sprintf("{\"state\":\"started\",\"time\":100}\n{\"state\":%q,\"windowRecoveryVersion\":1,\"events\":2,\"time\":101}", reason)
			if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(events), 0600); err != nil {
				t.Fatal(err)
			}
			_, terminal, err := ReadArchivedExplorationMetrics(dir, "", "")
			if err != nil || terminal != reason {
				t.Fatalf("got terminal %q, %v", terminal, err)
			}
		})
	}
}

func TestArchivedJavaRelaunchYieldUsesCompleteWindows(t *testing.T) {
	const events = `{"state":"started","navigationVersion":1,"time":100}
{"state":"scene","semanticScene":"A","time":101}
{"state":"relaunch_requested","time":200}
{"state":"relaunch_completed","time":300}
{"state":"scene","semanticScene":"B","time":301}
{"state":"navigation_sample","fromSemantic":"A","toSemantic":"B","time":301}
{"state":"navigation_sample","fromSemantic":"A","toSemantic":"B","time":302}
{"state":"scene","semanticScene":"deadline","time":30300}
{"state":"relaunch_requested","time":30400}
{"state":"relaunch_completed","time":30500}
{"state":"scene","semanticScene":"A","time":31000}
{"state":"scene","semanticScene":"B","time":60500}
{"state":"relaunch_requested","time":61000}
{"state":"relaunch_completed","time":61001}
{"state":"scene","semanticScene":"partial","time":61002}
{"state":"relaunch_requested","time":61003}
{"state":"relaunch_completed","time":61004}
{"state":"completed","time":90200}
{"state":"log","time":99999}`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(events), 0600); err != nil {
		t.Fatal(err)
	}
	metrics, terminal, err := ReadArchivedExplorationMetrics(dir, "", "")
	want := execution.RelaunchYield{FullWindows: 2, NewStates: 1, NewTransitions: 1, ZeroYieldWindows: 1}
	if err != nil || metrics.RelaunchYield == nil || *metrics.RelaunchYield != want || terminal != "completed" {
		t.Fatalf("yield=%+v terminal=%s error=%v", metrics.RelaunchYield, terminal, err)
	}
}

func TestArchivedJavaRelaunchYieldRequiresEvidence(t *testing.T) {
	const events = `{"state":"started","windowRecoveryVersion":1,"time":100}
{"state":"relaunch_requested","time":200}
{"state":"relaunch_completed","time":300}
{"state":"scene","semanticScene":"page","time":1000}
{"state":"completed","time":40000}`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(events), 0600); err != nil {
		t.Fatal(err)
	}
	metrics, _, err := ReadArchivedExplorationMetrics(dir, "", "")
	if err != nil || metrics.RelaunchYield != nil {
		t.Fatalf("legacy event log reported yield %+v: %v", metrics.RelaunchYield, err)
	}
}
