package dashboard

// app_member_candidates.go — who an app manager can add as a member.
//
//   - GET /dashboard/api/apps/{id}/member-candidates
//   - GET /dashboard/api/frontend-apps/{id}/member-candidates
//
// The "Add member" drawer used to list every dashboard user through
// GET /dashboard/api/users, which is superadmin-only, so an app admin (who may add members:
// POST .../members requires CanManage) saw an empty list and could not pick anyone. This route
// gives the same choice with the narrowest data: only an app admin of THAT app (or a superadmin)
// may call it, and it returns just id, name and email of the users who are not members yet. No
// role, sign-in method or creation date, which GET /users also returns.

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/zeeplabs/zeep-orbit/internal/db"
)

// maxAppMemberCandidates bounds the response. The dashboard's users are the people of one
// installation; if it ever outgrows this, the drawer needs a real search.
const maxAppMemberCandidates = 1000

// AppMemberCandidate is one user that can still be added to an app.
type AppMemberCandidate struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Email string `json:"email"`
}

// ListAppMemberCandidates returns the dashboard users that are not members of the app, by name
// (email when there is none).
func ListAppMemberCandidates(ctx context.Context, pool *db.Pool, app AppRef) ([]*AppMemberCandidate, error) {
	column := ""
	id := ""
	switch {
	case app.BackendAppID != "" && app.FrontendAppID == "":
		column, id = "backend_app_id", app.BackendAppID
	case app.FrontendAppID != "" && app.BackendAppID == "":
		column, id = "frontend_app_id", app.FrontendAppID
	default:
		return nil, ErrInvalidAppRef
	}
	// column is one of two literals above, never user input.
	rows, err := pool.Query(ctx, fmt.Sprintf(
		`SELECT u.id, COALESCE(u.name, ''), u.email
		   FROM zeep_system.dashboard_users u
		  WHERE NOT EXISTS (
		        SELECT 1 FROM zeep_system.app_members m
		         WHERE m.%s = $1 AND m.user_id = u.id)
		  ORDER BY lower(COALESCE(NULLIF(u.name, ''), u.email)), u.email
		  LIMIT %d`, column, maxAppMemberCandidates), id)
	if err != nil {
		return nil, fmt.Errorf("rbac: list app member candidates: %w", err)
	}
	defer rows.Close()
	out := []*AppMemberCandidate{}
	for rows.Next() {
		var c AppMemberCandidate
		if err := rows.Scan(&c.ID, &c.Name, &c.Email); err != nil {
			return nil, fmt.Errorf("rbac: scan app member candidate: %w", err)
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

// ListAppMemberCandidates handles GET /dashboard/api/{apps|frontend-apps}/{id}/member-candidates.
// Same gate as adding a member: CanManage on the app, or superadmin. Anyone else, an editor, a
// viewer or someone with no membership, gets 403 and no identity.
func (h *Handler) ListAppMemberCandidates(w http.ResponseWriter, r *http.Request) {
	actor, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	id := chi.URLParam(r, "id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing app id"})
		return
	}
	app, err := appRefFromRequest(r, id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	role, err := ResolveAppRole(r.Context(), h.pool, actor, app)
	if err != nil {
		if errors.Is(err, ErrInvalidAppRef) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if !role.CanManage() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	candidates, err := ListAppMemberCandidates(r.Context(), h.pool, app)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"candidates": candidates})
}
