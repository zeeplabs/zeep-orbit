package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/zeeplabs/zeep-orbit/internal/auth"
	"github.com/zeeplabs/zeep-orbit/internal/config"
	"github.com/zeeplabs/zeep-orbit/internal/registry"
)

// AuthJWTMiddleware guards /auth/me and /auth/logout, which act on an
// _auth_users row. App tokens are signed with the same app secret but carry
// the app name as subject, so they must be refused here (401) rather than
// reaching a uuid lookup.
func TestAuthJWTMiddleware_RejectsAppTokens(t *testing.T) {
	const secret = "auth-jwt-mw-secret"
	reg := registry.New()
	reg.Register(&registry.App{
		Config: config.AppConfig{Name: "mwapp", Auth: config.AuthConfig{JWTSecret: secret}},
	})

	var gotUser *auth.AuthUser
	r := chi.NewRouter()
	r.With(AuthJWTMiddleware(reg)).Get("/{app}/auth/me", func(w http.ResponseWriter, r *http.Request) {
		gotUser, _ = auth.UserFromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	})

	call := func(token string) int {
		req := httptest.NewRequest(http.MethodGet, "/mwapp/auth/me", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec.Code
	}

	userTok, err := auth.IssueJWT([]byte(secret), "11111111-1111-1111-1111-111111111111", "u@example.com", "mwapp", "member")
	if err != nil {
		t.Fatal(err)
	}
	if code := call(userTok); code != http.StatusOK {
		t.Fatalf("user token: %d, want 200", code)
	}
	if gotUser == nil || gotUser.ID != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("user not injected: %+v", gotUser)
	}

	gotUser = nil
	appTok, err := auth.IssueAppTokenJWT([]byte(secret), "jti-mw", "mwapp", nil)
	if err != nil {
		t.Fatal(err)
	}
	if code := call(appTok); code != http.StatusUnauthorized {
		t.Fatalf("app token: %d, want 401", code)
	}
	if gotUser != nil {
		t.Fatalf("handler ran for an app token")
	}
}
