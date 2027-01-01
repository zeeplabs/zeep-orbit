package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/db"
	"github.com/zeeplabs/zeep-orbit/internal/realtime"
)

func realtimeTestApp(t *testing.T, pool *db.Pool, name string) *AppRow {
	t.Helper()
	ctx := context.Background()
	owner, err := CreateUser(ctx, pool, fmt.Sprintf("rt-%d@example.com", time.Now().UnixNano()), "Owner", "hash", "member")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	app, err := CreateApp(ctx, pool, name, owner.ID, true)
	if err != nil {
		t.Fatalf("create app: %v", err)
	}
	return app
}

func stateVersion(t *testing.T, pool *db.Pool) int64 {
	t.Helper()
	v, err := ReadStateVersion(context.Background(), pool)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestRealtimeStore(t *testing.T) {
	pool := stateVersionTestPool(t)
	ctx := context.Background()
	if err := ProvisionZeepSystem(ctx, pool); err != nil {
		t.Fatalf("second provision: %v", err)
	}
	app := realtimeTestApp(t, pool, "rtstore")
	other := realtimeTestApp(t, pool, "rtother")
	owner := realtime.Principal{Kind: realtime.PrincipalUser, UserID: "u1"}

	snapshot := func(name string) *realtime.AppConfig {
		t.Helper()
		snap, err := LoadRegistrySnapshot(ctx, pool)
		if err != nil {
			t.Fatalf("snapshot: %v", err)
		}
		return snap.Apps[name].Realtime
	}
	if snapshot(app.Name) != nil {
		t.Fatal("an app never configured has a realtime config")
	}

	v := stateVersion(t, pool)
	settings := RealtimeSettings{Enabled: true, AllowedOrigins: []string{"https://a.example.com"}, Quotas: json.RawMessage(`{"max_connections":5}`)}
	if err := SaveRealtimeSettings(ctx, pool, app.ID, settings); err != nil {
		t.Fatalf("save: %v", err)
	}
	settings.AllowedOrigins = nil
	if err := SaveRealtimeSettings(ctx, pool, app.ID, settings); err != nil {
		t.Fatalf("save again: %v", err)
	}
	if stateVersion(t, pool) <= v {
		t.Error("saving settings did not bump the state version")
	}
	got, err := GetRealtimeSettings(ctx, pool, app.ID)
	if err != nil || !got.Enabled || len(got.AllowedOrigins) != 0 || string(got.Quotas) != `{"max_connections": 5}` {
		t.Fatalf("settings = %+v (%s), err %v", got, got.Quotas, err)
	}
	if def, err := GetRealtimeSettings(ctx, pool, other.ID); err != nil || def.Enabled {
		t.Fatalf("default settings = %+v, err %v", def, err)
	}

	if _, err := CreateRealtimeRule(ctx, pool, app.ID, realtime.Rule{Pattern: "open:*", Actions: []realtime.Action{realtime.ActionJoin}}); !errors.Is(err, ErrInvalidRealtimeRule) {
		t.Fatalf("rule without scope: err = %v", err)
	}
	v = stateVersion(t, pool)
	rule := realtime.Rule{Pattern: "user:{uid}:*", Actions: []realtime.Action{realtime.ActionJoin}}
	id, err := CreateRealtimeRule(ctx, pool, app.ID, rule)
	if err != nil {
		t.Fatalf("create rule: %v", err)
	}
	if stateVersion(t, pool) <= v {
		t.Error("creating a rule did not bump the state version")
	}

	cfg := snapshot(app.Name)
	if cfg == nil || !cfg.Enabled || !cfg.Policy.Allows(owner, "user:u1:x", realtime.ActionJoin) || cfg.Policy.Allows(owner, "user:u1:x", realtime.ActionPublish) {
		t.Fatalf("snapshot config = %+v", cfg)
	}
	if snapshot(other.Name) != nil {
		t.Fatal("another app received the config")
	}

	// A row edited by hand must not break the load, and grants nothing.
	if _, err := pool.Exec(ctx, `INSERT INTO zeep_system.realtime_rules (app_id, pattern, actions, public) VALUES ($1, 'a::b', '{join}', true)`, app.ID); err != nil {
		t.Fatal(err)
	}
	if cfg = snapshot(app.Name); !cfg.Policy.Allows(owner, "user:u1:x", realtime.ActionJoin) {
		t.Fatal("one bad rule dropped the good ones")
	}

	if err := UpdateRealtimeRule(ctx, pool, other.ID, id, rule); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update through another app: %v", err)
	}
	if err := DeleteRealtimeRule(ctx, pool, other.ID, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete through another app: %v", err)
	}
	rule.Actions = []realtime.Action{realtime.ActionPublish}
	if err := UpdateRealtimeRule(ctx, pool, app.ID, id, rule); err != nil {
		t.Fatalf("update: %v", err)
	}
	rules, err := ListRealtimeRules(ctx, pool, app.ID)
	if err != nil || len(rules) != 2 || rules[0].ID != id || rules[0].Rule.Actions[0] != realtime.ActionPublish {
		t.Fatalf("rules = %+v, err %v", rules, err)
	}
	if err := DeleteRealtimeRule(ctx, pool, app.ID, id); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, err := pool.Exec(ctx, `DELETE FROM zeep_system.apps WHERE id = $1`, app.ID); err != nil {
		t.Fatalf("delete app: %v", err)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM zeep_system.realtime_config) + (SELECT count(*) FROM zeep_system.realtime_rules)`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("rows left after app delete: %d, err %v", left, err)
	}
}
