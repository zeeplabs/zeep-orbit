package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/zeeplabs/zeep-orbit/internal/db"
	"github.com/zeeplabs/zeep-orbit/internal/realtime"
	"github.com/zeeplabs/zeep-orbit/internal/registry"
	"golang.org/x/crypto/bcrypt"
)

const (
	bcryptCost = 12
	refreshTTL = 30 * 24 * time.Hour
)

func isValidEmail(email string) bool {
	addr, err := mail.ParseAddress(email)
	return err == nil && addr.Address == email
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// normalizeName title-cases each word: "JULIO augusto" -> "Julio Augusto".
func normalizeName(name string) string {
	words := strings.Fields(name)
	for i, w := range words {
		r := []rune(strings.ToLower(w))
		r[0] = unicode.ToUpper(r[0])
		words[i] = string(r)
	}
	return strings.Join(words, " ")
}

// Handler serves native email/password auth endpoints per app.
type Handler struct {
	pool *db.Pool
	reg  *registry.Registry
	rl   *rateLimiter
	// revoker is nil until SetRevoker: realtime off.
	revoker realtime.Revoker
}

// SetRevoker tells realtime when a user ends a session.
func (h *Handler) SetRevoker(r realtime.Revoker) { h.revoker = r }

func (h *Handler) revoke() realtime.Revoker {
	if h.revoker == nil {
		return realtime.NopRevoker{}
	}
	return h.revoker
}

// New creates an auth Handler.
func New(pool *db.Pool, reg *registry.Registry) *Handler {
	return &Handler{
		pool: pool,
		reg:  reg,
		rl:   newRateLimiter(10, time.Minute),
	}
}

// RateLimit returns the rate-limit middleware for sensitive endpoints.
func (h *Handler) RateLimit(next http.Handler) http.Handler {
	return h.rl.middleware(next)
}

// Register handles POST /{app}/auth/register
func (h *Handler) Register(w http.ResponseWriter, r *http.Request) {
	app, ok := h.appWithEmail(w, r)
	if !ok {
		return
	}

	var body struct {
		Email    string  `json:"email"`
		Password string  `json:"password"`
		Name     string  `json:"name"`
		Phone    *string `json:"phone"`
		// DeviceName labels the session in the session list.
		DeviceName string `json:"device_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	body.Email = normalizeEmail(body.Email)
	body.Name = normalizeName(body.Name)
	if body.Email == "" || body.Password == "" {
		writeError(w, http.StatusBadRequest, "email and password required")
		return
	}
	if !isValidEmail(body.Email) {
		writeError(w, http.StatusBadRequest, "invalid email address")
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcryptCost)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to hash password")
		return
	}

	schema := app.SchemaName
	var userID, role string
	err = h.pool.QueryRow(r.Context(),
		fmt.Sprintf(`INSERT INTO %q."_auth_users" (email, phone, password_hash, name, provider) VALUES ($1, $2, $3, $4, 'email') RETURNING id, role`, schema),
		body.Email, body.Phone, string(hash), body.Name,
	).Scan(&userID, &role)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeError(w, http.StatusConflict, "email already registered")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create user")
		return
	}

	sessionID, refreshToken, err := createSession(r.Context(), h.pool, schema, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}

	nameSession(r.Context(), h.pool, schema, sessionID, body.DeviceName)

	token, err := IssueSessionJWT([]byte(app.Config.Auth.JWTSecret), userID, body.Email, app.Config.Name, role, sessionID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to issue token")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]string{
		"token":         token,
		"refresh_token": refreshToken,
	})
}

// Login handles POST /{app}/auth/login
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	app, ok := h.appWithEmail(w, r)
	if !ok {
		return
	}

	var body struct {
		Email      string `json:"email"`
		Password   string `json:"password"`
		DeviceName string `json:"device_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	body.Email = normalizeEmail(body.Email)

	schema := app.SchemaName
	var userID, passwordHash, role string
	var active bool
	err := h.pool.QueryRow(r.Context(),
		fmt.Sprintf(`SELECT id, password_hash, active, role FROM %q."_auth_users" WHERE email = $1`, schema),
		body.Email,
	).Scan(&userID, &passwordHash, &active, &role)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "invalid credentials")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to query user")
		return
	}

	if !active {
		writeError(w, http.StatusForbidden, "account is deactivated")
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(body.Password)); err != nil {
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}

	if _, err := h.pool.Exec(r.Context(),
		fmt.Sprintf(`UPDATE %q."_auth_users" SET last_sign_in_at = now() WHERE id = $1`, schema),
		userID,
	); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update sign-in timestamp")
		return
	}

	sessionID, refreshToken, err := createSession(r.Context(), h.pool, schema, userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}

	nameSession(r.Context(), h.pool, schema, sessionID, body.DeviceName)

	token, err := IssueSessionJWT([]byte(app.Config.Auth.JWTSecret), userID, body.Email, app.Config.Name, role, sessionID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to issue token")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"token":         token,
		"refresh_token": refreshToken,
	})
}

// createSession opens a login session for userID and returns its id (the
// JWT's sid claim) and refresh token.
func createSession(ctx context.Context, pool *db.Pool, schema, userID string) (string, string, error) {
	refreshToken, err := generateRefreshToken()
	if err != nil {
		return "", "", err
	}
	var sessionID string
	err = pool.QueryRow(ctx,
		fmt.Sprintf(`INSERT INTO %q."_auth_sessions" (user_id, refresh_token, expires_at) VALUES ($1, $2, $3) RETURNING id`, schema),
		userID, refreshToken, time.Now().Add(refreshTTL),
	).Scan(&sessionID)
	return sessionID, refreshToken, err
}

// Refresh handles POST /{app}/auth/refresh
func (h *Handler) Refresh(w http.ResponseWriter, r *http.Request) {
	app, ok := h.appWithEndUsers(w, r)
	if !ok {
		return
	}

	var body struct {
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.RefreshToken == "" {
		writeError(w, http.StatusBadRequest, "refresh_token required")
		return
	}

	schema := app.SchemaName
	var sessionID, userID string
	var expiresAt time.Time
	err := h.pool.QueryRow(r.Context(),
		fmt.Sprintf(`SELECT id, user_id, expires_at FROM %q."_auth_sessions" WHERE refresh_token = $1`, schema),
		body.RefreshToken,
	).Scan(&sessionID, &userID, &expiresAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "invalid refresh token")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to query session")
		return
	}

	if time.Now().After(expiresAt) {
		writeError(w, http.StatusUnauthorized, "refresh token expired")
		return
	}

	var email, role string
	var active bool
	if err := h.pool.QueryRow(r.Context(),
		fmt.Sprintf(`SELECT email, role, active FROM %q."_auth_users" WHERE id = $1`, schema),
		userID,
	).Scan(&email, &role, &active); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to query user")
		return
	}

	if !active {
		writeError(w, http.StatusForbidden, "account is deactivated")
		return
	}

	newRefresh, err := generateRefreshToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate refresh token")
		return
	}

	_, err = h.pool.Exec(r.Context(),
		fmt.Sprintf(`UPDATE %q."_auth_sessions" SET refresh_token = $1, expires_at = $2 WHERE id = $3`, schema),
		newRefresh, time.Now().Add(refreshTTL), sessionID,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to rotate session")
		return
	}

	touchSession(r.Context(), h.pool, schema, sessionID)

	token, err := IssueSessionJWT([]byte(app.Config.Auth.JWTSecret), userID, email, app.Config.Name, role, sessionID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to issue token")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"token":         token,
		"refresh_token": newRefresh,
	})
}

// Logout handles POST /{app}/auth/logout (requires JWT via AuthJWTMiddleware)
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	app, ok := h.appWithEndUsers(w, r)
	if !ok {
		return
	}

	user, ok := UserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	_, err := h.pool.Exec(r.Context(),
		fmt.Sprintf(`DELETE FROM %q."_auth_sessions" WHERE user_id = $1`, app.SchemaName),
		user.ID,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete sessions")
		return
	}

	h.revoke().RevokeUser(r.Context(), app.Config.Name, user.ID)

	w.WriteHeader(http.StatusNoContent)
}

// Me handles GET /{app}/auth/me (requires JWT via AuthJWTMiddleware)
func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	app, ok := h.appWithEndUsers(w, r)
	if !ok {
		return
	}

	user, ok := UserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var id, email, role string
	var phone, name, avatarURL *string
	var emailConfirmedAt, lastSignInAt *time.Time
	var createdAt, updatedAt time.Time
	// role is read from the row, not from the token: the JWT claim only
	// changes at the next sign-in, so a promotion or demotion made in the
	// dashboard shows up here immediately.
	err := h.pool.QueryRow(r.Context(),
		fmt.Sprintf(`SELECT id, email, phone, name, avatar_url, email_confirmed_at, last_sign_in_at, created_at, updated_at, role FROM %q."_auth_users" WHERE id = $1`, app.SchemaName),
		user.ID,
	).Scan(&id, &email, &phone, &name, &avatarURL, &emailConfirmedAt, &lastSignInAt, &createdAt, &updatedAt, &role)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to query user")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":                 id,
		"email":              email,
		"phone":              phone,
		"name":               name,
		"avatar_url":         avatarURL,
		"email_confirmed_at": emailConfirmedAt,
		"last_sign_in_at":    lastSignInAt,
		"created_at":         createdAt,
		"updated_at":         updatedAt,
		"role":               role,
	})
}

// UpdateMe handles PATCH /{app}/auth/me, and PUT /{app}/auth/me as an alias:
// the SDK clients have always sent PUT. Both update only the fields present.
// (requires JWT via AuthJWTMiddleware)
func (h *Handler) UpdateMe(w http.ResponseWriter, r *http.Request) {
	app, ok := h.appWithEndUsers(w, r)
	if !ok {
		return
	}

	user, ok := UserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var body struct {
		Name      *string `json:"name"`
		Phone     *string `json:"phone"`
		AvatarURL *string `json:"avatar_url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.Name != nil {
		normalized := normalizeName(*body.Name)
		body.Name = &normalized
	}

	var id, email, role string
	var phone, name, avatarURL *string
	var emailConfirmedAt, lastSignInAt *time.Time
	var createdAt, updatedAt time.Time
	err := h.pool.QueryRow(r.Context(),
		fmt.Sprintf(`UPDATE %q."_auth_users"
			SET name = COALESCE($1, name), phone = COALESCE($2, phone), avatar_url = COALESCE($3, avatar_url), updated_at = now()
			WHERE id = $4
			RETURNING id, email, phone, name, avatar_url, email_confirmed_at, last_sign_in_at, created_at, updated_at, role`, app.SchemaName),
		body.Name, body.Phone, body.AvatarURL, user.ID,
	).Scan(&id, &email, &phone, &name, &avatarURL, &emailConfirmedAt, &lastSignInAt, &createdAt, &updatedAt, &role)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update user")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":                 id,
		"email":              email,
		"phone":              phone,
		"name":               name,
		"avatar_url":         avatarURL,
		"email_confirmed_at": emailConfirmedAt,
		"last_sign_in_at":    lastSignInAt,
		"created_at":         createdAt,
		"updated_at":         updatedAt,
		"role":               role,
	})
}

// TokenRefresh handles POST /{app}/auth/token/refresh for app tokens
func (h *Handler) TokenRefresh(w http.ResponseWriter, r *http.Request) {
	app, ok := h.appWithoutEmail(w, r)
	if !ok {
		return
	}

	authHeader := r.Header.Get("Authorization")
	if !strings.HasPrefix(authHeader, "Bearer ") {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	rawToken := strings.TrimPrefix(authHeader, "Bearer ")

	secret := []byte(app.Config.Auth.JWTSecret)
	claims, err := ParseAppTokenJWT(secret, rawToken)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if claims.TokenType != "app_token" {
		writeError(w, http.StatusUnauthorized, "invalid token type")
		return
	}

	var revokedAt *time.Time
	var expiresAt *time.Time
	var createdAt time.Time
	err = h.pool.QueryRow(r.Context(),
		`SELECT revoked_at, expires_at, created_at FROM zeep_system.app_tokens WHERE jti = $1`,
		claims.ID,
	).Scan(&revokedAt, &expiresAt, &createdAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "token not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to query token")
		return
	}
	if revokedAt != nil {
		writeError(w, http.StatusUnauthorized, "token revoked")
		return
	}
	if expiresAt != nil && time.Now().After(*expiresAt) {
		writeError(w, http.StatusUnauthorized, "token expired")
		return
	}

	newExpiresAt := expiresAt
	if expiresAt != nil {
		duration := expiresAt.Sub(createdAt)
		t := time.Now().Add(duration)
		newExpiresAt = &t
		if _, err := h.pool.Exec(r.Context(),
			`UPDATE zeep_system.app_tokens SET expires_at = $1 WHERE jti = $2`,
			newExpiresAt, claims.ID,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to extend token")
			return
		}
	}

	newJWT, err := IssueAppTokenJWT(secret, claims.ID, app.Config.Name, newExpiresAt)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to issue token")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"token": newJWT})
}

// appWithEmail retrieves the app and asserts email provider is enabled.
func (h *Handler) appWithEmail(w http.ResponseWriter, r *http.Request) (*registry.App, bool) {
	appName := chi.URLParam(r, "app")
	app, ok := h.reg.Get(appName)
	if !ok || !app.Config.Auth.Providers.Email {
		writeError(w, http.StatusNotFound, "not found")
		return nil, false
	}
	return app, true
}

// appWithEndUsers retrieves the app for endpoints that act on a signed-in
// end user (/auth/me, /auth/logout, /auth/refresh). End users exist when email/password
// or Google sign-in is enabled; both write to the same _auth_users table
// (EnsureAuthTables provisions it for any enabled provider), so these
// endpoints must not be limited to email apps — a Google-only app would
// otherwise get 404 for its own signed-in users.
func (h *Handler) appWithEndUsers(w http.ResponseWriter, r *http.Request) (*registry.App, bool) {
	appName := chi.URLParam(r, "app")
	app, ok := h.reg.Get(appName)
	if !ok || !(app.Config.Auth.Providers.Email || googleEnabled(app)) {
		writeError(w, http.StatusNotFound, "not found")
		return nil, false
	}
	return app, true
}

// googleEnabled reports whether the app has the Google provider switched
// on in its auth_providers config.
func googleEnabled(app *registry.App) bool {
	cfg, ok := app.AuthProviders["google"].(map[string]any)
	if !ok {
		return false
	}
	enabled, _ := cfg["enabled"].(bool)
	return enabled
}

// appWithoutEmail retrieves the app and asserts email provider is disabled.
func (h *Handler) appWithoutEmail(w http.ResponseWriter, r *http.Request) (*registry.App, bool) {
	appName := chi.URLParam(r, "app")
	app, ok := h.reg.Get(appName)
	if !ok || app.Config.Auth.Providers.Email {
		writeError(w, http.StatusNotFound, "not found")
		return nil, false
	}
	return app, true
}

func generateRefreshToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
