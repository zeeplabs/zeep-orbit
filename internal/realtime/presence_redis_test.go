package realtime

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func redisAdmin(t *testing.T) *redis.Client {
	t.Helper()
	o, err := redis.ParseURL(redisURL(t))
	if err != nil {
		t.Fatal(err)
	}
	c := redis.NewClient(o)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// redisPod is one pod's presence, with no leftovers of earlier runs.
func redisPod(t *testing.T, installation string) *RedisPresence {
	t.Helper()
	p := NewRedisPresence(redisBus(t, installation))
	t.Cleanup(p.Close)
	return p
}

// unique is an installation of its own, so runs never see each other's keys.
func unique() string { return strconv.FormatInt(time.Now().UnixNano(), 36) }

func kill(t *testing.T, p *RedisPresence) {
	t.Helper()
	if err := redisAdmin(t).Del(context.Background(), p.podKey(p.pod)).Err(); err != nil {
		t.Fatal(err)
	}
}

func ids(members []Member) string {
	s := ""
	for _, m := range members {
		s += m.ConnectionID + ";"
	}
	return s
}

// RT-26, RT-27: same contract as the memory store, across pods.
func TestRedisPresence(t *testing.T) {
	inst := unique()
	ctx := context.Background()
	a, b, foreign := redisPod(t, inst), redisPod(t, inst), redisPod(t, inst+"x")
	m1 := Member{ConnectionID: "c2", UserID: "u1", SessionID: "s1", Principal: PrincipalUser, State: json.RawMessage(`{"n":"<a>"}`)}
	if got, err := a.Join(ctx, "app1", "room:1", m1); err != nil || ids(got) != "c2;" {
		t.Fatal(got, err)
	}
	got, err := b.Join(ctx, "app1", "room:1", Member{ConnectionID: "c1", Principal: PrincipalService})
	if err != nil || ids(got) != "c1;c2;" || got[1].UserID != "u1" || got[1].SessionID != "s1" || string(got[1].State) != `{"n":"<a>"}` {
		t.Fatalf("%+v %v", got, err)
	}
	for _, other := range [][2]any{{a, "app2"}, {foreign, "app1"}} {
		if got, err := other[0].(*RedisPresence).List(ctx, other[1].(string), "room:1"); err != nil || len(got) != 0 {
			t.Fatal(got, err)
		}
	}
	updated, ok, err := a.Update(ctx, "app1", "room:1", "c2", json.RawMessage(`{"n":2}`))
	if err != nil || !ok || updated.UserID != "u1" || string(updated.State) != `{"n":2}` {
		t.Fatal(updated, ok, err)
	}
	if _, ok, err := a.Update(ctx, "app1", "room:1", "nobody", nil); ok || err != nil {
		t.Fatal(ok, err)
	}
	if left, ok, err := a.Leave(ctx, "app1", "room:1", "c2"); err != nil || !ok || left.UserID != "u1" {
		t.Fatal(left, ok, err)
	}
	if _, ok, err := a.Leave(ctx, "app1", "room:1", "c2"); ok || err != nil {
		t.Fatal("left twice", err)
	}
	if got, _ := b.List(ctx, "app1", "room:1"); ids(got) != "c1;" {
		t.Fatal(got)
	}
}

// RT-28: a dead pod's members are removed, and announced by one pod only.
func TestRedisPresenceDeadPod(t *testing.T) {
	inst := unique()
	ctx := context.Background()
	dead, b, c := redisPod(t, inst), redisPod(t, inst), redisPod(t, inst)
	for i, p := range []*RedisPresence{dead, b, c} {
		if _, err := p.Join(ctx, "app1", "room:1", Member{ConnectionID: string(rune('a' + i))}); err != nil {
			t.Fatal(err)
		}
	}
	here := []topic{{"app1", "room:1"}}
	if gone, expired, err := b.sweep(ctx, here); len(gone) != 0 || expired || err != nil {
		t.Fatal("live pods swept", gone, expired, err)
	}
	kill(t, dead)
	first, _, err := b.sweep(ctx, here)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := c.sweep(ctx, here)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || len(second) != 0 || first[0].Member.ConnectionID != "a" || first[0].topic != here[0] {
		t.Fatalf("%+v %+v", first, second)
	}
	// The dead pod, if it was only stalled, learns it was dropped.
	if _, expired, err := dead.sweep(ctx, nil); !expired || err != nil {
		t.Fatal(expired, err)
	}
	if _, expired, _ := dead.sweep(ctx, nil); expired {
		t.Fatal("reported twice")
	}
}

// A leave that fails is retried, so no ghost stays behind a live pod.
func TestRedisPresenceRetriesLeave(t *testing.T) {
	inst := unique()
	p := redisPod(t, inst)
	if _, err := p.Join(context.Background(), "app1", "room:1", Member{ConnectionID: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := redisAdmin(t).Do(context.Background(), "CLIENT", "PAUSE", "300", "ALL").Err(); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, _, err := p.Leave(short, "app1", "room:1", "a"); err == nil {
		t.Fatal("leave did not time out")
	}
	time.Sleep(350 * time.Millisecond)
	gone, _, err := p.sweep(context.Background(), nil)
	if err != nil || len(gone) != 1 || gone[0].Member.ConnectionID != "a" {
		t.Fatal(gone, err)
	}
	if got, _ := p.List(context.Background(), "app1", "room:1"); len(got) != 0 {
		t.Fatal(got)
	}
}

// Members of a pod that died are announced to the others, and a pod that was
// given up closes its connections so that clients join again.
func TestHubsSweepPresence(t *testing.T) {
	inst := unique()
	pod := func(interval time.Duration) (*hubFixture, *RedisPresence) {
		b := redisBus(t, inst)
		p := NewRedisPresence(b)
		t.Cleanup(p.Close)
		return newHubFixture(t, HubOptions{Bus: b, Presence: p, PresenceInterval: interval}), p
	}
	f1, p1 := pod(time.Hour)
	f2, p2 := pod(20 * time.Millisecond)
	a, z := f1.connect("app1", "u1/s1/member"), f2.connect("app1", "u2/s2/member")
	a.join("room:1", false)
	z.join("room:1", false)
	a.expectPresence(PresenceJoin, z.id)
	kill(t, p1)
	z.expectPresence(PresenceLeave, a.id)

	kill(t, p2)
	if m := z.next(); m.Close != CloseUnavailable {
		t.Fatalf("%+v", m)
	}
}
