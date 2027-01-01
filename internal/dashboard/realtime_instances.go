package dashboard

import (
	"context"
	"fmt"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/db"
)

// realtimeInstanceTTL is how long a pod counts as alive after its heartbeat.
const realtimeInstanceTTL = 15 * time.Second

// HeartbeatRealtimeInstance registers a pod that serves realtime and returns
// one plus the live pods it cannot exchange messages with: any other if this
// one or the other has the in-memory bus. The database clock decides, so pods
// with skewed clocks agree.
func HeartbeatRealtimeInstance(ctx context.Context, pool *db.Pool, id, bus string) (int, error) {
	if _, err := pool.Exec(ctx,
		`DELETE FROM zeep_system.instances WHERE last_seen < now() - make_interval(secs => $1)`,
		realtimeInstanceTTL.Seconds()); err != nil {
		return 0, fmt.Errorf("dashboard: expire realtime instances: %w", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO zeep_system.instances (id, bus) VALUES ($1, $2)
		 ON CONFLICT (id) DO UPDATE SET bus = excluded.bus, last_seen = now()`, id, bus); err != nil {
		return 0, fmt.Errorf("dashboard: realtime heartbeat: %w", err)
	}
	var alive int
	if err := pool.QueryRow(ctx,
		`SELECT 1 + count(*) FROM zeep_system.instances WHERE id <> $1 AND ($2 = 'memory' OR bus = 'memory')`,
		id, bus).Scan(&alive); err != nil {
		return 0, fmt.Errorf("dashboard: count realtime instances: %w", err)
	}
	return alive, nil
}

// RemoveRealtimeInstance takes a pod out on a clean shutdown.
func RemoveRealtimeInstance(ctx context.Context, pool *db.Pool, id string) error {
	if _, err := pool.Exec(ctx, `DELETE FROM zeep_system.instances WHERE id = $1`, id); err != nil {
		return fmt.Errorf("dashboard: remove realtime instance: %w", err)
	}
	return nil
}

// InstallationID identifies this database, shared by all its pods.
func InstallationID(ctx context.Context, pool *db.Pool) (string, error) {
	var id string
	if err := pool.QueryRow(ctx, `SELECT installation_id::text FROM zeep_system.system_config`).Scan(&id); err != nil {
		return "", fmt.Errorf("dashboard: installation id: %w", err)
	}
	return id, nil
}
