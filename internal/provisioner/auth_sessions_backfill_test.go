package provisioner

import (
	"context"
	"os"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/db"
)

// Apps created before session names existed get the new columns at boot.
func TestBackfillAuthSessionColumns(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	const old, none = "backfill_sessions_old", "backfill_sessions_none"
	for _, sql := range []string{
		`DROP SCHEMA IF EXISTS ` + old + ` CASCADE`,
		`DROP SCHEMA IF EXISTS ` + none + ` CASCADE`,
		`CREATE SCHEMA ` + old,
		`CREATE SCHEMA ` + none,
		`CREATE TABLE ` + old + `."_auth_sessions" (id UUID PRIMARY KEY DEFAULT gen_random_uuid())`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	defer pool.Exec(ctx, `DROP SCHEMA IF EXISTS `+old+`, `+none+` CASCADE`)

	for range 2 { // idempotent
		if errs := New(pool).BackfillAuthSessionColumns(ctx, []string{old, none}); len(errs) != 0 {
			t.Fatalf("backfill: %v", errs)
		}
	}

	var cols int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_schema = $1 AND table_name = '_auth_sessions' AND column_name IN ('name', 'last_used_at')`, old,
	).Scan(&cols); err != nil || cols != 2 {
		t.Fatalf("columns = %d (err %v), want 2", cols, err)
	}
}
