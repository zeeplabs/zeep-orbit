package dashboard

import (
	"context"
	"testing"
)

// RT-03: pods see each other while their heartbeat is fresh.
func TestRealtimeInstances(t *testing.T) {
	pool := stateVersionTestPool(t)
	ctx := context.Background()
	// A row left behind makes realtime refuse in any server test that follows.
	clear := func() {
		if _, err := pool.Exec(ctx, `DELETE FROM zeep_system.instances`); err != nil {
			t.Fatal(err)
		}
	}
	clear()
	t.Cleanup(clear)
	const one, two = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	beat := func(id string, want int) {
		t.Helper()
		got, err := HeartbeatRealtimeInstance(ctx, pool, id, "memory")
		if err != nil || got != want {
			t.Fatalf("heartbeat: alive = %d, err %v, want %d", got, err, want)
		}
	}
	beat(one, 1)
	beat(two, 2)
	beat(one, 2)
	if err := RemoveRealtimeInstance(ctx, pool, two); err != nil {
		t.Fatal(err)
	}
	beat(one, 1)

	// A pod that died without saying so ages out, and its row is cleared.
	beat(two, 2)
	if _, err := pool.Exec(ctx, `UPDATE zeep_system.instances SET last_seen = now() - interval '2 hours' WHERE id = $1`, two); err != nil {
		t.Fatal(err)
	}
	beat(one, 1)
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM zeep_system.instances`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("rows = %d, err %v", rows, err)
	}
}

// With a shared bus only instances without one are out of reach.
func TestRealtimeInstancesSharedBus(t *testing.T) {
	pool := stateVersionTestPool(t)
	ctx := context.Background()
	clear := func() {
		if _, err := pool.Exec(ctx, `DELETE FROM zeep_system.instances`); err != nil {
			t.Fatal(err)
		}
	}
	clear()
	t.Cleanup(clear)
	beat := func(id, bus string, want int) {
		t.Helper()
		got, err := HeartbeatRealtimeInstance(ctx, pool, id, bus)
		if err != nil || got != want {
			t.Fatalf("%s heartbeat: %d, err %v, want %d", bus, got, err, want)
		}
	}
	beat("11111111-1111-1111-1111-111111111111", "redis", 1)
	beat("22222222-2222-2222-2222-222222222222", "redis", 1)
	beat("33333333-3333-3333-3333-333333333333", "memory", 3)
	beat("11111111-1111-1111-1111-111111111111", "redis", 2)
}

func TestInstallationID(t *testing.T) {
	pool := stateVersionTestPool(t)
	ctx := context.Background()
	first, err := InstallationID(ctx, pool)
	if err != nil || len(first) != 36 {
		t.Fatalf("id %q, err %v", first, err)
	}
	if _, err := UpsertSystemConfig(ctx, pool, &SystemConfig{}); err != nil {
		t.Fatal(err)
	}
	if again, err := InstallationID(ctx, pool); err != nil || again != first {
		t.Fatalf("changed: %q, %v", again, err)
	}
}
