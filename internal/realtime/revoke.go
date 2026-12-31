package realtime

import (
	"context"
	"runtime/debug"
	"time"
)

// Revoker disconnects what a revocation takes access from, on every pod.
// Callers invoke it after the database change has committed. It returns no
// error: the periodic sweep is the safety net for a message that is lost.
type Revoker interface {
	RevokeSession(ctx context.Context, app, sessionID string)
	RevokeUser(ctx context.Context, app, userID string)
	RevokeToken(ctx context.Context, app, jti string)
}

// NopRevoker is the Revoker of an installation with realtime off.
type NopRevoker struct{}

// RevokeSession does nothing.
func (NopRevoker) RevokeSession(context.Context, string, string) {}

// RevokeUser does nothing.
func (NopRevoker) RevokeUser(context.Context, string, string) {}

// RevokeToken does nothing.
func (NopRevoker) RevokeToken(context.Context, string, string) {}

var (
	_ Revoker = (*Hub)(nil)
	_ Revoker = NopRevoker{}
)

// RevokeSession closes the connections of one login session.
func (h *Hub) RevokeSession(ctx context.Context, app, sessionID string) {
	h.revoke(ctx, ControlRevokeSession, app, sessionID)
}

// RevokeUser closes every connection of a user.
func (h *Hub) RevokeUser(ctx context.Context, app, userID string) {
	h.revoke(ctx, ControlRevokeUser, app, userID)
}

// RevokeToken closes the connections of an app token.
func (h *Hub) RevokeToken(ctx context.Context, app, jti string) {
	h.revoke(ctx, ControlRevokeToken, app, jti)
}

func (h *Hub) revoke(ctx context.Context, kind ControlKind, app, id string) {
	if id == "" {
		return
	}
	// The change is already committed, so a cancelled request must not stop it
	// from being announced.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), backendTimeout)
	defer cancel()
	if err := h.Bus.Control(ctx, ControlMsg{Kind: kind, AppID: app, ID: id}); err != nil {
		h.Logf("realtime: app %s: %s: %v", app, kind, err)
	}
}

func (h *Hub) control(m ControlMsg) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.conns {
		if c.app != m.AppID {
			continue
		}
		var id string
		switch m.Kind {
		case ControlRevokeSession:
			id = c.sid
		case ControlRevokeUser:
			id = c.userID
		case ControlRevokeToken:
			id = c.tokenID
		}
		if id != "" && id == m.ID {
			c.shutdown(CloseRevoked, "revoked")
		}
	}
}

// admit checks in the database that what the token names still exists. It runs
// after the connection is registered, so a revocation in between is not lost.
func (h *Hub) admit(ctx context.Context, c *conn) bool {
	ctx, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()
	dead, err := h.dead(ctx, c.app, []*conn{c})
	switch {
	case err != nil:
		h.Logf("realtime: app %s: check session: %v", c.app, err)
		c.shutdown(CloseUnavailable, "unavailable")
	case len(dead) > 0:
		c.shutdown(CloseRevoked, "revoked")
	default:
		return true
	}
	return false
}

// dead returns the connections of one app whose session or app token is gone.
func (h *Hub) dead(ctx context.Context, app string, conns []*conn) ([]*conn, error) {
	var sessions, tokens []string
	for _, c := range conns {
		if c.sid != "" {
			sessions = append(sessions, c.sid)
		}
		if c.tokenID != "" {
			tokens = append(tokens, c.tokenID)
		}
	}
	var liveSessions map[string]string
	var liveTokens map[string]bool
	var err error
	if len(sessions) > 0 && h.LiveSessions != nil {
		if liveSessions, err = h.LiveSessions(ctx, app, sessions); err != nil {
			return nil, err
		}
	}
	if len(tokens) > 0 && h.LiveTokens != nil {
		if liveTokens, err = h.LiveTokens(ctx, app, tokens); err != nil {
			return nil, err
		}
	}
	var dead []*conn
	for _, c := range conns {
		if c.sid != "" && h.LiveSessions != nil && liveSessions[c.sid] != c.userID ||
			c.tokenID != "" && h.LiveTokens != nil && !liveTokens[c.tokenID] {
			dead = append(dead, c)
		}
	}
	return dead, nil
}

func (h *Hub) sweepLoop() {
	t := time.NewTicker(h.SweepInterval)
	defer t.Stop()
	for {
		select {
		case <-h.done:
			return
		case <-t.C:
			h.sweep()
		}
	}
}

// sweep closes connections whose session or token went away without a control
// message. A failed query closes nothing.
func (h *Hub) sweep() {
	defer func() {
		if p := recover(); p != nil {
			h.Logf("realtime: sweep panic (%T)\n%s", p, debug.Stack())
		}
	}()
	byApp := map[string][]*conn{}
	h.mu.RLock()
	for c := range h.conns {
		byApp[c.app] = append(byApp[c.app], c)
	}
	h.mu.RUnlock()

	for app, conns := range byApp {
		ctx, cancel := context.WithTimeout(context.Background(), backendTimeout)
		dead, err := h.dead(ctx, app, conns)
		cancel()
		if err != nil {
			h.Logf("realtime: app %s: sweep: %v", app, err)
			continue
		}
		for _, c := range dead {
			c.shutdown(CloseRevoked, "revoked")
		}
	}
}

// closing reports whether a connection of this pod is being closed.
func (h *Hub) closing(app, connectionID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.conns {
		if c.app == app && c.id == connectionID {
			return c.isClosing()
		}
	}
	return false
}
