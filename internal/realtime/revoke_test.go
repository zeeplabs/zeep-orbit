package realtime

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

var bg = context.Background()

func expectClose(t *testing.T, c *client, code int) {
	t.Helper()
	for {
		m := c.next()
		if m.Close == 0 && m.Type == TypePresence {
			continue
		}
		if m.Close != code {
			t.Fatalf("want close %d, got %+v", code, m)
		}
		return
	}
}

// RT-30, RT-31, RT-32 and RT-27.
func TestHubRevoke(t *testing.T) {
	f := newHubFixture(t, HubOptions{})
	watcher := f.connect("app1", "u9/s9/member")
	watcher.join("room:1", false)
	lost, kept := f.connect("app1", "u1/s1/member"), f.connect("app1", "u1/s2/member")
	elsewhere := f.connect("app2", "u1/s1/member")
	svc := f.connect("app1", "svc/j1/x")
	lost.join("room:1", false)
	watcher.expectPresence(PresenceJoin, lost.id)

	f.hub.RevokeSession(bg, "app1", "s1")
	expectClose(t, lost, CloseRevoked)
	watcher.expectPresence(PresenceLeave, lost.id)
	kept.join("room:1", false)      // same user, other session
	elsewhere.join("room:1", false) // same ids, other app

	f.hub.RevokeToken(bg, "app1", "j1")
	expectClose(t, svc, CloseRevoked)

	f.hub.RevokeUser(bg, "app1", "u1")
	expectClose(t, kept, CloseRevoked)
	elsewhere.publish("room:1", "alive", "")
	elsewhere.expectAck()

	// An empty id must not match the connections that lack that id.
	other := f.connect("app1", "svc/j2/x")
	f.hub.RevokeSession(bg, "app1", "")
	f.hub.RevokeUser(bg, "app1", "")
	f.hub.RevokeToken(bg, "app1", "")
	time.Sleep(50 * time.Millisecond)
	other.join("room:1", false)
}

// Frames that arrive between the revocation and the end of the close
// handshake are ignored.
func TestHubIgnoresFramesAfterRevocation(t *testing.T) {
	f := newHubFixture(t, HubOptions{})
	bad, victim := f.connect("app1", "u1/s1/member"), f.connect("app1", "u2/s2/member")
	victim.join("room:1", true)
	bad.join("room:1", false)
	victim.expectPresence(PresenceJoin, bad.id)

	f.hub.RevokeSession(bg, "app1", "s1")
	deadline := time.Now().Add(2 * time.Second)
	for !f.hub.closing("app1", bad.id) {
		if time.Now().After(deadline) {
			t.Fatal("not revoked")
		}
		time.Sleep(time.Millisecond)
	}
	// Not reading yet, so the server has not seen the close reply.
	bad.publish("room:1", "from a revoked session", "")
	expectClose(t, bad, CloseRevoked)
	victim.expectPresence(PresenceLeave, bad.id)
	victim.publish("room:1", "marker", `,"self":true`)
	got := []frame{victim.next(), victim.next()}
	for _, m := range got {
		if m.Type == TypeMessage && m.Data != "marker" {
			t.Fatalf("delivered after revocation: %q", m.Data)
		}
	}
}

type liveness struct {
	mu       sync.Mutex
	sessions map[string]string // sid to user id
	tokens   map[string]bool
	err      error
}

func (l *liveness) options(sweep time.Duration) HubOptions {
	return HubOptions{
		SweepInterval: sweep,
		LiveSessions: func(_ context.Context, _ string, sids []string) (map[string]string, error) {
			l.mu.Lock()
			defer l.mu.Unlock()
			live := map[string]string{}
			for _, sid := range sids {
				if user, ok := l.sessions[sid]; ok {
					live[sid] = user
				}
			}
			return live, l.err
		},
		LiveTokens: func(_ context.Context, _ string, jtis []string) (map[string]bool, error) {
			l.mu.Lock()
			defer l.mu.Unlock()
			live := map[string]bool{}
			for _, jti := range jtis {
				live[jti] = l.tokens[jti]
			}
			return live, l.err
		},
	}
}

func (l *liveness) set(fn func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fn()
}

// RT-33: a still valid JWT of a revoked session is refused before auth_ok.
func TestHubChecksLivenessOnConnect(t *testing.T) {
	l := &liveness{sessions: map[string]string{"s1": "u1", "s2": "someone-else"}, tokens: map[string]bool{"j1": true}}
	f := newHubFixture(t, l.options(time.Hour))
	f.connect("app1", "u1/s1/member").join("room:1", false)
	f.connect("app1", "svc/j1/x").join("room:1", false)

	refused := func(token string, code int) {
		t.Helper()
		ws, _, err := dial(t, f.srv, "app1", bearer(token))
		if err != nil {
			t.Fatal(err)
		}
		if m, got := readServer(t, ws); int(got) != code {
			t.Fatalf("%s: message %+v, close %d, want %d", token, m, got, code)
		}
	}
	refused("u1/gone/member", CloseRevoked)
	refused("u1/s2/member", CloseRevoked) // session of another user
	refused("svc/j2/x", CloseRevoked)
	l.set(func() { l.err = errors.New("database down") })
	refused("u1/s1/member", CloseUnavailable)
}

// Safety net for a change made straight in the database, or a lost message.
func TestHubSweep(t *testing.T) {
	l := &liveness{sessions: map[string]string{"s1": "u1", "s2": "u2"}, tokens: map[string]bool{"j1": true}}
	f := newHubFixture(t, l.options(20*time.Millisecond))
	a, b, svc := f.connect("app1", "u1/s1/member"), f.connect("app1", "u2/s2/member"), f.connect("app1", "svc/j1/x")

	// A failing query closes nobody.
	l.set(func() { l.err = errors.New("database down"); delete(l.sessions, "s1") })
	time.Sleep(100 * time.Millisecond)
	if f.hub.closing("app1", a.id) {
		t.Fatal("closed on a failed query")
	}
	l.set(func() { l.err = nil; l.tokens["j1"] = false })
	expectClose(t, a, CloseRevoked)
	expectClose(t, svc, CloseRevoked)
	b.join("room:1", false)
}
