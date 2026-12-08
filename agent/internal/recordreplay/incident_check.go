package recordreplay

import (
	"context"
	"encoding/hex"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

type IncidentCheckpoint struct {
	FingerprintVersion string `json:"fingerprintVersion"`
	Fingerprint        string `json:"fingerprint"`
	ObserveMillis      int64  `json:"observeMillis"`
}

type IncidentCheckResult = runner.IncidentCheckResult

func (c IncidentCheckpoint) valid() bool {
	_, err := hex.DecodeString(c.Fingerprint)
	return c.FingerprintVersion == "java-stack/v2" && len(c.Fingerprint) == 24 && err == nil &&
		c.ObserveMillis >= 2000 && c.ObserveMillis <= 30000
}

func checkReplayIncident(ctx context.Context, c Case, dispatch time.Time) (IncidentCheckResult, error) {
	if err := waitContext(ctx, time.Duration(c.Incident.ObserveMillis)*time.Millisecond); err != nil {
		return IncidentCheckResult{}, err
	}
	result := runner.CheckJavaIncident(ctx, c.Package, c.Incident.Fingerprint, dispatch, time.Now().UTC())
	return result, ctx.Err()
}
