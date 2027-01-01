package realtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestQuotas(t *testing.T) {
	d := Quotas{}.WithDefaults()
	want := Quotas{Connections: 1000, MessagesPerSecond: 100, ConnectionMessagesPerSecond: 10,
		ChannelsPerConnection: 20, PresenceBytes: 2048, MessageBytes: 65536}
	if d != want {
		t.Fatalf("defaults %+v", d)
	}
	if got := (Quotas{Connections: 5}).WithDefaults(); got.Connections != 5 || got.MessagesPerSecond != 100 {
		t.Fatalf("partial %+v", got)
	}
	// An app lowers, never raises; anything else keeps the ceiling.
	got := d.lower(json.RawMessage(`{"connections":10,"messages_per_second":101,"connection_messages_per_second":-1,"channels_per_connection":0,"presence_bytes":100,"message_bytes":1}`))
	want.Connections, want.PresenceBytes, want.MessageBytes = 10, 100, 1
	if got != want {
		t.Fatalf("lowered %+v", got)
	}
	for _, raw := range []string{``, `{}`, `null`, `[1]`, `{"connections":"x"}`} {
		if got := d.lower(json.RawMessage(raw)); got != d {
			t.Errorf("%q changed quotas: %+v", raw, got)
		}
	}
}

func TestBucket(t *testing.T) {
	var b bucket
	now := time.Unix(1000, 0)
	for i := range 3 {
		if !b.take(1, 3, now) {
			t.Fatalf("burst %d refused", i)
		}
	}
	if b.take(1, 3, now) {
		t.Fatal("over the burst")
	}
	if !b.take(1, 3, now.Add(time.Second)) || b.take(1, 3, now.Add(time.Second)) {
		t.Fatal("refill of one per second")
	}
	// Idle time never accumulates past the burst.
	later := now.Add(time.Hour)
	for range 3 {
		b.take(1, 3, later)
	}
	if b.take(1, 3, later) {
		t.Fatal("accumulated past the burst")
	}
}

func limited(t *testing.T, limits Quotas) *hubFixture {
	return newHubFixture(t, HubOptions{Limits: limits})
}

func TestHubChannelQuota(t *testing.T) {
	f := limited(t, Quotas{ChannelsPerConnection: 2})
	a := f.connect("app1", "u1/s1/member")
	a.join("room:1", false)
	a.join("room:2", false)
	a.send(`{"type":"join","ref":"j","channel":"room:3"}`)
	a.expectError(CodeQuotaExceeded)
	a.join("room:2", false) // joining again is not another channel
	a.send(`{"type":"leave","ref":"l","channel":"room:1"}`)
	a.expectAck()
	a.join("room:3", false)
}

// RT-25: a connection over its rate affects no other.
func TestHubConnectionRate(t *testing.T) {
	f := limited(t, Quotas{ConnectionMessagesPerSecond: 3})
	a, b := f.connect("app1", "u1/s1/member"), f.connect("app1", "u2/s2/member")
	a.join("room:1", false)
	b.join("room:1", false)
	a.expectPresence(PresenceJoin, b.id)
	for range 3 {
		a.publish("room:1", "x", "")
		a.expectAck()
	}
	a.publish("room:1", "x", "")
	a.expectError(CodeQuotaExceeded)
	b.publish("room:1", "x", "")
	b.expectAck()
}

// RT-25: the app rate is shared by its connections and by nobody else.
func TestHubAppRate(t *testing.T) {
	f := limited(t, Quotas{MessagesPerSecond: 2})
	a, b, other := f.connect("app1", "u1/s1/member"), f.connect("app1", "u2/s2/member"), f.connect("app2", "u1/s1/member")
	a.join("room:1", false)
	b.join("room:1", false)
	a.expectPresence(PresenceJoin, b.id)
	other.join("room:1", false)
	a.publish("room:1", "x", "")
	a.expectAck()
	b.publish("room:1", "x", "")
	b.expectAck()
	b.publish("room:1", "x", "")
	b.expectError(CodeQuotaExceeded)
	other.publish("room:1", "x", "")
	other.expectAck()
}

// A client that ignores the errors is disconnected.
func TestHubRepeatedlyOverQuota(t *testing.T) {
	f := limited(t, Quotas{ConnectionMessagesPerSecond: 1})
	a := f.connect("app1", "u1/s1/member")
	a.join("room:1", false)
	for range maxQuotaRefusals + 10 {
		ctxSend(a, `{"type":"publish","ref":"p","channel":"room:1","data":"x"}`)
	}
	for {
		m := a.next()
		if m.Close != 0 {
			if m.Close != CloseQuotaExceeded {
				t.Fatalf("close %d", m.Close)
			}
			return
		}
	}
}

func TestHubConnectionQuota(t *testing.T) {
	f := limited(t, Quotas{Connections: 1})
	first := f.connect("app1", "u1/s1/member")
	ws, _, err := dial(t, f.srv, "app1", bearer("u2/s2/member"))
	if err != nil {
		t.Fatal(err)
	}
	if m, got := readServer(t, ws); int(got) != CloseQuotaExceeded {
		t.Fatalf("over the app's connections: %+v, close %d", m, got)
	}
	f.connect("app2", "u1/s1/member")
	first.join("room:1", false)

	// The place is freed, and refused connections did not take one.
	first.ws.CloseNow()
	deadline := time.Now().Add(2 * time.Second)
	for {
		ws, _, err := dial(t, f.srv, "app1", bearer("u3/s3/member"))
		if err != nil {
			t.Fatal(err)
		}
		if m, _ := readServer(t, ws); m.Type == TypeAuthOK {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("place not freed")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The app's own quotas apply, and change with its config.
func TestHubAppQuotas(t *testing.T) {
	f := newHubFixture(t, HubOptions{})
	cfg := *f.config.Load()
	cfg.Quotas = json.RawMessage(`{"channels_per_connection":1,"message_bytes":4,"presence_bytes":10}`)
	f.config.Store(&cfg)

	a := f.connect("app1", "u1/s1/member")
	a.send(`{"type":"join","ref":"j","channel":"room:1","presence":{"name":"too long"}}`)
	a.expectError(CodePayloadTooLarge)
	a.join("room:1", false)
	a.send(`{"type":"join","ref":"j","channel":"room:2"}`)
	a.expectError(CodeQuotaExceeded)
	a.publish("room:1", "12345", "")
	a.expectError(CodePayloadTooLarge)
	a.publish("room:1", "1", "")
	a.expectAck()
	a.send(`{"type":"presence_update","ref":"u","channel":"room:1","state":{"n":"` + strings.Repeat("x", 20) + `"}}`)
	a.expectError(CodePayloadTooLarge)

	cfg2 := cfg
	cfg2.Quotas = nil
	f.config.Store(&cfg2)
	a.join("room:2", false)
}

// ctxSend writes without failing: the server may already be closing.
func ctxSend(c *client, s string) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = c.ws.Write(ctx, websocket.MessageText, []byte(s))
}
