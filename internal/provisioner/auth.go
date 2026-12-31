package provisioner

import (
	"context"
	"fmt"
)

// Idempotent — safe to call on every startup.
func (p *Provisioner) provisionAuthTables(ctx context.Context, schema string) ([]string, error) {
	var created []string

	usersDDL := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %q."_auth_users" (
		"id"                 UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
		"email"              TEXT        NOT NULL UNIQUE,
		"phone"              TEXT,
		"password_hash"      TEXT        NOT NULL,
		"name"               TEXT,
		"avatar_url"         TEXT,
		"email_confirmed_at" TIMESTAMPTZ,
		"last_sign_in_at"    TIMESTAMPTZ,
		"provider"           TEXT        NOT NULL DEFAULT 'email',
		"google_id"          TEXT,
		"created_at"         TIMESTAMPTZ NOT NULL DEFAULT now(),
		"updated_at"         TIMESTAMPTZ NOT NULL DEFAULT now()
	)`, schema)

	usersCreated, err := p.createAuthTable(ctx, schema, "_auth_users", usersDDL)
	if err != nil {
		return nil, err
	}
	if usersCreated {
		created = append(created, schema+"._auth_users")
	}

	if err := p.addMissingAuthUserColumns(ctx, schema); err != nil {
		return nil, err
	}

	sessionsDDL := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %q."_auth_sessions" (
		"id"            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
		"user_id"       UUID        NOT NULL REFERENCES %q."_auth_users"("id") ON DELETE CASCADE,
		"refresh_token" TEXT        NOT NULL UNIQUE,
		"expires_at"    TIMESTAMPTZ NOT NULL,
		"created_at"    TIMESTAMPTZ NOT NULL DEFAULT now(),
		"name"          TEXT,
		"last_used_at"  TIMESTAMPTZ
	)`, schema, schema)

	sessionsCreated, err := p.createAuthTable(ctx, schema, "_auth_sessions", sessionsDDL)
	if err != nil {
		return nil, err
	}
	if sessionsCreated {
		created = append(created, schema+"._auth_sessions")
	}
	if err := p.addMissingAuthSessionColumns(ctx, schema); err != nil {
		return nil, err
	}

	return created, nil
}

// authUserColumns are the _auth_users columns added after the table was
// first shipped; addMissingAuthUserColumns adds them on older apps.
var authUserColumns = []string{"phone", "email_confirmed_at", "last_sign_in_at", "active", "provider", "google_id", "role"}

// authUserColumnsPresent reports whether _auth_users already has every
// column in authUserColumns and the email index, using catalog reads only
// (no table lock).
func (p *Provisioner) authUserColumnsPresent(ctx context.Context, schema string) (bool, error) {
	var cols int
	var hasIndex bool
	err := p.q.QueryRow(ctx,
		`SELECT
		   (SELECT count(*) FROM information_schema.columns
		    WHERE table_schema = $1 AND table_name = '_auth_users' AND column_name = ANY($2)),
		   EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname = $1 AND indexname = $3)`,
		schema, authUserColumns, schema+"_auth_users_email_idx",
	).Scan(&cols, &hasIndex)
	if err != nil {
		return false, err
	}
	return cols == len(authUserColumns) && hasIndex, nil
}

// ensureAuthUserColumns is the body of EnsureAuthUserColumns, run under the per-app DDL lock.
func (p *Provisioner) ensureAuthUserColumns(ctx context.Context, schema string) error {
	return p.addMissingAuthUserColumns(ctx, schema)
}

func (p *Provisioner) addMissingAuthUserColumns(ctx context.Context, schema string) error {
	alters := []string{
		fmt.Sprintf(`ALTER TABLE %q."_auth_users" ADD COLUMN IF NOT EXISTS "phone"              TEXT`, schema),
		fmt.Sprintf(`ALTER TABLE %q."_auth_users" ADD COLUMN IF NOT EXISTS "email_confirmed_at" TIMESTAMPTZ`, schema),
		fmt.Sprintf(`ALTER TABLE %q."_auth_users" ADD COLUMN IF NOT EXISTS "last_sign_in_at"    TIMESTAMPTZ`, schema),
		fmt.Sprintf(`ALTER TABLE %q."_auth_users" ADD COLUMN IF NOT EXISTS "active"             BOOLEAN NOT NULL DEFAULT true`, schema),
		fmt.Sprintf(`ALTER TABLE %q."_auth_users" ADD COLUMN IF NOT EXISTS "provider"           TEXT NOT NULL DEFAULT 'email'`, schema),
		fmt.Sprintf(`ALTER TABLE %q."_auth_users" ADD COLUMN IF NOT EXISTS "google_id"          TEXT`, schema),
		fmt.Sprintf(`ALTER TABLE %q."_auth_users" ADD COLUMN IF NOT EXISTS "role"               TEXT NOT NULL DEFAULT 'member'`, schema),
		fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %q ON %q."_auth_users" ("email")`, schema+"_auth_users_email_idx", schema),
	}
	for _, sql := range alters {
		if _, err := p.q.Exec(ctx, sql); err != nil {
			return fmt.Errorf("auth migration %q: %w", sql, err)
		}
	}
	return nil
}

// BackfillAuthSessionColumns runs EnsureAuthSessionColumns for every schema.
// It collects failures instead of stopping, like BackfillEnduserGrants.
func (p *Provisioner) BackfillAuthSessionColumns(ctx context.Context, schemaNames []string) []error {
	var errs []error
	for _, schema := range schemaNames {
		if err := p.EnsureAuthSessionColumns(ctx, schema); err != nil {
			errs = append(errs, fmt.Errorf("provisioner: backfill auth session columns %q: %w", schema, err))
		}
	}
	return errs
}

// EnsureAuthSessionColumns adds the _auth_sessions columns that came after the
// table first shipped. It is a no-op for an app without that table, and reads
// only the catalog (no table lock) when nothing is missing.
func (p *Provisioner) EnsureAuthSessionColumns(ctx context.Context, schema string) error {
	var table, columns bool
	err := p.q.QueryRow(ctx,
		`SELECT
		   EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = $1 AND table_name = '_auth_sessions'),
		   (SELECT count(*) = 2 FROM information_schema.columns
		    WHERE table_schema = $1 AND table_name = '_auth_sessions' AND column_name IN ('name', 'last_used_at'))`,
		schema,
	).Scan(&table, &columns)
	if err != nil {
		return err
	}
	if !table || columns {
		return nil
	}
	return p.withAppLock(ctx, schema, func(tp *Provisioner) error {
		return tp.addMissingAuthSessionColumns(ctx, schema)
	})
}

func (p *Provisioner) addMissingAuthSessionColumns(ctx context.Context, schema string) error {
	var present bool
	if err := p.q.QueryRow(ctx,
		`SELECT count(*) = 2 FROM information_schema.columns
		 WHERE table_schema = $1 AND table_name = '_auth_sessions' AND column_name IN ('name', 'last_used_at')`,
		schema,
	).Scan(&present); err != nil || present {
		return err
	}
	sql := fmt.Sprintf(`ALTER TABLE %q."_auth_sessions" ADD COLUMN IF NOT EXISTS "name" TEXT, ADD COLUMN IF NOT EXISTS "last_used_at" TIMESTAMPTZ`, schema)
	if _, err := p.q.Exec(ctx, sql); err != nil {
		return fmt.Errorf("auth migration %q: %w", sql, err)
	}
	return nil
}

func (p *Provisioner) createAuthTable(ctx context.Context, schema, table, ddl string) (bool, error) {
	var exists bool
	err := p.q.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema = $1 AND table_name = $2)`,
		schema, table,
	).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("auth table: check existence %q.%q: %w", schema, table, err)
	}
	if exists {
		return false, nil
	}
	if _, err := p.q.Exec(ctx, ddl); err != nil {
		return false, fmt.Errorf("auth table: create %q.%q: %w", schema, table, err)
	}
	return true, nil
}
