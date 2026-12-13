package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeeplabs/zeep-orbit/internal/dashboard"
)

// orbitRetentionClauseInput is one literal-only condition clause of a table
// retention config (same shape as a policy clause, but claims are rejected).
type orbitRetentionClauseInput struct {
	Column      string `json:"column" jsonschema:"table column this clause checks (user columns or created_at/updated_at/deleted_at)"`
	Operator    string `json:"operator" jsonschema:"comparison operator: = != IN NOT IN > < >= <= IS NULL IS NOT NULL"`
	ValueSource string `json:"value_source,omitempty" jsonschema:"literal; omit for IS NULL / IS NOT NULL. claim is rejected"`
	Value       string `json:"value,omitempty" jsonschema:"literal value; IN / NOT IN take a comma-separated list"`
	Logic       string `json:"logic,omitempty" jsonschema:"AND or OR joining this clause to the previous one; omit on the first clause"`
}

// orbitGetTableRetentionInput is the input for orbit_get_table_retention.
type orbitGetTableRetentionInput struct {
	AppID     string `json:"app_id" jsonschema:"id of the app that owns the table"`
	TableName string `json:"table_name" jsonschema:"name of the table"`
}

// orbitGetTableRetentionOutput wraps the config so "no retention" is an
// explicit null rather than an empty result.
type orbitGetTableRetentionOutput struct {
	Retention *dashboard.TableRetention `json:"retention"`
}

// orbitSetTableRetentionInput is the input for orbit_set_table_retention.
type orbitSetTableRetentionInput struct {
	AppID     string                      `json:"app_id" jsonschema:"id of the app that owns the table"`
	TableName string                      `json:"table_name" jsonschema:"name of the table"`
	Remove    bool                        `json:"remove,omitempty" jsonschema:"true removes the table's retention config; every other field is then ignored"`
	Column    string                      `json:"column,omitempty" jsonschema:"timestamptz reference column: created_at, updated_at, deleted_at or a user timestamptz column"`
	Days      int                         `json:"days,omitempty" jsonschema:"delete rows whose column is older than this many days (1 to 36500)"`
	Clauses   []orbitRetentionClauseInput `json:"clauses,omitempty" jsonschema:"literal-only condition; only matching rows are deleted. Required unless remove is true: send [] for no condition (full replace, an omitted key is refused)"`
	Enabled   *bool                       `json:"enabled,omitempty" jsonschema:"false pauses deletion but keeps the config; omitted keeps the current value (true for a new config)"`
}

// registerRetentionTools registers the table-row-retention tools
// (RETAIN-14). Both go through the same *ForUser functions as REST, so the
// admin-only gate, validation and audit entry are identical.
func registerRetentionTools(server *mcp.Server, deps ToolDeps) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "orbit_get_table_retention",
		Description: "Get a table's row-retention config (reference column, days, condition, enabled) and its last run summary. Returns retention: null when none is set. Admin only.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in orbitGetTableRetentionInput) (*mcp.CallToolResult, any, error) {
		// Output typed as any (like the sibling tools): an inferred output
		// schema would mark the nullable last_* fields as non-null strings.
		user, ok := dashboard.UserFromContext(ctx)
		if !ok {
			return nil, nil, errUnauthorized
		}
		ret, err := dashboard.GetTableRetentionForUser(ctx, deps.Pool, user, in.AppID, in.TableName)
		if err != nil {
			return nil, nil, mapReadError(err)
		}
		return nil, orbitGetTableRetentionOutput{Retention: ret}, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name: "orbit_set_table_retention",
		Description: "Set or remove a table's row retention. The server periodically and permanently DELETEs rows whose " +
			"timestamptz column is older than days and that match the optional literal-only condition; rows with a NULL " +
			"column are never deleted. Full replace: always send clauses, [] for no condition (an omitted clauses is refused, so changing only days can never silently drop an existing condition). Use remove: true to delete the config. Admin only.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in orbitSetTableRetentionInput) (*mcp.CallToolResult, any, error) {
		user, ok := dashboard.UserFromContext(ctx)
		if !ok {
			return nil, nil, errUnauthorized
		}
		if in.Remove {
			if err := deps.DashH.DeleteTableRetentionForUser(ctx, user, in.AppID, in.TableName, "mcp"); err != nil {
				return nil, nil, mapWriteError(err)
			}
			return nil, orbitGetTableRetentionOutput{Retention: nil}, nil
		}
		// nil (key omitted) must stay nil so SetTableRetentionForUser can refuse
		// it; [] is an explicit "no condition".
		var clauses []dashboard.PolicyClause
		if in.Clauses != nil {
			clauses = make([]dashboard.PolicyClause, len(in.Clauses))
			for i, c := range in.Clauses {
				clauses[i] = dashboard.PolicyClause{
					Column:      c.Column,
					Operator:    c.Operator,
					ValueSource: c.ValueSource,
					Value:       c.Value,
					Logic:       c.Logic,
				}
			}
		}
		ret, err := deps.DashH.SetTableRetentionForUser(ctx, user, in.AppID, in.TableName, dashboard.RetentionInput{
			Column:  in.Column,
			Days:    in.Days,
			Clauses: clauses,
			Enabled: in.Enabled,
		}, "mcp")
		if err != nil {
			return nil, nil, mapWriteError(err)
		}
		return nil, orbitGetTableRetentionOutput{Retention: ret}, nil
	})
}
