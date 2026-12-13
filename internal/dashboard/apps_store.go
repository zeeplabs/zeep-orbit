package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/zeeplabs/zeep-orbit/internal/config"
	"github.com/zeeplabs/zeep-orbit/internal/db"
	"github.com/zeeplabs/zeep-orbit/internal/provisioner"
	"github.com/zeeplabs/zeep-orbit/internal/storage"
)

// JWTSecret is omitted from JSON when empty (list responses never populate it).
type AppRow struct {
	ID                 string                  `json:"id"`
	Name               string                  `json:"name"`
	JWTSecret          string                  `json:"jwt_secret,omitempty"`
	AuthEmailEnabled   bool                    `json:"auth_email_enabled"`
	AuthProviders      json.RawMessage         `json:"auth_providers,omitempty"`
	StorageConfig      *storage.StorageConfig  `json:"storage_config,omitempty"`
	RateLimit          *config.RateLimitConfig `json:"rate_limit,omitempty"`
	EnduserRolesConfig []string                `json:"enduser_roles_config"`
	// DefaultEnduserRole is the role a new end user gets on first login. It is
	// mirrored into the DEFAULT of the app's _auth_users.role column, so every
	// replica applies it without reading this row (see SetAuthUserDefaultRole).
	DefaultEnduserRole string        `json:"default_enduser_role"`
	OwnerID            string        `json:"owner_id"`
	OwnerEmail         string        `json:"owner_email,omitempty"`
	OwnerName          string        `json:"owner_name,omitempty"`
	CreatedAt          time.Time     `json:"created_at"`
	Tables             []AppTableRow `json:"tables"`

	// CanWrite reflects the requesting user's resolved AppRole for this app
	// (GetApp handler only — never populated by ListApps/CreateApp/UpdateApp).
	// It lets a non-owner editor/admin member know they can use write-gated
	// UI (e.g. "Edit with AI") without needing /apps/{id}/members, which is
	// CanManage()-gated and 403s for anyone but an app admin.
	CanWrite bool `json:"can_write,omitempty"`
}

// EndUserAuthEnabled reports whether the app has any end-user login on: email/password or a login
// provider such as Google. _auth_users and the owner_id foreign key that restricted access
// (rls owner/enabled/policy) needs exist for every one of them (EnsureAuthTables runs when a
// provider is enabled, see anyProviderEnabled), so this, not AuthEmailEnabled alone, is the right
// condition for "this app can use restricted access". An app that only uses Google login has
// AuthEmailEnabled == false and was wrongly refused.
func (a *AppRow) EndUserAuthEnabled() bool {
	return a.AuthEmailEnabled || anyProviderEnabled(a.AuthProviders)
}

// RedactSecrets strips every credential AppRow can carry before it's ever
// serialized to a caller — the dashboard REST API (ListApps/GetApp
// handlers) and the MCP tool orbit_list_apps both hand a *AppRow straight
// to a JSON encoder, and until this existed neither one masked anything:
// StorageConfig.SecretAccessKey (a real AWS secret key), every configured
// auth provider's client_secret (e.g. a real Google OAuth client secret),
// and JWTSecret were all returned in plaintext to any caller who could see
// the app at all (any app member, not just an admin) — confirmed as a live
// incident on a production app's asset-manager schema before this fix.
//
// This must NEVER be called on the AppRow that appRowToRegistryApp
// (handler.go) converts into a live registry.App — that path needs the
// real secrets to actually operate the app (sign JWTs, talk to S3). Only
// call this immediately before a response leaves the process.
func (a *AppRow) RedactSecrets() {
	if a == nil {
		return
	}
	a.JWTSecret = ""
	if a.StorageConfig != nil {
		a.StorageConfig.SecretAccessKey = ""
	}
	a.AuthProviders = redactAuthProviderSecrets(a.AuthProviders)
}

// redactAuthProviderSecrets parses the auth_providers JSONB shape
// (map[provider]map[field]value — see internal/auth/google.go's
// getGoogleConfig for the fields a provider config actually carries) and
// replaces each provider's client_secret with a client_secret_set boolean,
// the same reveal-nothing-but-whether-it's-configured pattern
// auth_providers_store.go's GoogleProviderConfig already uses for the
// separate (dashboard-login, not per-app) auth providers table.
//
// Deliberately an ALLOW-list (appProviderDisplayFields), not a deny-list of
// known secret field names: a deny-list only protects against a secret it
// already knows to look for by exact key name, so a provider config
// carrying a credential under a different key (a future provider's
// api_key/private_key, or client_secret nested one level deeper) would
// pass straight through unredacted. Projecting onto a fixed set of known-
// safe display fields fails closed by construction — a new provider field
// is invisible here until someone deliberately adds it to the allow-list.
//
// Fails closed to an empty object on anything that doesn't parse as
// map[string]map[string]any, rather than risk passing an unrecognized
// shape through unredacted.
func redactAuthProviderSecrets(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var providers map[string]map[string]any
	if err := json.Unmarshal(raw, &providers); err != nil {
		return json.RawMessage(`{}`)
	}
	redacted := make(map[string]map[string]any, len(providers))
	for name, cfg := range providers {
		safe := make(map[string]any, len(appProviderDisplayFields)+1)
		for field := range appProviderDisplayFields {
			if v, ok := cfg[field]; ok {
				safe[field] = v
			}
		}
		if s, ok := cfg["client_secret"].(string); ok && s != "" {
			safe["client_secret_set"] = true
		}
		redacted[name] = safe
	}
	out, err := json.Marshal(redacted)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return out
}

// appProviderDisplayFields is every field an app auth provider's config
// carries that's safe to hand back to a caller as-is. See
// redactAuthProviderSecrets' doc comment for why this is an allow-list.
// Mirrors the fields internal/auth/google.go's getGoogleConfig and
// AppProviderConfig (app_providers.go) already treat as the provider's
// non-secret shape.
var appProviderDisplayFields = map[string]bool{
	"enabled":         true,
	"client_id":       true,
	"redirect_url":    true,
	"allowed_domains": true,
	// redirect_allowlist: URLs the app JWT may be delivered to after a
	// Google sign-in (internal/redirectallow). Not secret; admins and the
	// MCP read tool need to see it to diagnose a rejected redirect.
	"redirect_allowlist": true,
	"client_secret_set":  true, // so re-redacting an already-redacted config (double redaction is idempotent elsewhere) doesn't silently drop this derived flag
}

// mergeAppAuthProviders merges an incoming auth_providers payload onto the
// app's currently-stored config, per provider and per field — a field
// key that's absent, nil, or an empty string in incoming leaves the
// existing stored value untouched, exactly the convention
// auth_providers_store.go's mergeProviderConfig already established for
// the separate system-wide auth providers table (AGENTS.md §5's merge-on-
// absent-key rule). This matters specifically for client_secret: the
// dashboard UI never re-populates that field from a GET (GetAppAuthProviders
// only ever returns client_secret_set, never the plaintext), so its save
// button had no way to send back a value that wasn't either freshly
// retyped or blank — a raw column overwrite (the pre-fix behavior) meant
// saving any other field on the Login tab silently wiped out a
// previously-configured OAuth client_secret, breaking that app's Google
// login. A provider present in current but entirely absent from incoming
// is dropped — incoming represents the full desired set of providers.
func mergeAppAuthProviders(current, incoming json.RawMessage) (json.RawMessage, error) {
	var currentMap map[string]map[string]any
	if len(current) > 0 {
		_ = json.Unmarshal(current, &currentMap) // tolerate empty/malformed existing data
	}

	var incomingMap map[string]map[string]any
	if err := json.Unmarshal(incoming, &incomingMap); err != nil {
		return nil, fmt.Errorf("dashboard: invalid auth_providers payload: %w", err)
	}
	if incomingMap == nil {
		// A literal JSON `null` body unmarshals cleanly to a nil map —
		// without this, it would fall through to the loop below (which
		// ranges zero times over a nil map), produce an empty `merged`,
		// and wipe every provider the app had configured. Treat it as a
		// no-op instead: nothing to merge, current config stands.
		return current, nil
	}

	merged := make(map[string]map[string]any, len(incomingMap))
	for provider, incomingCfg := range incomingMap {
		base := make(map[string]any, len(incomingCfg))
		for k, v := range currentMap[provider] {
			base[k] = v
		}
		for k, v := range incomingCfg {
			if v == nil || v == "" {
				continue // absent/nil/empty in incoming: keep whatever's already stored
			}
			base[k] = v
		}
		merged[provider] = base
	}
	return json.Marshal(merged)
}

// decodeEnduserRolesConfig unmarshals the enduser_roles_config JSONB column.
// The column is NOT NULL DEFAULT '["member"]' (see ProvisionZeepSystem), so
// raw is never empty for a provisioned row — this only guards against a
// malformed/missing value so callers always get a non-nil slice, never null.
func decodeEnduserRolesConfig(raw []byte) []string {
	var roles []string
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &roles)
	}
	if roles == nil {
		roles = []string{}
	}
	return roles
}

// decodeAppJSONColumns fills the JSONB-backed fields of an AppRow from the
// raw column bytes. Shared by every query that reads a full apps row, so the
// dashboard, the registry snapshot and the API never decode them differently:
// an empty "{}" or a config without a bucket/enabled flag decodes to nil.
func decodeAppJSONColumns(a *AppRow, storageJSON, rateLimitJSON, enduserRolesJSON []byte) {
	if len(storageJSON) > 0 && string(storageJSON) != "{}" {
		var sc storage.StorageConfig
		if json.Unmarshal(storageJSON, &sc) == nil && sc.Bucket != "" {
			a.StorageConfig = &sc
		}
	}
	if len(rateLimitJSON) > 0 && string(rateLimitJSON) != "{}" {
		var rc config.RateLimitConfig
		if json.Unmarshal(rateLimitJSON, &rc) == nil && rc.Enabled {
			a.RateLimit = &rc
		}
	}
	a.EnduserRolesConfig = decodeEnduserRolesConfig(enduserRolesJSON)
}

// AppTableRow represents a row from zeep_system.app_tables.
type AppTableRow struct {
	ID      string                `json:"id"`
	Name    string                `json:"name"`
	RLS     string                `json:"rls"`
	Columns []config.ColumnConfig `json:"columns"`
	Indexes []config.IndexConfig  `json:"indexes"`
}

// superadmin or CanReadAnyApp (admin/auditor global) → all apps. Members → only
// apps in app_members for this user. ErrNotFound semantics are NOT used here —
// ListApps returns an empty list when the user can't see anything.
func ListApps(ctx context.Context, pool *db.Pool, user *DashboardUser) ([]*AppRow, error) {
	if user == nil {
		return nil, errors.New("dashboard: ListApps called with nil user")
	}

	var (
		rows pgx.Rows
		err  error
	)

	if user.Role == "superadmin" || CanReadAnyApp(user.Role) {
		rows, err = pool.Query(ctx,
			`SELECT a.id, a.name, a.auth_email_enabled, COALESCE(a.auth_providers, '{}'), COALESCE(a.storage_config, '{}'), COALESCE(a.rate_limit_config, '{}'), COALESCE(a.enduser_roles_config, '["member"]'), a.owner_id, COALESCE(u.email, ''), COALESCE(u.name, ''), a.created_at, a.default_enduser_role
			 FROM zeep_system.apps a
			 LEFT JOIN zeep_system.dashboard_users u ON u.id = a.owner_id
			 ORDER BY a.created_at DESC`,
		)
	} else {
		rows, err = pool.Query(ctx,
			`SELECT a.id, a.name, a.auth_email_enabled, COALESCE(a.auth_providers, '{}'), COALESCE(a.storage_config, '{}'), COALESCE(a.rate_limit_config, '{}'), COALESCE(a.enduser_roles_config, '["member"]'), a.owner_id, COALESCE(u.email, ''), COALESCE(u.name, ''), a.created_at, a.default_enduser_role
			 FROM zeep_system.apps a
			 LEFT JOIN zeep_system.dashboard_users u ON u.id = a.owner_id
			 INNER JOIN zeep_system.app_members m ON m.backend_app_id = a.id AND m.user_id = $1
			 ORDER BY a.created_at DESC`,
			user.ID,
		)
	}
	if err != nil {
		return nil, fmt.Errorf("dashboard: list apps: %w", err)
	}
	defer rows.Close()

	var apps []*AppRow
	for rows.Next() {
		var a AppRow
		var providersJSON, storageJSON, rateLimitJSON, enduserRolesJSON []byte
		if err := rows.Scan(&a.ID, &a.Name, &a.AuthEmailEnabled, &providersJSON, &storageJSON, &rateLimitJSON, &enduserRolesJSON, &a.OwnerID, &a.OwnerEmail, &a.OwnerName, &a.CreatedAt, &a.DefaultEnduserRole); err != nil {
			return nil, fmt.Errorf("dashboard: list apps scan: %w", err)
		}
		if len(providersJSON) > 0 {
			a.AuthProviders = providersJSON
		}
		decodeAppJSONColumns(&a, storageJSON, rateLimitJSON, enduserRolesJSON)
		apps = append(apps, &a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("dashboard: list apps rows: %w", err)
	}

	for _, app := range apps {
		tables, err := loadAppTables(ctx, pool, app.ID)
		if err != nil {
			return nil, err
		}
		app.Tables = tables
	}

	return apps, nil
}

// Returns the created AppRow with ID and CreatedAt populated. Tables are
// created afterwards, one at a time, via InsertAppTable.
func CreateApp(ctx context.Context, pool *db.Pool, name, ownerID string, authEmail bool) (*AppRow, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("dashboard: create app begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var app AppRow
	var storageJSON, rateLimitJSONCreate, enduserRolesJSONCreate []byte
	err = tx.QueryRow(ctx,
		`INSERT INTO zeep_system.apps (name, owner_id, auth_email_enabled)
		 VALUES ($1, $2, $3)
		 RETURNING id, name, jwt_secret, auth_email_enabled, COALESCE(auth_providers, '{}'), COALESCE(storage_config, '{}'), COALESCE(rate_limit_config, '{}'), COALESCE(enduser_roles_config, '["member"]'), owner_id, created_at, default_enduser_role`,
		name, ownerID, authEmail,
	).Scan(&app.ID, &app.Name, &app.JWTSecret, &app.AuthEmailEnabled, &app.AuthProviders, &storageJSON, &rateLimitJSONCreate, &enduserRolesJSONCreate, &app.OwnerID, &app.CreatedAt, &app.DefaultEnduserRole)
	decodeAppJSONColumns(&app, storageJSON, rateLimitJSONCreate, enduserRolesJSONCreate)
	if err != nil {
		return nil, fmt.Errorf("dashboard: create app insert: %w", err)
	}
	app.Tables = make([]AppTableRow, 0)

	// The owner is added directly to `app_members` as `admin`, replacing
	// the pre-rbac `app_ownership` insert. The migration in
	// `ProvisionZeepSystem` handles existing apps; this is the path new
	// apps take. The partial UNIQUE index on
	// (backend_app_id, user_id) WHERE backend_app_id IS NOT NULL prevents
	// duplicates (e.g. if a future migration re-runs for some reason).
	if _, err := tx.Exec(ctx,
		`INSERT INTO zeep_system.app_members (backend_app_id, user_id, role) VALUES ($1, $2, 'admin')`,
		app.ID, ownerID,
	); err != nil {
		return nil, fmt.Errorf("dashboard: add app owner to app_members: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("dashboard: create app commit: %w", err)
	}

	return &app, nil
}

// Returns the app plus the user's role on it. The role is the source of truth
// for any further capability checks the handler wants to make. ErrNotFound is
// returned both when the app doesn't exist and when the user has no access —
// "doesn't exist for you" is the security-sensitive default.
func GetApp(ctx context.Context, pool *db.Pool, appID string, user *DashboardUser) (*AppRow, AppRole, error) {
	role, err := ResolveAppRole(ctx, pool, user, AppRef{BackendAppID: appID})
	if err != nil {
		if errors.Is(err, ErrInvalidAppRef) {
			return nil, "", ErrNotFound
		}
		return nil, "", err
	}
	if !role.Effective() {
		return nil, "", ErrNotFound
	}

	var app AppRow
	var storageJSON, rateLimitJSONGet, enduserRolesJSONGet []byte
	err = pool.QueryRow(ctx,
		`SELECT id, name, jwt_secret, auth_email_enabled, COALESCE(auth_providers, '{}'), COALESCE(storage_config, '{}'), COALESCE(rate_limit_config, '{}'), COALESCE(enduser_roles_config, '["member"]'), owner_id, created_at, default_enduser_role
		 FROM zeep_system.apps WHERE id = $1`,
		appID,
	).Scan(&app.ID, &app.Name, &app.JWTSecret, &app.AuthEmailEnabled, &app.AuthProviders, &storageJSON, &rateLimitJSONGet, &enduserRolesJSONGet, &app.OwnerID, &app.CreatedAt, &app.DefaultEnduserRole)
	decodeAppJSONColumns(&app, storageJSON, rateLimitJSONGet, enduserRolesJSONGet)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", ErrNotFound
		}
		return nil, "", fmt.Errorf("dashboard: get app: %w", err)
	}

	app.Tables, err = loadAppTables(ctx, pool, app.ID)
	if err != nil {
		return nil, "", err
	}

	return &app, role, nil
}

// Requires CanWrite() (admin/editor). Tables are managed separately via
// InsertAppTable/UpdateAppTable/DeleteAppTable, one at a time. The HTTP
// handler does its own CanManage() check on top when the request touches
// auth_providers / storage_config / rate_limit_config (management-level fields).
func UpdateApp(ctx context.Context, pool *db.Pool, appID string, user *DashboardUser, authEmail bool) (*AppRow, error) {
	existing, role, err := GetApp(ctx, pool, appID, user)
	if err != nil {
		return nil, err
	}
	if !role.CanWrite() {
		return nil, ErrForbidden
	}

	var app AppRow
	var storageJSON, rateLimitJSONUpd, enduserRolesJSONUpd []byte
	err = pool.QueryRow(ctx,
		`UPDATE zeep_system.apps
		 SET auth_email_enabled = $2
		 WHERE id = $1
		 RETURNING id, name, jwt_secret, auth_email_enabled, COALESCE(auth_providers, '{}'), COALESCE(storage_config, '{}'), COALESCE(rate_limit_config, '{}'), COALESCE(enduser_roles_config, '["member"]'), owner_id, created_at, default_enduser_role`,
		appID, authEmail,
	).Scan(&app.ID, &app.Name, &app.JWTSecret, &app.AuthEmailEnabled, &app.AuthProviders, &storageJSON, &rateLimitJSONUpd, &enduserRolesJSONUpd, &app.OwnerID, &app.CreatedAt, &app.DefaultEnduserRole)
	decodeAppJSONColumns(&app, storageJSON, rateLimitJSONUpd, enduserRolesJSONUpd)
	if err != nil {
		return nil, fmt.Errorf("dashboard: update app: %w", err)
	}

	app.Tables = existing.Tables

	return &app, nil
}

// Requires CanManage() (admin only). Returns ErrForbidden if the user can see
// the app but cannot delete it; ErrNotFound if the app doesn't exist or the
// user has no access at all.
func DeleteApp(ctx context.Context, pool *db.Pool, appID string, user *DashboardUser) error {
	if _, role, err := GetApp(ctx, pool, appID, user); err != nil {
		return err
	} else if !role.CanManage() {
		return ErrForbidden
	}

	tag, err := pool.Exec(ctx, `DELETE FROM zeep_system.apps WHERE id = $1`, appID)
	if err != nil {
		return fmt.Errorf("dashboard: delete app: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CountAppUsersByRole counts _auth_users rows in the app's schema with the
// given role. Used by UpdateAppEnduserRoles to block removing a role that is
// still assigned to at least one end user. schema must be resolved via
// schemaNameForDB — never hardcode "app_" + name (AGENTS.md).
func CountAppUsersByRole(ctx context.Context, pool *db.Pool, schema, role string) (int, error) {
	var count int
	err := pool.QueryRow(ctx,
		fmt.Sprintf(`SELECT COUNT(*) FROM %q."_auth_users" WHERE role = $1`, schema),
		role,
	).Scan(&count)
	if err != nil {
		if isPgRelationNotFound(err) {
			return 0, nil
		}
		return 0, fmt.Errorf("dashboard: count app users by role: %w", err)
	}
	return count, nil
}

// CountTablePoliciesByRole counts zeep_system.table_policies rows for the app
// whose roles array contains the given role. roles is a flat JSONB array of
// strings, so the "?" existence operator (does the array contain this
// top-level element) is the correct check — not "@>", which compares JSON
// document containment. Used by UpdateAppEnduserRoles to block removing a
// role still referenced by at least one row policy.
func CountTablePoliciesByRole(ctx context.Context, pool *db.Pool, appID, role string) (int, error) {
	var count int
	err := pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM zeep_system.table_policies WHERE app_id = $1 AND roles ? $2`,
		appID, role,
	).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("dashboard: count table policies by role: %w", err)
	}
	return count, nil
}

// UpdateAppEnduserRoles replaces the full enduser_roles_config list for an
// app. Pure persistence, no validation — format checks, duplicate rejection,
// and the in-use guard against removed roles all live in the handler
// (UpdateAppEnduserRoles in handler.go), which computes the diff and calls
// this only once every check has passed.
func UpdateAppEnduserRoles(ctx context.Context, q db.Querier, appID string, roles []string, defaultRole *string) error {
	rolesJSON, err := json.Marshal(roles)
	if err != nil {
		return fmt.Errorf("dashboard: marshal enduser roles: %w", err)
	}
	// A nil defaultRole keeps the stored default (COALESCE on a NULL param).
	tag, err := q.Exec(ctx,
		`UPDATE zeep_system.apps SET enduser_roles_config = $1, default_enduser_role = COALESCE($3, default_enduser_role) WHERE id = $2`,
		rolesJSON, appID, defaultRole,
	)
	if err != nil {
		return fmt.Errorf("dashboard: update enduser roles: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateAppDefaultEnduserRole sets only the default end-user role, leaving
// enduser_roles_config untouched, so a request that only changes the default
// can't overwrite a role another admin added in the meantime. Pure
// persistence: the handler validates the role and keeps the schema's
// _auth_users.role DEFAULT in step with it.
func UpdateAppDefaultEnduserRole(ctx context.Context, q db.Querier, appID, role string) error {
	tag, err := q.Exec(ctx,
		`UPDATE zeep_system.apps SET default_enduser_role = $1 WHERE id = $2`,
		role, appID,
	)
	if err != nil {
		return fmt.Errorf("dashboard: update default enduser role: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func UpdateAppRateLimitConfig(ctx context.Context, pool *db.Pool, appID string, cfg *config.RateLimitConfig) error {
	jsonCfg, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("dashboard: marshal rate limit config: %w", err)
	}
	_, err = pool.Exec(ctx,
		`UPDATE zeep_system.apps SET rate_limit_config = $1 WHERE id = $2`,
		jsonCfg, appID,
	)
	if err != nil {
		return fmt.Errorf("dashboard: update rate limit config: %w", err)
	}
	return nil
}

func UpdateAppStorageConfig(ctx context.Context, pool *db.Pool, appID string, cfg *storage.StorageConfig) error {
	jsonCfg, err := json.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("dashboard: marshal storage config: %w", err)
	}
	_, err = pool.Exec(ctx,
		`UPDATE zeep_system.apps SET storage_config = $1 WHERE id = $2`,
		jsonCfg, appID,
	)
	if err != nil {
		return fmt.Errorf("dashboard: update storage config: %w", err)
	}
	return nil
}

// ResolveAppRoleByName looks up a backend app's ID by name and resolves the
// user's effective role on it via ResolveAppRole. Used by handlers that only
// have the app name (e.g. the Data Browser, which addresses apps by name via
// the registry, not by UUID). Returns ErrNotFound if no app has that name.
func ResolveAppRoleByName(ctx context.Context, pool *db.Pool, user *DashboardUser, appName string) (AppRole, error) {
	var appID string
	err := pool.QueryRow(ctx,
		`SELECT id FROM zeep_system.apps WHERE name = $1`, appName,
	).Scan(&appID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("dashboard: lookup app by name: %w", err)
	}
	return ResolveAppRole(ctx, pool, user, AppRef{BackendAppID: appID})
}

// superadmin or CanReadAnyApp (admin/auditor global) → nil (no filter).
// Members → names of apps in app_members for this user. Used by the table-name
// collision checks in the handler layer; mirrors ListApps' filter.
func ListOwnedAppNames(ctx context.Context, pool *db.Pool, user *DashboardUser) (map[string]bool, error) {
	if user == nil {
		return nil, errors.New("dashboard: ListOwnedAppNames called with nil user")
	}
	if user.Role == "superadmin" || CanReadAnyApp(user.Role) {
		return nil, nil
	}

	rows, err := pool.Query(ctx,
		`SELECT DISTINCT a.name
		 FROM zeep_system.apps a
		 INNER JOIN zeep_system.app_members m ON m.backend_app_id = a.id AND m.user_id = $1`,
		user.ID,
	)
	if err != nil {
		return nil, fmt.Errorf("dashboard: list owned apps: %w", err)
	}
	defer rows.Close()

	apps := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("dashboard: scan app name: %w", err)
		}
		apps[name] = true
	}
	return apps, rows.Err()
}

// loadAppTables fetches all tables for a given app ID from the pool (not in a transaction).
func loadAppTables(ctx context.Context, pool *db.Pool, appID string) ([]AppTableRow, error) {
	rows, err := pool.Query(ctx,
		`SELECT id, name, rls, columns, indexes FROM zeep_system.app_tables WHERE app_id = $1 ORDER BY name`,
		appID,
	)
	if err != nil {
		return nil, fmt.Errorf("dashboard: load app tables: %w", err)
	}
	defer rows.Close()
	return scanAppTableRows(rows)
}

// InsertAppTable creates a single table for an app and returns the saved row.
func InsertAppTable(ctx context.Context, pool *db.Pool, appID string, t AppTableRow) (AppTableRow, error) {
	if t.Indexes == nil {
		t.Indexes = []config.IndexConfig{}
	}
	colsJSON, err := json.Marshal(t.Columns)
	if err != nil {
		return AppTableRow{}, fmt.Errorf("dashboard: marshal columns for table %q: %w", t.Name, err)
	}
	idxJSON, err := json.Marshal(t.Indexes)
	if err != nil {
		return AppTableRow{}, fmt.Errorf("dashboard: marshal indexes for table %q: %w", t.Name, err)
	}
	var row AppTableRow
	err = pool.QueryRow(ctx,
		`INSERT INTO zeep_system.app_tables (app_id, name, rls, columns, indexes)
		 VALUES ($1, $2, $3, $4, $5)
		 RETURNING id, name, rls, columns, indexes`,
		appID, t.Name, t.RLS, colsJSON, idxJSON,
	).Scan(&row.ID, &row.Name, &row.RLS, &colsJSON, &idxJSON)
	if err != nil {
		return AppTableRow{}, fmt.Errorf("dashboard: insert app table %q: %w", t.Name, err)
	}
	if err := json.Unmarshal(colsJSON, &row.Columns); err != nil {
		return AppTableRow{}, fmt.Errorf("dashboard: unmarshal columns for table %q: %w", t.Name, err)
	}
	if err := json.Unmarshal(idxJSON, &row.Indexes); err != nil {
		return AppTableRow{}, fmt.Errorf("dashboard: unmarshal indexes for table %q: %w", t.Name, err)
	}
	return row, nil
}

// UpdateAppTable updates rls/columns/indexes of an existing table. The table
// name is immutable once created — renaming would require renaming the
// physical table too, out of scope here. schemaName is the app's physical
// Postgres schema (schemaNameForDB(app.Name)) — the caller already has it
// from GetApp, so this avoids a second lookup here.
//
// When the new rls is "policy", this also enables native RLS on the
// physical table (provisioner.EnsureRowLevelSecurity) before returning, so a
// table switching into policy mode preserves the fail-closed guarantee
// (RLSP-02) even if it never got RLS enabled lazily (a legacy "enabled"
// table with no policies yet never triggered table_policies_store.go's
// enable-on-first-policy path). The call is unconditional on the new value,
// not conditioned on the old one — EnsureRowLevelSecurity is idempotent, and
// switching "policy" → "enabled"/"owner" intentionally never disables RLS
// (RLSP-08: RLS enabled is a one-way ratchet here, never turned back off).
// GetAppTableName resolves a table's name from its id, scoped to appID — a
// single indexed-row lookup, unlike GetApp's full app+tables+columns fetch.
// Used by REST handlers whose URL addresses a table by id but whose shared
// *ForUser business logic (also called from MCP, which naturally has the
// name already) takes a table name, so the REST caller doesn't need to pay
// for a full GetApp just to resolve one string before that function does
// its own (necessary) GetApp internally.
func GetAppTableName(ctx context.Context, pool *db.Pool, appID, tableID string) (string, error) {
	var name string
	err := pool.QueryRow(ctx,
		`SELECT name FROM zeep_system.app_tables WHERE id = $1 AND app_id = $2`,
		tableID, appID,
	).Scan(&name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("dashboard: get table name for %s/%s: %w", appID, tableID, err)
	}
	return name, nil
}

func UpdateAppTable(ctx context.Context, pool *db.Pool, appID, tableID, schemaName, rls string, columns []config.ColumnConfig, indexes []config.IndexConfig) (AppTableRow, error) {
	if indexes == nil {
		indexes = []config.IndexConfig{}
	}
	colsJSON, err := json.Marshal(columns)
	if err != nil {
		return AppTableRow{}, fmt.Errorf("dashboard: marshal columns for table %s: %w", tableID, err)
	}
	idxJSON, err := json.Marshal(indexes)
	if err != nil {
		return AppTableRow{}, fmt.Errorf("dashboard: marshal indexes for table %s: %w", tableID, err)
	}
	// The metadata write and the RLS DDL share one transaction under the
	// per-app DDL lock: a lock timeout on the DDL rolls the metadata back
	// too, instead of leaving a table marked "policy" without RLS enabled.
	tx, err := pool.Begin(ctx)
	if err != nil {
		return AppTableRow{}, fmt.Errorf("dashboard: update app table %s begin tx: %w", tableID, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// DDL first, metadata UPDATE last: the UPDATE fires the state_version
	// trigger, which row-locks the single version row until commit. Taking
	// it before a table-lock wait of up to DDLLockTimeout would stall every
	// other app's metadata write behind this one.
	if rls == "policy" {
		if err := db.LockAppDDL(ctx, tx, schemaName); err != nil {
			return AppTableRow{}, provisioner.WrapLockTimeout(schemaName, err)
		}
		var name string
		err := tx.QueryRow(ctx,
			`SELECT name FROM zeep_system.app_tables WHERE id = $1 AND app_id = $2`,
			tableID, appID,
		).Scan(&name)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return AppTableRow{}, ErrNotFound
			}
			return AppTableRow{}, fmt.Errorf("dashboard: get table name for %s: %w", tableID, err)
		}
		if err := provisioner.EnsureRowLevelSecurity(ctx, tx, schemaName, name); err != nil {
			return AppTableRow{}, provisioner.WrapLockTimeout(schemaName, fmt.Errorf("dashboard: enable row level security for table %s: %w", tableID, err))
		}
		if err := provisioner.RelaxOwnerColumn(ctx, tx, schemaName, name); err != nil {
			return AppTableRow{}, provisioner.WrapLockTimeout(schemaName, fmt.Errorf("dashboard: relax owner_id for table %s: %w", tableID, err))
		}
	}

	var row AppTableRow
	err = tx.QueryRow(ctx,
		`UPDATE zeep_system.app_tables
		 SET rls = $3, columns = $4, indexes = $5
		 WHERE id = $1 AND app_id = $2
		 RETURNING id, name, rls, columns, indexes`,
		tableID, appID, rls, colsJSON, idxJSON,
	).Scan(&row.ID, &row.Name, &row.RLS, &colsJSON, &idxJSON)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AppTableRow{}, ErrNotFound
		}
		// The state_version trigger can time out waiting for the version
		// row under this transaction's lock_timeout.
		return AppTableRow{}, provisioner.WrapLockTimeout(schemaName, fmt.Errorf("dashboard: update app table %s: %w", tableID, err))
	}
	if err := json.Unmarshal(colsJSON, &row.Columns); err != nil {
		return AppTableRow{}, fmt.Errorf("dashboard: unmarshal columns for table %s: %w", tableID, err)
	}
	if err := json.Unmarshal(idxJSON, &row.Indexes); err != nil {
		return AppTableRow{}, fmt.Errorf("dashboard: unmarshal indexes for table %s: %w", tableID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return AppTableRow{}, provisioner.WrapLockTimeout(schemaName, fmt.Errorf("dashboard: update app table %s commit: %w", tableID, err))
	}
	return row, nil
}

// DeleteAppTable removes a table's metadata row and returns its name so the
// caller can drop the physical table too. Also deletes any table_policies
// rows registered for this table (end-user-row-policies spec edge case: the
// physical DROP TABLE already removes the native Postgres policies, this
// only cleans up Orbit's own policy metadata, which has no DB-level FK to
// app_tables to cascade on its own). The handler runs it inside
// Provisioner.DropTableWith's transaction, so it commits with the DROP.
func DeleteAppTable(ctx context.Context, pool db.Querier, appID, tableID string) (string, error) {
	var name string
	err := pool.QueryRow(ctx,
		`DELETE FROM zeep_system.app_tables WHERE id = $1 AND app_id = $2 RETURNING name`,
		tableID, appID,
	).Scan(&name)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("dashboard: delete app table %s: %w", tableID, err)
	}
	if err := deleteTablePoliciesForTable(ctx, pool, appID, name); err != nil {
		return "", err
	}
	if err := deleteTableRetentionForTable(ctx, pool, appID, name); err != nil {
		return "", err
	}
	return name, nil
}

// scanAppTableRows scans pgx.Rows into a slice of AppTableRow. Always
// returns a non-nil slice (even when empty) so it serializes as JSON "[]"
// instead of "null" — the frontend always expects an array to call
// .length/.map on.
func scanAppTableRows(rows pgx.Rows) ([]AppTableRow, error) {
	result := make([]AppTableRow, 0)
	for rows.Next() {
		var t AppTableRow
		var colsJSON, idxJSON []byte
		if err := rows.Scan(&t.ID, &t.Name, &t.RLS, &colsJSON, &idxJSON); err != nil {
			return nil, fmt.Errorf("dashboard: scan app table row: %w", err)
		}
		if err := json.Unmarshal(colsJSON, &t.Columns); err != nil {
			return nil, fmt.Errorf("dashboard: unmarshal columns: %w", err)
		}
		if err := json.Unmarshal(idxJSON, &t.Indexes); err != nil {
			return nil, fmt.Errorf("dashboard: unmarshal indexes: %w", err)
		}
		result = append(result, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("dashboard: app table rows: %w", err)
	}
	return result, nil
}
