package provisioner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zeeplabs/zeep-orbit/internal/config"
)

// maxIdentBytes is Postgres's identifier limit (NAMEDATALEN-1). A longer name
// is silently truncated by the server, which would make the IF NOT EXISTS
// lookup and the stored metadata disagree about which index exists.
const maxIdentBytes = 63

// quoteIdent quotes s as a Postgres identifier: wrapped in double quotes with
// every embedded double quote doubled. It must be used for every identifier
// that reaches DDL. Go's %q is NOT SQL quoting: it escapes a quote as \" and
// Postgres reads "x\" as a complete identifier, so a name containing a quote
// ended the identifier early and let the rest run as SQL.
func quoteIdent(s string) string { return pgx.Identifier{s}.Sanitize() }

// IndexConflictError is returned when an index cannot be created because of
// what already exists: the name is taken by another table of the app, or the
// data already violates a unique index. Error() is safe to show to the caller
// (it never carries row values); Cause is for server-side logging only.
type IndexConflictError struct {
	Index string
	msg   string
	Cause error
}

func (e *IndexConflictError) Error() string { return e.msg }
func (e *IndexConflictError) Unwrap() error { return e.Cause }

// existingIndex is what pg_index says about an index that already exists.
type existingIndex struct {
	table   string
	unique  bool
	partial bool
	columns []string
}

// existingIndexes lists every index of the schema by name. Index names are
// unique per schema in Postgres, not per table.
func (p *Provisioner) existingIndexes(ctx context.Context, schemaName string) (map[string]existingIndex, error) {
	rows, err := p.q.Query(ctx, `
		SELECT ic.relname, tc.relname, i.indisunique, i.indpred IS NOT NULL,
		       ARRAY(SELECT a.attname::text
		             FROM unnest(i.indkey) WITH ORDINALITY k(attnum, ord)
		             JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
		             ORDER BY k.ord)
		FROM pg_index i
		JOIN pg_class ic ON ic.oid = i.indexrelid
		JOIN pg_class tc ON tc.oid = i.indrelid
		JOIN pg_namespace n ON n.oid = ic.relnamespace
		WHERE n.nspname = $1`, schemaName)
	if err != nil {
		return nil, fmt.Errorf("index: list existing indexes in %q: %w", schemaName, err)
	}
	defer rows.Close()
	out := map[string]existingIndex{}
	for rows.Next() {
		var name string
		var ex existingIndex
		if err := rows.Scan(&name, &ex.table, &ex.unique, &ex.partial, &ex.columns); err != nil {
			return nil, fmt.Errorf("index: scan existing indexes in %q: %w", schemaName, err)
		}
		out[name] = ex
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("index: list existing indexes in %q: %w", schemaName, err)
	}
	return out, nil
}

// sameShape compares what is cheap to compare without building anything: the
// table, uniqueness, the ordered columns and whether the index is partial.
func (ex existingIndex) sameShape(table string, idx config.IndexConfig) bool {
	if ex.table != table || ex.unique != idx.Unique || ex.partial != (len(idx.Where) > 0) || len(ex.columns) != len(idx.Columns) {
		return false
	}
	for i, c := range idx.Columns {
		if ex.columns[i] != c {
			return false
		}
	}
	return true
}

func newIndexDefinitionConflict(name string) *IndexConflictError {
	return &IndexConflictError{Index: name, msg: fmt.Sprintf("an index named %q already exists in this app with a different definition (an index removed from a table is not dropped, and a definition is never rebuilt); pick another name", name)}
}

// CheckNewIndex is for an index the caller is adding under a name that is not
// in the table's stored metadata. If no index of that name exists the name is
// free. If one exists it is an orphan (removing an index from the metadata
// never drops it) and is adopted only when it is exactly what would be built:
// the same table, uniqueness, columns and, for a partial index, the same
// condition as Postgres deparses it. Otherwise CREATE INDEX IF NOT EXISTS
// would silently keep the old definition while the metadata claimed the new
// one, so the name is refused with an *IndexConflictError.
func (p *Provisioner) CheckNewIndex(ctx context.Context, schemaName string, table config.TableConfig, idx config.IndexConfig) error {
	existing, err := p.existingIndexes(ctx, schemaName)
	if err != nil {
		return err
	}
	ex, ok := existing[idx.Name]
	if !ok {
		return nil
	}
	if !ex.sameShape(table.Name, idx) {
		return newIndexDefinitionConflict(idx.Name)
	}
	if !ex.partial {
		return nil
	}
	same, err := p.samePartialPredicate(ctx, schemaName, table, idx)
	if err != nil || !same {
		// A comparison that cannot run is not a reason to guess: refuse.
		return newIndexDefinitionConflict(idx.Name)
	}
	return nil
}

// samePartialPredicate builds the index idx would create on an empty temporary
// copy of the table (instant, rolled back) and compares Postgres's own
// rendering of it with the existing one, so quoting, casts and parentheses
// cannot make equal conditions look different.
func (p *Provisioner) samePartialPredicate(ctx context.Context, schemaName string, table config.TableConfig, idx config.IndexConfig) (bool, error) {
	predicate, err := BuildIndexPredicate(idx.Where, table.Columns)
	if err != nil {
		return false, err
	}
	quotedCols := make([]string, len(idx.Columns))
	for i, c := range idx.Columns {
		quotedCols[i] = quoteIdent(c)
	}
	tx, err := p.q.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	if _, err := tx.Exec(ctx, fmt.Sprintf(`CREATE TEMP TABLE zeep_index_cmp (LIKE %s.%s)`, quoteIdent(schemaName), quoteIdent(table.Name))); err != nil {
		return false, err
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(`CREATE INDEX zeep_index_cmp_idx ON zeep_index_cmp (%s) WHERE (%s)`, strings.Join(quotedCols, ", "), predicate)); err != nil {
		return false, err
	}
	var want, have string
	if err := tx.QueryRow(ctx, `SELECT pg_get_indexdef('zeep_index_cmp_idx'::regclass)`).Scan(&want); err != nil {
		return false, err
	}
	if err := tx.QueryRow(ctx, `
		SELECT pg_get_indexdef(ic.oid) FROM pg_class ic JOIN pg_namespace n ON n.oid = ic.relnamespace
		WHERE n.nspname = $1 AND ic.relname = $2`, schemaName, idx.Name).Scan(&have); err != nil {
		return false, err
	}
	tail := func(def string) string {
		if i := strings.Index(def, " USING "); i >= 0 {
			return def[i:]
		}
		return def
	}
	return tail(want) == tail(have), nil
}

// ensureIndexes creates any indexes declared on the table that don't already
// exist. Idempotent: an index that already exists on this table is left as it
// is. Never drops an index that was removed from the YAML — an index
// disappearing from config is not treated as intent to drop it, since that's
// a destructive, easy-to-trigger-by-accident operation.
func (p *Provisioner) ensureIndexes(ctx context.Context, schemaName string, table config.TableConfig) ([]string, error) {
	if len(table.Indexes) == 0 {
		return nil, nil
	}
	existing, err := p.existingIndexes(ctx, schemaName)
	if err != nil {
		return nil, err
	}

	var created []string

	for _, idx := range table.Indexes {
		if err := validateIndexIdentifier(idx.Name); err != nil {
			return nil, err
		}
		quotedCols := make([]string, len(idx.Columns))
		for i, c := range idx.Columns {
			quotedCols[i] = quoteIdent(c)
		}

		uniqueClause := ""
		if idx.Unique {
			uniqueClause = "UNIQUE "
		}

		predicate, err := BuildIndexPredicate(idx.Where, table.Columns)
		if err != nil {
			return nil, fmt.Errorf("index %q: %w", idx.Name, err)
		}
		whereClause := ""
		if predicate != "" {
			whereClause = " WHERE (" + predicate + ")"
		}

		if ex, ok := existing[idx.Name]; ok {
			if ex.table != table.Name {
				return nil, &IndexConflictError{Index: idx.Name, msg: fmt.Sprintf("index name %q is already used by table %q of this app; index names are unique per app, pick another name", idx.Name, ex.table)}
			}
			if !ex.sameShape(table.Name, idx) {
				return nil, newIndexDefinitionConflict(idx.Name)
			}
			continue // already built; the definition is never rebuilt
		}

		sql := fmt.Sprintf(
			`CREATE %sINDEX IF NOT EXISTS %s ON %s.%s (%s)%s`,
			uniqueClause, quoteIdent(idx.Name), quoteIdent(schemaName), quoteIdent(table.Name), strings.Join(quotedCols, ", "), whereClause,
		)

		if _, err := p.q.Exec(ctx, sql); err != nil {
			return nil, classifyIndexError(idx, schemaName, table.Name, err)
		}
		existing[idx.Name] = existingIndex{table: table.Name, unique: idx.Unique, partial: len(idx.Where) > 0, columns: idx.Columns}

		created = append(created, fmt.Sprintf("%s.%s.%s", schemaName, table.Name, idx.Name))
	}

	return created, nil
}

// validateIndexIdentifier rejects an index name Postgres would truncate or
// that is not valid text. Quoting (quoteIdent) is what keeps the name from
// being interpreted as SQL; this keeps the stored name and the real one equal.
func validateIndexIdentifier(name string) error {
	switch {
	case name == "":
		return &ValidationError{msg: "index name is required"}
	case len(name) > maxIdentBytes:
		return &ValidationError{msg: fmt.Sprintf("index name is too long: %d bytes, the limit is %d", len(name), maxIdentBytes)}
	case !utf8.ValidString(name) || strings.ContainsRune(name, 0):
		return &ValidationError{msg: "index name contains invalid characters"}
	}
	return nil
}

// classifyIndexError turns the Postgres errors a user can cause while an index
// is built into messages that name the problem without carrying row values
// (pgErr.Detail holds them, so it is never copied). Anything else is returned
// wrapped for the server log and surfaces as the generic 500.
func classifyIndexError(idx config.IndexConfig, schemaName, tableName string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.Code == "23505":
			return &IndexConflictError{Index: idx.Name, Cause: err, msg: fmt.Sprintf("cannot create unique index %q: existing rows already contain duplicate values for the indexed columns", idx.Name)}
		case strings.HasPrefix(pgErr.Code, "22"), pgErr.Code == "42804", pgErr.Code == "42883":
			return &ValidationError{msg: fmt.Sprintf("index %q: a value in the where condition is not valid for its column type", idx.Name)}
		}
	}
	return fmt.Errorf("index: create %q on %q.%q: %w", idx.Name, schemaName, tableName, err)
}

// indexSystemColumns are the system columns a partial index condition may
// reference (see systemColumnNames in table.go for the reserved set).
var indexSystemColumns = map[string]string{
	"id":         "uuid",
	"owner_id":   "uuid",
	"created_at": "timestamptz",
	"updated_at": "timestamptz",
	"deleted_at": "timestamptz",
}

// BuildIndexPredicate validates an index's Where condition against the
// table's columns and translates it into the SQL boolean expression of a
// partial index (without the WHERE keyword). An empty condition returns "".
//
// It reuses the row policy clause compiler, so the operator allowlist,
// identifier validation, literal escaping and left-to-right fold are the
// same as for policies. Claims are refused: an index predicate is evaluated
// without any request context. Every rejection is a *ValidationError and
// happens before any SQL is assembled.
func BuildIndexPredicate(where []config.IndexCondition, tableColumns []config.ColumnConfig) (string, error) {
	if len(where) == 0 {
		return "", nil
	}

	clauses := make([]PolicyClause, len(where))
	for i, w := range where {
		switch w.ValueSource {
		case "", "literal":
		case "claim":
			return "", &ValidationError{msg: fmt.Sprintf("where clause %d: JWT claims are not allowed in index conditions, use a literal value", i+1)}
		default:
			return "", &ValidationError{msg: fmt.Sprintf("where clause %d: invalid value_source %q, only literal is allowed", i+1, w.ValueSource)}
		}

		source := "literal"
		if unaryOperators[w.Operator] {
			source = "" // unary operators take no operand
		}
		clauses[i] = PolicyClause{Column: w.Column, Operator: w.Operator, ValueSource: source, Value: w.Value, Logic: w.Logic}
	}

	colByName := make(map[string]config.ColumnConfig, len(tableColumns)+len(indexSystemColumns))
	// The columns every table carries but never lists, so the most common
	// partial-unique case ("unique among rows WHERE deleted_at IS NULL") can
	// be expressed. A user column of the same name cannot exist (reserved).
	for name, typ := range indexSystemColumns {
		colByName[name] = config.ColumnConfig{Name: name, Type: typ}
	}
	for _, c := range tableColumns {
		colByName[c.Name] = c
	}

	expr, err := foldClauses(clauses, colByName)
	if err != nil {
		// foldClauses prefixes with "policy: clause N"; reword for indexes.
		return "", &ValidationError{msg: strings.Replace(err.Error(), "policy: clause", "where clause", 1)}
	}
	return expr, nil
}
