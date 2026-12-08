package runner

import (
	"regexp"
	"time"
)

// The incident stream already tracks target process lifetimes. Only the
// exception class and the emitting PID and time leave that stream.
type DependencySignal struct {
	At        time.Time `json:"at"`
	PID       int       `json:"pid"`
	Exception string    `json:"exception"`
}

var dependencyException = regexp.MustCompile(`\b(?:UnknownHostException|ConnectException|SocketTimeoutException|NoRouteToHostException|SSLHandshakeException)\b`)

func (s *IncidentLog) RecentDependencySignal(now time.Time) *DependencySignal {
	if s == nil || s.writer == nil || s.writer.incidents == nil {
		return nil
	}
	s.writer.mu.Lock()
	defer s.writer.mu.Unlock()
	last := s.writer.incidents.lastDependency
	if last.At.IsZero() || last.At.After(now) || now.Sub(last.At) > 10*time.Second {
		return nil
	}
	return &last
}
