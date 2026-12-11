package provisioner

import (
	"context"
	"fmt"
	"strings"

	"github.com/zeeplabs/zeep-orbit/internal/config"
)

// ensureIndexes creates any indexes declared on the table that don't already
// exist. Idempotent via IF NOT EXISTS. Never drops an index that was removed
// from the YAML — an index disappearing from config is not treated as
// intent to drop it, since that's a destructive, easy-to-trigger-by-accident
// operation.
func (p *Provisioner) ensureIndexes(ctx context.Context, schemaName string, table config.TableConfig) ([]string, error) {
	var created []string

	for _, idx := range table.Indexes {
		quotedCols := make([]string, len(idx.Columns))
		for i, c := range idx.Columns {
			quotedCols[i] = fmt.Sprintf("%q", c)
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

		sql := fmt.Sprintf(
			`CREATE %sINDEX IF NOT EXISTS %q ON %q.%q (%s)%s`,
			uniqueClause, idx.Name, schemaName, table.Name, strings.Join(quotedCols, ", "), whereClause,
		)

		if _, err := p.q.Exec(ctx, sql); err != nil {
			return nil, fmt.Errorf("index: create %q on %q.%q: %w", idx.Name, schemaName, table.Name, err)
		}

		created = append(created, fmt.Sprintf("%s.%s.%s", schemaName, table.Name, idx.Name))
	}

	return created, nil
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

	colByName := make(map[string]config.ColumnConfig, len(tableColumns))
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
