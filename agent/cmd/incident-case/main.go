// Command incident-case exports the verified tap sequence ending at an
// archived incident as a sealed request for POST /v1/replays.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/zhoujun94511/xtest-nova/agent/internal/evidence"
	"github.com/zhoujun94511/xtest-nova/agent/internal/execution"
	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
	"github.com/zhoujun94511/xtest-nova/agent/internal/recordreplay"
)

func main() {
	dir := flag.String("run", "", "pulled Go exploration archive containing evidence.json")
	name := flag.String("incident", "", "incident subdirectory inside that archive")
	limit := flag.Int("max-actions", 32, "longest contiguous suffix of confirmed semantic taps to export")
	output := flag.String("out", "", "new replay request JSON file (default stdout)")
	flag.Parse()
	c, err := exportCase(*dir, *name, *limit)
	if err == nil {
		err = writeRequest(c, *output)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func writeRequest(c recordreplay.Case, path string) error {
	data, err := json.MarshalIndent(recordreplay.ReplayConfig{Execute: true, Speed: 1, Loops: 1, Case: c, CaseFingerprint: c.Integrity}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if path == "" {
		_, err = os.Stdout.Write(data)
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	if err = errors.Join(writeErr, f.Close()); err != nil {
		_ = os.Remove(path)
	}
	return err
}

type incident struct {
	Kind, Fingerprint, FingerprintVersion string
	Time                                  time.Time
	LastTap                               struct {
		StepID, Type, Activity, CommandResult string
		DispatchedAt                          time.Time
		X, Y                                  int
	}
}

func exportCase(dir, name string, limit int) (recordreplay.Case, error) {
	var c recordreplay.Case
	if dir == "" || !filepath.IsLocal(name) || name == "." || filepath.Base(name) != name || limit <= 0 || limit > 10000 {
		return c, errors.New("specify a run directory, one incident subdirectory, and a positive max-actions <= 10000")
	}
	var index evidence.Index
	raw, err := os.ReadFile(filepath.Join(dir, "evidence.json"))
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(raw, &index); err != nil {
		return c, err
	}
	if index.SchemaVersion != evidence.SchemaVersion || index.Identity.SessionID == "" {
		return c, errors.New("missing session evidence identity")
	}
	load := func(path string, value any) error {
		data, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			return err
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		if !slices.ContainsFunc(index.Items, func(i evidence.Item) bool {
			return strings.HasSuffix("/"+filepath.ToSlash(i.Path), "/"+filepath.ToSlash(path)) && i.SHA256 == sum && i.SizeBytes == int64(len(data))
		}) {
			return fmt.Errorf("artifact missing or does not match evidence index: %s", path)
		}
		return json.Unmarshal(data, value)
	}
	var state exploration.State
	var steps []exploration.Step
	var receipts []execution.ActionReceipt
	var graph exploration.Graph
	var issue incident
	for _, file := range []struct {
		name  string
		value any
	}{
		{"state.json", &state}, {"steps.json", &steps}, {"graph.json", &graph}, {"receipts.json", &receipts}, {filepath.Join(name, "incident.json"), &issue},
	} {
		if err := load(file.name, file.value); err != nil {
			return c, err
		}
	}
	if state.Identity.SessionID != index.Identity.SessionID || state.Package != index.Package || state.StartedAt == nil || state.EndedAt == nil ||
		issue.Time.Before(*state.StartedAt) || issue.Time.After(*state.EndedAt) {
		return c, errors.New("incident does not fall within the indexed session")
	}
	if issue.Kind != "java_crash" || issue.FingerprintVersion != "java-stack/v2" {
		return c, errors.New("unconfirmed issue identity: a cross-run stack fingerprint is unavailable")
	}
	point := issue.LastTap
	age := issue.Time.Sub(point.DispatchedAt)
	if point.StepID == "" || point.Type != "tap" || point.CommandResult != "succeeded" || age < 0 || age > 28*time.Second {
		return c, errors.New("no verified recent tap for this incident")
	}
	last := slices.IndexFunc(steps, func(s exploration.Step) bool { return s.StepID == point.StepID })
	if last < 0 {
		return c, errors.New("incident tap missing from steps")
	}
	pages := make(map[string]string)
	for _, n := range graph.States {
		pages[n.Fingerprint] = n.Activity
	}
	end := steps[last]
	if pages[end.From] != point.Activity || end.Action.X != point.X || end.Action.Y != point.Y ||
		point.DispatchedAt.Before(end.DispatchedAt) || end.At.Before(point.DispatchedAt) {
		return c, errors.New("incident point and source action disagree")
	}
	timeline := exploration.IndexActionTimeline(state, receipts)
	if state.Incidents != nil {
		for _, e := range state.Incidents.NavigationInterruptions {
			if e.Kind != issue.Kind || !e.At.Equal(issue.Time) || e.StepID != point.StepID {
				timeline.Breaks = append(timeline.Breaks, e.At)
			}
		}
		sort.Slice(timeline.Breaks, func(i, j int) bool { return timeline.Breaks[i].Before(timeline.Breaks[j]) })
	}
	nextAt := issue.Time
	for i := last; i >= 0 && len(c.Actions) < limit; i-- {
		s := steps[i]
		a := s.Action
		receipt := timeline.Receipts[s.StepID]
		if !validTap(s, receipt, state.Package, pages[s.From]) || receipt.AcceptedAt.After(nextAt) ||
			exploration.CrossedNavigationBreak(timeline.Breaks, receipt.AcceptedAt.Add(-time.Nanosecond), nextAt) {
			break
		}
		if i == last {
			if receipt.AcceptedAt.After(point.DispatchedAt) || (s.Interruption != nil &&
				(s.Interruption.Package != state.Package || !s.Interruption.At.Equal(issue.Time) || s.Interruption.Kind != issue.Kind)) {
				break
			}
		} else if s.Interruption != nil || s.Destination != steps[i+1].From || s.Destination != receipt.SettledFingerprint ||
			s.Number+1 != steps[i+1].Number || receipt.FinishedAt == nil || !receipt.FinishedAt.Before(nextAt) {
			break
		}
		// Include both ends for the final input. Earlier pairs have the next
		// verified receipt exactly at nextAt; exclude that one from the window.
		j := sort.Search(len(timeline.InputStarts), func(j int) bool { return !timeline.InputStarts[j].Before(receipt.AcceptedAt) })
		boundary := nextAt
		if i == last {
			boundary = boundary.Add(time.Nanosecond)
		}
		if j >= len(timeline.InputStarts) || !timeline.InputStarts[j].Equal(receipt.AcceptedAt) ||
			(j+1 < len(timeline.InputStarts) && timeline.InputStarts[j+1].Before(boundary)) {
			break
		}
		when := s.DispatchedAt
		if i == last {
			when = point.DispatchedAt
		} else if when.IsZero() {
			when = receipt.AcceptedAt
		}
		c.RecordedAt = when
		c.Actions = append(c.Actions, recordreplay.Action{Type: "tap", OffsetMillis: when.UnixMilli(), Target: &recordreplay.ActionTarget{
			Activity: pages[s.From], ResourceID: a.ResourceID, Text: a.Text, ContentDescription: a.Description, ClassName: a.Class, ObservationID: s.ObservationID,
		}})
		nextAt = receipt.AcceptedAt
	}
	if len(c.Actions) == 0 {
		return c, errors.New("unconfirmed sequence: final action lacks a matching semantic tap, receipt or continuous timeline")
	}
	slices.Reverse(c.Actions)
	origin := c.Actions[0].OffsetMillis
	for i := range c.Actions {
		c.Actions[i].OffsetMillis -= origin
	}
	c.SchemaVersion, c.Name, c.Package = recordreplay.SchemaVersion, "incident-"+issue.Fingerprint, state.Package
	c.Incident = &recordreplay.IncidentCheckpoint{FingerprintVersion: issue.FingerprintVersion, Fingerprint: issue.Fingerprint, ObserveMillis: age.Milliseconds() + 2000}
	err = c.Seal()
	return c, err
}

func validTap(s exploration.Step, r execution.ActionReceipt, pkg, activity string) bool {
	a := s.Action
	if a.Type != "tap" || a.Backtrack || a.Recovery || a.SpecialKind != "" || (a.Text == "" && a.Description == "" && a.ResourceID == "") ||
		!strings.HasPrefix(activity, pkg+"/") || s.StepID == "" || s.ObservationID == "" || s.ObservationID != r.ObservationID ||
		r.Status != execution.ReceiptExecuted || r.AcceptedAt.IsZero() || r.SourceFingerprint != s.From {
		return false
	}
	data, err := json.Marshal(a)
	return err == nil && r.ActionFingerprint == fmt.Sprintf("%x", sha256.Sum256(data))
}
