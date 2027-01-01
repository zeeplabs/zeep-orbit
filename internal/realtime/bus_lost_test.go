package realtime

import (
	"net/http"
	"sync/atomic"
	"testing"
)

type flakyBus struct {
	*MemoryBus
	down atomic.Bool
}

func (b *flakyBus) Healthy() bool { return !b.down.Load() }

// RT-39: without the bus, connections are closed and new ones refused.
func TestHubBusLost(t *testing.T) {
	bus := &flakyBus{MemoryBus: NewMemoryBus(8)}
	f := newHubFixture(t, HubOptions{Bus: bus})
	a := f.connect("app1", "u1/s1/member")
	bus.down.Store(true)
	bus.events <- Event{Lost: true}
	if m := a.next(); m.Close != CloseUnavailable {
		t.Fatalf("%+v", m)
	}
	_, status, err := dial(t, f.srv, "app1", bearer("u1/s1/member"))
	if err == nil || status != http.StatusServiceUnavailable {
		t.Fatalf("connected without a bus: %v", err)
	}
	bus.down.Store(false)
	f.connect("app1", "u1/s1/member")
}
