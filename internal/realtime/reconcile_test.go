package realtime

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func reconciling(t *testing.T) *hubFixture {
	return newHubFixture(t, HubOptions{ReconcileInterval: 20 * time.Millisecond})
}

// RT-16: removing access reaches channels already open.
func TestHubReconcileRules(t *testing.T) {
	f := reconciling(t)
	a, b := f.connect("app1", "u1/s1/member"), f.connect("app1", "u2/s2/member")
	a.join("room:1", true)
	a.join("readonly", true)
	b.join("readonly", false)
	a.expectPresence(PresenceJoin, b.id)

	// Only room:* goes.
	f.setConfig(true, hubRules()[1:]...)
	if m := a.next(); m.Type != TypeError || m.Code != CodeForbidden || m.Channel != "room:1" {
		t.Fatalf("removed channel: %+v", m)
	}
	a.publish("room:1", "x", "")
	a.expectError(CodeNotJoined)

	// Subscribing is removed: still a member, no longer receives.
	f.setConfig(true, Rule{Pattern: "readonly", Actions: []Action{ActionJoin, ActionPublish}, Public: true})
	for _, c := range []*client{a} {
		if m := c.next(); m.Type != TypeError || m.Channel != "readonly" {
			t.Fatalf("unsubscribed: %+v", m)
		}
	}
	b.publish("readonly", "after", "")
	b.expectAck()
	a.publish("readonly", "mine", "")
	a.expectAck() // nothing delivered in between
}

// RT-02: disabling, or removing the app, closes; so does a rotated secret.
func TestHubReconcileClosesConnections(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*hubFixture)
		code   int
	}{
		"disabled": {func(f *hubFixture) { f.setConfig(false) }, CloseDisabled},
		"app gone": {func(f *hubFixture) { f.gone.Store(true) }, CloseDisabled},
		"secret":   {func(f *hubFixture) { s := "rotated"; f.secret.Store(&s) }, CloseUnauthenticated},
		"origin":   {func(f *hubFixture) { f.setConfig(true, hubRules()...) }, CloseDisabled},
	} {
		t.Run(name, func(t *testing.T) {
			f := reconciling(t)
			cfg := *f.config.Load()
			cfg.AllowedOrigins = []string{"https://a.example.com"}
			f.config.Store(&cfg)

			header := bearer("u1/s1/member")
			if name == "origin" {
				header.Set("Origin", "https://a.example.com")
			}
			ws, _, err := dial(t, f.srv, "app1", header)
			if err != nil {
				t.Fatal(err)
			}
			c := &client{t: t, ws: ws}
			c.next()
			c.join("room:1", false)
			tc.change(f)
			expectClose(t, c, tc.code)
		})
	}
}

// RT-03: a bus that stays in one pod must not serve alongside another pod.
func TestHubRefusesWithOtherInstances(t *testing.T) {
	var alive atomic.Int32
	var broken atomic.Bool
	alive.Store(1)
	f := newHubFixture(t, HubOptions{
		HeartbeatInterval: 20 * time.Millisecond,
		Heartbeat: func(context.Context) (int, error) {
			if broken.Load() {
				return 0, errors.New("database down")
			}
			return int(alive.Load()), nil
		},
	})
	a := f.connect("app1", "u1/s1/member") // available as soon as it is built

	broken.Store(true) // unknown is not "alone" nor "crowded": keep as is
	time.Sleep(80 * time.Millisecond)
	a.join("room:1", false)

	broken.Store(false)
	alive.Store(2)
	expectClose(t, a, CloseUnavailable)
	if _, status, err := dial(t, f.srv, "app1", bearer("u1/s1/member")); err == nil || status != http.StatusServiceUnavailable {
		t.Fatalf("second instance alive: status %d, err %v", status, err)
	}

	alive.Store(1)
	deadline := time.Now().Add(2 * time.Second)
	for !f.hub.Available() {
		if time.Now().After(deadline) {
			t.Fatal("did not recover")
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.connect("app1", "u1/s1/member").join("room:1", false)
}

// RT-38.
func TestHubDrain(t *testing.T) {
	var unregistered atomic.Bool
	f := newHubFixture(t, HubOptions{
		DrainSpread: 50 * time.Millisecond,
		Unregister:  func(context.Context) error { unregistered.Store(true); return nil },
	})
	clients := []*client{f.connect("app1", "u1/s1/member"), f.connect("app1", "u2/s2/member")}

	done := make(chan struct{})
	ctx, cancel := context.WithTimeout(bg, 5*time.Second)
	defer cancel()
	go func() { f.hub.Drain(ctx); close(done) }()
	for _, c := range clients {
		expectClose(t, c, CloseRestart)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("drain did not finish")
	}
	if !unregistered.Load() {
		t.Error("not unregistered")
	}
	if _, status, err := dial(t, f.srv, "app1", bearer("u1/s1/member")); err == nil || status != http.StatusServiceUnavailable {
		t.Fatalf("after drain: status %d, err %v", status, err)
	}
}
