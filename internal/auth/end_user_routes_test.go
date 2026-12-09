package auth

import (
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
