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
// how many are alive, itself included. The database clock decides, so pods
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
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM zeep_system.instances`).Scan(&alive); err != nil {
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
