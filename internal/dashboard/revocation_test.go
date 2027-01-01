package dashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/zeeplabs/zeep-orbit/internal/provisioner"
)

type recordingRevoker struct{ calls []string }

func (r *recordingRevoker) RevokeSession(_ context.Context, app, id string) {
	r.calls = append(r.calls, "session "+app+" "+id)
}
func (r *recordingRevoker) RevokeUser(_ context.Context, app, id string) {
	r.calls = append(r.calls, "user "+app+" "+id)
}
func (r *recordingRevoker) RevokeToken(_ context.Context, app, id string) {
	r.calls = append(r.calls, "token "+app+" "+id)
}

// RT-30..32: every way the dashboard takes access away reaches realtime.
func TestDashboardRevocations(t *testing.T) {
	pool, h, actors, appID, _ := appsHandlerTestPool(t)
	defer pool.Close()
	ctx := context.Background()
	actor := actors["loner"]

	app, _, err := GetApp(ctx, pool, appID, actor)
	if err != nil {
		t.Fatalf("GetApp: %v", err)
	}
	schema := appUsersHandlerSetup(t, pool, app.Name)
	if errs := provisioner.New(pool).BackfillAuthSessionColumns(ctx, []string{schema}); len(errs) != 0 {
		t.Fatalf("backfill: %v", errs)
	}
	userID := appUsersHandlerInsertUser(t, pool, schema, "revoke@example.com")

	call := func(name string, handler http.HandlerFunc, body string, params map[string]string, want []string) {
		t.Helper()
		rev := &recordingRevoker{}
		h.SetRevoker(rev)
		req := withUser(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)), actor)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", appID)
		for k, v := range params {
			rctx.URLParams.Add(k, v)
		}
		w := httptest.NewRecorder()
		handler(w, req.WithContext(withCtx(req, rctx)))
		if w.Code >= 300 {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body.String())
		}
		slices.Sort(rev.calls)
		slices.Sort(want)
		if !slices.Equal(rev.calls, want) {
			t.Errorf("%s: revoked %q, want %q", name, rev.calls, want)
		}
	}
	user := map[string]string{"userId": userID}
	wantUser := []string{"user " + app.Name + " " + userID}

	appUsersHandlerInsertSession(t, pool, schema, userID, "r1")
	var sessionID string
	if err := pool.QueryRow(ctx, `SELECT id FROM `+schema+`."_auth_sessions" WHERE refresh_token = 'r1'`).Scan(&sessionID); err != nil {
		t.Fatal(err)
	}
	call("revoke session", h.RevokeAppUserSession, "", map[string]string{"userId": userID, "sessionId": sessionID},
		[]string{"session " + app.Name + " " + sessionID})

	appUsersHandlerInsertSession(t, pool, schema, userID, "r2")
	call("reset sessions", h.ResetAppUserSessions, "", user, wantUser)
	call("email change", h.UpdateAppUser, `{"email":"new@example.com","role":"member"}`, user, wantUser)
	call("same email", h.UpdateAppUser, `{"email":"new@example.com","role":"member"}`, user, nil)
	call("deactivate", h.DeactivateAppUser, "", user, wantUser)

	// App tokens exist only for apps without email auth.
	if _, err := pool.Exec(ctx, `UPDATE zeep_system.apps SET auth_email_enabled = false WHERE id = $1`, appID); err != nil {
		t.Fatal(err)
	}
	var jtis []string
	var tokenIDs []string
	for _, name := range []string{"one", "two", "three"} {
		tok, err := CreateAppToken(ctx, pool, CreateAppTokenInput{AppID: appID, Name: name})
		if err != nil {
			t.Fatalf("create token: %v", err)
		}
		jtis, tokenIDs = append(jtis, tok.JTI), append(tokenIDs, tok.ID)
	}
	call("revoke token", h.RevokeAppToken, "", map[string]string{"tokenId": tokenIDs[0]},
		[]string{"token " + app.Name + " " + jtis[0]})
	call("regenerate secret", h.RegenerateAppSecret, `{"confirm":true}`, nil,
		[]string{"token " + app.Name + " " + jtis[1], "token " + app.Name + " " + jtis[2]})
}
