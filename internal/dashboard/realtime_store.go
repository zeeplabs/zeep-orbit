package dashboard

// realtime_store.go — persistence of the per-app realtime settings and channel
// rules (.specs/features/realtime-channels). Both tables fire the
// state_version trigger, so every pod reloads them through the registry.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"

	"github.com/jackc/pgx/v5"

	"github.com/zeeplabs/zeep-orbit/internal/db"
	"github.com/zeeplabs/zeep-orbit/internal/realtime"
)

// ErrInvalidRealtimeRule wraps the reason a rule was refused. The reason is
// safe to show to the caller.
var ErrInvalidRealtimeRule = errors.New("invalid realtime rule")

// RealtimeSettings are an app's settings, without its rules.
type RealtimeSettings struct {
	Enabled        bool            `json:"enabled"`
	AllowedOrigins []string        `json:"allowed_origins"`
	Quotas         json.RawMessage `json:"quotas"`
}

// RealtimeRule is a stored channel rule.
type RealtimeRule struct {
	ID   string
	Rule realtime.Rule
}

// GetRealtimeSettings returns the app's settings, disabled when never saved.
func GetRealtimeSettings(ctx context.Context, pool *db.Pool, appID string) (RealtimeSettings, error) {
	s := RealtimeSettings{AllowedOrigins: []string{}, Quotas: json.RawMessage(`{}`)}
	err := pool.QueryRow(ctx,
		`SELECT enabled, allowed_origins, quotas FROM zeep_system.realtime_config WHERE app_id = $1`, appID,
	).Scan(&s.Enabled, &s.AllowedOrigins, &s.Quotas)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return s, fmt.Errorf("dashboard: get realtime settings: %w", err)
	}
	return s, nil
}

// SaveRealtimeSettings replaces the app's settings.
func SaveRealtimeSettings(ctx context.Context, pool *db.Pool, appID string, s RealtimeSettings) error {
	if s.AllowedOrigins == nil {
		s.AllowedOrigins = []string{}
	}
	if len(s.Quotas) == 0 {
		s.Quotas = json.RawMessage(`{}`)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO zeep_system.realtime_config (app_id, enabled, allowed_origins, quotas)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (app_id) DO UPDATE SET enabled = $2, allowed_origins = $3, quotas = $4`,
		appID, s.Enabled, s.AllowedOrigins, s.Quotas,
	); err != nil {
		return fmt.Errorf("dashboard: save realtime settings: %w", err)
	}
	return nil
}

// RealtimePatch changes the settings that are set; nil keeps the stored value.
type RealtimePatch struct {
	Enabled        *bool
	AllowedOrigins *[]string
	Quotas         json.RawMessage
}

// UpdateRealtimeSettings applies a patch in one statement, so two admins
// changing different settings do not undo each other.
func UpdateRealtimeSettings(ctx context.Context, pool *db.Pool, appID string, p RealtimePatch) error {
	if _, err := pool.Exec(ctx,
		`INSERT INTO zeep_system.realtime_config AS c (app_id, enabled, allowed_origins, quotas)
		 VALUES ($1, COALESCE($2::boolean, false), COALESCE($3::text[], '{}'), COALESCE($4::jsonb, '{}'))
		 ON CONFLICT (app_id) DO UPDATE SET
		   enabled = COALESCE($2::boolean, c.enabled),
		   allowed_origins = COALESCE($3::text[], c.allowed_origins),
		   quotas = COALESCE($4::jsonb, c.quotas)`,
		appID, p.Enabled, p.AllowedOrigins, p.Quotas,
	); err != nil {
		return fmt.Errorf("dashboard: update realtime settings: %w", err)
	}
	return nil
}

const realtimeRuleColumns = `id, app_id, pattern, actions, principals, roles, public`

func scanRealtimeRule(rows pgx.Rows) (appID string, r RealtimeRule, err error) {
	var actions, principals []string
	if err := rows.Scan(&r.ID, &appID, &r.Rule.Pattern, &actions, &principals, &r.Rule.Roles, &r.Rule.Public); err != nil {
		return "", r, err
	}
	for _, a := range actions {
		r.Rule.Actions = append(r.Rule.Actions, realtime.Action(a))
	}
	for _, p := range principals {
		r.Rule.Principals = append(r.Rule.Principals, realtime.PrincipalKind(p))
	}
	return appID, r, nil
}

// ListRealtimeRules returns the app's rules, oldest first.
func ListRealtimeRules(ctx context.Context, pool *db.Pool, appID string) ([]RealtimeRule, error) {
	rows, err := pool.Query(ctx,
		`SELECT `+realtimeRuleColumns+` FROM zeep_system.realtime_rules WHERE app_id = $1 ORDER BY created_at, id`, appID)
	if err != nil {
		return nil, fmt.Errorf("dashboard: list realtime rules: %w", err)
	}
	defer rows.Close()
	rules := []RealtimeRule{}
	for rows.Next() {
		_, r, err := scanRealtimeRule(rows)
		if err != nil {
			return nil, fmt.Errorf("dashboard: scan realtime rule: %w", err)
		}
		rules = append(rules, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("dashboard: realtime rules: %w", err)
	}
	return rules, nil
}

// realtimeRuleArgs validates a rule and returns its column values from
// pattern to public.
func realtimeRuleArgs(r realtime.Rule) ([]any, error) {
	if _, err := realtime.CompileRules([]realtime.Rule{r}); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRealtimeRule, err)
	}
	actions := make([]string, len(r.Actions))
	for i, a := range r.Actions {
		actions[i] = string(a)
	}
	principals := make([]string, len(r.Principals))
	for i, p := range r.Principals {
		principals[i] = string(p)
	}
	roles := r.Roles
	if roles == nil {
		roles = []string{}
	}
	return []any{r.Pattern, actions, principals, roles, r.Public}, nil
}

// CreateRealtimeRule validates and stores a rule, returning its id.
func CreateRealtimeRule(ctx context.Context, pool *db.Pool, appID string, r realtime.Rule) (string, error) {
	args, err := realtimeRuleArgs(r)
	if err != nil {
		return "", err
	}
	var id string
	if err := pool.QueryRow(ctx,
		`INSERT INTO zeep_system.realtime_rules (app_id, pattern, actions, principals, roles, public)
		 VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		append([]any{appID}, args...)...,
	).Scan(&id); err != nil {
		return "", fmt.Errorf("dashboard: create realtime rule: %w", err)
	}
	return id, nil
}

// UpdateRealtimeRule replaces a rule of this app; ErrNotFound otherwise.
func UpdateRealtimeRule(ctx context.Context, pool *db.Pool, appID, ruleID string, r realtime.Rule) error {
	args, err := realtimeRuleArgs(r)
	if err != nil {
		return err
	}
	tag, err := pool.Exec(ctx,
		`UPDATE zeep_system.realtime_rules SET pattern = $3, actions = $4, principals = $5, roles = $6, public = $7
		 WHERE app_id = $1 AND id = $2`,
		append([]any{appID, ruleID}, args...)...,
	)
	if err != nil {
		return fmt.Errorf("dashboard: update realtime rule: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteRealtimeRule removes a rule of this app; ErrNotFound otherwise.
func DeleteRealtimeRule(ctx context.Context, pool *db.Pool, appID, ruleID string) error {
	tag, err := pool.Exec(ctx, `DELETE FROM zeep_system.realtime_rules WHERE app_id = $1 AND id = $2`, appID, ruleID)
	if err != nil {
		return fmt.Errorf("dashboard: delete realtime rule: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// loadRealtimeConfigs returns the realtime config of every app that has
// settings or rules, keyed by app id. A stored rule that no longer validates
// is skipped and logged: rules only allow, so dropping one denies, and one bad
// row must not stop the whole registry from loading.
func loadRealtimeConfigs(ctx context.Context, pool *db.Pool) (map[string]*realtime.AppConfig, error) {
	configs := map[string]*realtime.AppConfig{}
	config := func(appID string) *realtime.AppConfig {
		if configs[appID] == nil {
			configs[appID] = &realtime.AppConfig{}
		}
		return configs[appID]
	}

	rows, err := pool.Query(ctx, `SELECT app_id, enabled, allowed_origins, quotas FROM zeep_system.realtime_config`)
	if err != nil {
		return nil, fmt.Errorf("dashboard: load realtime settings: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var appID string
		var s RealtimeSettings
		if err := rows.Scan(&appID, &s.Enabled, &s.AllowedOrigins, &s.Quotas); err != nil {
			return nil, fmt.Errorf("dashboard: scan realtime settings: %w", err)
		}
		c := config(appID)
		c.Enabled, c.AllowedOrigins, c.Quotas = s.Enabled, s.AllowedOrigins, s.Quotas
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("dashboard: realtime settings: %w", err)
	}

	ruleRows, err := pool.Query(ctx, `SELECT `+realtimeRuleColumns+` FROM zeep_system.realtime_rules ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("dashboard: load realtime rules: %w", err)
	}
	defer ruleRows.Close()
	valid := map[string][]realtime.Rule{}
	for ruleRows.Next() {
		appID, r, err := scanRealtimeRule(ruleRows)
		if err != nil {
			return nil, fmt.Errorf("dashboard: scan realtime rule: %w", err)
		}
		if _, err := realtime.CompileRules([]realtime.Rule{r.Rule}); err != nil {
			log.Printf("dashboard: skipping invalid realtime rule %s: %v", r.ID, err)
			continue
		}
		valid[appID] = append(valid[appID], r.Rule)
	}
	if err := ruleRows.Err(); err != nil {
		return nil, fmt.Errorf("dashboard: realtime rules: %w", err)
	}
	for appID, rules := range valid {
		policy, err := realtime.CompileRules(rules)
		if err != nil {
			return nil, fmt.Errorf("dashboard: compile realtime rules: %w", err)
		}
		config(appID).Policy = policy
	}
	return configs, nil
}
