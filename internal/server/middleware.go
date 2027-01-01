package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/zeeplabs/zeep-orbit/internal/auth"
	"github.com/zeeplabs/zeep-orbit/internal/dashboard"
	"github.com/zeeplabs/zeep-orbit/internal/db"
	"github.com/zeeplabs/zeep-orbit/internal/registry"
	"github.com/zeeplabs/zeep-orbit/internal/tokenverify"
)

// contextKey is the type for context keys in this package.
type contextKey int

const appContextKey contextKey = 0

// AppFromContext retrieves the *registry.App injected by middleware.
func AppFromContext(ctx context.Context) (*registry.App, bool) {
	app, ok := ctx.Value(appContextKey).(*registry.App)
	return app, ok
}

// Used for /{app}/auth/logout, /me, and PUT /me.
func AuthJWTMiddleware(reg *registry.Registry) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			appName := chi.URLParam(r, "app")
			app, ok := reg.Get(appName)
			if !ok {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}

			authHeader := r.Header.Get("Authorization")
			if !strings.HasPrefix(authHeader, "Bearer ") {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			rawToken := strings.TrimPrefix(authHeader, "Bearer ")

			// ParseUserJWT: these routes act on an _auth_users row, so an
			// app token (subject = app name) is not a valid caller.
			claims, err := auth.ParseUserJWT([]byte(app.Config.Auth.JWTSecret), rawToken)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}

			ctx := auth.WithUser(r.Context(), &auth.AuthUser{
				ID:        claims.Subject,
				Email:     claims.Email,
				App:       claims.App,
				SessionID: claims.SessionID,
			})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// Returns 401 {"error": "unauthorized"} on any failure.
func JWTMiddleware(reg *registry.Registry, pool *db.Pool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			appName := chi.URLParam(r, "app")
			if appName == "" {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}

			app, ok := reg.Get(appName)
			if !ok {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}

			authHeader := r.Header.Get("Authorization")
			if !strings.HasPrefix(authHeader, "Bearer ") {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			rawToken := strings.TrimPrefix(authHeader, "Bearer ")
			if rawToken == "" {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}

			var store tokenverify.AppTokens
			if pool != nil {
				store = appTokenStore{pool}
			}
			tok, err := tokenverify.Verify(r.Context(), store, []byte(app.Config.Auth.JWTSecret), rawToken)
			if errors.Is(err, tokenverify.ErrInactive) {
				writeError(w, http.StatusUnauthorized, "token revoked or expired")
				return
			}
			if err != nil {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}

			ctx := r.Context()
			if tok.Subject != "" {
				ctx = auth.WithUser(ctx, &auth.AuthUser{
					ID:    tok.Subject,
					Email: tok.Email,
					App:   tok.App,
					Role:  tok.Role,
				})
			}
			ctx = context.WithValue(ctx, appContextKey, app)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// appTokenStore adapts the dashboard's app_tokens table to tokenverify.
type appTokenStore struct{ pool *db.Pool }

func (s appTokenStore) Lookup(ctx context.Context, jti string) (revokedAt, expiresAt *time.Time, err error) {
	row, err := dashboard.GetAppTokenByJTI(ctx, s.pool, jti)
	if err != nil {
		return nil, nil, err
	}
	if row == nil {
		return nil, nil, errors.New("app token not found")
	}
	return row.RevokedAt, row.ExpiresAt, nil
}

func (s appTokenStore) Touch(ctx context.Context, jti string) {
	dashboard.TouchAppToken(ctx, s.pool, jti)
}
