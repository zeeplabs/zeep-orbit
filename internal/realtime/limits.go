package realtime

import "sync"

// pendingLimiter caps connections that have not authenticated yet.
type pendingLimiter struct {
	mu         sync.Mutex
	total      int
	byIP       map[string]int
	max, perIP int
}

func newPendingLimiter(max, perIP int) *pendingLimiter {
	return &pendingLimiter{byIP: map[string]int{}, max: max, perIP: perIP}
}

// acquire takes a slot for ip. release may be called more than once.
func (l *pendingLimiter) acquire(ip string) (release func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total >= l.max || l.byIP[ip] >= l.perIP {
		return nil, false
	}
	l.total++
	l.byIP[ip]++
	return sync.OnceFunc(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.total--
		if l.byIP[ip]--; l.byIP[ip] == 0 {
			delete(l.byIP, ip)
		}
	}), true
}
