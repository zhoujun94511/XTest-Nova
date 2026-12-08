package runner

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Each group counts matching log lines and occupied one-second windows. Several
// lines can describe a single operation. Messages and URLs are never exported.
type AppLogGroup struct {
	Kind                   string    `json:"kind"`
	Code                   string    `json:"code"`
	PID                    int       `json:"pid"`
	FirstAt                time.Time `json:"firstAt"`
	LastAt                 time.Time `json:"lastAt"`
	Lines                  int       `json:"lines"`
	SecondWindows          int       `json:"secondWindows"`
	SecondWindowsTruncated bool      `json:"secondWindowsTruncated,omitempty"`
}

type AppLogSignals struct {
	Groups             []AppLogGroup `json:"groups"`
	HTTP2xxMillis      []int64       `json:"http2xxMillis,omitempty"`
	DroppedGroupsLines int           `json:"droppedGroupLines,omitempty"`
	HTTP2xxTruncated   bool          `json:"http2xxTruncated,omitempty"`
}

type signalKey struct {
	kind, code string
	pid        int
}

type appLogCollector struct {
	groups    map[signalKey]*signalGroup
	responses []int64
	dropped   int
	truncated bool
}

type signalGroup struct {
	AppLogGroup
	seconds map[int64]struct{}
}

var (
	responseHeader  = regexp.MustCompile(`(?i)^response\s*:\s*[^,\r\n]{1,512},\s*code\s*=\s*([2-5][0-9][0-9])\b`)
	httpResult      = regexp.MustCompile(`(?i)(?:<--\s+|HTTP(?:/[0-9.]+)?\s+|HTTP(?:\s+status)?(?:\s*code)?["'\s:=]+)([2-5][0-9][0-9])\b`)
	componentResult = regexp.MustCompile(`(?i)\b(statusCode|responseCode)["'\s:=]+(-?[0-9]{1,4})\b`)
)

func (c *appLogCollector) observe(pid int, message string, at time.Time) {
	lower := strings.ToLower(message)
	if strings.HasPrefix(lower, "response:") {
		if m := responseHeader.FindStringSubmatch(message); m != nil {
			// The transport may return 200 while the body reports an upstream 403.
			// Both signals have meaning; the outer status belongs to the response.
			c.http(pid, m[1], at)
		}
	}
	if strings.Contains(lower, "http") || strings.Contains(message, "<--") {
		if m := httpResult.FindStringSubmatch(message); m != nil {
			c.http(pid, m[1], at)
			return
		}
	}
	if strings.Contains(lower, "responsecode") || strings.Contains(lower, "statuscode") {
		if m := componentResult.FindStringSubmatch(message); m != nil {
			code, _ := strconv.Atoi(m[2])
			if code >= 200 && code <= 599 && (strings.Contains(lower, "http") || strings.Contains(lower, "url")) {
				c.http(pid, m[2], at)
			} else if code != 0 {
				c.record(signalKey{strings.ToLower(m[1]), m[2], pid}, at)
			}
		}
	}
	if strings.Contains(lower, "not found") && (strings.Contains(lower, "status") || strings.Contains(lower, "resource")) {
		c.record(signalKey{"resource_lookup", "not_found", pid}, at)
	}
}

func (c *appLogCollector) http(pid int, code string, at time.Time) {
	switch code[0] {
	case '2':
		ms := at.UnixMilli()
		if n := len(c.responses); n > 0 && c.responses[n-1] == ms {
			return
		}
		if len(c.responses) >= 8192 {
			c.truncated = true
			return
		}
		c.responses = append(c.responses, ms)
	case '4', '5':
		c.record(signalKey{"http_response", code, pid}, at)
	}
}

func (c *appLogCollector) record(key signalKey, at time.Time) {
	if c.groups == nil {
		c.groups = map[signalKey]*signalGroup{}
	}
	g := c.groups[key]
	if g == nil {
		if len(c.groups) >= 128 {
			c.dropped++
			return
		}
		g = &signalGroup{AppLogGroup: AppLogGroup{Kind: key.kind, Code: key.code, PID: key.pid, FirstAt: at}, seconds: map[int64]struct{}{}}
		c.groups[key] = g
	}
	g.Lines++
	if _, seen := g.seconds[at.Unix()]; !seen {
		if len(g.seconds) < 8192 {
			g.seconds[at.Unix()] = struct{}{}
			g.SecondWindows++
		} else {
			g.SecondWindowsTruncated = true
		}
	}
	if at.Before(g.FirstAt) {
		g.FirstAt = at
	}
	if at.After(g.LastAt) {
		g.LastAt = at
	}
}

func (s *IncidentLog) AppLogSignals() *AppLogSignals {
	if s == nil || s.writer == nil || s.writer.incidents == nil {
		return nil
	}
	s.writer.mu.Lock()
	defer s.writer.mu.Unlock()
	c := &s.writer.incidents.signals
	out := &AppLogSignals{Groups: []AppLogGroup{}, HTTP2xxMillis: append([]int64(nil), c.responses...), DroppedGroupsLines: c.dropped, HTTP2xxTruncated: c.truncated}
	sort.Slice(out.HTTP2xxMillis, func(i, j int) bool { return out.HTTP2xxMillis[i] < out.HTTP2xxMillis[j] })
	for _, g := range c.groups {
		out.Groups = append(out.Groups, g.AppLogGroup)
	}
	sort.Slice(out.Groups, func(i, j int) bool {
		a, b := out.Groups[i], out.Groups[j]
		if a.PID != b.PID {
			return a.PID < b.PID
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Code < b.Code
	})
	return out
}
