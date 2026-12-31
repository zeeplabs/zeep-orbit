package dashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/zeeplabs/zeep-orbit/internal/provisioner"
)

func callAppUserSessions(handler http.HandlerFunc, method string, actor *DashboardUser, params map[string]string) *httptest.ResponseRecorder {
	req := withUser(httptest.NewRequest(method, "/", nil), actor)
	rctx := chi.NewRouteContext()
	for k, v := range params {
		rctx.URLParams.Add(k, v)
	}
	req = req.WithContext(withCtx(req, rctx))
	w := httptest.NewRecorder()
	handler(w, req)
	return w
}

func TestAppUserSessionsHandlers(t *testing.T) {
	pool, h, actors, appID, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()

	app, _, err := GetApp(ctx, pool, appID, actors["loner"])
	if err != nil {
		t.Fatalf("GetApp: %v", err)
	}
	schema := appUsersHandlerSetup(t, pool, app.Name)
	if errs := provisioner.New(pool).BackfillAuthSessionColumns(ctx, []string{schema}); len(errs) != 0 {
		t.Fatalf("backfill: %v", errs)
	}
	userID := appUsersHandlerInsertUser(t, pool, schema, "admin-sessions@example.com")
	appUsersHandlerInsertSession(t, pool, schema, userID, "secret-refresh-1")
	appUsersHandlerInsertSession(t, pool, schema, userID, "secret-refresh-2")
	var sessionID string
	if err := pool.QueryRow(ctx, `SELECT id FROM `+schema+`."_auth_sessions" WHERE refresh_token = 'secret-refresh-1'`).Scan(&sessionID); err != nil {
		t.Fatal(err)
	}

	params := map[string]string{"id": appID, "userId": userID, "sessionId": sessionID}
	list := callAppUserSessions(h.ListAppUserSessions, http.MethodGet, actors["loner"], params)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), sessionID) {
		t.Fatalf("list: %d %s", list.Code, list.Body.String())
	}
	if strings.Contains(list.Body.String(), "secret-refresh") {
		t.Fatal("list exposes refresh tokens")
	}

	for name, handler := range map[string]http.HandlerFunc{"list": h.ListAppUserSessions, "revoke": h.RevokeAppUserSession} {
		if w := callAppUserSessions(handler, http.MethodGet, actors["appeditor"], params); w.Code == http.StatusOK || w.Code == http.StatusNoContent {
			t.Fatalf("%s as non-manager: %d", name, w.Code)
		}
	}

	if w := callAppUserSessions(h.RevokeAppUserSession, http.MethodDelete, actors["loner"], params); w.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", w.Code, w.Body.String())
	}
	if w := callAppUserSessions(h.RevokeAppUserSession, http.MethodDelete, actors["loner"], params); w.Code != http.StatusNotFound {
		t.Fatalf("revoke twice: %d, want 404", w.Code)
	}
	var left int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM `+schema+`."_auth_sessions" WHERE user_id = $1`, userID).Scan(&left); err != nil || left != 1 {
		t.Fatalf("sessions left = %d (err %v), want 1", left, err)
	}
}
