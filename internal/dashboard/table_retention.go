package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/zeeplabs/zeep-orbit/internal/db"
	"github.com/zeeplabs/zeep-orbit/internal/provisioner"
)

// RetentionInput is the body of PUT .../retention and of the MCP
// orbit_set_table_retention tool. It is a full replace of the config, so
// Clauses must be sent: [] means "no condition" and an absent key (nil) is
// refused, because every other partial-update surface of this API reads an
// absent key as "leave it alone" and a caller who only meant to change days
// would silently drop the condition and widen what the job deletes. Enabled is
// the one exception: nil keeps the current value (true for a new config).
type RetentionInput struct {
	Column  string         `json:"column"`
	Days    int            `json:"days"`
	Clauses []PolicyClause `json:"clauses"`
	Enabled *bool          `json:"enabled,omitempty"`
}

// retentionPreviewTimeoutMs bounds the preview COUNT so a huge table can't
// pin a connection.
const retentionPreviewTimeoutMs = 5000

// ErrRetentionPreviewTimeout is returned when the preview count exceeds
// retentionPreviewTimeoutMs.
var ErrRetentionPreviewTimeout = errors.New("dashboard: retention preview timed out")

// retentionTableForUser resolves the app and table for a retention operation
// and applies the CanManage gate (admin only, same as table policies:
// retention is as destructive as an access-control change).
func retentionTableForUser(ctx context.Context, pool *db.Pool, user *DashboardUser, appID, tableName string) (*AppRow, *AppTableRow, error) {
	app, role, err := GetApp(ctx, pool, appID, user)
	if err != nil {
		return nil, nil, err
	}
	if !role.CanManage() {
		return nil, nil, ErrForbidden
	}
	table := findAppTableByName(app, tableName)
	if table == nil {
		return nil, nil, ErrTableNotFound
	}
	return app, table, nil
}

// GetTableRetentionForUser returns the table's config, or (nil, nil) when
// unset.
func GetTableRetentionForUser(ctx context.Context, pool *db.Pool, user *DashboardUser, appID, tableName string) (*TableRetention, error) {
	if _, _, err := retentionTableForUser(ctx, pool, user, appID, tableName); err != nil {
		return nil, err
	}
	return GetTableRetention(ctx, pool, appID, tableName)
}

// SetTableRetentionForUser validates in against the table's current columns
// (a *provisioner.ValidationError on rejection), upserts it and writes an
// audit entry with the config before and after.
func (h *Handler) SetTableRetentionForUser(ctx context.Context, user *DashboardUser, appID, tableName string, in RetentionInput, ip string) (*TableRetention, error) {
	app, table, err := retentionTableForUser(ctx, h.pool, user, appID, tableName)
	if err != nil {
		return nil, err
	}
	if in.Clauses == nil {
		return nil, provisioner.NewValidationError("clauses is required: send [] for no condition (the config is replaced as a whole, so an omitted condition would be dropped)")
	}
	if _, err := provisioner.BuildRetentionWhere(in.Column, in.Days, toProvisionerClauses(in.Clauses), table.Columns); err != nil {
		return nil, err
	}

	before, err := GetTableRetention(ctx, h.pool, appID, tableName)
	if err != nil {
		return nil, err
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	} else if before != nil {
		enabled = before.Enabled
	}

	after, err := UpsertTableRetention(ctx, h.pool, appID, tableName, in.Column, in.Days, in.Clauses, enabled, user.ID)
	if err != nil {
		return nil, err
	}
	h.audit(ctx, user.ID, user.Email, "app.table_retention.set", "table_retention", appID+"/"+tableName,
		app.Name+"/"+tableName, retentionAuditMeta(before, after), ip)
	return after, nil
}

// DeleteTableRetentionForUser removes the table's config (ErrNotFound when
// there was none) and writes an audit entry.
func (h *Handler) DeleteTableRetentionForUser(ctx context.Context, user *DashboardUser, appID, tableName, ip string) error {
	app, _, err := retentionTableForUser(ctx, h.pool, user, appID, tableName)
	if err != nil {
		return err
	}
	before, err := GetTableRetention(ctx, h.pool, appID, tableName)
	if err != nil {
		return err
	}
	if err := DeleteTableRetention(ctx, h.pool, appID, tableName); err != nil {
		return err
	}
	h.audit(ctx, user.ID, user.Email, "app.table_retention.delete", "table_retention", appID+"/"+tableName,
		app.Name+"/"+tableName, retentionAuditMeta(before, nil), ip)
	return nil
}

// ListRetentionRunsForUser returns the table's run log, newest first.
func ListRetentionRunsForUser(ctx context.Context, pool *db.Pool, user *DashboardUser, appID, tableName string, limit, offset int) ([]RetentionRun, error) {
	if _, _, err := retentionTableForUser(ctx, pool, user, appID, tableName); err != nil {
		return nil, err
	}
	return ListRetentionRuns(ctx, pool, appID, tableName, limit, offset)
}

// PreviewTableRetentionForUser counts the rows a (possibly unsaved) config
// would delete right now, without deleting anything and without returning
// row content (RETAIN-16).
func PreviewTableRetentionForUser(ctx context.Context, pool *db.Pool, user *DashboardUser, appID, tableName string, in RetentionInput) (int64, error) {
	app, table, err := retentionTableForUser(ctx, pool, user, appID, tableName)
	if err != nil {
		return 0, err
	}
	where, err := provisioner.BuildRetentionWhere(in.Column, in.Days, toProvisionerClauses(in.Clauses), table.Columns)
	if err != nil {
		return 0, err
	}
	ident := pgx.Identifier{schemaNameForDB(app.Name), tableName}.Sanitize()
	var count int64
	err = pool.WithTimeout(ctx, retentionPreviewTimeoutMs, func(q db.Querier) error {
		return q.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE %s`, ident, where)).Scan(&count)
	})
	if db.IsStatementTimeout(err) {
		return 0, ErrRetentionPreviewTimeout
	}
	if err != nil {
		return 0, fmt.Errorf("dashboard: retention preview: %w", err)
	}
	return count, nil
}

// retentionAuditMeta is the before/after config for the audit log. Conditions
// are recorded by column, operator and logic only: their literal values are
// whatever the admin typed (an email, a customer id) and the audit log is
// readable by more people and kept longer than the rows the job deletes.
// has_value says a literal was there without saying which.
func retentionAuditMeta(before, after *TableRetention) json.RawMessage {
	type clause struct {
		Column      string `json:"column"`
		Operator    string `json:"operator"`
		ValueSource string `json:"value_source,omitempty"`
		Logic       string `json:"logic,omitempty"`
		HasValue    bool   `json:"has_value,omitempty"`
	}
	type cfg struct {
		Column  string   `json:"column"`
		Days    int      `json:"days"`
		Clauses []clause `json:"clauses"`
		Enabled bool     `json:"enabled"`
	}
	toCfg := func(r *TableRetention) *cfg {
		if r == nil {
			return nil
		}
		clauses := make([]clause, len(r.Clauses))
		for i, c := range r.Clauses {
			clauses[i] = clause{Column: c.Column, Operator: c.Operator, ValueSource: c.ValueSource, Logic: c.Logic, HasValue: c.Value != ""}
		}
		return &cfg{Column: r.Column, Days: r.Days, Clauses: clauses, Enabled: r.Enabled}
	}
	meta, _ := json.Marshal(map[string]any{"before": toCfg(before), "after": toCfg(after)})
	return meta
}

// writeRetentionError maps the retention operations' errors to HTTP.
func (h *Handler) writeRetentionError(w http.ResponseWriter, r *http.Request, err error) {
	var valErr *provisioner.ValidationError
	switch {
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	case errors.Is(err, ErrForbidden):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
	case errors.Is(err, ErrTableNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
	case errors.As(err, &valErr):
		// Safe to expose: names the field/clause that failed, never
		// internal detail (AGENTS.md §4 exception).
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": valErr.Error()})
	case errors.Is(err, ErrRetentionPreviewTimeout):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "preview timed out"})
	default:
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
	}
}

// GetTableRetention handles GET /dashboard/api/apps/{id}/tables/{table}/retention.
// Responds with the config, or JSON null when the table has none.
func (h *Handler) GetTableRetention(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	ret, err := GetTableRetentionForUser(r.Context(), h.pool, user, chi.URLParam(r, "id"), chi.URLParam(r, "table"))
	if err != nil {
		h.writeRetentionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ret)
}

// SetTableRetention handles PUT /dashboard/api/apps/{id}/tables/{table}/retention.
func (h *Handler) SetTableRetention(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var body RetentionInput
	if !h.decodeJSONBody(w, r, &body) {
		return
	}
	ret, err := h.SetTableRetentionForUser(r.Context(), user, chi.URLParam(r, "id"), chi.URLParam(r, "table"), body, r.RemoteAddr)
	if err != nil {
		h.writeRetentionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ret)
}

// DeleteTableRetention handles DELETE /dashboard/api/apps/{id}/tables/{table}/retention.
func (h *Handler) DeleteTableRetention(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if err := h.DeleteTableRetentionForUser(r.Context(), user, chi.URLParam(r, "id"), chi.URLParam(r, "table"), r.RemoteAddr); err != nil {
		h.writeRetentionError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PreviewTableRetention handles POST /dashboard/api/apps/{id}/tables/{table}/retention/preview.
func (h *Handler) PreviewTableRetention(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var body RetentionInput
	if !h.decodeJSONBody(w, r, &body) {
		return
	}
	count, err := PreviewTableRetentionForUser(r.Context(), h.pool, user, chi.URLParam(r, "id"), chi.URLParam(r, "table"), body)
	if err != nil {
		h.writeRetentionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"count": count})
}

// ListTableRetentionRuns handles GET /dashboard/api/apps/{id}/tables/{table}/retention/runs.
func (h *Handler) ListTableRetentionRuns(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	limit, offset := 50, 0
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 {
		limit = min(v, 200)
	}
	if v, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && v > 0 {
		offset = v
	}
	runs, err := ListRetentionRunsForUser(r.Context(), h.pool, user, chi.URLParam(r, "id"), chi.URLParam(r, "table"), limit, offset)
	if err != nil {
		h.writeRetentionError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, runs)
}
