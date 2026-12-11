package provisioner

import (
	"fmt"
	"strings"

	"github.com/zeeplabs/zeep-orbit/internal/config"
)

// RetentionMinDays and RetentionMaxDays bound a table retention config's
// "older than N days" window (table-row-retention spec RETAIN-03). The 1-day
// floor keeps a typo from wiping a table on the next tick.
const (
	RetentionMinDays = 1
	RetentionMaxDays = 36500
)

// retentionSystemColumns are the timestamp columns every app table carries
// (provisioner/table.go buildCreateTable) but that never appear in a table's
// configured column list. created_at is the most common retention reference,
// so they are always valid as a reference or condition column.
var retentionSystemColumns = []string{"created_at", "updated_at", "deleted_at"}

// RetentionReferenceColumns lists the columns of a table that can be used as
// a retention reference: the system timestamp columns first, then every user
// column of type timestamptz, in table order.
func RetentionReferenceColumns(tableColumns []config.ColumnConfig) []string {
	out := append([]string(nil), retentionSystemColumns...)
	for _, c := range tableColumns {
		if c.Type == "timestamptz" {
			out = append(out, c.Name)
		}
	}
	return out
}

// BuildRetentionWhere validates a retention config against a table's current
// columns and returns the boolean SQL expression selecting the rows it
// expires:
//
//	("<ref>" IS NOT NULL AND "<ref>" < now() - make_interval(days => N)) [AND (<clauses>)]
//
// Rows whose reference column is NULL never match (RETAIN-08). Condition
// clauses reuse the policy clause validator and translator (same column,
// operator and logic allowlists, same literal quoting), but only literal
// value sources are accepted: the retention job runs without an end-user
// JWT, so a claim would have no value (RETAIN-04). Every rejection is a
// *ValidationError, safe to show to the caller.
func BuildRetentionWhere(refColumn string, days int, clauses []PolicyClause, tableColumns []config.ColumnConfig) (string, error) {
	sql, err := buildRetentionWhere(refColumn, days, clauses, tableColumns)
	if err != nil {
		return "", &ValidationError{msg: err.Error()}
	}
	return sql, nil
}

func buildRetentionWhere(refColumn string, days int, clauses []PolicyClause, tableColumns []config.ColumnConfig) (string, error) {
	if !identRe.MatchString(refColumn) {
		return "", fmt.Errorf("retention: invalid column name %q", refColumn)
	}
	if days < RetentionMinDays || days > RetentionMaxDays {
		return "", fmt.Errorf("retention: days must be between %d and %d", RetentionMinDays, RetentionMaxDays)
	}

	colByName := make(map[string]config.ColumnConfig, len(tableColumns)+len(retentionSystemColumns))
	for _, c := range tableColumns {
		colByName[c.Name] = c
	}
	for _, name := range retentionSystemColumns {
		colByName[name] = config.ColumnConfig{Name: name, Type: "timestamptz"}
	}

	ref, ok := colByName[refColumn]
	if !ok {
		return "", fmt.Errorf("retention: unknown column %q", refColumn)
	}
	if ref.Type != "timestamptz" {
		return "", fmt.Errorf("retention: column %q must be a timestamptz column", refColumn)
	}

	expiry := fmt.Sprintf("(%q IS NOT NULL AND %q < now() - make_interval(days => %d))", refColumn, refColumn, days)
	if len(clauses) == 0 {
		return expiry, nil
	}

	for i, c := range clauses {
		if c.ValueSource != "" && c.ValueSource != "literal" {
			return "", fmt.Errorf("retention: clause %d: only literal values are allowed in a retention condition", i+1)
		}
	}
	cond, err := foldClauses(clauses, colByName)
	if err != nil {
		return "", fmt.Errorf("retention: %s", strings.TrimPrefix(err.Error(), "policy: "))
	}
	return fmt.Sprintf("%s AND (%s)", expiry, cond), nil
}
