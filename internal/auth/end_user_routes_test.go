package auth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/zeeplabs/zeep-orbit/internal/config"
	"github.com/zeeplabs/zeep-orbit/internal/registry"
)

// endUserRouter mounts /logout and /me for a registry that holds a
// Google-only app and an app with no sign-in at all, both backed by the
// test schema's _auth_users table.
func endUserRouter(t *testing.T) (http.Handler, *registry.Registry) {
	t.Helper()
	reg := registry.New()
	reg.Register(&registry.App{
		Config: config.AppConfig{
			Name: "googleonly",
			Auth: config.AuthConfig{JWTSecret: testSecret},
		},
		SchemaName: testSchema,
		AuthProviders: map[string]any{
			"google": map[string]any{"enabled": true, "client_id": "cid"},
		},
	})
	reg.Register(&registry.App{
		Config: config.AppConfig{
			Name: "nosignin",
			Auth: config.AuthConfig{JWTSecret: testSecret},
		},
		SchemaName: testSchema,
		AuthProviders: map[string]any{
			"google": map[string]any{"enabled": false, "client_id": "cid"},
		},
	})
	h := New(testPool, reg)

	mw := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			app, ok := reg.Get(chi.URLParam(r, "app"))
			if !ok {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			raw := r.Header.Get("Authorization")
			if len(raw) < 7 {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			claims, err := ParseUserJWT([]byte(app.Config.Auth.JWTSecret), raw[7:])
			if err != nil {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			next.ServeHTTP(w, r.WithContext(WithUser(r.Context(), &AuthUser{ID: claims.Subject, Email: claims.Email, App: claims.App})))
		})
	}

	r := chi.NewRouter()
	r.Route("/{app}/auth", func(r chi.Router) {
		r.Post("/register", h.Register)
		r.With(mw).Post("/logout", h.Logout)
		r.With(mw).Get("/me", h.Me)
		r.With(mw).Patch("/me", h.UpdateMe)
		r.With(mw).Put("/me", h.UpdateMe)
	})
	return r, reg
}

// googleUserToken registers a user in the shared test schema through the
// email app and returns a JWT for that same user as issued by Google login
// (IssueJWT with the user's id), so it can be used against the Google-only
// app registered on the same schema.
func googleUserToken(t *testing.T, appName, email string) string {
	t.Helper()
	router := buildAuthRouter()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/"+testApp+"/auth/register", jsonBody(map[string]any{
		"email": email, "password": "pass", "name": "Google User",
	}))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "10.0.0.120:1234"
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	regClaims, err := ParseJWT([]byte(testSecret), decodeJSON(t, rec.Body)["token"].(string))
	if err != nil {
		t.Fatal(err)
	}
	tok, err := IssueJWT([]byte(testSecret), regClaims.Subject, email, appName, "member")
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func doReq(router http.Handler, method, path, token string, body any) *httptest.ResponseRecorder {
	var req *http.Request
	if body != nil {
		req = httptest.NewRequest(method, path, jsonBody(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestEndUserRoutes_GoogleOnlyApp(t *testing.T) {
	router, _ := endUserRouter(t)
	token := googleUserToken(t, "googleonly", "google-only@test.com")

	rec := doReq(router, http.MethodGet, "/googleonly/auth/me", token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /me on Google-only app: %d %s, want 200", rec.Code, rec.Body.String())
	}
	if got := decodeJSON(t, rec.Body)["email"]; got != "google-only@test.com" {
		t.Fatalf("GET /me email = %v", got)
	}

	rec = doReq(router, http.MethodPatch, "/googleonly/auth/me", token, map[string]any{"name": "renamed user"})
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH /me on Google-only app: %d %s, want 200", rec.Code, rec.Body.String())
	}

	rec = doReq(router, http.MethodPost, "/googleonly/auth/logout", token, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST /logout on Google-only app: %d %s, want 204", rec.Code, rec.Body.String())
	}

	// Email-only routes stay closed for a Google-only app.
	rec = doReq(router, http.MethodPost, "/googleonly/auth/register", "", map[string]any{"email": "x@test.com", "password": "pw"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST /register on Google-only app: %d, want 404", rec.Code)
	}
}

func TestEndUserRoutes_AppWithoutSignIn(t *testing.T) {
	router, _ := endUserRouter(t)
	token := googleUserToken(t, "nosignin", "no-signin@test.com")
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/nosignin/auth/me"},
		{http.MethodPatch, "/nosignin/auth/me"},
		{http.MethodPost, "/nosignin/auth/logout"},
	} {
		rec := doReq(router, tc.method, tc.path, token, map[string]any{"name": "x"})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s with no sign-in provider: %d, want 404", tc.method, tc.path, rec.Code)
		}
	}
}

func TestEndUserRoutes_RejectAppTokens(t *testing.T) {
	router, _ := endUserRouter(t)
	appTok, err := IssueAppTokenJWT([]byte(testSecret), "jti-end-user-test", "googleonly", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/googleonly/auth/me"},
		{http.MethodPatch, "/googleonly/auth/me"},
		{http.MethodPost, "/googleonly/auth/logout"},
	} {
		rec := doReq(router, tc.method, tc.path, appTok, map[string]any{"name": "x"})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s with an app token: %d %s, want 401", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

// role comes from _auth_users.role, not from the token: the JWT claim only
// changes at the next sign-in, so an admin's promotion in the dashboard has
// to show up in /me right away (issue #80).
func TestMe_ReturnsRoleFromDatabaseNotToken(t *testing.T) {
	router, _ := endUserRouter(t)
	email := "role-from-db@test.com"
	token := googleUserToken(t, "googleonly", email) // JWT claim: role "member"

	rec := doReq(router, http.MethodGet, "/googleonly/auth/me", token, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /me: %d %s", rec.Code, rec.Body.String())
	}
	if got := decodeJSON(t, rec.Body)["role"]; got != "member" {
		t.Fatalf("role = %v, want the default %q", got, "member")
	}

	if _, err := testPool.Exec(context.Background(),
		fmt.Sprintf(`UPDATE %q."_auth_users" SET role = 'approver' WHERE email = $1`, testSchema), email); err != nil {
		t.Fatal(err)
	}
	rec = doReq(router, http.MethodGet, "/googleonly/auth/me", token, nil) // same token, claim still "member"
	if got := decodeJSON(t, rec.Body)["role"]; got != "approver" {
		t.Fatalf("role after the dashboard changed it = %v, want %q (read from the row, not the token)", got, "approver")
	}

	// The update response carries it too.
	rec = doReq(router, http.MethodPatch, "/googleonly/auth/me", token, map[string]any{"name": "role check"})
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH /me: %d %s", rec.Code, rec.Body.String())
	}
	if got := decodeJSON(t, rec.Body)["role"]; got != "approver" {
		t.Fatalf("PATCH /me role = %v, want %q", got, "approver")
	}
}

// Every SDK client sends PUT for updateMe; the server only had PATCH (405).
func TestUpdateMe_PutIsAnAliasOfPatch(t *testing.T) {
	router, _ := endUserRouter(t)
	token := googleUserToken(t, "googleonly", "put-alias@test.com")

	rec := doReq(router, http.MethodPut, "/googleonly/auth/me", token, map[string]any{"name": "put alias user", "phone": "+5511999990000"})
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /me: %d %s, want 200", rec.Code, rec.Body.String())
	}
	m := decodeJSON(t, rec.Body)
	if m["name"] != "Put Alias User" || m["phone"] != "+5511999990000" {
		t.Fatalf("PUT /me response = %+v; want the name normalized like PATCH and the phone stored", m)
	}

	// A field left out is not touched, same as PATCH.
	rec = doReq(router, http.MethodPut, "/googleonly/auth/me", token, map[string]any{"name": "Only Name"})
	if got := decodeJSON(t, rec.Body)["phone"]; got != "+5511999990000" {
		t.Fatalf("phone after a PUT without it = %v, want it kept", got)
	}

	if rec := doReq(router, http.MethodPut, "/googleonly/auth/me", "", map[string]any{"name": "x"}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT /me without a token: %d, want 401", rec.Code)
	}
}
