package realtime

import (
	"context"
	"maps"
	"math/rand/v2"
	"runtime/debug"
	"slices"
	"time"
)

// Available reports whether this pod may take connections: it is not draining
// its bus works and, with a single-pod bus, no other pod is alive.
func (h *Hub) Available() bool {
	if bus, ok := h.Bus.(interface{ Healthy() bool }); ok && !bus.Healthy() {
		return false
	}
	return !h.draining.Load() && !h.crowded.Load()
}

func (h *Hub) connections() []*conn {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return slices.Collect(maps.Keys(h.conns))
}

func (h *Hub) every(interval time.Duration, fn func()) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-h.done:
			return
		case <-t.C:
			func() {
				defer func() {
					if p := recover(); p != nil {
						h.Logf("realtime: background panic (%T)\n%s", p, debug.Stack())
					}
				}()
				fn()
			}()
		}
	}
}

// sweeper is a presence store shared by pods, which has to be kept alive and
// cleared of dead ones.
type sweeper interface {
	sweep(ctx context.Context, here []topic) (gone []departure, expired bool, err error)
}

func (h *Hub) sweepPresence() {
	ctx, cancel := context.WithTimeout(context.Background(), backendTimeout)
	defer cancel()
	h.mu.RLock()
	here := slices.Collect(maps.Keys(h.channels))
	connections := maps.Clone(h.appConns)
	h.mu.RUnlock()
	if h.Shared != nil {
		if err := h.Shared.sync(ctx, connections); err != nil {
			h.Logf("realtime: connection quota: %v", err)
		}
	}
	gone, expired, err := h.Presence.(sweeper).sweep(ctx, here)
	for _, d := range gone {
		if err := h.announce(ctx, d.appID, d.channel, PresenceLeave, d.Member); err != nil {
			h.Logf("realtime: app %s: announce leave: %v", d.appID, err)
		}
	}
	if err != nil {
		h.Logf("realtime: presence sweep: %v", err)
	}
	if expired {
		h.Logf("realtime: this instance was considered dead, closing connections")
		for _, c := range h.connections() {
			c.shutdown(CloseUnavailable, "unavailable")
		}
	}
}

// reconcile applies the current app config to open connections.
func (h *Hub) reconcile() {
	for _, c := range h.connections() {
		h.reconcileConn(c)
	}
}

func (h *Hub) reconcileConn(c *conn) {
	// A busy connection is left for the next round, so it delays no other.
	if !c.opMu.TryLock() {
		return
	}
	defer c.opMu.Unlock()
	if c.isClosing() {
		return
	}
	cfg := c.session.Config()
	switch {
	case cfg == nil || !cfg.Enabled:
		c.shutdown(CloseDisabled, "realtime disabled")
	case c.session.Origin != "" && !originAllowed([]string{c.session.Origin}, cfg.AllowedOrigins):
		c.shutdown(CloseDisabled, "origin not allowed")
	case c.session.Stale != nil && c.session.Stale():
		c.shutdown(CloseUnauthenticated, "unauthorized")
	case cfg != c.checked:
		c.checked = cfg
		h.applyPolicy(c, cfg.Policy)
	}
}

// applyPolicy removes the connection from what it may no longer use. The
// caller holds c.opMu.
func (h *Hub) applyPolicy(c *conn, policy Policy) {
	p := c.session.Principal
	for _, channel := range slices.Sorted(maps.Keys(c.channels)) {
		switch {
		case !policy.Allows(p, channel, ActionJoin):
			h.leaveChannel(c, channel)
		case !policy.Allows(p, channel, ActionSubscribe) && h.unsubscribe(topic{c.app, channel}, c):
		default:
			continue
		}
		c.reply(ServerMessage{Type: TypeError, Channel: channel, Code: CodeForbidden})
	}
}

// beat registers the pod and, with more than one alive, stops serving: the bus
// cannot reach the others, so messages would arrive by halves. A failed
// heartbeat changes nothing.
func (h *Hub) beat() {
	if h.draining.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), backendTimeout)
	defer cancel()
	alive, err := h.Heartbeat(ctx)
	if err != nil {
		h.Logf("realtime: heartbeat: %v", err)
		return
	}
	crowded := alive > 1
	if was := h.crowded.Swap(crowded); crowded && !was {
		h.Logf("realtime: refusing connections: %d instances alive without a shared bus; set REALTIME_REDIS_URL on all or run one replica", alive)
	}
	if crowded {
		for _, c := range h.connections() {
			c.shutdown(CloseUnavailable, "unavailable")
		}
	}
}

// Drain stops taking connections, closes the open ones spread over
// DrainSpread, so clients do not all come back at once, and waits for them.
func (h *Hub) Drain(ctx context.Context) {
	h.mu.Lock()
	h.draining.Store(true)
	h.mu.Unlock()

	for _, c := range h.connections() {
		timer := time.AfterFunc(rand.N(h.DrainSpread), func() { c.shutdown(CloseRestart, "server restarting") })
		defer timer.Stop()
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for waiting := true; waiting; {
		h.mu.RLock()
		waiting = len(h.conns) > 0
		h.mu.RUnlock()
		select {
		case <-ctx.Done():
			waiting = false
		case <-tick.C:
		}
	}
	if h.Unregister != nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), backendTimeout)
		defer cancel()
		if err := h.Unregister(ctx); err != nil {
			h.Logf("realtime: unregister: %v", err)
		}
	}
}
