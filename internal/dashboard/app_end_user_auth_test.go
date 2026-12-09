package dashboard

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/config"
)

func TestAppRowEndUserAuthEnabled(t *testing.T) {
	cases := []struct {
		name      string
		email     bool
		providers string
		want      bool
	}{
		{"email only", true, ``, true},
		{"google only", false, `{"google":{"enabled":true,"client_id":"c"}}`, true},
		{"google configured but off", false, `{"google":{"enabled":false,"client_id":"c"}}`, false},
		{"email and google", true, `{"google":{"enabled":true}}`, true},
		{"nothing", false, ``, false},
		{"empty providers object", false, `{}`, false},
	}
	for _, c := range cases {
		app := &AppRow{AuthEmailEnabled: c.email, AuthProviders: json.RawMessage(c.providers)}
		if got := app.EndUserAuthEnabled(); got != c.want {
			t.Errorf("%s: EndUserAuthEnabled() = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestResolveTableRLSDefaultsToRestrictedWithAnyEndUserLogin(t *testing.T) {
	if got := resolveTableRLS("", true, true); got != "enabled" {
		t.Errorf("require-RLS default with an end-user login = %q, want enabled", got)
	}
	if got := resolveTableRLS("", true, false); got != "" {
		t.Errorf("without a login the default stays public, got %q", got)
	}
	if got := resolveTableRLS("policy", true, false); got != "policy" {
		t.Errorf("an explicit level is always respected, got %q", got)
	}
}

// The reported case, end to end in Postgres: an app that only uses Google login (email off) could
// not have restricted access. Without any login it is still refused; once Google is on, the table
// is created with its owner_id foreign key to _auth_users.
func TestGoogleOnlyApp_CanCreateRestrictedTables(t *testing.T) {
	pool, h, actors, _, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	app, err := h.CreateAppForUser(ctx, actors["loner"], AppRequestBody{Name: uniqueAppName(t, "google-only")}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppForUser: %v", err)
	}
	if app.AuthEmailEnabled {
		t.Fatal("fixture: the app must start with email login off")
	}
	cols := []config.ColumnConfig{{Name: "title", Type: "text"}}

	// No end-user login at all: restricted access is still refused, with the new message.
	_, err = h.CreateAppTableForUser(ctx, actors["loner"], app.ID, TableRequestBody{Name: "notes_a", RLS: "enabled", Columns: cols}, "127.0.0.1")
	if err == nil || !strings.Contains(err.Error(), "end-user login") {
		t.Fatalf("restricted table without any login: err = %v, want a refusal naming the end-user login", err)
	}

	// Google on (email stays off).
	if err := UpdateAppAuthProviders(ctx, h.pool, app.ID, actors["loner"],
		json.RawMessage(`{"google":{"enabled":true,"client_id":"cid","client_secret":"secret","redirect_url":"https://example.com/cb"}}`)); err != nil {
		t.Fatalf("enable google: %v", err)
	}
	schema := schemaNameForDB(app.Name)
	if err := h.prov.EnsureAuthTables(ctx, schema); err != nil {
		t.Fatalf("EnsureAuthTables: %v", err)
	}

	for _, mode := range []string{"enabled", "owner", "policy"} {
		name := "notes_" + mode
		tbl, err := h.CreateAppTableForUser(ctx, actors["loner"], app.ID, TableRequestBody{Name: name, RLS: mode, Columns: cols}, "127.0.0.1")
		if err != nil {
			t.Fatalf("rls %q on a Google-only app: %v", mode, err)
		}
		if tbl.RLS != mode {
			t.Errorf("rls %q: persisted %q", mode, tbl.RLS)
		}
		var fk int
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM information_schema.table_constraints tc
			   JOIN information_schema.key_column_usage k ON k.constraint_name = tc.constraint_name AND k.table_schema = tc.table_schema
			   JOIN information_schema.constraint_column_usage c ON c.constraint_name = tc.constraint_name AND c.table_schema = tc.table_schema
			  WHERE tc.constraint_type = 'FOREIGN KEY' AND tc.table_schema = $1 AND tc.table_name = $2
			    AND k.column_name = 'owner_id' AND c.table_name = '_auth_users'`, schema, name).Scan(&fk); err != nil {
			t.Fatal(err)
		}
		if fk != 1 {
			t.Errorf("rls %q: owner_id -> _auth_users foreign key count = %d, want 1", mode, fk)
		}
	}

	// Changing the access of an existing public table works the same way.
	pub, err := h.CreateAppTableForUser(ctx, actors["loner"], app.ID, TableRequestBody{Name: "notes_pub", Columns: cols}, "127.0.0.1")
	if err != nil {
		t.Fatalf("public table: %v", err)
	}
	if _, err := h.UpdateTableRLSModeForUser(ctx, actors["loner"], app.ID, pub.Name, "enabled", "127.0.0.1"); err != nil {
		t.Fatalf("set rls mode on a Google-only app: %v", err)
	}
}
