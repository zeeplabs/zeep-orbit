package dashboard

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/config"
	"github.com/zeeplabs/zeep-orbit/internal/provisioner"
)

// TestAddTableIndexForUser_AddsIndexLeavesColumnsAndOtherIndexesUnchanged is
// the concrete regression test for the orphaning risk, applied to indexes.
func TestAddTableIndexForUser_AddsIndexLeavesColumnsAndOtherIndexesUnchanged(t *testing.T) {
	pool, h, actors, _, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	app, err := h.CreateAppForUser(ctx, actors["loner"], AppRequestBody{Name: "idx-add-app"}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppForUser: %v", err)
	}
	table, err := h.CreateAppTableForUser(ctx, actors["loner"], app.ID, TableRequestBody{
		Name: "items",
		Columns: []config.ColumnConfig{
			{Name: "title", Type: "text"},
			{Name: "sku", Type: "text"},
		},
		Indexes: []config.IndexConfig{{Name: "items_title_idx", Columns: []string{"title"}}},
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppTableForUser: %v", err)
	}

	updated, err := h.AddTableIndexForUser(ctx, actors["loner"], app.ID, table.Name, config.IndexConfig{
		Name: "items_sku_idx", Columns: []string{"sku"}, Unique: true,
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("AddTableIndexForUser: %v", err)
	}
	if len(updated.Indexes) != 2 {
		t.Fatalf("expected 2 indexes after add, got %d: %+v", len(updated.Indexes), updated.Indexes)
	}
	if len(updated.Columns) != 2 {
		t.Fatalf("expected columns unchanged (2), got %d: %+v", len(updated.Columns), updated.Columns)
	}
	if updated.Indexes[0].Name != "items_title_idx" {
		t.Fatalf("original index mutated: %+v", updated.Indexes[0])
	}
	if updated.Indexes[1].Name != "items_sku_idx" || !updated.Indexes[1].Unique {
		t.Fatalf("new index not persisted correctly: %+v", updated.Indexes[1])
	}
}

// TestAddTableIndexForUser_DuplicateNameRejected covers spec P2 AC2.
func TestAddTableIndexForUser_DuplicateNameRejected(t *testing.T) {
	pool, h, actors, _, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	app, err := h.CreateAppForUser(ctx, actors["loner"], AppRequestBody{Name: "idx-dup-app"}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppForUser: %v", err)
	}
	table, err := h.CreateAppTableForUser(ctx, actors["loner"], app.ID, TableRequestBody{
		Name:    "items",
		Columns: []config.ColumnConfig{{Name: "title", Type: "text"}},
		Indexes: []config.IndexConfig{{Name: "items_title_idx", Columns: []string{"title"}}},
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppTableForUser: %v", err)
	}

	_, err = h.AddTableIndexForUser(ctx, actors["loner"], app.ID, table.Name, config.IndexConfig{
		Name: "items_title_idx", Columns: []string{"title"},
	}, "127.0.0.1")
	if !errors.Is(err, ErrIndexAlreadyExists) {
		t.Fatalf("expected ErrIndexAlreadyExists, got %v", err)
	}

	refreshed, _, err := GetApp(ctx, pool, app.ID, actors["loner"])
	if err != nil {
		t.Fatalf("GetApp: %v", err)
	}
	refreshedTable := findAppTableByName(refreshed, table.Name)
	if refreshedTable == nil || len(refreshedTable.Indexes) != 1 {
		t.Fatalf("expected table untouched with 1 index, got %+v", refreshedTable)
	}
}

// TestAddTableIndexForUser_UnknownColumnRejected covers spec P2 AC3.
func TestAddTableIndexForUser_UnknownColumnRejected(t *testing.T) {
	pool, h, actors, _, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	app, err := h.CreateAppForUser(ctx, actors["loner"], AppRequestBody{Name: "idx-badcol-app"}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppForUser: %v", err)
	}
	table, err := h.CreateAppTableForUser(ctx, actors["loner"], app.ID, TableRequestBody{
		Name:    "items",
		Columns: []config.ColumnConfig{{Name: "title", Type: "text"}},
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppTableForUser: %v", err)
	}

	_, err = h.AddTableIndexForUser(ctx, actors["loner"], app.ID, table.Name, config.IndexConfig{
		Name: "items_bad_idx", Columns: []string{"no_such_column"},
	}, "127.0.0.1")
	var valErr *ValidationError
	if !errors.As(err, &valErr) {
		t.Fatalf("expected *ValidationError for an index on a nonexistent column, got %v (%T)", err, err)
	}

	refreshed, _, err := GetApp(ctx, pool, app.ID, actors["loner"])
	if err != nil {
		t.Fatalf("GetApp: %v", err)
	}
	refreshedTable := findAppTableByName(refreshed, table.Name)
	if refreshedTable == nil || len(refreshedTable.Indexes) != 0 {
		t.Fatalf("expected table untouched with 0 indexes, got %+v", refreshedTable)
	}
}

// TestAddTableIndexForUser_SuperadminBypassesMembership covers the spec's
// Edge Cases line: a superadmin with no app_members row still succeeds
// (ResolveAppRole's superadmin bypass grants AppRoleAdmin, satisfying
// CanWrite()) — no additional restriction from the MCP layer.
func TestAddTableIndexForUser_SuperadminBypassesMembership(t *testing.T) {
	pool, h, actors, _, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	app, err := h.CreateAppForUser(ctx, actors["loner"], AppRequestBody{Name: "idx-super-app"}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppForUser: %v", err)
	}
	table, err := h.CreateAppTableForUser(ctx, actors["loner"], app.ID, TableRequestBody{
		Name:    "items",
		Columns: []config.ColumnConfig{{Name: "title", Type: "text"}},
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppTableForUser: %v", err)
	}

	updated, err := h.AddTableIndexForUser(ctx, actors["super"], app.ID, table.Name, config.IndexConfig{
		Name: "items_title_idx", Columns: []string{"title"},
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("AddTableIndexForUser as superadmin with no app_members row: %v", err)
	}
	if len(updated.Indexes) != 1 {
		t.Fatalf("expected 1 index after superadmin add, got %d: %+v", len(updated.Indexes), updated.Indexes)
	}
}

// TestAddTableIndexForUser_ViewerForbidden covers spec P2 AC4.
func TestAddTableIndexForUser_ViewerForbidden(t *testing.T) {
	pool, h, actors, appID, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	_, err := h.AddTableIndexForUser(ctx, actors["appviewer"], appID, "test_table", config.IndexConfig{
		Name: "new_idx", Columns: []string{"id"},
	}, "127.0.0.1")
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for a viewer (CanWrite()==false), got %v", err)
	}
}

// TestAddTableIndexForUser_UnknownTableNotFound covers spec P2 AC4's
// not-found branch.
func TestAddTableIndexForUser_UnknownTableNotFound(t *testing.T) {
	pool, h, actors, appID, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	_, err := h.AddTableIndexForUser(ctx, actors["loner"], appID, "no-such-table", config.IndexConfig{
		Name: "new_idx", Columns: []string{"id"},
	}, "127.0.0.1")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

// TestAddTableIndexForUser_RecordsAudit covers spec P2 AC5.
func TestAddTableIndexForUser_RecordsAudit(t *testing.T) {
	pool, h, actors, _, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	app, err := h.CreateAppForUser(ctx, actors["loner"], AppRequestBody{Name: "idx-audit-app"}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppForUser: %v", err)
	}
	table, err := h.CreateAppTableForUser(ctx, actors["loner"], app.ID, TableRequestBody{
		Name:    "items",
		Columns: []config.ColumnConfig{{Name: "title", Type: "text"}},
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppTableForUser: %v", err)
	}

	if _, err := h.AddTableIndexForUser(ctx, actors["loner"], app.ID, table.Name, config.IndexConfig{
		Name: "items_title_idx", Columns: []string{"title"},
	}, "127.0.0.1"); err != nil {
		t.Fatalf("AddTableIndexForUser: %v", err)
	}

	var count int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM zeep_system.audit_log WHERE action = 'app.table_index.create' AND resource_id = $1`,
		table.ID,
	).Scan(&count); err != nil {
		t.Fatalf("query audit_log: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 audit_log row for app.table_index.create, got %d", count)
	}
}

// TestAddTableIndexForUser_PartialUniquePersistsWhere covers issue #78: the
// optional where condition is applied and persisted with the index.
func TestAddTableIndexForUser_PartialUniquePersistsWhere(t *testing.T) {
	pool, h, actors, _, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	app, err := h.CreateAppForUser(ctx, actors["loner"], AppRequestBody{Name: "idx-partial-app"}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppForUser: %v", err)
	}
	table, err := h.CreateAppTableForUser(ctx, actors["loner"], app.ID, TableRequestBody{
		Name: "orders",
		Columns: []config.ColumnConfig{
			{Name: "email", Type: "text"},
			{Name: "status", Type: "text"},
		},
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppTableForUser: %v", err)
	}

	where := []config.IndexCondition{{Column: "status", Operator: "=", Value: "open"}}
	updated, err := h.AddTableIndexForUser(ctx, actors["loner"], app.ID, table.Name, config.IndexConfig{
		Name: "one_open_per_email", Columns: []string{"email"}, Unique: true, Where: where,
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("AddTableIndexForUser: %v", err)
	}
	if len(updated.Indexes) != 1 || len(updated.Indexes[0].Where) != 1 || updated.Indexes[0].Where[0] != where[0] {
		t.Fatalf("where not persisted: %+v", updated.Indexes)
	}

	var def string
	if err := pool.QueryRow(ctx,
		`SELECT indexdef FROM pg_indexes WHERE schemaname = $1 AND indexname = $2`,
		schemaNameForDB(app.Name), "one_open_per_email",
	).Scan(&def); err != nil {
		t.Fatalf("read indexdef: %v", err)
	}
	if !strings.Contains(def, "WHERE") {
		t.Fatalf("expected a partial index, got %q", def)
	}
}

// TestAddTableIndexForUser_WhereClaimRejectedBeforeDDL covers issue #78's
// acceptance criterion: a condition using a JWT claim, an operator outside
// the allowlist or an unknown column is refused before any DDL runs.
func TestAddTableIndexForUser_WhereClaimRejectedBeforeDDL(t *testing.T) {
	pool, h, actors, _, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	app, err := h.CreateAppForUser(ctx, actors["loner"], AppRequestBody{Name: "idx-partial-bad-app"}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppForUser: %v", err)
	}
	table, err := h.CreateAppTableForUser(ctx, actors["loner"], app.ID, TableRequestBody{
		Name: "orders",
		Columns: []config.ColumnConfig{
			{Name: "email", Type: "text"},
			{Name: "status", Type: "text"},
		},
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppTableForUser: %v", err)
	}

	bad := map[string][]config.IndexCondition{
		"claim":    {{Column: "email", Operator: "=", ValueSource: "claim", Value: "email"}},
		"operator": {{Column: "status", Operator: "LIKE", Value: "o%"}},
		"column":   {{Column: "no_such_column", Operator: "=", Value: "x"}},
	}
	for name, where := range bad {
		idxName := "bad_" + name + "_idx"
		_, err = h.AddTableIndexForUser(ctx, actors["loner"], app.ID, table.Name, config.IndexConfig{
			Name: idxName, Columns: []string{"email"}, Unique: true, Where: where,
		}, "127.0.0.1")
		var valErr *ValidationError
		if !errors.As(err, &valErr) {
			t.Fatalf("%s: expected *ValidationError, got %v (%T)", name, err, err)
		}

		var exists bool
		if err := pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM pg_indexes WHERE schemaname = $1 AND indexname = $2)`,
			schemaNameForDB(app.Name), idxName,
		).Scan(&exists); err != nil {
			t.Fatalf("check index: %v", err)
		}
		if exists {
			t.Fatalf("%s: index %q was created despite the rejection", name, idxName)
		}
	}
}

// TestUpdateAppTable_RejectsIndexDefinitionChange covers the review of the
// partial-index PR: ensureIndexes uses CREATE INDEX IF NOT EXISTS, so changing
// the where of an existing index would persist metadata while Postgres kept
// the old index. The full-replace update refuses it and leaves both untouched.
func TestUpdateAppTable_RejectsIndexDefinitionChange(t *testing.T) {
	pool, h, actors, _, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	app, err := h.CreateAppForUser(ctx, actors["loner"], AppRequestBody{Name: uniqueAppName(t, "idx-edit-reject")}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppForUser: %v", err)
	}
	table, err := h.CreateAppTableForUser(ctx, actors["loner"], app.ID, TableRequestBody{
		Name: "orders",
		Columns: []config.ColumnConfig{
			{Name: "email", Type: "text"},
			{Name: "status", Type: "text"},
		},
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppTableForUser: %v", err)
	}
	open := []config.IndexCondition{{Column: "status", Operator: "=", Value: "open"}}
	withIdx, err := h.AddTableIndexForUser(ctx, actors["loner"], app.ID, table.Name, config.IndexConfig{
		Name: "one_open_per_email", Columns: []string{"email"}, Unique: true, Where: open,
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("AddTableIndexForUser: %v", err)
	}

	// Same index, different where: refused.
	closed := []config.IndexCondition{{Column: "status", Operator: "=", Value: "closed"}}
	w := callUpdateAppTable(t, h, actors["loner"], app.ID, withIdx.ID, TableRequestBody{
		RLS: withIdx.RLS, Columns: withIdx.Columns,
		Indexes: []config.IndexConfig{{Name: "one_open_per_email", Columns: []string{"email"}, Unique: true, Where: closed}},
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for a changed index definition, got %d (body: %s)", w.Code, w.Body.String())
	}

	refreshed, _, err := GetApp(ctx, pool, app.ID, actors["loner"])
	if err != nil {
		t.Fatalf("GetApp: %v", err)
	}
	stored := findAppTableByName(refreshed, "orders")
	if stored == nil || len(stored.Indexes) != 1 || stored.Indexes[0].Where[0] != open[0] {
		t.Fatalf("stored index must be untouched, got %+v", stored)
	}
	var def string
	if err := pool.QueryRow(ctx,
		`SELECT indexdef FROM pg_indexes WHERE schemaname = $1 AND indexname = $2`,
		schemaNameForDB(app.Name), "one_open_per_email",
	).Scan(&def); err != nil {
		t.Fatalf("read indexdef: %v", err)
	}
	if !strings.Contains(def, "'open'") {
		t.Fatalf("Postgres index must keep the original condition, got %q", def)
	}

	// Resending the index unchanged (as the dashboard does on any table edit) still works.
	w = callUpdateAppTable(t, h, actors["loner"], app.ID, withIdx.ID, TableRequestBody{
		RLS: withIdx.RLS, Columns: withIdx.Columns, Indexes: withIdx.Indexes,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 when the index is unchanged, got %d (body: %s)", w.Code, w.Body.String())
	}
}

// A new index name must be a plain identifier: it reaches DDL, and the quoting
// there is the second line of defence, not the only one.
func TestAddTableIndexForUser_NameMustBeAnIdentifier(t *testing.T) {
	pool, h, actors, _, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	app, err := h.CreateAppForUser(ctx, actors["loner"], AppRequestBody{Name: uniqueAppName(t, "idx-name-ident")}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppForUser: %v", err)
	}
	table, err := h.CreateAppTableForUser(ctx, actors["loner"], app.ID, TableRequestBody{
		Name: "items", Columns: []config.ColumnConfig{{Name: "title", Type: "text"}},
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppTableForUser: %v", err)
	}

	for _, name := range []string{
		`x" ON t (title); DROP TABLE items; --`,
		`has space`,
		`Upper`,
		`1leading_digit`,
		strings.Repeat("a", 64),
	} {
		_, err := h.AddTableIndexForUser(ctx, actors["loner"], app.ID, table.Name, config.IndexConfig{Name: name, Columns: []string{"title"}}, "127.0.0.1")
		var valErr *ValidationError
		if !errors.As(err, &valErr) {
			t.Errorf("name %q: err = %v, want *ValidationError", name, err)
		}
	}
	refreshed, _, err := GetApp(ctx, pool, app.ID, actors["loner"])
	if err != nil {
		t.Fatalf("GetApp: %v", err)
	}
	if got := findAppTableByName(refreshed, "items"); got == nil || len(got.Indexes) != 0 {
		t.Fatalf("no index must be stored after the rejections, got %+v", got)
	}

	// An index stored before this check, with a name that would not pass it,
	// keeps working when a table edit resends it unchanged.
	legacy := []config.IndexConfig{{Name: "Legacy-Name", Columns: []string{"title"}}}
	if _, err := UpdateAppTable(ctx, pool, app.ID, table.ID, schemaNameForDB(app.Name), table.RLS, table.Columns, legacy); err != nil {
		t.Fatalf("seed legacy index metadata: %v", err)
	}
	w := callUpdateAppTable(t, h, actors["loner"], app.ID, table.ID, TableRequestBody{RLS: table.RLS, Columns: table.Columns, Indexes: legacy})
	if w.Code != http.StatusOK {
		t.Fatalf("resending a stored legacy index name must still work, got %d (body: %s)", w.Code, w.Body.String())
	}
}

// Removing an index from the metadata never drops it. Re-adding the name with
// another definition used to persist the new metadata while Postgres kept the
// old index (CREATE INDEX IF NOT EXISTS is a no-op), or the reverse.
func TestUpdateAppTable_RefusesReusingTheNameOfARemovedIndex(t *testing.T) {
	pool, h, actors, _, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	app, err := h.CreateAppForUser(ctx, actors["loner"], AppRequestBody{Name: uniqueAppName(t, "idx-orphan")}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppForUser: %v", err)
	}
	table, err := h.CreateAppTableForUser(ctx, actors["loner"], app.ID, TableRequestBody{
		Name: "orders",
		Columns: []config.ColumnConfig{
			{Name: "email", Type: "text"},
			{Name: "status", Type: "text"},
		},
		Indexes: []config.IndexConfig{{Name: "u_email", Columns: []string{"email"}, Unique: true}},
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppTableForUser: %v", err)
	}

	// Step 1: a full-replace update without the index. Metadata loses it, the
	// physical index stays.
	w := callUpdateAppTable(t, h, actors["loner"], app.ID, table.ID, TableRequestBody{RLS: table.RLS, Columns: table.Columns, Indexes: []config.IndexConfig{}})
	if w.Code != http.StatusOK {
		t.Fatalf("removing the index from the metadata: %d (body: %s)", w.Code, w.Body.String())
	}

	// Step 2: the same name with a different definition is refused, through
	// the REST update and through the add-index operation alike.
	redefined := config.IndexConfig{
		Name: "u_email", Columns: []string{"email"}, Unique: true,
		Where: []config.IndexCondition{{Column: "status", Operator: "=", Value: "open"}},
	}
	w = callUpdateAppTable(t, h, actors["loner"], app.ID, table.ID, TableRequestBody{RLS: table.RLS, Columns: table.Columns, Indexes: []config.IndexConfig{redefined}})
	if w.Code != http.StatusConflict {
		t.Fatalf("PUT reusing a removed index name: want 409, got %d (body: %s)", w.Code, w.Body.String())
	}
	_, err = h.AddTableIndexForUser(ctx, actors["loner"], app.ID, table.Name, redefined, "127.0.0.1")
	var conflict *provisioner.IndexConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("AddTableIndexForUser reusing a removed index name: err = %v, want *IndexConflictError", err)
	}

	refreshed, _, err := GetApp(ctx, pool, app.ID, actors["loner"])
	if err != nil {
		t.Fatalf("GetApp: %v", err)
	}
	if got := findAppTableByName(refreshed, "orders"); got == nil || len(got.Indexes) != 0 {
		t.Fatalf("metadata must stay without the index, got %+v", got)
	}
	// A different name is fine.
	renamed := redefined
	renamed.Name = "u_email_open"
	if _, err := h.AddTableIndexForUser(ctx, actors["loner"], app.ID, table.Name, renamed, "127.0.0.1"); err != nil {
		t.Fatalf("a new name must work: %v", err)
	}
	// The orphan itself can be put back exactly as it was: nothing to mismatch.
	back, err := h.AddTableIndexForUser(ctx, actors["loner"], app.ID, table.Name, config.IndexConfig{Name: "u_email", Columns: []string{"email"}, Unique: true}, "127.0.0.1")
	if err != nil {
		t.Fatalf("re-adding the orphan with its original definition must work: %v", err)
	}
	if len(back.Indexes) != 2 {
		t.Fatalf("expected both indexes in the metadata, got %+v", back.Indexes)
	}
}

// Building a unique index over rows that already hold duplicates is the
// caller's to fix: a 409 that says so, without the duplicated value (Postgres
// puts it in the error detail), not the generic 500.
func TestUpdateAppTable_UniqueIndexOverDuplicatesIsA409WithoutValues(t *testing.T) {
	pool, h, actors, _, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	app, err := h.CreateAppForUser(ctx, actors["loner"], AppRequestBody{Name: uniqueAppName(t, "idx-dup-data")}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppForUser: %v", err)
	}
	table, err := h.CreateAppTableForUser(ctx, actors["loner"], app.ID, TableRequestBody{
		Name: "people", Columns: []config.ColumnConfig{{Name: "email", Type: "text"}},
	}, "127.0.0.1")
	if err != nil {
		t.Fatalf("CreateAppTableForUser: %v", err)
	}
	const secret = "ana.silva@example.com"
	if _, err := pool.Exec(ctx, `INSERT INTO "`+schemaNameForDB(app.Name)+`".people (email) VALUES ($1), ($1)`, secret); err != nil {
		t.Fatalf("seed duplicates: %v", err)
	}

	w := callUpdateAppTable(t, h, actors["loner"], app.ID, table.ID, TableRequestBody{
		RLS: table.RLS, Columns: table.Columns,
		Indexes: []config.IndexConfig{{Name: "u_email", Columns: []string{"email"}, Unique: true}},
	})
	if w.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d (body: %s)", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), secret) {
		t.Fatalf("the response must not carry the duplicated value: %s", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "duplicate") {
		t.Fatalf("the message should say why: %s", w.Body.String())
	}
}
