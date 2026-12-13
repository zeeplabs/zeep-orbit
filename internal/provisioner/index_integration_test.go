package provisioner_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/config"
	"github.com/zeeplabs/zeep-orbit/internal/db"
	"github.com/zeeplabs/zeep-orbit/internal/provisioner"
)

// shortSchema returns a unique schema name short enough for an index-name
// payload that names it twice to stay under Postgres's 63-byte limit.
func shortSchema() string {
	return fmt.Sprintf("s%d", time.Now().UnixNano()%1_000_000_000)
}

func textTable(name string, idx ...config.IndexConfig) config.TableConfig {
	return config.TableConfig{
		Name:    name,
		Columns: []config.ColumnConfig{{Name: "e", Type: "text"}},
		Indexes: idx,
	}
}

func applyTables(prov *provisioner.Provisioner, schema string, tables ...config.TableConfig) error {
	_, err := prov.Apply(context.Background(), &config.Config{Apps: []config.AppConfig{{Name: schema, Tables: tables}}})
	return err
}

func tableExists(t *testing.T, pool *db.Pool, schema, table string) bool {
	t.Helper()
	var ok bool
	if err := pool.QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = $1 AND table_name = $2)`,
		schema, table).Scan(&ok); err != nil {
		t.Fatalf("table exists query: %v", err)
	}
	return ok
}

func indexTable(t *testing.T, pool *db.Pool, schema, index string) (string, bool) {
	t.Helper()
	var table string
	err := pool.QueryRow(context.Background(),
		`SELECT tablename FROM pg_indexes WHERE schemaname = $1 AND indexname = $2`, schema, index).Scan(&table)
	if err != nil {
		return "", false
	}
	return table, true
}

// An index name is user input (REST, MCP). Go's %q escaped a double quote as
// \" and Postgres reads "x\" as a complete identifier, so a name carrying a
// quote ended the identifier early and the rest ran as SQL (several statements
// go through one Exec with no arguments, which pgx sends as a simple query).
func TestEnsureIndexes_NameCannotInjectSQL(t *testing.T) {
	pool := testPool(t)
	defer pool.Close()
	prov := provisioner.New(pool)

	schema := shortSchema()
	t.Cleanup(func() { dropSchema(t, pool, schema) })

	if err := applyTables(prov, schema, textTable("t"), textTable("v")); err != nil {
		t.Fatalf("setup: %v", err)
	}

	// The payload has a single double quote, so %q escaped only that one and the
	// rest reached Postgres as SQL: a valid CREATE INDEX, then a DROP.
	evil := fmt.Sprintf(`x" ON %s.t (e); DROP TABLE %s.v; --`, schema, schema)
	if len(evil) > 63 {
		t.Fatalf("payload is %d bytes, the test needs it to fit the 63-byte limit", len(evil))
	}
	// v is left out of this config on purpose: Apply would recreate it and hide the DROP.
	err := applyTables(prov, schema, textTable("t", config.IndexConfig{Name: evil, Columns: []string{"e"}}))
	if err != nil {
		t.Fatalf("a quote in an index name is a valid identifier once quoted, Apply failed: %v", err)
	}

	if !tableExists(t, pool, schema, "v") {
		t.Fatal("table v was dropped: the index name was executed as SQL")
	}
	if table, ok := indexTable(t, pool, schema, evil); !ok || table != "t" {
		t.Fatalf("index with the literal name should exist on t, got table=%q exists=%v", table, ok)
	}
}

func TestEnsureIndexes_QuoteInNameIsEscaped(t *testing.T) {
	pool := testPool(t)
	defer pool.Close()
	prov := provisioner.New(pool)

	schema := shortSchema()
	t.Cleanup(func() { dropSchema(t, pool, schema) })

	if err := applyTables(prov, schema, textTable("t", config.IndexConfig{Name: `a"b`, Columns: []string{"e"}})); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if _, ok := indexTable(t, pool, schema, `a"b`); !ok {
		t.Fatal(`index a"b not found`)
	}
}

func TestEnsureIndexes_RejectsOverlongAndInvalidNames(t *testing.T) {
	pool := testPool(t)
	defer pool.Close()
	prov := provisioner.New(pool)

	schema := shortSchema()
	t.Cleanup(func() { dropSchema(t, pool, schema) })

	for name, idxName := range map[string]string{
		"too long": strings.Repeat("a", 64),
		"nul byte": "a\x00b",
		"not utf8": "a\xffb",
	} {
		err := applyTables(prov, schema, textTable("t", config.IndexConfig{Name: idxName, Columns: []string{"e"}}))
		var valErr *provisioner.ValidationError
		if !errors.As(err, &valErr) {
			t.Errorf("%s: err = %v, want *ValidationError", name, err)
		}
	}
}

// Index names are unique per schema in Postgres, not per table. With
// CREATE INDEX IF NOT EXISTS a second table reusing a name got no index and no
// error.
func TestEnsureIndexes_NameUsedByAnotherTableIsRefused(t *testing.T) {
	pool := testPool(t)
	defer pool.Close()
	prov := provisioner.New(pool)

	schema := shortSchema()
	t.Cleanup(func() { dropSchema(t, pool, schema) })

	idx := config.IndexConfig{Name: "dup", Columns: []string{"e"}}
	if err := applyTables(prov, schema, textTable("a", idx), textTable("b")); err != nil {
		t.Fatalf("setup: %v", err)
	}
	err := applyTables(prov, schema, textTable("a", idx), textTable("b", idx))
	var conflict *provisioner.IndexConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("err = %v, want *IndexConflictError", err)
	}
	if !strings.Contains(conflict.Error(), `"a"`) {
		t.Errorf("message should name the owning table: %q", conflict.Error())
	}
	// Re-applying the same config stays idempotent.
	if err := applyTables(prov, schema, textTable("a", idx), textTable("b")); err != nil {
		t.Fatalf("idempotent re-apply: %v", err)
	}
}

// A name that is not in the stored metadata but exists physically is an orphan
// (removing an index from the metadata never drops it). It is adopted only when
// it is exactly what would be built; anything else would leave the metadata
// claiming a definition Postgres does not enforce.
func TestCheckNewIndex(t *testing.T) {
	pool := testPool(t)
	defer pool.Close()
	prov := provisioner.New(pool)

	schema := shortSchema()
	t.Cleanup(func() { dropSchema(t, pool, schema) })

	open := []config.IndexCondition{{Column: "e", Operator: "=", Value: "open"}}
	table := config.TableConfig{Name: "t", Columns: []config.ColumnConfig{{Name: "e", Type: "text"}, {Name: "f", Type: "text"}}}
	existing := table
	existing.Indexes = []config.IndexConfig{
		{Name: "plain", Columns: []string{"e"}},
		{Name: "uniq_open", Columns: []string{"e"}, Unique: true, Where: open},
	}
	other := config.TableConfig{Name: "u", Columns: table.Columns}
	if err := applyTables(prov, schema, existing, other); err != nil {
		t.Fatalf("setup: %v", err)
	}

	ctx := context.Background()
	cases := []struct {
		name    string
		table   config.TableConfig
		idx     config.IndexConfig
		wantErr bool
	}{
		{"free name", table, config.IndexConfig{Name: "free", Columns: []string{"e"}}, false},
		{"identical plain index is adopted", table, config.IndexConfig{Name: "plain", Columns: []string{"e"}}, false},
		{"identical partial index is adopted", table, config.IndexConfig{Name: "uniq_open", Columns: []string{"e"}, Unique: true, Where: open}, false},
		{"different columns", table, config.IndexConfig{Name: "plain", Columns: []string{"f"}}, true},
		{"different uniqueness", table, config.IndexConfig{Name: "plain", Columns: []string{"e"}, Unique: true}, true},
		{"plain over a partial one", table, config.IndexConfig{Name: "uniq_open", Columns: []string{"e"}, Unique: true}, true},
		{"partial over a plain one", table, config.IndexConfig{Name: "plain", Columns: []string{"e"}, Where: open}, true},
		{"different condition literal", table, config.IndexConfig{Name: "uniq_open", Columns: []string{"e"}, Unique: true, Where: []config.IndexCondition{{Column: "e", Operator: "=", Value: "closed"}}}, true},
		{"different condition operator", table, config.IndexConfig{Name: "uniq_open", Columns: []string{"e"}, Unique: true, Where: []config.IndexCondition{{Column: "e", Operator: "!=", Value: "open"}}}, true},
		{"name owned by another table", other, config.IndexConfig{Name: "plain", Columns: []string{"e"}}, true},
	}
	for _, tc := range cases {
		err := prov.CheckNewIndex(ctx, schema, tc.table, tc.idx)
		var conflict *provisioner.IndexConflictError
		switch {
		case tc.wantErr && !errors.As(err, &conflict):
			t.Errorf("%s: err = %v, want *IndexConflictError", tc.name, err)
		case !tc.wantErr && err != nil:
			t.Errorf("%s: unexpected error %v", tc.name, err)
		}
	}
}

// Re-applying a table whose index name now means a different definition (same
// table) is refused instead of silently keeping the old index.
func TestEnsureIndexes_ExistingNameWithAnotherShapeIsRefused(t *testing.T) {
	pool := testPool(t)
	defer pool.Close()
	prov := provisioner.New(pool)

	schema := shortSchema()
	t.Cleanup(func() { dropSchema(t, pool, schema) })

	tbl := func(idx config.IndexConfig) config.TableConfig {
		return config.TableConfig{
			Name:    "t",
			Columns: []config.ColumnConfig{{Name: "e", Type: "text"}, {Name: "f", Type: "text"}},
			Indexes: []config.IndexConfig{idx},
		}
	}
	if err := applyTables(prov, schema, tbl(config.IndexConfig{Name: "i", Columns: []string{"e"}})); err != nil {
		t.Fatalf("setup: %v", err)
	}
	for name, idx := range map[string]config.IndexConfig{
		"other column": {Name: "i", Columns: []string{"f"}},
		"unique":       {Name: "i", Columns: []string{"e"}, Unique: true},
		"partial":      {Name: "i", Columns: []string{"e"}, Where: []config.IndexCondition{{Column: "f", Operator: "IS NULL"}}},
	} {
		err := applyTables(prov, schema, tbl(idx))
		var conflict *provisioner.IndexConflictError
		if !errors.As(err, &conflict) {
			t.Errorf("%s: err = %v, want *IndexConflictError", name, err)
		}
	}
	// The same definition stays idempotent.
	if err := applyTables(prov, schema, tbl(config.IndexConfig{Name: "i", Columns: []string{"e"}})); err != nil {
		t.Fatalf("idempotent re-apply: %v", err)
	}
}

// The common partial-unique case: unique among rows that are not soft-deleted.
func TestEnsureIndexes_PartialIndexOnSystemColumn(t *testing.T) {
	pool := testPool(t)
	defer pool.Close()
	prov := provisioner.New(pool)

	schema := shortSchema()
	t.Cleanup(func() { dropSchema(t, pool, schema) })

	idx := config.IndexConfig{
		Name: "live_e", Columns: []string{"e"}, Unique: true,
		Where: []config.IndexCondition{{Column: "deleted_at", Operator: "IS NULL"}},
	}
	if err := applyTables(prov, schema, textTable("t", idx)); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	ctx := context.Background()
	q := func(sql string) error { _, err := pool.Exec(ctx, sql); return err }
	tbl := fmt.Sprintf("%q.%q", schema, "t")
	if err := q(`INSERT INTO ` + tbl + ` (e) VALUES ('x')`); err != nil {
		t.Fatal(err)
	}
	if err := q(`INSERT INTO ` + tbl + ` (e) VALUES ('x')`); err == nil {
		t.Fatal("a second live row with the same value must violate the partial unique index")
	}
	if err := q(`UPDATE ` + tbl + ` SET deleted_at = now()`); err != nil {
		t.Fatal(err)
	}
	if err := q(`INSERT INTO ` + tbl + ` (e) VALUES ('x')`); err != nil {
		t.Fatalf("after soft delete the value must be free again: %v", err)
	}
}

// Creating a unique index over data that already has duplicates is the
// caller's problem to fix, not a 500; the message must not carry the values.
func TestEnsureIndexes_DuplicateDataIsAConflictWithoutValues(t *testing.T) {
	pool := testPool(t)
	defer pool.Close()
	prov := provisioner.New(pool)

	schema := shortSchema()
	t.Cleanup(func() { dropSchema(t, pool, schema) })

	if err := applyTables(prov, schema, textTable("t")); err != nil {
		t.Fatalf("setup: %v", err)
	}
	tbl := fmt.Sprintf("%q.%q", schema, "t")
	if _, err := pool.Exec(context.Background(), `INSERT INTO `+tbl+` (e) VALUES ('secret@example.com'), ('secret@example.com')`); err != nil {
		t.Fatal(err)
	}

	err := applyTables(prov, schema, textTable("t", config.IndexConfig{Name: "u_e", Columns: []string{"e"}, Unique: true}))
	var conflict *provisioner.IndexConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("err = %v, want *IndexConflictError", err)
	}
	if strings.Contains(conflict.Error(), "secret@example.com") {
		t.Fatalf("message leaks a row value: %q", conflict.Error())
	}
	if conflict.Unwrap() == nil {
		t.Error("the Postgres error must be kept as Cause for the server log")
	}
}
