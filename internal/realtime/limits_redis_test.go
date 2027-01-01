package realtime

import (
	"context"
	"testing"
	"time"
)

func redisLimits(t *testing.T, installation string) (*RedisPresence, *RedisLimits) {
	t.Helper()
	p := redisPod(t, installation)
	return p, NewRedisLimits(p)
}

// RT-25: the app's connection quota counts every pod, and a dead pod's
// connections stop counting.
func TestRedisConnectionQuota(t *testing.T) {
	ctx := context.Background()
	inst := unique()
	deadPod, a := redisLimits(t, inst)
	_, b := redisLimits(t, inst)
	connect := func(l *RedisLimits, app string, want bool) {
		t.Helper()
		got, err := l.connect(ctx, app, 2)
		if err != nil || got != want {
			t.Fatalf("connect %s = %v, %v", app, got, err)
		}
	}
	connect(a, "app1", true)
	connect(a, "app1", true)
	connect(b, "app1", false)
	connect(b, "app2", true)
	a.disconnect(ctx, "app1")
	connect(b, "app1", true)
	connect(b, "app1", false)
	kill(t, deadPod)
	connect(b, "app1", true)
}

// Counts that drifted, after a failed release or a flushed Redis, are
// corrected by what the pod really holds.
func TestRedisConnectionQuotaHeals(t *testing.T) {
	ctx := context.Background()
	inst := unique()
	_, a := redisLimits(t, inst)
	_, b := redisLimits(t, inst)
	for range 2 {
		if _, err := a.connect(ctx, "app1", 2); err != nil {
			t.Fatal(err)
		}
	}
	// Both releases were lost: the pod now holds nothing.
	if err := a.sync(ctx, map[string]int{}); err != nil {
		t.Fatal(err)
	}
	if ok, err := b.connect(ctx, "app1", 1); !ok || err != nil {
		t.Fatal("still counted", err)
	}
	// And a count Redis forgot comes back.
	if err := a.sync(ctx, map[string]int{"app1": 1}); err != nil {
		t.Fatal(err)
	}
	if ok, err := b.connect(ctx, "app1", 2); ok || err != nil {
		t.Fatal("forgotten connection not counted", err)
	}
}

// RT-25: the app's message rate is shared by the pods, within a batch.
func TestRedisMessageRate(t *testing.T) {
	ctx := context.Background()
	inst := unique()
	_, a := redisLimits(t, inst)
	_, b := redisLimits(t, inst)
	const rate = 20
	passed := 0
	start := time.Now()
	for range 100 {
		for _, l := range []*RedisLimits{a, b} {
			ok, err := l.message(ctx, "app1", rate)
			if err != nil {
				t.Fatal(err)
			}
			if ok {
				passed++
			}
		}
	}
	// Each second touched may grant up to the rate, and no more.
	windows := int(time.Since(start)/time.Second) + 2
	if passed < rate/2 || passed > rate*windows {
		t.Fatalf("%d passed in %v", passed, time.Since(start))
	}
	if ok, err := a.message(ctx, "app2", rate); !ok || err != nil {
		t.Fatal("another app limited", err)
	}
	time.Sleep(1100 * time.Millisecond)
	if ok, err := b.message(ctx, "app1", rate); !ok || err != nil {
		t.Fatal("rate did not refill", err)
	}
}

func TestRedisJoinBucket(t *testing.T) {
	ctx := context.Background()
	inst := unique()
	_, a := redisLimits(t, inst)
	_, b := redisLimits(t, inst)
	for i, l := range []*RedisLimits{a, b, a, b} {
		ok, err := l.join(ctx, "app1", 1, 3)
		if err != nil || ok != (i < 3) {
			t.Fatalf("join %d: %v %v", i, ok, err)
		}
	}
}

// Two hubs enforce one quota.
func TestHubsShareQuotas(t *testing.T) {
	inst := unique()
	pod := func(limits Quotas) *hubFixture {
		b := redisBus(t, inst)
		p := NewRedisPresence(b)
		t.Cleanup(p.Close)
		return newHubFixture(t, HubOptions{Bus: b, Presence: p, Shared: NewRedisLimits(p), Limits: limits, PresenceInterval: time.Hour})
	}
	limits := Quotas{Connections: 2, MessagesPerSecond: 3, ConnectionMessagesPerSecond: 1000, ChannelsPerConnection: 5}
	f1, f2 := pod(limits), pod(limits)
	a, z := f1.connect("app1", "u1/s1/member"), f2.connect("app1", "u2/s2/member")
	ws, _, err := dial(t, f1.srv, "app1", bearer("u3/s3/member"))
	if err != nil {
		t.Fatal(err)
	}
	if m, got := readServer(t, ws); int(got) != CloseQuotaExceeded {
		t.Fatalf("over the installation's connections: %+v, close %d", m, got)
	}
	a.join("room:1", false)
	z.join("room:1", false)
	a.expectPresence(PresenceJoin, z.id)
	// Start with a fresh second of Redis, so only one window is touched.
	now, err := redisAdmin(t).Time(context.Background()).Result()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second - time.Duration(now.Nanosecond()) + 10*time.Millisecond)
	refused := 0
	for range 10 {
		for _, c := range []*client{a, z} {
			c.publish("room:1", "x", "")
			if m := c.next(); m.Type == TypeError && m.Code == CodeQuotaExceeded {
				refused++
			}
		}
	}
	// Two pods counting alone would let 3 each through.
	if passed := 20 - refused; passed == 0 || passed > 3 {
		t.Fatalf("%d passed, want at most 3", passed)
	}
	// A place is freed for either pod.
	a.ws.CloseNow()
	waitFor(t, "the place to free", func() bool {
		ws, _, err := dial(t, f2.srv, "app1", bearer("u4/s4/member"))
		if err != nil {
			t.Fatal(err)
		}
		m, _ := readServer(t, ws)
		return m.Type == TypeAuthOK
	})
}
