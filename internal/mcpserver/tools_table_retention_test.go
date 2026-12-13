package mcpserver

// tools_table_retention_test.go — table-row-retention spec RETAIN-14:
// orbit_set_table_retention / orbit_get_table_retention round-trip, literal-
// only validation, explicit remove, and the admin-only gate.

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/zeeplabs/zeep-orbit/internal/dashboard"
	"github.com/zeeplabs/zeep-orbit/internal/db"
)

func retentionToolFixture(t *testing.T, appName, ownerEmail string) (*db.Pool, string, string) {
	t.Helper()
	pool := authTestPool(t)
	owner := authTestUser(t, pool, ownerEmail)
	token, _, err := dashboard.CreatePAT(context.Background(), pool, owner.ID, "cli", dashboard.PATKindManual, nil)
	if err != nil {
		t.Fatalf("CreatePAT: %v", err)
	}
	app, err := dashboard.CreateApp(context.Background(), pool, appName, owner.ID, true)
	if err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	if _, err := dashboard.InsertAppTable(context.Background(), pool, app.ID, dashboard.AppTableRow{Name: "sessions"}); err != nil {
		t.Fatalf("InsertAppTable: %v", err)
	}
	return pool, app.ID, token
}

func callRetentionTool(t *testing.T, sess *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool %s: %v", name, err)
	}
	return res
}

func toolErrorText(res *mcp.CallToolResult) string {
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

func TestOrbitTableRetention_SetGetRemove(t *testing.T) {
	pool, appID, token := retentionToolFixture(t, "tools-retention-app", "tools-retention@example.com")
	sess := startMCPSession(t, pool, token)

	// Nothing configured yet.
	res := callRetentionTool(t, sess, "orbit_get_table_retention", map[string]any{"app_id": appID, "table_name": "sessions"})
	if res.IsError {
		t.Fatalf("get (empty): %s", toolErrorText(res))
	}
	var empty struct {
		Retention *dashboard.TableRetention `json:"retention"`
	}
	decodeToolResult(t, res, &empty)
	if empty.Retention != nil {
		t.Fatalf("expected no retention, got %+v", empty.Retention)
	}

	res = callRetentionTool(t, sess, "orbit_set_table_retention", map[string]any{
		"app_id": appID, "table_name": "sessions", "column": "created_at", "days": 7,
		"clauses": []map[string]any{{"column": "deleted_at", "operator": "IS NOT NULL"}},
	})
	if res.IsError {
		t.Fatalf("set: %s", toolErrorText(res))
	}

	res = callRetentionTool(t, sess, "orbit_get_table_retention", map[string]any{"app_id": appID, "table_name": "sessions"})
	var got struct {
		Retention *dashboard.TableRetention `json:"retention"`
	}
	decodeToolResult(t, res, &got)
	if got.Retention == nil || got.Retention.Column != "created_at" || got.Retention.Days != 7 || !got.Retention.Enabled || len(got.Retention.Clauses) != 1 {
		t.Fatalf("unexpected retention: %+v", got.Retention)
	}

	res = callRetentionTool(t, sess, "orbit_set_table_retention", map[string]any{"app_id": appID, "table_name": "sessions", "remove": true})
	if res.IsError {
		t.Fatalf("remove: %s", toolErrorText(res))
	}
	res = callRetentionTool(t, sess, "orbit_get_table_retention", map[string]any{"app_id": appID, "table_name": "sessions"})
	var after struct {
		Retention *dashboard.TableRetention `json:"retention"`
	}
	decodeToolResult(t, res, &after)
	if after.Retention != nil {
		t.Fatalf("retention survived remove: %+v", after.Retention)
	}
}

func TestOrbitTableRetention_RejectsClaimAndBadDays(t *testing.T) {
	pool, appID, token := retentionToolFixture(t, "tools-retention-bad", "tools-retention-bad@example.com")
	sess := startMCPSession(t, pool, token)

	res := callRetentionTool(t, sess, "orbit_set_table_retention", map[string]any{
		"app_id": appID, "table_name": "sessions", "column": "created_at", "days": 7,
		"clauses": []map[string]any{{"column": "created_at", "operator": "=", "value_source": "claim", "value": "sub"}},
	})
	if !res.IsError || !strings.Contains(toolErrorText(res), "only literal values") {
		t.Fatalf("claim clause: expected literal-only error, got %+v", toolErrorText(res))
	}
	res = callRetentionTool(t, sess, "orbit_set_table_retention", map[string]any{
		"app_id": appID, "table_name": "sessions", "column": "created_at", "days": 0,
		"clauses": []map[string]any{},
	})
	if !res.IsError || !strings.Contains(toolErrorText(res), "days must be between") {
		t.Fatalf("days 0: expected range error, got %+v", toolErrorText(res))
	}
}

func TestOrbitTableRetention_EditorForbidden(t *testing.T) {
	pool, appID, _ := retentionToolFixture(t, "tools-retention-editor", "tools-retention-owner@example.com")
	editor := authTestUser(t, pool, "tools-retention-editor@example.com")
	if _, err := dashboard.AddAppMember(context.Background(), pool, dashboard.AppRef{BackendAppID: appID}, editor.ID, dashboard.AppRoleEditor); err != nil {
		t.Fatalf("AddAppMember: %v", err)
	}
	token, _, err := dashboard.CreatePAT(context.Background(), pool, editor.ID, "cli", dashboard.PATKindManual, nil)
	if err != nil {
		t.Fatalf("CreatePAT: %v", err)
	}
	sess := startMCPSession(t, pool, token)
	res := callRetentionTool(t, sess, "orbit_set_table_retention", map[string]any{
		"app_id": appID, "table_name": "sessions", "column": "created_at", "days": 7,
	})
	if !res.IsError || !strings.Contains(toolErrorText(res), "forbidden") {
		t.Fatalf("editor: expected forbidden, got %q", toolErrorText(res))
	}
}

// A caller who only wants to change days must not silently drop the stored
// condition: the tool is a full replace, so an omitted clauses is refused and
// the existing config stays as it was. [] is the explicit "no condition".
func TestOrbitTableRetention_OmittedClausesIsRefusedAndKeepsTheCondition(t *testing.T) {
	pool, appID, token := retentionToolFixture(t, "tools-retention-omit", "tools-retention-omit@example.com")
	sess := startMCPSession(t, pool, token)

	res := callRetentionTool(t, sess, "orbit_set_table_retention", map[string]any{
		"app_id": appID, "table_name": "sessions", "column": "created_at", "days": 30,
		"clauses": []map[string]any{{"column": "deleted_at", "operator": "IS NOT NULL"}},
	})
	if res.IsError {
		t.Fatalf("set: %s", toolErrorText(res))
	}

	res = callRetentionTool(t, sess, "orbit_set_table_retention", map[string]any{
		"app_id": appID, "table_name": "sessions", "column": "created_at", "days": 5,
	})
	if !res.IsError || !strings.Contains(toolErrorText(res), "clauses is required") {
		t.Fatalf("omitted clauses: expected a clear refusal, got %+v", toolErrorText(res))
	}

	res = callRetentionTool(t, sess, "orbit_get_table_retention", map[string]any{"app_id": appID, "table_name": "sessions"})
	var got struct {
		Retention *dashboard.TableRetention `json:"retention"`
	}
	decodeToolResult(t, res, &got)
	if got.Retention == nil || got.Retention.Days != 30 || len(got.Retention.Clauses) != 1 {
		t.Fatalf("the stored config must be untouched by the refused call, got %+v", got.Retention)
	}

	res = callRetentionTool(t, sess, "orbit_set_table_retention", map[string]any{
		"app_id": appID, "table_name": "sessions", "column": "created_at", "days": 5,
		"clauses": []map[string]any{},
	})
	if res.IsError {
		t.Fatalf("explicit empty clauses must be accepted: %s", toolErrorText(res))
	}
	res = callRetentionTool(t, sess, "orbit_get_table_retention", map[string]any{"app_id": appID, "table_name": "sessions"})
	got.Retention = nil
	decodeToolResult(t, res, &got)
	if got.Retention == nil || got.Retention.Days != 5 || len(got.Retention.Clauses) != 0 {
		t.Fatalf("explicit [] must clear the condition, got %+v", got.Retention)
	}
}
