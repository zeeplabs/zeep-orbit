package dashboard

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/zeeplabs/zeep-orbit/internal/auth"
)

// appUserSessionsTarget resolves the app and end user of a session route for a
// caller who may manage the app.
func (h *Handler) appUserSessionsTarget(w http.ResponseWriter, r *http.Request) (user *DashboardUser, appName, schema, userID string, ok bool) {
	user, ok = UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return nil, "", "", "", false
	}
	app, role, err := GetApp(r.Context(), h.pool, chi.URLParam(r, "id"), user)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return nil, "", "", "", false
	}
	if !role.CanManage() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return nil, "", "", "", false
	}
	schema = schemaNameForDB(app.Name)
	if err := h.prov.EnsureAuthSessionColumns(r.Context(), schema); err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to prepare sessions table", err)
		return nil, "", "", "", false
	}
	return user, app.Name, schema, chi.URLParam(r, "userId"), true
}

// ListAppUserSessions handles GET /dashboard/api/apps/{id}/users/{userId}/sessions
func (h *Handler) ListAppUserSessions(w http.ResponseWriter, r *http.Request) {
	_, _, schema, userID, ok := h.appUserSessionsTarget(w, r)
	if !ok {
		return
	}
	sessions, err := auth.ListSessions(r.Context(), h.pool, schema, userID)
	if err != nil {
		if isPgRelationNotFound(err) {
			sessions = []auth.Session{}
		} else {
			h.writeError(w, r, http.StatusInternalServerError, "failed to list sessions", err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions})
}

// RevokeAppUserSession handles DELETE /dashboard/api/apps/{id}/users/{userId}/sessions/{sessionId}
func (h *Handler) RevokeAppUserSession(w http.ResponseWriter, r *http.Request) {
	user, appName, schema, userID, ok := h.appUserSessionsTarget(w, r)
	if !ok {
		return
	}
	sessionID := chi.URLParam(r, "sessionId")
	deleted, err := auth.DeleteSession(r.Context(), h.pool, schema, userID, sessionID)
	if err != nil && !isPgRelationNotFound(err) {
		h.writeError(w, r, http.StatusInternalServerError, "failed to revoke session", err)
		return
	}
	if !deleted {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "session not found"})
		return
	}
	h.revoke().RevokeSession(r.Context(), appName, sessionID)
	w.WriteHeader(http.StatusNoContent)
	h.audit(r.Context(), user.ID, user.Email, "app.user.session.revoke", "app_user", chi.URLParam(r, "id"), appName+"/"+userID+"/"+sessionID, nil, r.RemoteAddr)
}
