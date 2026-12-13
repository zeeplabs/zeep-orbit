package dashboard

// table_retention_test.go — table-row-retention spec. Integration tests for
// the retention store, the REST handlers (RBAC, validation, audit) and the
// RetentionRunner (delete set, batching, SKIP LOCKED, replicas, run log).
//
// Skips if TEST_DATABASE_URL is not set.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/zeeplabs/zeep-orbit/internal/db"
	"github.com/zeeplabs/zeep-orbit/internal/registry"
)

const retentionTestApp = "retentiontest"

type retentionFixture struct {
	pool   *db.Pool
	h      *Handler
	actors map[string]*DashboardUser
	appID  string
}

// retentionTestPool provisions zeep_system and one app with a physical table
// "events" (system timestamp columns + expires_at timestamptz + status text)
// and a child table "event_notes" referencing it ON DELETE RESTRICT.
func retentionTestPool(t *testing.T) *retentionFixture {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect to test DB: %v", err)
	}
	t.Cleanup(pool.Close)

	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("exec %q: %v", sql, err)
		}
	}
	mustExec(`DROP SCHEMA IF EXISTS zeep_system CASCADE`)
	if err := ProvisionZeepSystem(ctx, pool); err != nil {
		t.Fatalf("ProvisionZeepSystem: %v", err)
	}
	mustExec(fmt.Sprintf(`DROP SCHEMA IF EXISTS %q CASCADE`, retentionTestApp))
	mustExec(fmt.Sprintf(`CREATE SCHEMA %q`, retentionTestApp))
	mustExec(fmt.Sprintf(`CREATE TABLE %q.events (
		id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		deleted_at TIMESTAMPTZ,
		expires_at TIMESTAMPTZ,
		status     TEXT NOT NULL DEFAULT 'open'
	)`, retentionTestApp))
	mustExec(fmt.Sprintf(`CREATE TABLE %q.event_notes (
		id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
		created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		event_id   UUID NOT NULL REFERENCES %q.events(id) ON DELETE RESTRICT
	)`, retentionTestApp, retentionTestApp))
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf(`DROP SCHEMA IF EXISTS %q CASCADE`, retentionTestApp))
	})

	actors := map[string]*DashboardUser{}
	for _, key := range []string{"appadmin", "appeditor"} {
		u, err := CreateUser(ctx, pool, fmt.Sprintf("ret-%s-%d@example.com", key, time.Now().UnixNano()), key, "hash", "member")
		if err != nil {
			t.Fatalf("create user: %v", err)
		}
		actors[key] = u
	}
	var appID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO zeep_system.apps (name, owner_id) VALUES ($1, $2) RETURNING id`,
		retentionTestApp, actors["appadmin"].ID).Scan(&appID); err != nil {
		t.Fatalf("create app: %v", err)
	}
	mustExec(`INSERT INTO zeep_system.app_members (backend_app_id, user_id, role) VALUES ($1, $2, 'admin') ON CONFLICT DO NOTHING`, appID, actors["appadmin"].ID)
	mustExec(`INSERT INTO zeep_system.app_members (backend_app_id, user_id, role) VALUES ($1, $2, 'editor')`, appID, actors["appeditor"].ID)
	mustExec(`INSERT INTO zeep_system.app_tables (app_id, name, rls, columns, indexes)
		VALUES ($1, 'events', '', $2::jsonb, '[]'::jsonb)`, appID,
		`[{"name":"expires_at","type":"timestamptz"},{"name":"status","type":"text"}]`)
	mustExec(`INSERT INTO zeep_system.app_tables (app_id, name, rls, columns, indexes)
		VALUES ($1, 'event_notes', '', $2::jsonb, '[]'::jsonb)`, appID,
		`[{"name":"event_id","type":"uuid"}]`)

	return &retentionFixture{
		pool:   pool,
		h:      NewHandler(pool, registry.New(), zap.NewNop()),
		actors: actors,
		appID:  appID,
	}
}

// insertEvent inserts one row with created_at = now() - ageDays and returns its id.
func (f *retentionFixture) insertEvent(t *testing.T, ageDays int, status string) string {
	t.Helper()
	var id string
	if err := f.pool.QueryRow(context.Background(), fmt.Sprintf(
		`INSERT INTO %q.events (created_at, status) VALUES (now() - make_interval(days => $1), $2) RETURNING id`,
		retentionTestApp), ageDays, status).Scan(&id); err != nil {
		t.Fatalf("insert event: %v", err)
	}
	return id
}

func (f *retentionFixture) remainingEvents(t *testing.T) map[string]bool {
	t.Helper()
	rows, err := f.pool.Query(context.Background(), fmt.Sprintf(`SELECT id FROM %q.events`, retentionTestApp))
	if err != nil {
		t.Fatalf("list events: %v", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out[id] = true
	}
	return out
}

func (f *retentionFixture) setRetention(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/dashboard/api/apps/x/tables/events/retention", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req = withUser(req, f.actors["appadmin"])
	req = withChiParams(req, map[string]string{"id": f.appID, "table": "events"})
	w := httptest.NewRecorder()
	f.h.SetTableRetention(w, req)
	return w
}

func newTestRetentionRunner(f *retentionFixture) *RetentionRunner {
	return NewRetentionRunner(f.pool, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
}

// ---- handlers ----

// The audit log is read by more people and kept longer than the rows the job
// deletes, so a condition's literal (an email, a customer id) stays out of it.
func TestTableRetentionAudit_DoesNotRecordConditionLiterals(t *testing.T) {
	f := retentionTestPool(t)
	ctx := context.Background()

	const secret = "ana.silva@example.com"
	body := `{"column":"created_at","days":30,"clauses":[{"column":"status","operator":"=","value_source":"literal","value":"` + secret + `"}]}`
	if w := f.setRetention(t, body); w.Code != http.StatusOK {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	if w := f.setRetention(t, `{"column":"created_at","days":7,"clauses":[]}`); w.Code != http.StatusOK {
		t.Fatalf("update: %d %s", w.Code, w.Body)
	}

	var all string
	if err := f.pool.QueryRow(ctx,
		`SELECT COALESCE(string_agg(metadata::text, ' '), '') FROM zeep_system.audit_log WHERE action = 'app.table_retention.set'`).Scan(&all); err != nil {
		t.Fatalf("read audit meta: %v", err)
	}
	if strings.Contains(all, secret) {
		t.Fatalf("the audit log must not carry the condition literal, got %s", all)
	}
	if !strings.Contains(all, `"status"`) || !strings.Contains(all, `"has_value": true`) && !strings.Contains(all, `"has_value":true`) {
		t.Fatalf("the audit entry should still name the column and say a value existed, got %s", all)
	}
}

// PUT is a full replace. An omitted (or null) clauses must not be read as "no
// condition": a client that only changed days would drop the stored condition
// and the next run would delete every row older than that, not just the matching ones.
func TestTableRetentionHandlers_OmittedClausesIsRefusedAndKeepsTheCondition(t *testing.T) {
	f := retentionTestPool(t)
	ctx := context.Background()

	if w := f.setRetention(t, `{"column":"created_at","days":30,"clauses":[{"column":"status","operator":"=","value_source":"literal","value":"closed"}]}`); w.Code != http.StatusOK {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	for name, body := range map[string]string{
		"omitted": `{"column":"created_at","days":5}`,
		"null":    `{"column":"created_at","days":5,"clauses":null}`,
	} {
		w := f.setRetention(t, body)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "clauses is required") {
			t.Fatalf("%s: want 400 mentioning clauses, got %d %s", name, w.Code, w.Body)
		}
	}
	cur, err := GetTableRetention(ctx, f.pool, f.appID, "events")
	if err != nil || cur == nil || cur.Days != 30 || len(cur.Clauses) != 1 {
		t.Fatalf("the stored config must be untouched, got %+v (err %v)", cur, err)
	}

	if w := f.setRetention(t, `{"column":"created_at","days":5,"clauses":[]}`); w.Code != http.StatusOK {
		t.Fatalf("explicit []: %d %s", w.Code, w.Body)
	}
	cur, err = GetTableRetention(ctx, f.pool, f.appID, "events")
	if err != nil || cur == nil || cur.Days != 5 || len(cur.Clauses) != 0 {
		t.Fatalf("explicit [] must clear the condition, got %+v (err %v)", cur, err)
	}
}

func TestTableRetentionHandlers_SetGetDeleteAndAudit(t *testing.T) {
	f := retentionTestPool(t)
	ctx := context.Background()

	w := f.setRetention(t, `{"column":"created_at","days":30,"clauses":[{"column":"status","operator":"=","value_source":"literal","value":"closed"}]}`)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, body %s", w.Code, w.Body)
	}
	var got TableRetention
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Column != "created_at" || got.Days != 30 || !got.Enabled || len(got.Clauses) != 1 {
		t.Fatalf("unexpected config: %+v", got)
	}

	// Disabling keeps the config; omitting enabled keeps the current value.
	if w := f.setRetention(t, `{"column":"created_at","days":30,"enabled":false,"clauses":[]}`); w.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
	if w := f.setRetention(t, `{"column":"expires_at","days":10,"clauses":[]}`); w.Code != http.StatusOK {
		t.Fatalf("update: %d %s", w.Code, w.Body)
	}
	cur, err := GetTableRetention(ctx, f.pool, f.appID, "events")
	if err != nil || cur == nil {
		t.Fatalf("get: %v %v", cur, err)
	}
	if cur.Enabled || cur.Column != "expires_at" || cur.Days != 10 || len(cur.Clauses) != 0 {
		t.Fatalf("after update: %+v", cur)
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req = withChiParams(withUser(req, f.actors["appadmin"]), map[string]string{"id": f.appID, "table": "events"})
	gw := httptest.NewRecorder()
	f.h.GetTableRetention(gw, req)
	if gw.Code != http.StatusOK || !strings.Contains(gw.Body.String(), `"expires_at"`) {
		t.Fatalf("GET = %d %s", gw.Code, gw.Body)
	}

	req = httptest.NewRequest(http.MethodDelete, "/", nil)
	req = withChiParams(withUser(req, f.actors["appadmin"]), map[string]string{"id": f.appID, "table": "events"})
	dw := httptest.NewRecorder()
	f.h.DeleteTableRetention(dw, req)
	if dw.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d %s", dw.Code, dw.Body)
	}
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req = withChiParams(withUser(req, f.actors["appadmin"]), map[string]string{"id": f.appID, "table": "events"})
	gw = httptest.NewRecorder()
	f.h.GetTableRetention(gw, req)
	if strings.TrimSpace(gw.Body.String()) != "null" {
		t.Fatalf("GET after delete = %s, want null", gw.Body)
	}

	var sets, deletes int
	if err := f.pool.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE action = 'app.table_retention.set'),
		        count(*) FILTER (WHERE action = 'app.table_retention.delete')
		 FROM zeep_system.audit_log`).Scan(&sets, &deletes); err != nil {
		t.Fatalf("audit: %v", err)
	}
	if sets != 3 || deletes != 1 {
		t.Fatalf("audit sets=%d deletes=%d, want 3/1", sets, deletes)
	}
}

func TestTableRetentionHandlers_Validation(t *testing.T) {
	f := retentionTestPool(t)
	for name, body := range map[string]string{
		"text column":    `{"column":"status","days":30,"clauses":[]}`,
		"unknown column": `{"column":"nope","days":30,"clauses":[]}`,
		"days zero":      `{"column":"created_at","days":0,"clauses":[]}`,
		"days too big":   `{"column":"created_at","days":36501,"clauses":[]}`,
		"claim clause":   `{"column":"created_at","days":30,"clauses":[{"column":"status","operator":"=","value_source":"claim","value":"sub"}]}`,
	} {
		if w := f.setRetention(t, body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400 (%s)", name, w.Code, w.Body)
		}
	}
	if cur, _ := GetTableRetention(context.Background(), f.pool, f.appID, "events"); cur != nil {
		t.Fatalf("rejected input must not persist, got %+v", cur)
	}
}

func TestTableRetentionHandlers_EditorForbidden(t *testing.T) {
	f := retentionTestPool(t)
	req := httptest.NewRequest(http.MethodPut, "/", bytes.NewReader([]byte(`{"column":"created_at","days":30}`)))
	req.Header.Set("Content-Type", "application/json")
	req = withChiParams(withUser(req, f.actors["appeditor"]), map[string]string{"id": f.appID, "table": "events"})
	w := httptest.NewRecorder()
	f.h.SetTableRetention(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("editor PUT = %d, want 403", w.Code)
	}
}

func TestTableRetentionPreview_CountsWithoutDeleting(t *testing.T) {
	f := retentionTestPool(t)
	f.insertEvent(t, 40, "closed")
	f.insertEvent(t, 40, "open")
	f.insertEvent(t, 5, "closed")

	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(
		`{"column":"created_at","days":30,"clauses":[{"column":"status","operator":"=","value_source":"literal","value":"closed"}]}`)))
	req.Header.Set("Content-Type", "application/json")
	req = withChiParams(withUser(req, f.actors["appadmin"]), map[string]string{"id": f.appID, "table": "events"})
	w := httptest.NewRecorder()
	f.h.PreviewTableRetention(w, req)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"count":1}` {
		t.Fatalf("preview = %d %s", w.Code, w.Body)
	}
	if n := len(f.remainingEvents(t)); n != 3 {
		t.Fatalf("preview deleted rows: %d left", n)
	}
}

func TestDeleteAppTable_RemovesRetention(t *testing.T) {
	f := retentionTestPool(t)
	ctx := context.Background()
	if w := f.setRetention(t, `{"column":"created_at","days":30,"clauses":[]}`); w.Code != http.StatusOK {
		t.Fatalf("set: %d", w.Code)
	}
	var tableID string
	if err := f.pool.QueryRow(ctx, `SELECT id FROM zeep_system.app_tables WHERE app_id = $1 AND name = 'events'`, f.appID).Scan(&tableID); err != nil {
		t.Fatalf("table id: %v", err)
	}
	if _, err := DeleteAppTable(ctx, f.pool, f.appID, tableID); err != nil {
		t.Fatalf("DeleteAppTable: %v", err)
	}
	if cur, err := GetTableRetention(ctx, f.pool, f.appID, "events"); err != nil || cur != nil {
		t.Fatalf("retention survived table delete: %+v %v", cur, err)
	}
}

// ---- runner ----

func TestRetentionRunner_DeletesOnlyExpiredMatchingNonNull(t *testing.T) {
	f := retentionTestPool(t)
	ctx := context.Background()
	oldClosed := f.insertEvent(t, 40, "closed")
	oldOpen := f.insertEvent(t, 40, "open")
	newClosed := f.insertEvent(t, 10, "closed")
	// NULL reference column must never be deleted.
	var nullExpiry string
	if err := f.pool.QueryRow(ctx, fmt.Sprintf(`INSERT INTO %q.events (status) VALUES ('closed') RETURNING id`, retentionTestApp)).Scan(&nullExpiry); err != nil {
		t.Fatal(err)
	}

	if w := f.setRetention(t, `{"column":"created_at","days":30,"clauses":[{"column":"status","operator":"=","value_source":"literal","value":"closed"}]}`); w.Code != http.StatusOK {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	sum, err := newTestRetentionRunner(f).RunOnce(ctx)
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if sum.RowsDeleted != 1 {
		t.Fatalf("deleted = %d, want 1", sum.RowsDeleted)
	}
	left := f.remainingEvents(t)
	if left[oldClosed] || !left[oldOpen] || !left[newClosed] || !left[nullExpiry] {
		t.Fatalf("wrong delete set, remaining: %v", left)
	}

	// expires_at reference: NULL rows stay.
	if w := f.setRetention(t, `{"column":"expires_at","days":1,"clauses":[]}`); w.Code != http.StatusOK {
		t.Fatalf("set: %d", w.Code)
	}
	if _, err := newTestRetentionRunner(f).RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(f.remainingEvents(t)); n != 3 {
		t.Fatalf("rows with NULL expires_at deleted: %d left, want 3", n)
	}

	cur, _ := GetTableRetention(ctx, f.pool, f.appID, "events")
	if cur.LastRunAt == nil || cur.LastOutcome == nil || *cur.LastOutcome != RetentionStatusOK || *cur.LastDeleted != 0 {
		t.Fatalf("last-run summary not updated: %+v", cur)
	}
	runs, err := ListRetentionRuns(ctx, f.pool, f.appID, "events", 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	// One run deleted 1 row; the 0-row ok run is not logged.
	if len(runs) != 1 || runs[0].RowsDeleted != 1 || runs[0].Status != RetentionStatusOK || runs[0].ErrorCode != "" {
		t.Fatalf("runs = %+v", runs)
	}
}

func TestRetentionRunner_DisabledAndUnconfiguredUntouched(t *testing.T) {
	f := retentionTestPool(t)
	ctx := context.Background()
	f.insertEvent(t, 400, "closed")
	if _, err := newTestRetentionRunner(f).RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if w := f.setRetention(t, `{"column":"created_at","days":30,"enabled":false,"clauses":[]}`); w.Code != http.StatusOK {
		t.Fatalf("set: %d", w.Code)
	}
	if _, err := newTestRetentionRunner(f).RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(f.remainingEvents(t)); n != 1 {
		t.Fatalf("unconfigured/disabled table lost rows: %d left", n)
	}
}

func TestRetentionRunner_BatchesAndSkipsLockedRows(t *testing.T) {
	f := retentionTestPool(t)
	ctx := context.Background()
	for i := 0; i < 7; i++ {
		f.insertEvent(t, 40, "closed")
	}
	locked := f.insertEvent(t, 40, "closed")
	if w := f.setRetention(t, `{"column":"created_at","days":30,"clauses":[]}`); w.Code != http.StatusOK {
		t.Fatalf("set: %d", w.Code)
	}

	// An end-user transaction holds a row lock: the runner must skip that
	// row instead of waiting on it.
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, fmt.Sprintf(`SELECT 1 FROM %q.events WHERE id = $1 FOR UPDATE`, retentionTestApp), locked); err != nil {
		t.Fatal(err)
	}

	r := newTestRetentionRunner(f)
	r.batchSize = 2
	sum, err := r.RunOnce(ctx)
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if sum.RowsDeleted != 7 {
		t.Fatalf("deleted = %d, want 7", sum.RowsDeleted)
	}
	left := f.remainingEvents(t)
	if len(left) != 1 || !left[locked] {
		t.Fatalf("remaining = %v, want only the locked row", left)
	}
	_ = tx.Rollback(ctx)

	// Next run picks up the previously locked row (idempotent continuation).
	sum, err = newTestRetentionRunner(f).RunOnce(ctx)
	if err != nil || sum.RowsDeleted != 1 {
		t.Fatalf("second run deleted %d (err %v), want 1", sum.RowsDeleted, err)
	}
}

func TestRetentionRunner_TimeBudgetPartial(t *testing.T) {
	f := retentionTestPool(t)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		f.insertEvent(t, 40, "closed")
	}
	if w := f.setRetention(t, `{"column":"created_at","days":30,"clauses":[]}`); w.Code != http.StatusOK {
		t.Fatalf("set: %d", w.Code)
	}
	r := newTestRetentionRunner(f)
	r.batchSize = 1
	r.tableBudget = 0 // budget exhausted after the first batch
	sum, err := r.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sum.RowsDeleted != 1 {
		t.Fatalf("deleted = %d, want 1 (one batch before budget)", sum.RowsDeleted)
	}
	runs, _ := ListRetentionRuns(ctx, f.pool, f.appID, "events", 50, 0)
	if len(runs) != 1 || runs[0].Status != RetentionStatusPartial {
		t.Fatalf("runs = %+v, want one partial", runs)
	}
}

func TestRetentionRunner_InvalidConfigDeletesNothing(t *testing.T) {
	f := retentionTestPool(t)
	ctx := context.Background()
	f.insertEvent(t, 40, "closed")
	if w := f.setRetention(t, `{"column":"created_at","days":30,"clauses":[{"column":"status","operator":"=","value_source":"literal","value":"closed"}]}`); w.Code != http.StatusOK {
		t.Fatalf("set: %d", w.Code)
	}
	// The condition column is dropped from the table definition afterwards:
	// the run must fail closed instead of widening the delete set.
	if _, err := f.pool.Exec(ctx,
		`UPDATE zeep_system.app_tables SET columns = '[{"name":"expires_at","type":"timestamptz"}]'::jsonb
		 WHERE app_id = $1 AND name = 'events'`, f.appID); err != nil {
		t.Fatal(err)
	}
	sum, err := newTestRetentionRunner(f).RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if sum.RowsDeleted != 0 || len(f.remainingEvents(t)) != 1 {
		t.Fatalf("invalid config deleted rows")
	}
	runs, _ := ListRetentionRuns(ctx, f.pool, f.appID, "events", 50, 0)
	if len(runs) != 1 || runs[0].Status != RetentionStatusError || runs[0].ErrorCode != RetentionErrInvalidConfig {
		t.Fatalf("runs = %+v, want error/invalid_config", runs)
	}
}

func TestRetentionRunner_FKRestrictLoggedAndOthersContinue(t *testing.T) {
	f := retentionTestPool(t)
	ctx := context.Background()
	parent := f.insertEvent(t, 40, "closed")
	if _, err := f.pool.Exec(ctx, fmt.Sprintf(`INSERT INTO %q.event_notes (event_id) VALUES ($1)`, retentionTestApp), parent); err != nil {
		t.Fatal(err)
	}
	if w := f.setRetention(t, `{"column":"created_at","days":30,"clauses":[]}`); w.Code != http.StatusOK {
		t.Fatalf("set: %d", w.Code)
	}
	// A second, healthy config on another table still runs.
	if _, err := f.pool.Exec(ctx, fmt.Sprintf(`INSERT INTO %q.event_notes (event_id) VALUES ($1)`, retentionTestApp), f.insertEvent(t, 1, "open")); err != nil {
		t.Fatal(err)
	}
	if _, err := UpsertTableRetention(ctx, f.pool, f.appID, "event_notes", "created_at", 1, nil, true, ""); err != nil {
		t.Fatal(err)
	}

	sum, err := newTestRetentionRunner(f).RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !f.remainingEvents(t)[parent] {
		t.Fatalf("FK-restricted parent was deleted")
	}
	if sum.Tables != 2 {
		t.Fatalf("tables processed = %d, want 2", sum.Tables)
	}
	runs, _ := ListRetentionRuns(ctx, f.pool, f.appID, "events", 50, 0)
	if len(runs) != 1 || runs[0].ErrorCode != RetentionErrFKViolation {
		t.Fatalf("runs = %+v, want fk_violation", runs)
	}
}

// One row the database refuses to delete (a RESTRICT foreign key) used to roll
// back the whole batch, so the next pass picked the same rows and the table
// never made progress. The refused row now stays and everything else goes.
func TestRetentionRunner_FKRestrictedRowDoesNotBlockTheRest(t *testing.T) {
	f := retentionTestPool(t)
	ctx := context.Background()
	parent := f.insertEvent(t, 40, "closed")
	if _, err := f.pool.Exec(ctx, fmt.Sprintf(`INSERT INTO %q.event_notes (event_id) VALUES ($1)`, retentionTestApp), parent); err != nil {
		t.Fatal(err)
	}
	free := []string{f.insertEvent(t, 40, "closed"), f.insertEvent(t, 41, "closed"), f.insertEvent(t, 42, "closed")}
	fresh := f.insertEvent(t, 1, "open")
	if w := f.setRetention(t, `{"column":"created_at","days":30,"clauses":[]}`); w.Code != http.StatusOK {
		t.Fatalf("set: %d", w.Code)
	}

	r := newTestRetentionRunner(f)
	sum, err := r.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	left := f.remainingEvents(t)
	if !left[parent] || !left[fresh] {
		t.Fatalf("the referenced row and the fresh row must stay, left=%v", left)
	}
	for _, id := range free {
		if left[id] {
			t.Fatalf("unreferenced expired row %s must be deleted despite the refused one", id)
		}
	}
	if sum.RowsDeleted != 3 {
		t.Fatalf("rows deleted = %d, want 3", sum.RowsDeleted)
	}
	runs, _ := ListRetentionRuns(ctx, f.pool, f.appID, "events", 50, 0)
	if len(runs) != 1 || runs[0].Status != RetentionStatusError || runs[0].ErrorCode != RetentionErrFKViolation || runs[0].RowsDeleted != 3 {
		t.Fatalf("run log = %+v, want one error run with fk_violation and 3 rows", runs)
	}

	// A second pass must finish (no endless retry of the refused row) and report it again.
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := r.RunOnce(ctx); err != nil {
			t.Errorf("second pass: %v", err)
		}
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the second pass did not finish")
	}
	if !f.remainingEvents(t)[parent] {
		t.Fatal("the referenced row must still be there")
	}
}

// A pass works from a snapshot of the configs and a table can take a while, so
// a config disabled (or narrowed) in the meantime must not run with the old values.
func TestRetentionRunner_ReloadsTheConfigBeforeEachTable(t *testing.T) {
	f := retentionTestPool(t)
	ctx := context.Background()
	old := f.insertEvent(t, 40, "closed")
	if w := f.setRetention(t, `{"column":"created_at","days":30,"clauses":[]}`); w.Code != http.StatusOK {
		t.Fatalf("set: %d", w.Code)
	}
	// "event_notes" sorts before "events", so it runs first and the hook below
	// fires while "events" is still waiting in the snapshot.
	if _, err := UpsertTableRetention(ctx, f.pool, f.appID, "event_notes", "created_at", 1, []PolicyClause{}, true, ""); err != nil {
		t.Fatal(err)
	}

	r := newTestRetentionRunner(f)
	r.onTableStart = func(app, table string) {
		if table != "event_notes" {
			return
		}
		if w := f.setRetention(t, `{"column":"created_at","days":30,"enabled":false,"clauses":[]}`); w.Code != http.StatusOK {
			t.Errorf("disable during the pass: %d", w.Code)
		}
	}
	sum, err := r.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !f.remainingEvents(t)[old] {
		t.Fatal("the config was disabled before its turn: its expired row must not be deleted")
	}
	if sum.Tables != 1 {
		t.Fatalf("tables processed = %d, want 1 (the disabled one is skipped)", sum.Tables)
	}
	if runs, _ := ListRetentionRuns(ctx, f.pool, f.appID, "events", 50, 0); len(runs) != 0 {
		t.Fatalf("a skipped table must not log a run, got %+v", runs)
	}

	// And a narrowed condition is the one that applies: re-enable with a condition nothing matches.
	r.onTableStart = func(app, table string) {
		if table != "event_notes" {
			return
		}
		if w := f.setRetention(t, `{"column":"created_at","days":30,"clauses":[{"column":"status","operator":"=","value_source":"literal","value":"never"}]}`); w.Code != http.StatusOK {
			t.Errorf("narrow during the pass: %d", w.Code)
		}
	}
	if _, err := r.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if !f.remainingEvents(t)[old] {
		t.Fatal("the narrowed condition matches nothing: the row must stay")
	}
}

func TestRetentionRunner_ConcurrentReplicasDeleteOnce(t *testing.T) {
	f := retentionTestPool(t)
	ctx := context.Background()
	for i := 0; i < 20; i++ {
		f.insertEvent(t, 40, "closed")
	}
	if w := f.setRetention(t, `{"column":"created_at","days":30,"clauses":[]}`); w.Code != http.StatusOK {
		t.Fatalf("set: %d", w.Code)
	}

	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		total int64
		errs  []error
	)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := newTestRetentionRunner(f)
			r.batchSize = 3
			sum, err := r.RunOnce(ctx)
			mu.Lock()
			defer mu.Unlock()
			total += sum.RowsDeleted
			if err != nil {
				errs = append(errs, err)
			}
		}()
	}
	wg.Wait()
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	if total != 20 || len(f.remainingEvents(t)) != 0 {
		t.Fatalf("total reported = %d, remaining = %d; want 20/0", total, len(f.remainingEvents(t)))
	}
	var logged int64
	if err := f.pool.QueryRow(ctx, `SELECT COALESCE(sum(rows_deleted), 0) FROM zeep_system.table_retention_runs`).Scan(&logged); err != nil {
		t.Fatal(err)
	}
	if logged != 20 {
		t.Fatalf("run log sums to %d, want 20", logged)
	}
}

func TestRetentionRunner_PrunesOldRunLog(t *testing.T) {
	f := retentionTestPool(t)
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx,
		`INSERT INTO zeep_system.table_retention_runs (app_id, table_name, started_at, finished_at, rows_deleted, status)
		 VALUES ($1, 'events', now() - interval '91 days', now() - interval '91 days', 3, 'ok'),
		        ($1, 'events', now() - interval '89 days', now() - interval '89 days', 2, 'ok')`, f.appID); err != nil {
		t.Fatal(err)
	}
	if _, err := newTestRetentionRunner(f).RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	runs, _ := ListRetentionRuns(ctx, f.pool, f.appID, "events", 50, 0)
	if len(runs) != 1 || runs[0].RowsDeleted != 2 {
		t.Fatalf("runs after prune = %+v", runs)
	}
}
