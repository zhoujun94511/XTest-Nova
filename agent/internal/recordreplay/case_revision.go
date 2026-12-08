package recordreplay

import (
	"encoding/json"
	"errors"
	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// ReviseStep publishes a new verified case and carries forward its assertion assets.
func (m *Manager) ReviseStep(id, fingerprint string, index int, action Action, insertBefore bool) (Case, error) {
	c, err := m.LoadCase(id)
	if err != nil {
		return Case{}, err
	}
	if c.Integrity != fingerprint || index < 0 || index > len(c.Actions) || (!insertBefore && index == len(c.Actions)) {
		return Case{}, errors.New("case revision or step does not match")
	}
	if insertBefore {
		if action.ReferencePath != "" && !slices.ContainsFunc(c.Actions, func(existing Action) bool { return existing.ReferencePath == action.ReferencePath }) {
			return Case{}, errors.New("new assertion image must be recorded before inserting it")
		}
		c.Actions = slices.Insert(c.Actions, index, action)
	} else {
		if action.ReferencePath != c.Actions[index].ReferencePath {
			return Case{}, errors.New("changing an assertion image requires recording a new assertion")
		}
		c.Actions[index] = action
	}
	c.RecordedAt = time.Now().UTC()
	if err = c.Seal(); err != nil {
		return Case{}, err
	}
	original, err := m.caseJSONPath(id)
	if err != nil {
		return Case{}, err
	}
	assets := map[string][]byte{}
	for _, step := range c.Actions {
		if step.ReferencePath != "" {
			data, err := os.ReadFile(filepath.Join(filepath.Dir(original), step.ReferencePath))
			if err != nil {
				return Case{}, err
			}
			assets[step.ReferencePath] = data
		}
	}
	result, err := persistRecording(recordingSnapshot{root: m.root, value: c, assets: assets, identity: execution.NewIdentity("recording", "revision", uint64(c.RecordedAt.UnixNano()))})
	return result.value, err
}

func (m *Manager) LatestCaseResult(id string) (*ReplayState, error) {
	c, err := m.LoadCase(id)
	if err != nil {
		return nil, err
	}
	base := filepath.Join(m.root, c.Package, "ReplayRuns")
	dirs, err := os.ReadDir(base)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var latest *ReplayState
	for _, dir := range dirs {
		if !dir.IsDir() || dir.Name()[0] == '.' {
			continue
		}
		data, err := os.ReadFile(filepath.Join(base, dir.Name(), "replay.json"))
		if err != nil {
			continue
		}
		var s ReplayState
		if json.Unmarshal(data, &s) == nil && s.CaseFingerprint == c.Integrity && s.EndedAt != nil && (latest == nil || s.EndedAt.After(*latest.EndedAt)) {
			latest = &s
		}
	}
	return latest, nil
}
