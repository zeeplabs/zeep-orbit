package realtime

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func redisURL(t *testing.T) string {
	t.Helper()
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("TEST_REDIS_URL not set")
	}
	return url
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

func redisBus(t *testing.T, installation string) *RedisBus {
	t.Helper()
	b, err := NewRedisBus(redisURL(t), installation, 16)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	waitFor(t, "redis", b.Healthy)
	return b
}

func received(t *testing.T, b *RedisBus) Event {
	t.Helper()
	select {
	case e := <-b.Receive():
		return e
	case <-time.After(3 * time.Second):
		t.Fatal("nothing received")
		return Event{}
	}
}

func silent(t *testing.T, b *RedisBus) {
	t.Helper()
	select {
	case e := <-b.Receive():
		t.Fatalf("unexpected %+v %+v", e, e.Envelope)
	case <-time.After(200 * time.Millisecond):
	}
}

// killSubscribers drops every subscriber connection, as a Redis restart would.
func killSubscribers(t *testing.T) {
	t.Helper()
	o, err := redis.ParseURL(redisURL(t))
	if err != nil {
		t.Fatal(err)
	}
	c := redis.NewClient(o)
	defer c.Close()
	if err := c.Do(context.Background(), "CLIENT", "KILL", "TYPE", "pubsub").Err(); err != nil {
		t.Fatal(err)
	}
}

// RT-18, RT-19: pods of one installation share a channel of one app and
// nothing else.
func TestRedisBus(t *testing.T) {
	ctx := context.Background()
	a, b, foreign := redisBus(t, "one"), redisBus(t, "one"), redisBus(t, "two")
	for _, bus := range []*RedisBus{b, foreign} {
		if err := bus.Subscribe(ctx, "app1", "room:1"); err != nil {
			t.Fatal(err)
		}
	}
	// Subscribed means subscribed: nothing published from now on is missed.
	env := Envelope{From: Sender{ConnectionID: "c1"}, Binary: true, Payload: []byte{0, 1, 2}}
	if err := a.Publish(ctx, "app1", "room:1", env); err != nil {
		t.Fatal(err)
	}
	e := received(t, b)
	if e.AppID != "app1" || e.Channel != "room:1" || e.Envelope == nil || e.Envelope.From != env.From ||
		string(e.Envelope.Payload) != string(env.Payload) || !e.Envelope.Binary {
		t.Fatalf("%+v %+v", e, e.Envelope)
	}
	silent(t, foreign)
	if err := a.Publish(ctx, "app2", "room:1", env); err != nil {
		t.Fatal(err)
	}
	silent(t, b)

	// Control reaches every pod without a subscription.
	msg := ControlMsg{Kind: ControlRevokeUser, AppID: "app1", ID: "u1"}
	if err := a.Control(ctx, msg); err != nil {
		t.Fatal(err)
	}
	for _, bus := range []*RedisBus{a, b} {
		if e := received(t, bus); e.Control == nil || *e.Control != msg || e.AppID != "app1" {
			t.Fatalf("%+v", e)
		}
	}
	silent(t, foreign)

	if err := b.Unsubscribe(ctx, "app1", "room:1"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if err := a.Publish(ctx, "app1", "room:1", env); err != nil {
		t.Fatal(err)
	}
	silent(t, b)
}

// RT-39: a lost subscription is reported once and comes back by itself.
func TestRedisBusRecovers(t *testing.T) {
	ctx := context.Background()
	b := redisBus(t, "recover")
	if err := b.Subscribe(ctx, "app1", "room:1"); err != nil {
		t.Fatal(err)
	}
	killSubscribers(t)
	if e := received(t, b); !e.Lost {
		t.Fatalf("%+v", e)
	}
	waitFor(t, "recovery", b.Healthy)
	time.Sleep(100 * time.Millisecond)
	if err := b.Publish(ctx, "app1", "room:1", Envelope{Payload: []byte("x")}); err != nil {
		t.Fatal(err)
	}
	if e := received(t, b); e.Envelope == nil {
		t.Fatalf("%+v", e)
	}
}

func TestRedisBusUnreachable(t *testing.T) {
	b, err := NewRedisBus("redis://127.0.0.1:1", "x", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if b.Healthy() || b.Subscribe(ctx, "app1", "room:1") == nil {
		t.Fatal("unreachable redis reported as usable")
	}
	if _, err := NewRedisBus("redis://user:secret@[bad", "x", 1); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("err %v", err)
	}
}

// Two pods exchange messages and survive a Redis outage.
func TestHubsShareRedis(t *testing.T) {
	url := redisURL(t)
	presence := NewMemoryPresence() // shared until presence moves to Redis
	pod := func() (*hubFixture, *RedisBus) {
		b, err := NewRedisBus(url, "hubs", 16)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(b.Close)
		waitFor(t, "redis", b.Healthy)
		return newHubFixture(t, HubOptions{Bus: b, Presence: presence}), b
	}
	f1, b1 := pod()
	f2, _ := pod()
	a, z := f1.connect("app1", "u1/s1/member"), f2.connect("app1", "u2/s2/member")
	a.join("room:1", true)
	z.join("room:1", true)
	a.expectPresence(PresenceJoin, z.id)
	a.publish("room:1", "over", "")
	a.expectAck()
	z.expectMessage("over")
	z.publish("room:1", "back", "")
	z.expectAck()
	a.expectMessage("back")

	killSubscribers(t)
	for _, c := range []*client{a, z} {
		for {
			m := c.next()
			if m.Close == 0 {
				continue // leaves of the others closing
			}
			if m.Close != CloseUnavailable {
				t.Fatalf("close %d", m.Close)
			}
			break
		}
	}
	waitFor(t, "recovery", b1.Healthy)
	f1.connect("app1", "u3/s3/member").join("room:1", false)
}

// Subscribe must not return before Redis confirms, or a publish made right
// after could be missed.
func TestRedisBusWaitsForConfirmation(t *testing.T) {
	b := redisBus(t, "confirm")
	o, err := redis.ParseURL(redisURL(t))
	if err != nil {
		t.Fatal(err)
	}
	admin := redis.NewClient(o)
	defer admin.Close()
	if err := admin.Do(context.Background(), "CLIENT", "PAUSE", "300", "ALL").Err(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := b.Subscribe(context.Background(), "app1", "room:1"); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(start); waited < 200*time.Millisecond {
		t.Fatalf("returned after %v, before the confirmation", waited)
	}
}
