package auth

import (
	"sync"
	"time"
)

// logLimiter caps how many log lines an unauthenticated endpoint can write
// per window. /google/login takes a caller-chosen redirect and needs no
// credentials, so without a cap anyone could fill the log by repeating
// rejected requests. When a window that suppressed lines ends, the next
// allowed call reports how many were dropped.
type logLimiter struct {
	mu          sync.Mutex
	max         int
	window      time.Duration
	now         func() time.Time
	windowStart time.Time
	count       int
	suppressed  int
}

func newLogLimiter(max int, window time.Duration) *logLimiter {
	return &logLimiter{max: max, window: window, now: time.Now}
}

// allow reports whether a line may be logged now, and how many lines were
// suppressed in earlier windows (to be reported once).
func (l *logLimiter) allow() (ok bool, suppressedBefore int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if l.windowStart.IsZero() || now.Sub(l.windowStart) >= l.window {
		l.windowStart = now
		l.count = 0
		suppressedBefore = l.suppressed
		l.suppressed = 0
	}
	if l.count >= l.max {
		l.suppressed++
		return false, suppressedBefore
	}
	l.count++
	return true, suppressedBefore
}
