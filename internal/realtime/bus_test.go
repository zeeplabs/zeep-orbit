package realtime

import (
	"context"
	"testing"
	"time"
)

func nextEvent(t *testing.T, b Bus) Event {
	t.Helper()
	select {
	case e := <-b.Receive():
		return e
	case <-time.After(time.Second):
		t.Fatal("no event")
		return Event{}
	}
}

func noEvent(t *testing.T, b Bus) {
	t.Helper()
	select {
	case e := <-b.Receive():
		t.Fatalf("unexpected event %+v", e)
	case <-time.After(20 * time.Millisecond):
	}
}

// RT-18, RT-20: publish order is kept, and apps never see each other.
func TestMemoryBusOrderAndIsolation(t *testing.T) {
	ctx := context.Background()
	b := NewMemoryBus(16)
	defer b.Close()
	if err := b.Subscribe(ctx, "app1", "lobby"); err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{"1", "2", "3"} {
		if err := b.Publish(ctx, "app1", "lobby", Envelope{Payload: []byte(p)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"1", "2", "3"} {
		e := nextEvent(t, b)
		if e.AppID != "app1" || e.Channel != "lobby" || e.Envelope == nil || string(e.Envelope.Payload) != want {
			t.Fatalf("got %+v, want payload %s", e, want)
		}
	}

	_ = b.Publish(ctx, "app2", "lobby", Envelope{})
	_ = b.Publish(ctx, "app1", "other", Envelope{})
	noEvent(t, b)

	if err := b.Unsubscribe(ctx, "app1", "lobby"); err != nil {
		t.Fatal(err)
	}
	_ = b.Publish(ctx, "app1", "lobby", Envelope{})
	noEvent(t, b)
}

func TestMemoryBusControlAndBackpressure(t *testing.T) {
	ctx := context.Background()
	b := NewMemoryBus(1)
	if err := b.Control(ctx, ControlMsg{Kind: ControlRevokeSession, AppID: "app1", ID: "s1"}); err != nil {
		t.Fatal(err)
	}

	// The queue is full: a publisher waits, bounded by its context, instead
	// of dropping or growing without limit.
	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if err := b.Control(short, ControlMsg{Kind: ControlRevokeUser}); err == nil {
		t.Fatal("full queue accepted a message")
	}

	if e := nextEvent(t, b); e.Control == nil || e.Control.ID != "s1" || e.Control.Kind != ControlRevokeSession {
		t.Fatalf("got %+v", e)
	}

	b.Close()
	b.Close()
	if err := b.Control(ctx, ControlMsg{}); err == nil {
		t.Fatal("closed bus accepted a message")
	}
}
