package dashboard

import (
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/zeeplabs/zeep-orbit/internal/auth"
	"github.com/zeeplabs/zeep-orbit/internal/config"
	"github.com/zeeplabs/zeep-orbit/internal/db"
	"github.com/zeeplabs/zeep-orbit/internal/provisioner"
	"github.com/zeeplabs/zeep-orbit/internal/query"
	"github.com/zeeplabs/zeep-orbit/internal/realtime"
	"github.com/zeeplabs/zeep-orbit/internal/registry"
	"github.com/zeeplabs/zeep-orbit/internal/storage"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
)

// Handler holds dependencies for dashboard HTTP handlers.
type Handler struct {
	pool   *db.Pool
	reg    *registry.Registry
	prov   *provisioner.Provisioner
	Logs   *RingBuffer
	logger *zap.Logger
	// revoker is nil until SetRevoker: realtime off.
	revoker realtime.Revoker
	// realtimeStatus is nil until SetRealtimeStatus.
	realtimeStatus func() RealtimeStatus
}

// Logger returns the Handler's configured logger — used by internal/mcpserver
// so an MCP tool's internal (500-class) failures are logged server-side with
// the same detail a REST 500 gets via writeError, instead of only returning
// the fixed generic message to the caller (AGENTS.md §4 requires both halves:
// log the real error, return a safe one).
func (h *Handler) Logger() *zap.Logger { return h.logger }

// NewHandler creates a new Handler. logger receives detailed error context for
// every failed request so infra can diagnose issues from container logs alone;
// pass zap.NewNop() if no logger is available.
func NewHandler(pool *db.Pool, reg *registry.Registry, logger *zap.Logger) *Handler {
	bufSize := 2000
	if v := os.Getenv("DASHBOARD_LOG_BUFFER_SIZE"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			bufSize = n
		}
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Handler{
		pool:   pool,
		reg:    reg,
		prov:   provisioner.New(pool),
		Logs:   NewRingBuffer(bufSize),
		logger: logger,
	}
}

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

var (
	identRe      = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	appNameRe    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	phoneE164Re  = regexp.MustCompile(`^\+[1-9]\d{7,14}$`)
	allowedTypes = map[string]bool{
		"text": true, "integer": true, "bigint": true, "boolean": true,
		"uuid": true, "timestamptz": true, "numeric": true, "jsonb": true,
		"enum": true,
	}
)

// sameStringSet reports whether two string slices hold the same values,
// ignoring order. Used only to detect an AllowedValues *change* on an
// already-existing column — never to validate the values themselves
// (config.ValidateEnumValues owns that, and already rejects duplicates, so
// membership plus length is a complete comparison here).
func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	inA := make(map[string]struct{}, len(a))
	for _, v := range a {
		inA[v] = struct{}{}
	}
	for _, v := range b {
		if _, ok := inA[v]; !ok {
			return false
		}
	}
	return true
}

// validateAppInput checks the app name is a safe SQL schema identifier.
func validateAppInput(name string) error {
	if !appNameRe.MatchString(name) {
		return errors.New("app name must be lowercase letters, digits, hyphens, or underscores (max 32), starting with a letter")
	}
	return nil
}

// resolveTableRLS applies the global "require RLS by default" setting: when a
// create request omits the access level and the setting is on AND the app has
// an end-user login on (email/password or a provider such as Google; required
// for owner-scoped RLS), the table defaults to Restricted ("enabled"). An
// explicit access level from the client is always respected, and without an
// end-user login an omitted level stays Public (empty) — forcing Restricted
// there would fail provisioning (owner_id FK needs _auth_users).
func resolveTableRLS(requested string, requireRLSDefault, endUserAuth bool) string {
	if requested == "" && requireRLSDefault && endUserAuth {
		return "enabled"
	}
	return requested
}

// validateTableInput checks a single table before it reaches the provisioner
// DDL: safe identifiers, known column types, no duplicate name against the
// app's other tables (otherTables — exclude the table being updated, if any),
// no duplicate column name within the table, and the RLS×auth rule.
func validateTableInput(t AppTableRow, endUserAuth bool, otherTables []AppTableRow) error {
	if !identRe.MatchString(t.Name) {
		return errors.New("table name must be lowercase letters, digits, or underscores (max 63), starting with a letter")
	}
	for _, other := range otherTables {
		if other.Name == t.Name {
			return errors.New("duplicate table name: " + t.Name)
		}
	}

	if !config.ValidRLS(t.RLS) {
		return errors.New("table " + t.Name + " has an invalid rls value: " + t.RLS + " (must be one of \"\", \"owner\", \"enabled\", \"policy\")")
	}

	// owner_id FK points at "_auth_users", which is created when any end-user
	// login is on (email/password or a provider such as Google) — restricted
	// access without one is a guaranteed provisioning failure, not a soft
	// misconfiguration.
	if config.HasOwnerColumn(t.RLS) && !endUserAuth {
		return errors.New("table " + t.Name + " uses restricted access (RLS), which requires an end-user login (email/password or a provider such as Google) to be enabled for this app")
	}

	seenColumns := make(map[string]bool, len(t.Columns))
	for _, c := range t.Columns {
		if !identRe.MatchString(c.Name) {
			return errors.New("column name must be lowercase letters, digits, or underscores (max 63), starting with a letter")
		}
		if !allowedTypes[c.Type] {
			return errors.New("unsupported column type: " + c.Type)
		}
		if seenColumns[c.Name] {
			return errors.New("duplicate column name in table " + t.Name + ": " + c.Name)
		}
		seenColumns[c.Name] = true
	}

	// References/indexes can only be validated against the app's full table
	// set (a reference may point at another table, a cycle spans tables).
	allTables := make([]config.TableConfig, 0, len(otherTables)+1)
	allTables = append(allTables, config.TableConfig{Name: t.Name, Columns: t.Columns, Indexes: t.Indexes})
	for _, other := range otherTables {
		allTables = append(allTables, config.TableConfig{Name: other.Name, Columns: other.Columns, Indexes: other.Indexes})
	}
	if err := config.ValidateTables(allTables); err != nil {
		return err
	}

	// A partial index's condition is compiled here, before any DDL, so a
	// claim, an operator outside the allowlist or an unknown column is
	// refused up front (issue #78).
	for _, idx := range t.Indexes {
		if _, err := provisioner.BuildIndexPredicate(idx.Where, t.Columns); err != nil {
			return fmt.Errorf("table %s, index %s: %w", t.Name, idx.Name, err)
		}
	}

	return nil
}

// Creates the first superadmin. Requires DASHBOARD_BOOTSTRAP_SECRET env var.
func (h *Handler) Bootstrap(w http.ResponseWriter, r *http.Request) {
	secret := os.Getenv("DASHBOARD_BOOTSTRAP_SECRET")
	if secret == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "bootstrap not configured"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	var body struct {
		Secret   string `json:"secret"`
		Name     string `json:"name"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	if body.Secret != secret {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid secret"})
		return
	}

	body.Email = normalizeEmail(body.Email)
	body.Name = normalizeName(body.Name)

	if len(body.Password) < 8 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "password must be at least 8 characters"})
		return
	}
	if !isValidEmail(body.Email) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid email address"})
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), 12)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	created, err := BootstrapFirstSuperadmin(r.Context(), h.pool, body.Email, body.Name, string(hash))
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if !created {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "already bootstrapped"})
		return
	}

	writeJSON(w, http.StatusCreated, map[string]string{"message": "superadmin created", "email": body.Email})
	h.audit(r.Context(), "", body.Email, "bootstrap.complete", "user", "", body.Email, nil, r.RemoteAddr)
}

// BootstrapStatus handles GET /dashboard/api/bootstrap/status
func (h *Handler) BootstrapStatus(w http.ResponseWriter, r *http.Request) {
	ok, err := IsBootstrapped(r.Context(), h.pool)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"bootstrapped": ok})
}

// Reads from zeep_system.brand_config, falling back to environment defaults.
func (h *Handler) Config(w http.ResponseWriter, r *http.Request) {
	cfg, err := GetBrandConfig(r.Context(), h.pool)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	theme := os.Getenv("BRAND_THEME")
	if theme == "" {
		theme = "azure"
	}
	company := os.Getenv("BRAND_COMPANY_NAME")
	if company == "" {
		company = "Zeep Tecnologia"
	}

	if cfg != nil {
		theme = cfg.Theme
		company = cfg.CompanyName
	}

	googleProv, _ := GetAuthProvider(r.Context(), h.pool, "google")
	sysCfg, _ := GetSystemConfig(r.Context(), h.pool)

	writeJSON(w, http.StatusOK, map[string]any{
		"theme":                theme,
		"company_name":         company,
		"google_oauth_enabled": googleProv != nil && googleProv.Enabled && !googleProv.DecryptFailed,
		"storage_configured":   sysCfg != nil && sysCfg.StorageConfig != nil,
	})
}

// Updates the brand_config singleton row. Requires superadmin.
func (h *Handler) UpdateConfig(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if user.Role != "superadmin" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	var body struct {
		Theme       string `json:"theme"`
		CompanyName string `json:"company_name"`
		LogoURL     string `json:"logo_url"`
		IconURL     string `json:"icon_url"`
	}
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	validThemes := map[string]bool{"azure": true, "emerald": true, "ruby": true, "amber": true, "orange": true}
	if body.Theme != "" && !validThemes[body.Theme] {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid theme"})
		return
	}

	cfg, err := UpsertBrandConfig(r.Context(), h.pool, body.Theme, body.CompanyName, body.LogoURL, body.IconURL)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	writeJSON(w, http.StatusOK, cfg)
	meta, _ := json.Marshal(body)
	h.audit(r.Context(), user.ID, user.Email, "config.update", "config", "", "", meta, r.RemoteAddr)
}

// Lists all configured auth providers. Requires superadmin.
func (h *Handler) ListAuthProviders(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if user.Role != "superadmin" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	reveal := r.URL.Query().Get("reveal") == "true"
	providers, err := ListAuthProviders(r.Context(), h.pool, reveal)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	writeJSON(w, http.StatusOK, providers)
}

// Returns a single provider's config. Requires superadmin.
func (h *Handler) GetAuthProvider(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if user.Role != "superadmin" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	provider := chi.URLParam(r, "provider")
	reveal := r.URL.Query().Get("reveal") == "true"

	resp, err := GetAuthProvider(r.Context(), h.pool, provider)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	if !reveal {
		resp.Config = stripSecretFromConfig(provider, resp.Config)
	}

	writeJSON(w, http.StatusOK, resp)
}

// Creates or updates a provider's config. Requires superadmin. Encrypts config JSON.
func (h *Handler) UpsertAuthProvider(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if user.Role != "superadmin" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	provider := chi.URLParam(r, "provider")

	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	var body authProviderUpsertInput
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	result, err := UpsertAuthProvider(r.Context(), h.pool, provider, &body)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to update provider", err)
		return
	}

	// Never echo the plaintext client_secret back on a write response —
	// same class of bug as app_providers.go's UpdateAppProviders (this
	// endpoint's per-app twin) fixed for: mergeProviderConfig above may
	// have just pulled the *stored* secret back in when the caller sent
	// an empty client_secret, so this response could hand back a secret
	// the caller never actually typed. GetAuthProvider has an explicit
	// ?reveal=true escape hatch for viewing it; this write endpoint has
	// no equivalent need to.
	result.Config = stripSecretFromConfig(provider, result.Config)
	writeJSON(w, http.StatusOK, result)
	h.audit(r.Context(), user.ID, user.Email, "auth.provider.update", "auth_provider", provider, provider, nil, r.RemoteAddr)
}

func (h *Handler) GetSystemConfig(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if user.Role != "superadmin" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	cfg, err := GetSystemConfig(r.Context(), h.pool)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if cfg.StorageConfig != nil {
		cfg.StorageConfig.SecretAccessKey = ""
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (h *Handler) UpdateSystemConfig(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if user.Role != "superadmin" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var patch systemConfigPatch
	if !h.decodeJSONBody(w, r, &patch) {
		return
	}

	current, err := GetSystemConfig(r.Context(), h.pool)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to load system config", err)
		return
	}
	merged := mergeSystemConfig(*current, patch)

	cfg, err := UpsertSystemConfig(r.Context(), h.pool, &merged)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to update system config", err)
		return
	}

	if cfg.StorageConfig != nil {
		cfg.StorageConfig.SecretAccessKey = ""
	}

	h.reg.SetSystemConfig(registry.SystemConfig{
		SoftDeleteEnabled:  cfg.SoftDeleteEnabled,
		StatementTimeoutMs: cfg.StatementTimeoutMs,
	})

	writeJSON(w, http.StatusOK, cfg)
	h.audit(r.Context(), user.ID, user.Email, "config.system.update", "config", "system", "", nil, r.RemoteAddr)
}

// Login handles POST /dashboard/api/login
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	user, err := GetUserByEmail(r.Context(), h.pool, body.Email)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid credentials"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(body.Password)); err != nil {
		if user.PasswordHash == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "use Google to sign in"})
			return
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid credentials"})
		return
	}

	token, err := generateToken()
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	expiresAt := time.Now().Add(24 * time.Hour)
	if err := CreateSession(r.Context(), h.pool, token, user.ID, expiresAt); err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/dashboard",
		HttpOnly: true,
		Secure:   os.Getenv("ZEEP_INSECURE_COOKIES") != "1",
		SameSite: http.SameSiteStrictMode,
		MaxAge:   86400,
	})

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		DeleteExpiredSessions(ctx, h.pool) //nolint:errcheck
	}()

	writeJSON(w, http.StatusOK, map[string]any{
		"user": map[string]string{
			"id":       user.ID,
			"email":    user.Email,
			"name":     user.Name,
			"role":     user.Role,
			"language": user.Language,
		},
	})
	h.audit(r.Context(), user.ID, user.Email, "user.login", "session", "", user.Email, nil, r.RemoteAddr)
}

// Logout handles POST /dashboard/api/logout
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(cookieName)
	if err == nil {
		_ = DeleteSession(r.Context(), h.pool, cookie.Value)
	}

	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/dashboard",
		HttpOnly: true,
		Secure:   os.Getenv("ZEEP_INSECURE_COOKIES") != "1",
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})

	writeJSON(w, http.StatusOK, map[string]string{"message": "logged out"})
}

// Me handles GET /dashboard/api/me
func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id":          user.ID,
		"email":       user.Email,
		"name":        user.Name,
		"role":        user.Role,
		"language":    user.Language,
		"needs_setup": user.Name == "" && user.PasswordHash == "",
	})
}

// Authenticated user changes own password (requires current password).
func (h *Handler) ChangeMyPassword(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
		ConfirmPassword string `json:"confirm_password"`
	}
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	if body.CurrentPassword == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "current_password is required"})
		return
	}
	if body.NewPassword == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "new_password is required"})
		return
	}
	if len(body.NewPassword) < 8 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "new password must be at least 8 characters"})
		return
	}
	if body.NewPassword != body.ConfirmPassword {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "new password and confirmation do not match"})
		return
	}

	fullUser, err := GetUserByEmail(r.Context(), h.pool, user.Email)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	if fullUser.PasswordHash == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot change password for Google-only accounts. Use Google sign-in."})
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(fullUser.PasswordHash), []byte(body.CurrentPassword)); err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "current password is incorrect"})
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(body.NewPassword), 12)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	if err := UpdatePassword(r.Context(), h.pool, user.ID, string(hash)); err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to update password", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"message": "password updated successfully"})
	h.audit(r.Context(), user.ID, user.Email, "user.password.change", "user", user.ID, user.Email, nil, r.RemoteAddr)
}

// Superadmin changes any user's password (no current password required).
func (h *Handler) ChangeUserPassword(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if user.Role != "superadmin" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	targetID := chi.URLParam(r, "id")
	if targetID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "user id is required"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var body struct {
		NewPassword     string `json:"new_password"`
		ConfirmPassword string `json:"confirm_password"`
	}
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	if body.NewPassword == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "new_password is required"})
		return
	}
	if len(body.NewPassword) < 8 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "new password must be at least 8 characters"})
		return
	}
	if body.NewPassword != body.ConfirmPassword {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "new password and confirmation do not match"})
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(body.NewPassword), 12)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	if err := UpdatePassword(r.Context(), h.pool, targetID, string(hash)); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "failed to update password", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"message": "password updated successfully"})
	h.audit(r.Context(), user.ID, user.Email, "user.password.change", "user", targetID, "", nil, r.RemoteAddr)
}

// ListUsers handles GET /dashboard/api/users
func (h *Handler) ListUsers(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if user.Role != "superadmin" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	users, err := ListUsers(r.Context(), h.pool)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if users == nil {
		users = []*DashboardUser{}
	}
	writeJSON(w, http.StatusOK, users)
}

// CreateUser handles POST /dashboard/api/users
func (h *Handler) CreateUser(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	// admin can also manage users; the per-role target restriction (only
	// superadmin can create superadmin) is enforced separately below by
	// CanCreateUserWithRole.
	if !HasPlatformPermission(user.Role, ActionManageUsers) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var body struct {
		Email    string `json:"email"`
		Name     string `json:"name"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	body.Email = normalizeEmail(body.Email)
	body.Name = normalizeName(body.Name)

	if body.Email == "" || body.Password == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "email and password are required"})
		return
	}
	if !isValidEmail(body.Email) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid email address"})
		return
	}
	switch body.Role {
	case "superadmin", "admin", "auditor", "member":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "role must be one of: superadmin, admin, auditor, member"})
		return
	}
	// Only a superadmin can create another superadmin. Other restrictions on
	// the target role live in HasPlatformPermission; this is the only
	// function that decides "can actor X create role=Y?".
	if !CanCreateUserWithRole(user.Role, body.Role) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "only a superadmin can create a superadmin"})
		return
	}
	if len(body.Password) < 8 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "password must be at least 8 characters"})
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), 12)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	newUser, err := CreateUser(r.Context(), h.pool, body.Email, body.Name, string(hash), body.Role)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	writeJSON(w, http.StatusCreated, map[string]string{
		"id":    newUser.ID,
		"email": newUser.Email,
		"name":  newUser.Name,
		"role":  newUser.Role,
	})
	h.audit(r.Context(), user.ID, user.Email, "user.create", "user", newUser.ID, newUser.Email, nil, r.RemoteAddr)
}

// DeleteUser handles DELETE /dashboard/api/users/{id}
func (h *Handler) DeleteUser(w http.ResponseWriter, r *http.Request) {
	currentUser, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if currentUser.Role != "superadmin" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	targetID := chi.URLParam(r, "id")
	if targetID == currentUser.ID {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cannot delete yourself"})
		return
	}

	// ≥1 superadmin invariant. Before deleting, look up the target's role —
	// if it's a superadmin, verify at least one other superadmin exists.
	// Same helper as UpdateUserRole.
	target, err := GetUser(r.Context(), h.pool, targetID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if target.Role == "superadmin" {
		if err := assertAtLeastOneSuperadminRemains(r.Context(), h.pool, targetID); err != nil {
			if errors.Is(err, errLastSuperadmin) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "platform must have at least one superadmin"})
				return
			}
			h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
			return
		}
	}

	if err := DeleteUser(r.Context(), h.pool, targetID); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
	h.audit(r.Context(), currentUser.ID, currentUser.Email, "user.delete", "user", targetID, "", nil, r.RemoteAddr)
}

// ListApps handles GET /dashboard/api/apps
func (h *Handler) ListApps(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	apps, err := ListApps(r.Context(), h.pool, user)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if apps == nil {
		apps = []*AppRow{}
	}
	for _, app := range apps {
		app.RedactSecrets()
	}
	writeJSON(w, http.StatusOK, apps)
}

// AppRequestBody is the JSON body for create/update app requests. Tables are
// managed one at a time via the /apps/{id}/tables endpoints, not here.
type AppRequestBody struct {
	Name             string                  `json:"name"`
	AuthEmailEnabled bool                    `json:"auth_email_enabled"`
	AuthProviders    json.RawMessage         `json:"auth_providers,omitempty"`
	StorageConfig    *storage.StorageConfig  `json:"storage_config,omitempty"`
	RateLimit        *config.RateLimitConfig `json:"rate_limit,omitempty"`
}

// TableRequestBody is the JSON body for create/update table requests.
type TableRequestBody struct {
	Name    string                `json:"name"`
	RLS     string                `json:"rls"`
	Columns []config.ColumnConfig `json:"columns"`
	Indexes []config.IndexConfig  `json:"indexes"`
}

// ValidationError signals a client-input validation failure — safe to
// expose verbatim to the caller (same "safe to expose" exception AGENTS.md
// §4 carves out for provisioner.ValidationError). Extracted *ForUser
// functions return this for input the shared struct's own validation
// rejects, so both the REST handler and an MCP tool caller (mcp-server
// spec, MCP-08) can distinguish "bad input" from an internal failure.
type ValidationError struct {
	msg string
}

func (e *ValidationError) Error() string { return e.msg }

// Sentinels distinguishing CreateAppForUser's internal (500-class) failure
// points from one another, so the HTTP handler can keep returning the same
// distinct public message each point returned before the extraction
// (AGENTS.md §4: fixed public message, real error logged server-side only).
var (
	errAppCreateFailed         = errors.New("dashboard: create app failed")
	errSaveAuthProvidersFailed = errors.New("dashboard: save auth providers failed")
	errResolveStorageFailed    = errors.New("dashboard: resolve storage config failed")
	errSaveStorageFailed       = errors.New("dashboard: save storage config failed")
)

// CreateAppForUser is the shared operation behind CreateApp — the exact
// validation/store/provisioner/audit path a MCP tool call (orbit_create_app)
// will call into identically (mcp-server spec, MCP-06/MCP-10). Extracted
// verbatim from the former CreateApp handler body; behavior is unchanged.
func (h *Handler) CreateAppForUser(ctx context.Context, user *DashboardUser, body AppRequestBody, ip string) (*AppRow, error) {
	if err := validateAppInput(body.Name); err != nil {
		return nil, &ValidationError{msg: err.Error()}
	}
	// Validate auth_providers before creating anything, so a bad
	// redirect_allowlist never leaves a half-created app behind.
	if len(body.AuthProviders) > 0 {
		normalized, err := validateAuthProviders(body.AuthProviders)
		if err != nil {
			return nil, err
		}
		body.AuthProviders = normalized
	}

	app, err := CreateApp(ctx, h.pool, body.Name, user.ID, body.AuthEmailEnabled)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errAppCreateFailed, err)
	}

	if len(body.AuthProviders) > 0 {
		if err := UpdateAppAuthProvidersRaw(ctx, h.pool, app.ID, body.AuthProviders); err != nil {
			return nil, fmt.Errorf("%w: %v", errSaveAuthProvidersFailed, err)
		}
		app.AuthProviders = body.AuthProviders
	}

	if body.StorageConfig != nil && body.StorageConfig.Bucket != "" {
		sc, err := resolveAppStorage(ctx, h.pool, body.StorageConfig)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", errResolveStorageFailed, err)
		}
		if err := UpdateAppStorageConfig(ctx, h.pool, app.ID, sc); err != nil {
			return nil, fmt.Errorf("%w: %v", errSaveStorageFailed, err)
		}
		app.StorageConfig = sc
	}

	cfg := buildAppConfig(app)
	if _, err := h.prov.Apply(ctx, &config.Config{Apps: []config.AppConfig{cfg}}); err != nil {
		// Returned raw (not wrapped in a local sentinel): may be
		// *provisioner.TypeChangeError, which the caller unwraps via
		// errors.As the same way the pre-extraction handler did.
		return nil, err
	}

	// buildAppConfig only maps AuthEmailEnabled into cfg.Auth.Providers.Email,
	// so Apply above provisions _auth_users/_auth_sessions solely on that
	// flag — an app created with Google as its only provider would otherwise
	// get no auth tables at all (EnsureAuthTables is idempotent, so this is
	// safe to call again when AuthEmailEnabled already triggered it via Apply).
	if app.AuthEmailEnabled || anyProviderEnabled(app.AuthProviders) {
		if err := h.prov.EnsureAuthTables(ctx, schemaNameForDB(app.Name)); err != nil {
			return nil, err
		}
	}

	h.reg.Register(appRowToRegistryApp(app))

	app.RedactSecrets()
	h.audit(ctx, user.ID, user.Email, "app.create", "app", app.ID, app.Name, nil, ip)
	return app, nil
}

// CreateApp handles POST /dashboard/api/apps
func (h *Handler) CreateApp(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var body AppRequestBody
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	app, err := h.CreateAppForUser(r.Context(), user, body, r.RemoteAddr)
	if err != nil {
		var valErr *ValidationError
		var typeErr *provisioner.TypeChangeError
		var colErr *provisioner.ColumnConstraintError
		switch {
		case errors.As(err, &valErr):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": valErr.Error()})
		case errors.As(err, &typeErr):
			h.writeError(w, r, http.StatusBadRequest, typeErr.Error(), err)
		case errors.As(err, &colErr):
			h.writeError(w, r, http.StatusBadRequest, colErr.Error(), err)
		case errors.Is(err, errAppCreateFailed):
			h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		case errors.Is(err, errSaveAuthProvidersFailed):
			h.writeError(w, r, http.StatusInternalServerError, "failed to save auth providers", err)
		case errors.Is(err, errResolveStorageFailed):
			h.writeError(w, r, http.StatusInternalServerError, "failed to resolve storage config", err)
		case errors.Is(err, errSaveStorageFailed):
			h.writeError(w, r, http.StatusInternalServerError, "failed to save storage config", err)
		default:
			h.writeError(w, r, http.StatusInternalServerError, "provisioning failed — check server logs for details", err)
		}
		return
	}

	app.RedactSecrets()
	writeJSON(w, http.StatusCreated, app)
}

// GetApp handles GET /dashboard/api/apps/{id}
func (h *Handler) GetApp(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")

	app, role, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	app.CanWrite = role.CanWrite()
	app.RedactSecrets()
	writeJSON(w, http.StatusOK, app)
}

// UpdateApp handles PUT /dashboard/api/apps/{id}
func (h *Handler) UpdateApp(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")

	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var body AppRequestBody
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	if err := validateAppInput(body.Name); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	// App config (auth_providers / storage_config / rate_limit_config) is
	// management-level — only admin can change it. Editor has CanWrite but
	// not CanManage, so they're blocked here even though they can edit tables.
	current, role, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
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

	// Merge and validate auth_providers before any write, so a rejected
	// payload (e.g. an invalid redirect_allowlist entry) leaves the app
	// untouched instead of half-updated. The merge is onto the stored
	// value read above — a raw column overwrite would wipe a client_secret
	// this request doesn't mention (the dashboard UI never gets the
	// plaintext back to resend).
	var mergedProviders json.RawMessage
	if len(body.AuthProviders) > 0 {
		merged, err := mergeAppAuthProviders(current.AuthProviders, body.AuthProviders)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		merged, err = validateAuthProviders(merged)
		if err != nil {
			var valErr *ValidationError
			if errors.As(err, &valErr) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": valErr.Error()})
			} else {
				h.writeError(w, r, http.StatusInternalServerError, "failed to save auth providers", err)
			}
			return
		}
		mergedProviders = merged
	}

	app, err := UpdateApp(r.Context(), h.pool, appID, user, body.AuthEmailEnabled)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	if mergedProviders != nil {
		if err := UpdateAppAuthProvidersRaw(r.Context(), h.pool, app.ID, mergedProviders); err != nil {
			h.writeError(w, r, http.StatusInternalServerError, "failed to save auth providers", err)
			return
		}
		app.AuthProviders = mergedProviders
	}

	if body.StorageConfig != nil && body.StorageConfig.Bucket != "" {
		sc, err := resolveAppStorage(r.Context(), h.pool, body.StorageConfig)
		if err != nil {
			h.writeError(w, r, http.StatusInternalServerError, "failed to resolve storage config", err)
			return
		}
		if err := UpdateAppStorageConfig(r.Context(), h.pool, app.ID, sc); err != nil {
			h.writeError(w, r, http.StatusInternalServerError, "failed to save storage config", err)
			return
		}
		app.StorageConfig = sc

		// Bucket set for the first time (or re-saved): the app's schema may
		// never have gotten its "_files" table, since CreateApp only
		// provisions storage when the bucket is present at creation time.
		// Scoped to this app/table only — not a full Apply — so pre-existing
		// drift on unrelated tables can't fail this save.
		if err := h.prov.EnsureStorageTables(r.Context(), schemaNameForDB(app.Name)); err != nil {
			h.writeError(w, r, http.StatusInternalServerError, "failed to provision storage tables", err)
			return
		}
	}

	if body.RateLimit != nil {
		if err := UpdateAppRateLimitConfig(r.Context(), h.pool, app.ID, body.RateLimit); err != nil {
			h.writeError(w, r, http.StatusInternalServerError, "failed to save rate limit config", err)
			return
		}
		app.RateLimit = body.RateLimit
	}

	// No h.prov.Apply call here: this endpoint's AppRequestBody carries no
	// Tables field and never intends to touch table schema ("Tables are
	// managed one at a time via the /apps/{id}/tables endpoints, not here" —
	// see AppRequestBody's own doc comment). Reconciling every table/column
	// on every auth/storage/rate-limit save was pure unrelated blast radius:
	// any pre-existing schema drift on an untouched table (bad column type,
	// legacy rls value) failed this save with an error naming a table this
	// request never referenced (app-update-schema-drift-fix spec AUSD-01..03).
	// Auth/storage system tables still need provisioning though — that's
	// EnsureAuthTables/EnsureStorageTables above and below, scoped to just
	// those two tables instead of the whole app.
	if app.AuthEmailEnabled || anyProviderEnabled(app.AuthProviders) {
		if err := h.prov.EnsureAuthTables(r.Context(), schemaNameForDB(app.Name)); err != nil {
			h.writeError(w, r, http.StatusInternalServerError, "failed to provision auth tables", err)
			return
		}
	}

	h.reg.Register(appRowToRegistryApp(app))

	app.RedactSecrets()
	writeJSON(w, http.StatusOK, app)
	h.audit(r.Context(), user.ID, user.Email, "app.update", "app", app.ID, app.Name, nil, r.RemoteAddr)
}

// DeleteApp handles DELETE /dashboard/api/apps/{id}
func (h *Handler) DeleteApp(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")

	existing, role, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	// Deleting an app is admin-only. Check here (same as UpdateApp) instead
	// of relying solely on the store: DeleteApp returns ErrForbidden, which
	// has to be mapped explicitly or it falls through to a 500.
	if !role.CanManage() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	if err := DeleteApp(r.Context(), h.pool, appID, user); err != nil {
		if errors.Is(err, ErrForbidden) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	h.reg.Unregister(existing.Name)

	w.WriteHeader(http.StatusNoContent)
	h.audit(r.Context(), user.ID, user.Email, "app.delete", "app", appID, existing.Name, nil, r.RemoteAddr)
}

// errLoadSystemConfigFailed / errAppTableInternalFailed distinguish
// CreateAppTableForUser's internal (500-class) failure points, so the HTTP
// handler keeps returning the same distinct public message each point
// returned before the extraction. Both sides are wrapped with %w: a lock
// timeout underneath must stay visible to writeError and the MCP mapper,
// which turn it into 409 / "table is busy" instead of a 500.
var (
	errLoadSystemConfigFailed = errors.New("dashboard: load system config failed")
	errAppTableInternalFailed = errors.New("dashboard: app table internal failure")
)

// CreateAppTableForUser is the shared operation behind CreateAppTable — the
// exact validation/store/provisioner/audit path a MCP tool call
// (orbit_create_table) will call into identically (mcp-server spec,
// MCP-07/MCP-08/MCP-10). Extracted verbatim from the former CreateAppTable
// handler body; behavior is unchanged.
func (h *Handler) CreateAppTableForUser(ctx context.Context, user *DashboardUser, appID string, body TableRequestBody, ip string) (*AppTableRow, error) {
	app, role, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, err
	}
	if !role.CanWrite() {
		return nil, ErrForbidden
	}

	sysCfg, err := GetSystemConfig(ctx, h.pool)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errLoadSystemConfigFailed, err)
	}
	body.RLS = resolveTableRLS(body.RLS, sysCfg.RequireRLSDefault, app.EndUserAuthEnabled())

	table := AppTableRow{Name: body.Name, RLS: body.RLS, Columns: body.Columns, Indexes: body.Indexes}
	if err := validateTableInput(table, app.EndUserAuthEnabled(), app.Tables); err != nil {
		return nil, &ValidationError{msg: err.Error()}
	}
	if err := h.checkNewIndexNames(ctx, schemaNameForDB(app.Name), config.TableConfig{Name: table.Name, Columns: table.Columns}, nil, table.Indexes); err != nil {
		return nil, err
	}

	// Provision the physical table before persisting its metadata row — if
	// Apply fails, nothing should be left behind for the dashboard to think
	// exists (a metadata row with no matching physical table blocks retrying
	// with the same name and shows a table that errors on every operation).
	cfg := buildAppConfig(app)
	cfg.Tables = []config.TableConfig{{Name: table.Name, RLS: table.RLS, Columns: table.Columns, Indexes: table.Indexes}}
	if _, err := h.prov.Apply(ctx, &config.Config{Apps: []config.AppConfig{cfg}}); err != nil {
		// Returned raw: may be *provisioner.TypeChangeError, unwrapped by the
		// caller via errors.As the same way the pre-extraction handler did.
		return nil, err
	}

	row, err := InsertAppTable(ctx, h.pool, appID, table)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errAppTableInternalFailed, err)
	}

	updated, _, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errAppTableInternalFailed, err)
	}
	h.reg.Register(appRowToRegistryApp(updated))

	h.audit(ctx, user.ID, user.Email, "app.table.create", "app_table", row.ID, app.Name+"/"+row.Name, nil, ip)
	return &row, nil
}

// CreateAppTable handles POST /dashboard/api/apps/{id}/tables. Tables are
// created one at a time — the request only ever describes a single table,
// applied to the provisioner without touching the app's other tables.
func (h *Handler) CreateAppTable(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")

	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var body TableRequestBody
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	row, err := h.CreateAppTableForUser(r.Context(), user, appID, body, r.RemoteAddr)
	if err != nil {
		var valErr *ValidationError
		var typeErr *provisioner.TypeChangeError
		var colErr *provisioner.ColumnConstraintError
		var provValErr *provisioner.ValidationError
		var idxErr *provisioner.IndexConflictError
		switch {
		case errors.Is(err, ErrNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		case errors.Is(err, ErrForbidden):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		case errors.Is(err, errLoadSystemConfigFailed):
			h.writeError(w, r, http.StatusInternalServerError, "failed to load system config", err)
		case errors.As(err, &valErr):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": valErr.Error()})
		case errors.As(err, &provValErr):
			h.writeError(w, r, http.StatusBadRequest, provValErr.Error(), err)
		case errors.As(err, &idxErr):
			h.writeError(w, r, http.StatusConflict, idxErr.Error(), err)
		case errors.As(err, &typeErr):
			h.writeError(w, r, http.StatusBadRequest, typeErr.Error(), err)
		case errors.As(err, &colErr):
			h.writeError(w, r, http.StatusBadRequest, colErr.Error(), err)
		case errors.Is(err, errAppTableInternalFailed):
			h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		default:
			h.writeError(w, r, http.StatusInternalServerError, "provisioning failed — check server logs for details", err)
		}
		return
	}

	writeJSON(w, http.StatusCreated, row)
}

// UpdateAppTable handles PUT /dashboard/api/apps/{id}/tables/{tableId}. Table
// name is immutable once created; only rls/columns can change here.
func (h *Handler) UpdateAppTable(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	tableID := chi.URLParam(r, "tableId")
	app, role, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if !role.CanWrite() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	var existingTable *AppTableRow
	var otherTables []AppTableRow
	for _, t := range app.Tables {
		if t.ID == tableID {
			tCopy := t
			existingTable = &tCopy
		} else {
			otherTables = append(otherTables, t)
		}
	}
	if existingTable == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var body TableRequestBody
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	// Reject a References change on a column that already existed before
	// this request — Apply's addMissingColumns (called below) is
	// structurally add-only for columns and silently skips any column
	// that already exists, so accepting this here would validate and
	// persist a References change that never actually runs the DDL that
	// would create/drop the real Postgres constraint. A brand-new column
	// in this same request is unaffected: it has no "before" state to
	// compare against, so createTable/addMissingColumns still apply its
	// References inline exactly as before.
	existingCols := make(map[string]config.ColumnConfig, len(existingTable.Columns))
	for _, c := range existingTable.Columns {
		existingCols[c.Name] = c
	}
	for _, c := range body.Columns {
		old, existed := existingCols[c.Name]
		if !existed {
			continue
		}
		if !old.References.Equal(c.References) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "foreign-key changes on an existing column must go through the dedicated add/remove-foreign-key endpoint"})
			return
		}
		// Changing a column into or out of "enum" is a different mistake
		// than widening/narrowing one that is already enum on both sides:
		// there is no endpoint for it at all (config.ValidateTables treats
		// AllowedValues as declarable only at column creation — spec
		// column-enum-type CENUM-01), unlike widen/narrow which does have a
		// dedicated endpoint. Report each distinctly instead of pointing a
		// type-change request at an endpoint that will also reject it.
		if old.Type != c.Type && (old.Type == "enum" || c.Type == "enum") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "changing a column to or from the enum type is not supported; the type can only be set to enum when the column is created"})
			return
		}
		// Same reasoning as References above: an existing enum column's
		// CHECK constraint is never re-emitted by addMissingColumns, so
		// accepting an AllowedValues change here would persist a set the
		// database is not actually enforcing. Widening/narrowing has its own
		// endpoint, which runs the real constraint swap and the in-use
		// pre-check.
		if old.Type == "enum" && c.Type == "enum" && !sameStringSet(old.AllowedValues, c.AllowedValues) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "allowed-value changes on an existing enum column must go through the dedicated enum-values endpoint"})
			return
		}
	}

	// Same reasoning for an index that already exists: ensureIndexes uses
	// CREATE INDEX IF NOT EXISTS, which never rebuilds it, so accepting a
	// changed definition (columns, unique or the partial-index condition)
	// would persist metadata while Postgres keeps enforcing the old index.
	// There is no drop-index endpoint to point at, so the way to change one
	// is a new index under a different name.
	existingIdx := make(map[string]config.IndexConfig, len(existingTable.Indexes))
	for _, ix := range existingTable.Indexes {
		existingIdx[ix.Name] = ix
	}
	for _, ix := range body.Indexes {
		if old, existed := existingIdx[ix.Name]; existed && !old.SameDefinition(ix) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("the definition of existing index %q cannot be changed (columns, unique and where are applied only when the index is created); add a new index with a different name instead", ix.Name)})
			return
		}
	}

	table := AppTableRow{Name: existingTable.Name, RLS: body.RLS, Columns: body.Columns, Indexes: body.Indexes}
	if err := validateTableInput(table, app.EndUserAuthEnabled(), otherTables); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := h.checkNewIndexNames(r.Context(), schemaNameForDB(app.Name), config.TableConfig{Name: table.Name, Columns: table.Columns}, existingTable.Indexes, table.Indexes); err != nil {
		h.writeIndexNameError(w, r, err)
		return
	}

	// required/default/unique changes on columns that already existed:
	// Apply is add-only for existing columns and would otherwise persist
	// these as metadata the database never enforces (the asset-manager
	// assets.serial incident). Pre-checked read-only before any DDL in this
	// request, so a rejection leaves the table completely untouched.
	schemaName := schemaNameForDB(app.Name)
	constraintChanges := provisioner.DiffColumnConstraints(existingTable.Columns, body.Columns)
	if err := h.prov.CheckColumnConstraintChanges(r.Context(), schemaName, table.Name, constraintChanges); err != nil {
		h.writeProvisioningError(w, r, err)
		return
	}

	// Provision the physical change before persisting metadata — if Apply
	// fails, the stored columns/indexes must still match what's actually in
	// Postgres, not a shape the physical table was never migrated to.
	cfg := buildAppConfig(app)
	cfg.Tables = []config.TableConfig{{Name: table.Name, RLS: table.RLS, Columns: table.Columns, Indexes: table.Indexes}}
	if _, err := h.prov.Apply(r.Context(), &config.Config{Apps: []config.AppConfig{cfg}}); err != nil {
		h.writeProvisioningError(w, r, err)
		return
	}
	// After Apply, so a type change in the same request has already run
	// before a default for the new type is set.
	if _, err := h.prov.ApplyColumnConstraintChanges(r.Context(), schemaName, table.Name, constraintChanges); err != nil {
		h.writeProvisioningError(w, r, err)
		return
	}

	row, err := UpdateAppTable(r.Context(), h.pool, appID, tableID, schemaNameForDB(app.Name), body.RLS, body.Columns, body.Indexes)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	updated, _, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	h.reg.Register(appRowToRegistryApp(updated))

	writeJSON(w, http.StatusOK, row)
	h.audit(r.Context(), user.ID, user.Email, "app.table.update", "app_table", row.ID, app.Name+"/"+row.Name, nil, r.RemoteAddr)
}

// UpdateTableRLSModeForUser is the shared operation behind
// orbit_set_table_rls_mode (mcp-server spec, MCP-11) — narrower than
// UpdateAppTable's HTTP handler above, which this leaves untouched: that
// endpoint's request body always carries a full columns/indexes replace
// alongside rls, so there is no existing "RLS-only" REST code path to
// extract from. This is new, additive code addressing the table by name
// (matching how table-policy routes already do, via findAppTableByName)
// rather than by id, changing only rls while leaving the table's existing
// columns/indexes untouched, then applying/persisting/auditing through the
// same provisioner+store+audit calls UpdateAppTable's handler uses.
func (h *Handler) UpdateTableRLSModeForUser(ctx context.Context, user *DashboardUser, appID, tableName, rlsMode, ip string) (*AppTableRow, error) {
	app, role, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, err
	}
	if !role.CanWrite() {
		return nil, ErrForbidden
	}

	existingTable := findAppTableByName(app, tableName)
	if existingTable == nil {
		return nil, ErrNotFound
	}

	if !config.ValidRLS(rlsMode) {
		return nil, &ValidationError{msg: fmt.Sprintf(
			"table %s has an invalid rls value: %s (must be one of \"\", \"owner\", \"enabled\", \"policy\")",
			tableName, rlsMode,
		)}
	}
	if config.HasOwnerColumn(rlsMode) && !app.EndUserAuthEnabled() {
		return nil, &ValidationError{msg: fmt.Sprintf(
			"table %s uses restricted access (RLS), which requires an end-user login (email/password or a provider such as Google) to be enabled for this app",
			tableName,
		)}
	}

	// Provision the physical change before persisting metadata — same
	// ordering rationale as UpdateAppTable's handler: if Apply fails, the
	// stored rls must still match what's actually in Postgres.
	cfg := buildAppConfig(app)
	cfg.Tables = []config.TableConfig{{Name: existingTable.Name, RLS: rlsMode, Columns: existingTable.Columns, Indexes: existingTable.Indexes}}
	if _, err := h.prov.Apply(ctx, &config.Config{Apps: []config.AppConfig{cfg}}); err != nil {
		return nil, err
	}

	row, err := UpdateAppTable(ctx, h.pool, appID, existingTable.ID, schemaNameForDB(app.Name), rlsMode, existingTable.Columns, existingTable.Indexes)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("%w: %w", errAppTableInternalFailed, err)
	}

	updated, _, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errAppTableInternalFailed, err)
	}
	h.reg.Register(appRowToRegistryApp(updated))

	h.audit(ctx, user.ID, user.Email, "app.table.update", "app_table", row.ID, app.Name+"/"+row.Name, nil, ip)
	return &row, nil
}

// UpdateAppForUser is the shared operation behind orbit_update_app
// (ai-edit-chat spec, AIEC-12/AIEC-13) — toggles email/password auth
// (auth_email_enabled) on an existing app, following the same store-call +
// registry-refresh + audit shape as UpdateTableRLSModeForUser/
// AddTableColumnForUser.
//
// SPEC_DEVIATION: design.md's signature lists both an `origin` and an `ip`
// parameter; every sibling *ForUser function in this file (
// AddTableColumnForUser, AddTableIndexForUser, UpdateTableRLSModeForUser)
// instead takes exactly one trailing string, overloaded to carry either a
// real IP (REST callers) or a fixed origin marker like "ai_chat"/"mcp"
// (chat/MCP callers) — see CreateAppTableForUser's REST call (real
// r.RemoteAddr) vs. tools.go's orbit_add_table_column call ("mcp"). Reason:
// matching that single-param convention keeps this handler identical in
// shape to its siblings instead of introducing a two-param calling
// convention only this one function uses; the value passed still becomes
// the audit log's `ip` column exactly as design.md intends.
//
// RBAC: CanManage() — matching UpdateApp's REST handler, which requires
// CanManage() for this same auth_email_enabled field (see its comment:
// "App config ... is management-level — only admin can change it. Editor
// has CanWrite but not CanManage"). Toggling an app's own auth off/on is a
// security-tier change (it can disable every end-user login on the app),
// not a routine content edit like adding a column, so it does not follow
// AIEC-05's usual CanWrite() tier for edit-chat mutations. Checked
// explicitly here because the store-level UpdateApp only enforces
// CanWrite(), which the REST handler compensates for with its own
// pre-check — MCP/chat callers went through UpdateApp alone and were
// missing that compensation, letting an editor bypass the REST tier.
func (h *Handler) UpdateAppForUser(ctx context.Context, user *DashboardUser, appID string, authEmailEnabled bool, ip string) (*AppRow, error) {
	_, role, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, err
	}
	if !role.CanManage() {
		return nil, ErrForbidden
	}

	app, err := UpdateApp(ctx, h.pool, appID, user, authEmailEnabled)
	if err != nil {
		return nil, err
	}

	if app.AuthEmailEnabled || anyProviderEnabled(app.AuthProviders) {
		if err := h.prov.EnsureAuthTables(ctx, schemaNameForDB(app.Name)); err != nil {
			return nil, err
		}
	}

	h.reg.Register(appRowToRegistryApp(app))

	app.RedactSecrets()
	h.audit(ctx, user.ID, user.Email, "app.update", "app", app.ID, app.Name, nil, ip)
	return app, nil
}

// ErrColumnAlreadyExists is returned by AddTableColumnForUser when the
// requested column name already exists on the table — an "add" operation
// must never silently turn into a "replace", so this is rejected rather
// than merged/overwritten.
var ErrColumnAlreadyExists = errors.New("dashboard: column already exists")

// AddTableColumnForUser adds exactly one new column to an existing table by
// merging it server-side into the table's current stored Columns before
// validating/applying/persisting the whole merged set — mirroring
// UpdateTableRLSModeForUser's fetch-then-mutate-one-field-then-persist
// pattern. This exists because UpdateAppTable's full-replace endpoint is
// unsafe for an agent to resend a partial columns array against (silently
// orphans any column it omits, since validateTableInput/config.ValidateTables
// has no incremental single-column entry point and apps_store.UpdateAppTable
// always overwrites the whole columns array) — see
// .specs/features/mcp-safe-mutation-tools/design.md.
func (h *Handler) AddTableColumnForUser(ctx context.Context, user *DashboardUser, appID, tableName string, col config.ColumnConfig, ip string) (*AppTableRow, error) {
	app, role, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, err
	}
	if !role.CanWrite() {
		return nil, ErrForbidden
	}

	existingTable := findAppTableByName(app, tableName)
	if existingTable == nil {
		return nil, ErrNotFound
	}

	for _, c := range existingTable.Columns {
		if c.Name == col.Name {
			return nil, ErrColumnAlreadyExists
		}
	}

	// A brand-new column has nothing to rename from — force-clear it so a
	// caller can't smuggle a rename of an existing column through this
	// additive-only endpoint.
	col.RenameFrom = ""

	mergedColumns := make([]config.ColumnConfig, 0, len(existingTable.Columns)+1)
	mergedColumns = append(mergedColumns, existingTable.Columns...)
	mergedColumns = append(mergedColumns, col)

	otherTables := make([]AppTableRow, 0, len(app.Tables))
	for _, t := range app.Tables {
		if t.ID != existingTable.ID {
			otherTables = append(otherTables, t)
		}
	}

	table := AppTableRow{Name: existingTable.Name, RLS: existingTable.RLS, Columns: mergedColumns, Indexes: existingTable.Indexes}
	if err := validateTableInput(table, app.EndUserAuthEnabled(), otherTables); err != nil {
		return nil, &ValidationError{msg: err.Error()}
	}

	cfg := buildAppConfig(app)
	cfg.Tables = []config.TableConfig{{Name: table.Name, RLS: table.RLS, Columns: table.Columns, Indexes: table.Indexes}}
	if _, err := h.prov.Apply(ctx, &config.Config{Apps: []config.AppConfig{cfg}}); err != nil {
		return nil, err
	}

	row, err := UpdateAppTable(ctx, h.pool, appID, existingTable.ID, schemaNameForDB(app.Name), existingTable.RLS, mergedColumns, existingTable.Indexes)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("%w: %w", errAppTableInternalFailed, err)
	}

	updated, _, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errAppTableInternalFailed, err)
	}
	h.reg.Register(appRowToRegistryApp(updated))

	h.audit(ctx, user.ID, user.Email, "app.table_column.create", "app_table", row.ID, app.Name+"/"+row.Name+"/"+col.Name, nil, ip)
	return &row, nil
}

// checkNewIndexNames validates the index names of a write that are not in the
// table's stored metadata yet. Such a name must be a plain identifier
// (lowercase letters, digits, underscore: the same rule as tables and
// columns, and the one the UI enforces), and must not collide with an index
// that still exists in the app's schema with another definition: removing an
// index from the metadata never drops it, and CREATE INDEX IF NOT EXISTS would
// then keep the old definition while the metadata claims the new one. An
// orphan that is exactly what would be built is adopted. Names already stored
// are left alone, so tables created before this check keep working.
func (h *Handler) checkNewIndexNames(ctx context.Context, schemaName string, table config.TableConfig, stored, incoming []config.IndexConfig) error {
	known := make(map[string]bool, len(stored))
	for _, ix := range stored {
		known[ix.Name] = true
	}
	for _, ix := range incoming {
		if known[ix.Name] {
			continue
		}
		if !identRe.MatchString(ix.Name) {
			return &ValidationError{msg: "index name must be lowercase letters, digits, or underscores (max 63), starting with a letter"}
		}
		if err := h.prov.CheckNewIndex(ctx, schemaName, table, ix); err != nil {
			return err
		}
	}
	return nil
}

// writeIndexNameError answers a failed checkNewIndexNames from a handler that
// writes its own responses.
func (h *Handler) writeIndexNameError(w http.ResponseWriter, r *http.Request, err error) {
	var valErr *ValidationError
	var conflict *provisioner.IndexConflictError
	switch {
	case errors.As(err, &valErr):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": valErr.Error()})
	case errors.As(err, &conflict):
		h.writeError(w, r, http.StatusConflict, conflict.Error(), err)
	default:
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
	}
}

// ErrIndexAlreadyExists is returned by AddTableIndexForUser when the
// requested index name already exists on the table.
var ErrIndexAlreadyExists = errors.New("dashboard: index already exists")

// AddTableIndexForUser adds exactly one new index to an existing table,
// mirroring AddTableColumnForUser's merge-then-validate-then-apply-then-
// persist shape for Indexes instead of Columns. Uses the current blocking
// CREATE INDEX IF NOT EXISTS (not CONCURRENTLY) — see
// .specs/features/mcp-safe-mutation-tools/design.md's Tech Decisions for why
// CONCURRENTLY was deferred (missing INVALID-index cleanup logic, not a
// transactional blocker).
func (h *Handler) AddTableIndexForUser(ctx context.Context, user *DashboardUser, appID, tableName string, idx config.IndexConfig, ip string) (*AppTableRow, error) {
	app, role, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, err
	}
	if !role.CanWrite() {
		return nil, ErrForbidden
	}

	existingTable := findAppTableByName(app, tableName)
	if existingTable == nil {
		return nil, ErrNotFound
	}

	for _, existing := range existingTable.Indexes {
		if existing.Name == idx.Name {
			return nil, ErrIndexAlreadyExists
		}
	}

	mergedIndexes := make([]config.IndexConfig, 0, len(existingTable.Indexes)+1)
	mergedIndexes = append(mergedIndexes, existingTable.Indexes...)
	mergedIndexes = append(mergedIndexes, idx)

	otherTables := make([]AppTableRow, 0, len(app.Tables))
	for _, t := range app.Tables {
		if t.ID != existingTable.ID {
			otherTables = append(otherTables, t)
		}
	}

	table := AppTableRow{Name: existingTable.Name, RLS: existingTable.RLS, Columns: existingTable.Columns, Indexes: mergedIndexes}
	if err := validateTableInput(table, app.EndUserAuthEnabled(), otherTables); err != nil {
		return nil, &ValidationError{msg: err.Error()}
	}
	if err := h.checkNewIndexNames(ctx, schemaNameForDB(app.Name), config.TableConfig{Name: table.Name, Columns: table.Columns}, existingTable.Indexes, []config.IndexConfig{idx}); err != nil {
		return nil, err
	}

	cfg := buildAppConfig(app)
	cfg.Tables = []config.TableConfig{{Name: table.Name, RLS: table.RLS, Columns: table.Columns, Indexes: table.Indexes}}
	if _, err := h.prov.Apply(ctx, &config.Config{Apps: []config.AppConfig{cfg}}); err != nil {
		return nil, err
	}

	row, err := UpdateAppTable(ctx, h.pool, appID, existingTable.ID, schemaNameForDB(app.Name), existingTable.RLS, existingTable.Columns, mergedIndexes)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("%w: %w", errAppTableInternalFailed, err)
	}

	updated, _, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errAppTableInternalFailed, err)
	}
	h.reg.Register(appRowToRegistryApp(updated))

	h.audit(ctx, user.ID, user.Email, "app.table_index.create", "app_table", row.ID, app.Name+"/"+row.Name+"/"+idx.Name, nil, ip)
	return &row, nil
}

// ErrColumnAlreadyHasReference is returned by AddColumnForeignKeyForUser
// when the target column already has a References value set — an explicit
// two-step (remove, then add) is required rather than an implicit
// drop-and-recreate bundled into one call.
var ErrColumnAlreadyHasReference = errors.New("dashboard: column already has a foreign key")

// AddColumnForeignKeyForUser is the shared operation behind
// orbit_add_column_foreign_key and the chat's propose_add_foreign_key
// confirm step — adds a foreign key to a column that already exists,
// mirroring AddTableColumnForUser's fetch → mutate-one-field → validate →
// apply(DDL) → persist → refresh registry → audit shape. Unlike
// AddTableColumnForUser, the DDL step cannot go through h.prov.Apply: that
// reconciliation path's addMissingColumns is structurally add-only for
// columns and silently skips any column that already exists (see
// design.md's Risks & Concerns) — so this calls the two narrow,
// purpose-built provisioner functions directly instead.
func (h *Handler) AddColumnForeignKeyForUser(ctx context.Context, user *DashboardUser, appID, tableName, columnName string, ref config.ReferenceConfig, ip string) (*AppTableRow, error) {
	app, role, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, err
	}
	if !role.CanWrite() {
		return nil, ErrForbidden
	}

	existingTable := findAppTableByName(app, tableName)
	if existingTable == nil {
		return nil, ErrNotFound
	}

	colIndex := -1
	for i, c := range existingTable.Columns {
		if c.Name == columnName {
			colIndex = i
			break
		}
	}
	if colIndex == -1 {
		return nil, ErrNotFound
	}
	if existingTable.Columns[colIndex].References != nil {
		return nil, ErrColumnAlreadyHasReference
	}

	mergedColumns := make([]config.ColumnConfig, len(existingTable.Columns))
	copy(mergedColumns, existingTable.Columns)
	refCopy := ref
	mergedColumns[colIndex].References = &refCopy

	otherTables := make([]AppTableRow, 0, len(app.Tables))
	for _, t := range app.Tables {
		if t.ID != existingTable.ID {
			otherTables = append(otherTables, t)
		}
	}

	table := AppTableRow{Name: existingTable.Name, RLS: existingTable.RLS, Columns: mergedColumns, Indexes: existingTable.Indexes}
	if err := validateTableInput(table, app.EndUserAuthEnabled(), otherTables); err != nil {
		return nil, &ValidationError{msg: err.Error()}
	}

	schemaName := schemaNameForDB(app.Name)
	if err := h.prov.CheckForeignKeyColumnTypesMatch(ctx, schemaName, tableName, columnName, ref.Table, ref.Column); err != nil {
		return nil, &ValidationError{msg: err.Error()}
	}
	if err := h.prov.AddColumnForeignKey(ctx, schemaName, tableName, columnName, ref); err != nil {
		return nil, err
	}

	row, err := UpdateAppTable(ctx, h.pool, appID, existingTable.ID, schemaName, existingTable.RLS, mergedColumns, existingTable.Indexes)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("%w: %w", errAppTableInternalFailed, err)
	}

	updated, _, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errAppTableInternalFailed, err)
	}
	h.reg.Register(appRowToRegistryApp(updated))

	h.audit(ctx, user.ID, user.Email, "app.table_column.add_foreign_key", "app_table", row.ID, app.Name+"/"+row.Name+"/"+columnName, nil, ip)
	return &row, nil
}

// ErrColumnHasNoReference is returned by RemoveColumnForeignKeyForUser when
// the target column has no References value set.
var ErrColumnHasNoReference = errors.New("dashboard: column has no foreign key")

// RemoveColumnForeignKeyForUser is the shared operation behind
// orbit_remove_column_foreign_key and the chat's propose_remove_foreign_key
// confirm step — removes a foreign key from a column without touching the
// column itself, mirroring AddColumnForeignKeyForUser's skeleton minus the
// pre-DDL validation step (nothing to validate when removing). Handles the
// stale-schema self-healing edge case: if DropColumnForeignKey reports
// found=false (no constraint currently exists in Postgres), the stored
// References is still cleared, converging the stored schema with reality
// instead of erroring.
func (h *Handler) RemoveColumnForeignKeyForUser(ctx context.Context, user *DashboardUser, appID, tableName, columnName, ip string) (*AppTableRow, error) {
	app, role, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, err
	}
	if !role.CanWrite() {
		return nil, ErrForbidden
	}

	existingTable := findAppTableByName(app, tableName)
	if existingTable == nil {
		return nil, ErrNotFound
	}

	colIndex := -1
	for i, c := range existingTable.Columns {
		if c.Name == columnName {
			colIndex = i
			break
		}
	}
	if colIndex == -1 {
		return nil, ErrNotFound
	}
	if existingTable.Columns[colIndex].References == nil {
		return nil, ErrColumnHasNoReference
	}

	schemaName := schemaNameForDB(app.Name)
	if _, err := h.prov.DropColumnForeignKey(ctx, schemaName, tableName, columnName); err != nil {
		return nil, err
	}

	mergedColumns := make([]config.ColumnConfig, len(existingTable.Columns))
	copy(mergedColumns, existingTable.Columns)
	mergedColumns[colIndex].References = nil

	row, err := UpdateAppTable(ctx, h.pool, appID, existingTable.ID, schemaName, existingTable.RLS, mergedColumns, existingTable.Indexes)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("%w: %w", errAppTableInternalFailed, err)
	}

	updated, _, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errAppTableInternalFailed, err)
	}
	h.reg.Register(appRowToRegistryApp(updated))

	h.audit(ctx, user.ID, user.Email, "app.table_column.remove_foreign_key", "app_table", row.ID, app.Name+"/"+row.Name+"/"+columnName, nil, ip)
	return &row, nil
}

// ErrColumnIsNotEnum is returned by UpdateColumnEnumValuesForUser when the
// target column exists but is not an enum column — allowed values are only
// meaningful for type "enum", and this feature deliberately does not convert
// a column to or from enum.
var ErrColumnIsNotEnum = errors.New("dashboard: column is not an enum column")

// UpdateColumnEnumValuesForUser is the shared operation behind
// orbit_update_column_enum_values and PATCH
// /dashboard/api/apps/{id}/tables/{tableId}/columns/{columnName}/enum-values
// — widens or narrows an existing enum column's allowed values. It exists as
// its own operation for the same structural reason the foreign-key add/remove
// pair does: h.prov.Apply's addMissingColumns is add-only for columns and
// silently skips any column that already exists, so an existing column's
// CHECK constraint is never re-emitted through that path.
//
// A narrowing that would orphan rows is rejected by the provisioner with a
// *provisioner.EnumValueInUseError before any DDL runs, and nothing is
// persisted.
func (h *Handler) UpdateColumnEnumValuesForUser(ctx context.Context, user *DashboardUser, appID, tableName, columnName string, newValues []string, ip string) (*AppTableRow, error) {
	app, role, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, err
	}
	if !role.CanWrite() {
		return nil, ErrForbidden
	}

	existingTable := findAppTableByName(app, tableName)
	if existingTable == nil {
		return nil, ErrNotFound
	}

	colIndex := -1
	for i, c := range existingTable.Columns {
		if c.Name == columnName {
			colIndex = i
			break
		}
	}
	if colIndex == -1 {
		return nil, ErrNotFound
	}

	column := existingTable.Columns[colIndex]
	if column.Type != "enum" {
		return nil, ErrColumnIsNotEnum
	}

	if err := config.ValidateEnumValues(newValues); err != nil {
		return nil, &ValidationError{msg: err.Error()}
	}
	// A narrowing that drops the column's own default is as broken as
	// declaring one outside the set at creation time (config.validateDefault's
	// enum case) — just discovered later.
	if column.Default != "" && !slices.Contains(newValues, column.Default) {
		return nil, &ValidationError{msg: fmt.Sprintf("column %q has default %q, which is not one of the new allowed values", columnName, column.Default)}
	}

	schemaName := schemaNameForDB(app.Name)
	if err := h.prov.ReplaceColumnEnumValues(ctx, schemaName, tableName, columnName, column.AllowedValues, newValues); err != nil {
		return nil, err
	}

	mergedColumns := make([]config.ColumnConfig, len(existingTable.Columns))
	copy(mergedColumns, existingTable.Columns)
	mergedColumns[colIndex].AllowedValues = newValues

	row, err := UpdateAppTable(ctx, h.pool, appID, existingTable.ID, schemaName, existingTable.RLS, mergedColumns, existingTable.Indexes)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("%w: %w", errAppTableInternalFailed, err)
	}

	updated, _, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errAppTableInternalFailed, err)
	}
	h.reg.Register(appRowToRegistryApp(updated))

	h.audit(ctx, user.ID, user.Email, "app.table.column.enum_values.update", "app_table", row.ID, app.Name+"/"+row.Name+"/"+columnName, nil, ip)
	return &row, nil
}

// UpdateColumnEnumValues handles PATCH
// /dashboard/api/apps/{id}/tables/{tableId}/columns/{columnName}/enum-values.
// The table is addressed by id (consistent with the other /tables/{tableId}
// routes) and resolved to its name before delegating.
func (h *Handler) UpdateColumnEnumValues(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	tableID := chi.URLParam(r, "tableId")
	columnName := chi.URLParam(r, "columnName")

	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var body struct {
		AllowedValues []string `json:"allowed_values"`
	}
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	// A lightweight name lookup, not a full GetApp: the real authorization
	// check (role.CanWrite()) already happens inside
	// UpdateColumnEnumValuesForUser's own GetApp call right below — this one
	// only needs to translate the URL's tableId into the name that shared
	// function (also called from MCP, which already has the name) takes.
	tableName, err := GetAppTableName(r.Context(), h.pool, appID, tableID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	row, err := h.UpdateColumnEnumValuesForUser(r.Context(), user, appID, tableName, columnName, body.AllowedValues, r.RemoteAddr)
	if err != nil {
		var valErr *ValidationError
		var inUseErr *provisioner.EnumValueInUseError
		switch {
		case errors.Is(err, ErrNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		case errors.Is(err, ErrForbidden):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		case errors.Is(err, ErrColumnIsNotEnum):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "column is not an enum column"})
		case errors.As(err, &valErr):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": valErr.Error()})
		case errors.As(err, &inUseErr):
			h.writeError(w, r, http.StatusBadRequest, inUseErr.Error(), err)
		case errors.Is(err, errAppTableInternalFailed):
			h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		default:
			h.writeError(w, r, http.StatusInternalServerError, "provisioning failed — check server logs for details", err)
		}
		return
	}

	writeJSON(w, http.StatusOK, row)
}

// DeleteAppTable handles DELETE /dashboard/api/apps/{id}/tables/{tableId}.
// Removes the metadata row and drops the physical table — unlike the old
// bulk UpdateApp flow, a removed table is never left behind in the database.
func (h *Handler) DeleteAppTable(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	tableID := chi.URLParam(r, "tableId")
	app, role, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if !role.CanWrite() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	tableName, err := GetAppTableName(r.Context(), h.pool, appID, tableID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	// The DROP and the metadata delete commit together: a DROP that times
	// out on a busy table (409) leaves the table listed, so a retry works.
	err = h.prov.DropTableWith(r.Context(), schemaNameForDB(app.Name), tableName, func(q db.Querier) error {
		deleted, err := DeleteAppTable(r.Context(), q, appID, tableID)
		if err != nil {
			return err
		}
		if deleted != tableName {
			// Renamed between the lookup and the DROP: roll back.
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	updated, _, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	h.reg.Register(appRowToRegistryApp(updated))

	writeJSON(w, http.StatusOK, map[string]string{"message": "table deleted"})
	h.audit(r.Context(), user.ID, user.Email, "app.table.delete", "app_table", tableID, app.Name+"/"+tableName, nil, r.RemoteAddr)
}

// findAppTableByName looks up a table by name in an already-loaded AppRow.
// Table policy routes address the table by name (not tableId, per spec's
// API shape), so every policy handler resolves the real column list this way
// before it can call into policy.Builder via CreateTablePolicy.
func findAppTableByName(app *AppRow, tableName string) *AppTableRow {
	for i := range app.Tables {
		if app.Tables[i].Name == tableName {
			return &app.Tables[i]
		}
	}
	return nil
}

// ListTablePolicies handles GET /dashboard/api/apps/{id}/tables/{table}/policies.
// Gated the same as create/delete (CanManage — admin/superadmin only), per
// spec: policy definitions are part of an app's access-control surface, not
// general read-only data any member can see.
func (h *Handler) ListTablePolicies(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	tableName := chi.URLParam(r, "table")
	policies, err := ListTablePoliciesForUser(r.Context(), h.pool, user, appID, tableName)
	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		case errors.Is(err, ErrForbidden):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		case errors.Is(err, ErrTableNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
		default:
			h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, policies)
}

// ErrTableNotFound is returned by CreateTablePolicyForUser when tableName
// does not resolve to a table on the app — distinct from ErrNotFound (which
// covers "app not found/no access") so the caller can tell the two 404s
// apart, matching the two distinct messages CreateTablePolicy's handler
// returned before extraction ("not found" vs. "table not found").
var ErrTableNotFound = errors.New("dashboard: table not found")

// CreateTablePolicyForUser is the shared operation behind CreateTablePolicy
// — the exact authorization/store/audit path a MCP tool call
// (orbit_create_policy_from_template, mcp-server spec MCP-13/MCP-14/MCP-10)
// will call into identically. Extracted verbatim from the former
// CreateTablePolicy handler body; behavior is unchanged.
func (h *Handler) CreateTablePolicyForUser(ctx context.Context, user *DashboardUser, appID, tableName string, def PolicyDef, ip string) (*TablePolicyRow, error) {
	app, role, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return nil, err
	}
	if !role.CanManage() {
		return nil, ErrForbidden
	}
	table := findAppTableByName(app, tableName)
	if table == nil {
		return nil, ErrTableNotFound
	}

	schemaName := schemaNameForDB(app.Name)
	row, err := CreateTablePolicy(ctx, h.pool, appID, schemaName, tableName, table.Columns, def, user.ID)
	if err != nil {
		// Returned raw: may be *provisioner.ValidationError or
		// ErrPolicyAlreadyExists, unwrapped/matched by the caller the same
		// way the pre-extraction handler did.
		return nil, err
	}

	h.audit(ctx, user.ID, user.Email, "app.table_policy.create", "table_policy", row.ID, app.Name+"/"+tableName+"/"+row.PgPolicyName, nil, ip)
	return &row, nil
}

// CreateTablePolicy handles POST /dashboard/api/apps/{id}/tables/{table}/policies.
func (h *Handler) CreateTablePolicy(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	tableName := chi.URLParam(r, "table")

	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var body PolicyDef
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	row, err := h.CreateTablePolicyForUser(r.Context(), user, appID, tableName, body, r.RemoteAddr)
	if err != nil {
		var valErr *provisioner.ValidationError
		switch {
		case errors.Is(err, ErrNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		case errors.Is(err, ErrForbidden):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		case errors.Is(err, ErrTableNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
		case errors.As(err, &valErr):
			// Safe to expose: describes which clause/field failed, never
			// internal detail (AGENTS.md §4 — provisioner.ValidationError is
			// the explicit exception to "never leak err.Error() on 500s",
			// same pattern as provisioner.TypeChangeError).
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": valErr.Error()})
		case errors.Is(err, ErrPolicyAlreadyExists):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "a policy with this name already exists on this table"})
		default:
			h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		}
		return
	}

	writeJSON(w, http.StatusCreated, row)
}

// UpdateTablePolicy handles PUT /dashboard/api/apps/{id}/tables/{table}/policies/{policyId}.
func (h *Handler) UpdateTablePolicy(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	tableName := chi.URLParam(r, "table")
	policyID := chi.URLParam(r, "policyId")
	app, role, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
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
	table := findAppTableByName(app, tableName)
	if table == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	var body PolicyDef
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	schemaName := schemaNameForDB(app.Name)
	row, err := UpdateTablePolicy(r.Context(), h.pool, appID, schemaName, tableName, policyID, table.Columns, body, user.ID)
	if err != nil {
		var valErr *provisioner.ValidationError
		switch {
		case errors.As(err, &valErr):
			// Safe to expose: same exception as CreateTablePolicy above
			// (AGENTS.md §4 — provisioner.ValidationError never leaks
			// internal detail, only which clause/field failed).
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": valErr.Error()})
		case errors.Is(err, ErrPolicyNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "policy not found"})
		case errors.Is(err, ErrPolicyConflict):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "a policy with this name already exists on this table"})
		default:
			h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		}
		return
	}

	writeJSON(w, http.StatusOK, row)
	h.audit(r.Context(), user.ID, user.Email, "app.table_policy.update", "table_policy", row.ID, app.Name+"/"+tableName+"/"+row.PgPolicyName, nil, r.RemoteAddr)
}

// DeleteTablePolicy handles DELETE /dashboard/api/apps/{id}/tables/{table}/policies/{policyId}.
func (h *Handler) DeleteTablePolicy(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	tableName := chi.URLParam(r, "table")
	policyID := chi.URLParam(r, "policyId")
	app, role, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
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
	if findAppTableByName(app, tableName) == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
		return
	}

	schemaName := schemaNameForDB(app.Name)
	if err := DeleteTablePolicy(r.Context(), h.pool, appID, schemaName, policyID); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "policy not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"message": "policy deleted"})
	h.audit(r.Context(), user.ID, user.Email, "app.table_policy.delete", "table_policy", policyID, app.Name+"/"+tableName, nil, r.RemoteAddr)
}

// buildAppConfig converts an AppRow into a config.AppConfig for the provisioner.
func buildAppConfig(app *AppRow) config.AppConfig {
	tables := make([]config.TableConfig, 0, len(app.Tables))
	for _, t := range app.Tables {
		tables = append(tables, config.TableConfig{
			Name:    t.Name,
			RLS:     t.RLS,
			Columns: t.Columns,
		})
	}
	ac := config.AppConfig{
		Name: app.Name,
		Auth: config.AuthConfig{
			JWTSecret: app.JWTSecret,
			Providers: config.AuthProviders{Email: app.AuthEmailEnabled},
		},
		Tables: tables,
	}
	if app.StorageConfig != nil {
		ac.Storage = &config.StorageConfig{
			Bucket:          app.StorageConfig.Bucket,
			Region:          app.StorageConfig.Region,
			Endpoint:        app.StorageConfig.Endpoint,
			AccessKeyID:     app.StorageConfig.AccessKeyID,
			SecretAccessKey: app.StorageConfig.SecretAccessKey,
		}
	}
	if app.RateLimit != nil {
		ac.RateLimit = &config.RateLimitConfig{
			Enabled:           app.RateLimit.Enabled,
			RequestsPerMinute: app.RateLimit.RequestsPerMinute,
		}
	}
	return ac
}

// appRowToRegistryApp converts an AppRow into a *registry.App.
func appRowToRegistryApp(app *AppRow) *registry.App {
	tables := make(map[string]*registry.Table, len(app.Tables))
	for _, t := range app.Tables {
		cols := make([]registry.Column, 0, len(t.Columns))
		for _, c := range t.Columns {
			cols = append(cols, registry.Column{
				Name:          c.Name,
				Type:          c.Type,
				Required:      c.Required,
				Default:       c.Default,
				Unique:        c.Unique,
				AllowedValues: c.AllowedValues,
			})
		}
		tables[t.Name] = &registry.Table{
			Name:    t.Name,
			RLS:     t.RLS,
			Columns: cols,
		}
	}

	var authProviders map[string]any
	if len(app.AuthProviders) > 0 {
		json.Unmarshal(app.AuthProviders, &authProviders)
	}

	var sc *config.StorageConfig
	if app.StorageConfig != nil {
		sc = &config.StorageConfig{
			Bucket:          app.StorageConfig.Bucket,
			Region:          app.StorageConfig.Region,
			Endpoint:        app.StorageConfig.Endpoint,
			AccessKeyID:     app.StorageConfig.AccessKeyID,
			SecretAccessKey: app.StorageConfig.SecretAccessKey,
		}
	}

	var rl *config.RateLimitConfig
	if app.RateLimit != nil {
		rl = &config.RateLimitConfig{
			Enabled:           app.RateLimit.Enabled,
			RequestsPerMinute: app.RateLimit.RequestsPerMinute,
		}
	}

	return &registry.App{
		Config:        buildAppConfig(app),
		SchemaName:    schemaNameForDB(app.Name),
		Tables:        tables,
		AuthProviders: authProviders,
		StorageConfig: sc,
		RateLimit:     rl,
	}
}

// If the request has only bucket_name and global S3 is configured, merge the
// global endpoint/region/keys into the app's storage config. The app's bucket
// name becomes a folder prefix within the global bucket.
func resolveAppStorage(ctx context.Context, pool *db.Pool, input *storage.StorageConfig) (*storage.StorageConfig, error) {
	if input == nil || input.Bucket == "" {
		return input, nil
	}

	// If all fields are provided, use as-is
	if input.Endpoint != "" && input.AccessKeyID != "" {
		return input, nil
	}

	// Try to merge with global S3 config
	cfg, err := GetSystemConfig(ctx, pool)
	if err != nil || cfg.StorageConfig == nil {
		return input, nil
	}
	global := cfg.StorageConfig
	if global.Bucket == "" || global.Region == "" || global.Endpoint == "" {
		return input, nil
	}

	appFolder := input.Bucket
	merged := &storage.StorageConfig{
		Bucket:          global.Bucket,
		Region:          global.Region,
		Endpoint:        global.Endpoint,
		AccessKeyID:     global.AccessKeyID,
		SecretAccessKey: global.SecretAccessKey,
		Folder:          appFolder,
	}

	return merged, nil
}

// Hyphens are not valid in PostgreSQL identifiers, so convert them to underscores.
func schemaNameForDB(appName string) string {
	return strings.ReplaceAll(appName, "-", "_")
}

func (h *Handler) audit(ctx context.Context, userID, userEmail, action, resourceType, resourceID, resourceName string, metadata json.RawMessage, ip string) {
	if err := InsertAuditLog(ctx, h.pool, userID, userEmail, action, resourceType, resourceID, resourceName, metadata, ip); err != nil {
	}
}

// CompleteGoogleSetup handles setting a password for a Google-provisioned
// account that doesn't have one yet, completing its dashboard login setup.
func (h *Handler) CompleteGoogleSetup(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	fullUser, err := GetUserByEmail(r.Context(), h.pool, user.Email)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	if fullUser.PasswordHash != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "account already has a password"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var body struct {
		Name            string `json:"name"`
		Password        string `json:"password"`
		ConfirmPassword string `json:"confirm_password"`
	}
	if !h.decodeJSONBody(w, r, &body) {
		return
	}

	if body.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	if body.Password == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "password is required"})
		return
	}
	if len(body.Password) < 8 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "password must be at least 8 characters"})
		return
	}
	if body.Password != body.ConfirmPassword {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "passwords do not match"})
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	if err := UpdateUserName(r.Context(), h.pool, fullUser.ID, body.Name); err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if err := UpdatePassword(r.Context(), h.pool, fullUser.ID, string(hash)); err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Handler) SetLanguage(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 128)
	var body struct {
		Language string `json:"language"`
	}
	if !h.decodeJSONBody(w, r, &body) {
		return
	}
	if body.Language != "pt-BR" && body.Language != "en" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "language must be 'pt-BR' or 'en'"})
		return
	}

	if err := SetUserLanguage(r.Context(), h.pool, user.ID, body.Language); err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"language": body.Language})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck
}

// writeError logs the real err (with request context) at Error level, then
// sends only publicMsg to the client so internals never leak over the wire.
//
// A DDL lock timeout that would otherwise surface as a 500 becomes a 409
// with provisioner.ErrDDLLockTimeout's message (nothing was changed, the
// caller can retry) — handled here, not per handler, so every path that
// runs DDL gets it. The lock holders are logged for the operator.
func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, status int, publicMsg string, err error) {
	if status >= http.StatusInternalServerError && (errors.Is(err, provisioner.ErrDDLLockTimeout) || db.IsLockTimeout(err)) {
		var lockErr *provisioner.DDLLockTimeoutError
		if errors.As(err, &lockErr) {
			h.logDDLLockHolders(r.Context(), lockErr.Schema, lockErr.Err)
		}
		h.logger.Warn("dashboard request hit a DDL lock timeout",
			zap.String("method", r.Method),
			zap.String("path", RedactPreviewTokenPath(r.URL.Path)),
			zap.Error(err),
		)
		writeJSON(w, http.StatusConflict, map[string]string{"error": provisioner.ErrDDLLockTimeout.Error()})
		return
	}
	h.logger.Error("dashboard request failed",
		zap.String("method", r.Method),
		zap.String("path", RedactPreviewTokenPath(r.URL.Path)),
		zap.Int("status", status),
		zap.Error(err),
	)
	writeJSON(w, status, map[string]string{"error": publicMsg})
}

// writeProvisioningError answers a failed schema change: the provisioner's
// typed errors (*TypeChangeError, *ColumnConstraintError) are caused by the
// request meeting the existing data and are safe to expose as a 400;
// anything else is logged and answered with a fixed generic 500.
func (h *Handler) writeProvisioningError(w http.ResponseWriter, r *http.Request, err error) {
	var typeErr *provisioner.TypeChangeError
	var colErr *provisioner.ColumnConstraintError
	var valErr *provisioner.ValidationError
	var idxErr *provisioner.IndexConflictError
	switch {
	case errors.As(err, &typeErr):
		h.writeError(w, r, http.StatusBadRequest, typeErr.Error(), err)
	case errors.As(err, &colErr):
		h.writeError(w, r, http.StatusBadRequest, colErr.Error(), err)
	case errors.As(err, &valErr):
		h.writeError(w, r, http.StatusBadRequest, valErr.Error(), err)
	case errors.As(err, &idxErr):
		h.writeError(w, r, http.StatusConflict, idxErr.Error(), err)
	default:
		h.writeError(w, r, http.StatusInternalServerError, "provisioning failed — check server logs for details", err)
	}
}

// decodeJSONBody decodes r.Body into v, logging and responding on failure.
// It distinguishes an oversized body (http.MaxBytesReader) from a genuinely
// malformed payload, since both previously surfaced as the same opaque
// "invalid request body" message. Returns false when the caller should return.
func (h *Handler) decodeJSONBody(w http.ResponseWriter, r *http.Request, v any) bool {
	err := json.NewDecoder(r.Body).Decode(v)
	if err == nil {
		return true
	}
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		h.writeError(w, r, http.StatusRequestEntityTooLarge, "request payload too large", err)
		return false
	}
	h.writeError(w, r, http.StatusBadRequest, "invalid request body", err)
	return false
}

func generateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// ListLogs handles GET /dashboard/api/logs?app=&limit=
func (h *Handler) ListLogs(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	allowedApps, err := ListOwnedAppNames(r.Context(), h.pool, user)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	appFilter := r.URL.Query().Get("app")
	if appFilter != "" && allowedApps != nil && !allowedApps[appFilter] {
		appFilter = ""
	}

	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if parsed, err := parseInt(l); err == nil && parsed > 0 && parsed <= 500 {
			limit = parsed
		}
	}
	entries := h.Logs.Recent(limit, appFilter, allowedApps)
	if entries == nil {
		entries = []LogEntry{}
	}
	writeJSON(w, http.StatusOK, entries)
}

// LogsMetrics handles GET /dashboard/api/logs/metrics
func (h *Handler) LogsMetrics(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	metrics, err := LogsMetricsForUser(r.Context(), h.pool, h.Logs, user)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	writeJSON(w, http.StatusOK, metrics)
}

// DataBrowserTableColumn represents a column in the data browser tree.
type DataBrowserTableColumn struct {
	Name          string   `json:"name"`
	Type          string   `json:"type"`
	AllowedValues []string `json:"allowed_values,omitempty"`
}

// DataBrowserTable represents a table in the data browser tree.
type DataBrowserTable struct {
	Name    string                   `json:"name"`
	Columns []DataBrowserTableColumn `json:"columns"`
	Count   int                      `json:"count"`
}

// DataBrowserApp represents an app in the data browser tree.
type DataBrowserApp struct {
	Name   string             `json:"name"`
	Tables []DataBrowserTable `json:"tables"`
}

// Returns apps with their tables from the registry, filtered by ownership.
func (h *Handler) ListDataBrowserApps(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	allowedApps, err := ListOwnedAppNames(r.Context(), h.pool, user)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	apps := h.reg.Apps()
	resp := make([]DataBrowserApp, 0, len(apps))
	for _, app := range apps {
		if allowedApps != nil && !allowedApps[app.Config.Name] {
			continue
		}
		tables := make([]DataBrowserTable, 0, len(app.Tables))
		for _, t := range app.Tables {
			cols := make([]DataBrowserTableColumn, 0, len(t.Columns)+4)
			cols = append(cols, DataBrowserTableColumn{Name: "id", Type: "uuid"})
			for _, c := range t.Columns {
				cols = append(cols, DataBrowserTableColumn{Name: c.Name, Type: c.Type, AllowedValues: c.AllowedValues})
			}
			cols = append(cols, DataBrowserTableColumn{Name: "created_at", Type: "timestamptz"})
			cols = append(cols, DataBrowserTableColumn{Name: "updated_at", Type: "timestamptz"})
			if config.HasOwnerColumn(t.RLS) {
				cols = append(cols, DataBrowserTableColumn{Name: "owner_id", Type: "uuid"})
			}

			var count int
			if q, err := query.BuildList(app.SchemaName, t.Name, t, nil, "", h.reg.SystemConfig().SoftDeleteEnabled); err == nil {
				filterArgs := q.Args[:len(q.Args)-2]
				_ = h.pool.QueryRow(r.Context(), q.CountSQL, filterArgs...).Scan(&count)
			}

			tables = append(tables, DataBrowserTable{Name: t.Name, Columns: cols, Count: count})
		}
		sort.Slice(tables, func(i, j int) bool { return tables[i].Name < tables[j].Name })
		resp = append(resp, DataBrowserApp{Name: app.Config.Name, Tables: tables})
	}

	if resp == nil {
		resp = []DataBrowserApp{}
	}
	writeJSON(w, http.StatusOK, resp)
}

// Executes a paginated SELECT using the existing query builder.
func (h *Handler) DataBrowserQuery(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appName := r.URL.Query().Get("app")
	tableName := r.URL.Query().Get("table")
	if appName == "" || tableName == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "app and table are required"})
		return
	}

	allowedApps, err := ListOwnedAppNames(r.Context(), h.pool, user)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if allowedApps != nil && !allowedApps[appName] {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	app, ok := h.reg.Get(appName)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return
	}

	table, ok := app.Tables[tableName]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
		return
	}

	params := make(map[string]string)
	for k, vals := range r.URL.Query() {
		if k == "app" || k == "table" {
			continue
		}
		if len(vals) > 0 {
			params[k] = vals[0]
		}
	}

	q, err := query.BuildList(app.SchemaName, tableName, table, params, "", h.reg.SystemConfig().SoftDeleteEnabled)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	ctx := r.Context()

	// COUNT
	var count int
	filterArgs := q.Args[:len(q.Args)-2]
	if err := h.pool.QueryRow(ctx, q.CountSQL, filterArgs...).Scan(&count); err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to count rows", err)
		return
	}

	rows, err := h.pool.Query(ctx, q.SQL, q.Args...)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to query rows", err)
		return
	}
	data, err := pgx.CollectRows(rows, pgx.RowToMap)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to collect rows", err)
		return
	}
	if data == nil {
		data = []map[string]any{}
	}

	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 50
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"data":   sanitizeData(data),
		"count":  count,
		"limit":  limit,
		"offset": offset,
	})
}

// Exports table data as CSV (max 10 000 rows). Respects the same filters as DataBrowserQuery.
func (h *Handler) DataBrowserExport(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appName := r.URL.Query().Get("app")
	tableName := r.URL.Query().Get("table")
	if appName == "" || tableName == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "app and table are required"})
		return
	}

	allowedApps, err := ListOwnedAppNames(r.Context(), h.pool, user)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if allowedApps != nil && !allowedApps[appName] {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	app, ok := h.reg.Get(appName)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return
	}

	table, ok := app.Tables[tableName]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
		return
	}

	exportLimit := 10000
	if sysCfg, cfgErr := GetSystemConfig(r.Context(), h.pool); cfgErr == nil && sysCfg.MaxCSVExportRows > 0 {
		exportLimit = sysCfg.MaxCSVExportRows
	}
	params := make(map[string]string)
	params["limit"] = strconv.Itoa(exportLimit)
	params["offset"] = "0"
	for k, vals := range r.URL.Query() {
		if k == "app" || k == "table" {
			continue
		}
		if len(vals) > 0 {
			params[k] = vals[0]
		}
	}

	q, err := query.BuildList(app.SchemaName, tableName, table, params, "", h.reg.SystemConfig().SoftDeleteEnabled)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	rows, err := h.pool.Query(r.Context(), q.SQL, q.Args...)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to query rows", err)
		return
	}
	data, err := pgx.CollectRows(rows, pgx.RowToMap)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to collect rows", err)
		return
	}

	sanitized := sanitizeData(data)

	colNames := make([]string, 0, len(table.Columns))
	for _, col := range table.Columns {
		colNames = append(colNames, col.Name)
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s_%s.csv"`, appName, tableName))
	if len(sanitized) == exportLimit {
		w.Header().Set("X-Truncated", "true")
	}

	cw := csv.NewWriter(w)
	_ = cw.Write(colNames)
	for _, row := range sanitized {
		record := make([]string, len(colNames))
		for i, col := range colNames {
			v := row[col]
			if v == nil {
				record[i] = ""
			} else {
				record[i] = csvSafeCell(fmt.Sprintf("%v", v))
			}
		}
		_ = cw.Write(record)
	}
	cw.Flush()
}

// with characters interpreted by spreadsheets as formulas (=, +, -, @, tab, CR).
func csvSafeCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

// sanitizeData converte [16]byte (UUID do pgx v5) em string UUID.
func sanitizeData(rows []map[string]any) []map[string]any {
	for i, row := range rows {
		for k, v := range row {
			if b, ok := v.([16]byte); ok {
				row[k] = fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
					b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
			}
		}
		rows[i] = row
	}
	return rows
}

// sanitizeRow converts [16]byte to UUID string for a single row.
func sanitizeRow(row map[string]any) map[string]any {
	return sanitizeData([]map[string]any{row})[0]
}

type dataBrowserMutationRequest struct {
	App   string         `json:"app"`
	Table string         `json:"table"`
	ID    string         `json:"id,omitempty"`
	Data  map[string]any `json:"data,omitempty"`
}

func (h *Handler) DataBrowserCreate(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	var req dataBrowserMutationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, r, http.StatusBadRequest, "invalid JSON body", err)
		return
	}
	if req.App == "" || req.Table == "" || req.Data == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "app, table, and data are required"})
		return
	}

	role, err := ResolveAppRoleByName(r.Context(), h.pool, user, req.App)
	if err != nil && !errors.Is(err, ErrNotFound) {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if !role.CanWrite() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	app, ok := h.reg.Get(req.App)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return
	}
	table, ok := app.Tables[req.Table]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
		return
	}

	q, err := query.BuildInsert(app.SchemaName, req.Table, table, req.Data, "")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	rows, err := h.pool.Query(r.Context(), q.SQL, q.Args...)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	row, err := pgx.CollectOneRow(rows, pgx.RowToMap)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"data": sanitizeRow(row),
	})
	h.audit(r.Context(), user.ID, user.Email, "data.create", "data", "", req.App+"/"+req.Table, nil, r.RemoteAddr)
}

func (h *Handler) DataBrowserUpdate(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	var req dataBrowserMutationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, r, http.StatusBadRequest, "invalid JSON body", err)
		return
	}
	if req.App == "" || req.Table == "" || req.ID == "" || req.Data == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "app, table, id, and data are required"})
		return
	}

	role, err := ResolveAppRoleByName(r.Context(), h.pool, user, req.App)
	if err != nil && !errors.Is(err, ErrNotFound) {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if !role.CanWrite() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	app, ok := h.reg.Get(req.App)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return
	}
	table, ok := app.Tables[req.Table]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
		return
	}

	q, err := query.BuildUpdate(app.SchemaName, req.Table, table, req.ID, req.Data, "")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	rows, err := h.pool.Query(r.Context(), q.SQL, q.Args...)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	row, err := pgx.CollectOneRow(rows, pgx.RowToMap)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"data": sanitizeRow(row),
	})
	h.audit(r.Context(), user.ID, user.Email, "data.update", "data", req.ID, req.App+"/"+req.Table, nil, r.RemoteAddr)
}

func (h *Handler) DataBrowserDelete(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appName := r.URL.Query().Get("app")
	tableName := r.URL.Query().Get("table")
	id := r.URL.Query().Get("id")
	if appName == "" || tableName == "" || id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "app, table, and id are required"})
		return
	}

	role, err := ResolveAppRoleByName(r.Context(), h.pool, user, appName)
	if err != nil && !errors.Is(err, ErrNotFound) {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if !role.CanWrite() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	app, ok := h.reg.Get(appName)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return
	}
	_, ok = app.Tables[tableName]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "table not found"})
		return
	}

	q := query.BuildDelete(app.SchemaName, tableName, id, "", h.reg.SystemConfig().SoftDeleteEnabled)
	tag, err := h.pool.Exec(r.Context(), q.SQL, q.Args...)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "row not found"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"success": true})
	h.audit(r.Context(), user.ID, user.Email, "data.delete", "data", id, appName+"/"+tableName, nil, r.RemoteAddr)
}

// appUserListParams holds the query params for listing an app's users.
type appUserListParams struct {
	Search string `json:"search"`
	Limit  int    `json:"limit"`
	Offset int    `json:"offset"`
}

// Lists users registered in an app's _auth_users table.
func (h *Handler) ListAppUsers(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	app, _, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	schema := schemaNameForDB(app.Name)

	if err := h.prov.EnsureAuthUserColumns(r.Context(), schema); err != nil {
	}

	search := r.URL.Query().Get("search")
	limit := 50
	offset := 0
	if l, err := parseInt(r.URL.Query().Get("limit")); err == nil && l > 0 && l <= 100 {
		limit = l
	}
	if o, err := parseInt(r.URL.Query().Get("offset")); err == nil && o >= 0 {
		offset = o
	}

	users, total, err := ListAppUsers(r.Context(), h.pool, schema, search, limit, offset)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to list users", err)
		return
	}

	counts, err := CountAppUsersByProvider(r.Context(), h.pool, schema)
	if err != nil {
		counts = []*AppUserProviderCount{}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"data":           users,
		"total":          total,
		"limit":          limit,
		"offset":         offset,
		"providerCounts": counts,
	})
}

// DeactivateAppUser handles PUT /dashboard/api/apps/{id}/users/{userId}/deactivate
func (h *Handler) DeactivateAppUser(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	app, role, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return
	}
	if !role.CanManage() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	userID := chi.URLParam(r, "userId")
	schema := schemaNameForDB(app.Name)
	h.prov.EnsureAuthUserColumns(r.Context(), schema)
	if err := DeactivateAppUser(r.Context(), h.pool, schema, userID); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "failed to deactivate user", err)
		return
	}

	h.revoke().RevokeUser(r.Context(), app.Name, userID)

	writeJSON(w, http.StatusOK, map[string]string{"message": "user deactivated"})
	h.audit(r.Context(), user.ID, user.Email, "app.user.deactivate", "app_user", appID, app.Name+"/"+userID, nil, r.RemoteAddr)
}

// ActivateAppUser handles PUT /dashboard/api/apps/{id}/users/{userId}/activate
func (h *Handler) ActivateAppUser(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	app, role, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return
	}
	if !role.CanManage() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	userID := chi.URLParam(r, "userId")
	schema := schemaNameForDB(app.Name)
	h.prov.EnsureAuthUserColumns(r.Context(), schema)
	if err := ActivateAppUser(r.Context(), h.pool, schema, userID); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "failed to activate user", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"message": "user activated"})
	h.audit(r.Context(), user.ID, user.Email, "app.user.activate", "app_user", appID, app.Name+"/"+userID, nil, r.RemoteAddr)
}

// UpdateAppUser handles PUT /dashboard/api/apps/{id}/users/{userId}. Updates
// email, phone, and role together; email/phone are otherwise uneditable
// fields not covered by /activate, /deactivate, or /reset-sessions.
func (h *Handler) UpdateAppUser(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	app, role, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return
	}
	if !role.CanManage() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 4*1024)
	var body struct {
		Email string `json:"email"`
		Phone string `json:"phone"`
		Role  string `json:"role"`
	}
	if !h.decodeJSONBody(w, r, &body) {
		return
	}
	email := normalizeEmail(body.Email)
	if !isValidEmail(email) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid email"})
		return
	}
	if !identRe.MatchString(body.Role) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "role must match ^[a-z][a-z0-9_]{0,62}$"})
		return
	}
	if body.Phone != "" && !phoneE164Re.MatchString(body.Phone) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid phone number"})
		return
	}

	userID := chi.URLParam(r, "userId")
	schema := schemaNameForDB(app.Name)
	h.prov.EnsureAuthUserColumns(r.Context(), schema)
	emailChanged, err := UpdateAppUser(r.Context(), h.pool, schema, userID, email, body.Phone, body.Role)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "user not found"})
			return
		}
		if errors.Is(err, ErrEmailConflict) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "email already in use"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "failed to update user", err)
		return
	}
	if emailChanged {
		if err := ResetAppUserSessions(r.Context(), h.pool, schema, userID); err != nil {
			h.logger.Warn("failed to reset app user sessions after email change", zap.Error(err))
		}
		h.revoke().RevokeUser(r.Context(), app.Name, userID)
	}

	writeJSON(w, http.StatusOK, map[string]string{"message": "user updated"})
	h.audit(r.Context(), user.ID, user.Email, "app.user.update", "app_user", appID, app.Name+"/"+userID, nil, r.RemoteAddr)
}

// UpdateAppEnduserRoles handles PUT /dashboard/api/apps/{id}/roles. Replaces
// the app's full enduser_roles_config list (total replace, same semantics as
// storage_config/rate_limit_config — not a merge). Removing a role that is
// still assigned to at least one end user or referenced by at least one row
// policy is blocked with 409 (spec.md "role órfã" decision: values already
// persisted elsewhere keep working even after their role drops off this
// list, but the list itself can't drop a role still in active use).
func (h *Handler) UpdateAppEnduserRoles(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	app, appRole, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return
	}
	if !appRole.CanManage() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	var body struct {
		Roles []string `json:"roles"`
		// DefaultRole is the role new end users get on first login. Absent
		// keeps the stored default; it can't be cleared, only replaced.
		DefaultRole *string `json:"default_role"`
	}
	if !h.decodeJSONBody(w, r, &body) {
		return
	}
	// rolesOmitted: the request only touches the default, so the stored list
	// is validated against but never rewritten.
	rolesOmitted := body.Roles == nil && body.DefaultRole != nil
	if body.Roles == nil {
		if rolesOmitted {
			body.Roles = append([]string{}, app.EnduserRolesConfig...)
		} else {
			body.Roles = []string{}
		}
	}

	newSet := make(map[string]bool, len(body.Roles))
	for _, roleName := range body.Roles {
		if !identRe.MatchString(roleName) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "role must match ^[a-z][a-z0-9_]{0,62}$"})
			return
		}
		if newSet[roleName] {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "role already exists"})
			return
		}
		newSet[roleName] = true
	}
	if body.DefaultRole != nil && !newSet[*body.DefaultRole] {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "default role must be one of the app roles"})
		return
	}

	schema := schemaNameForDB(app.Name)
	h.prov.EnsureAuthUserColumns(r.Context(), schema)
	for _, oldRole := range app.EnduserRolesConfig {
		if newSet[oldRole] {
			continue
		}
		if body.DefaultRole == nil && oldRole == app.DefaultEnduserRole {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "role is default", "role": oldRole})
			return
		}
		endUserCount, err := CountAppUsersByRole(r.Context(), h.pool, schema, oldRole)
		if err != nil {
			h.writeError(w, r, http.StatusInternalServerError, "failed to check role usage", err)
			return
		}
		policyCount, err := CountTablePoliciesByRole(r.Context(), h.pool, app.ID, oldRole)
		if err != nil {
			h.writeError(w, r, http.StatusInternalServerError, "failed to check role usage", err)
			return
		}
		if endUserCount+policyCount > 0 {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":        "role in use",
				"role":         oldRole,
				"endUserCount": endUserCount,
				"policyCount":  policyCount,
			})
			return
		}
	}

	effectiveDefault := app.DefaultEnduserRole
	var auditMeta json.RawMessage
	if body.DefaultRole != nil {
		// The default is enforced by the DEFAULT of _auth_users.role, so the
		// DDL and the apps row change in one locked transaction: both commit
		// or neither does, and a retry of the same request is idempotent.
		role := *body.DefaultRole
		err := h.prov.SetAuthUserDefaultRole(r.Context(), schema, role, func(q db.Querier) error {
			if rolesOmitted {
				return UpdateAppDefaultEnduserRole(r.Context(), q, app.ID, role)
			}
			return UpdateAppEnduserRoles(r.Context(), q, app.ID, body.Roles, &role)
		})
		switch {
		case errors.Is(err, provisioner.ErrNoAuthUsersTable):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": provisioner.ErrNoAuthUsersTable.Error()})
			return
		case errors.Is(err, ErrNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
			return
		case err != nil:
			h.writeError(w, r, http.StatusInternalServerError, "failed to update enduser roles", err)
			return
		}
		effectiveDefault = role
		auditMeta, _ = json.Marshal(map[string]string{"default_role": role, "previous_default_role": app.DefaultEnduserRole})
	} else if err := UpdateAppEnduserRoles(r.Context(), h.pool, app.ID, body.Roles, nil); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "failed to update enduser roles", err)
		return
	}

	if rolesOmitted {
		body.Roles = app.EnduserRolesConfig
	}
	writeJSON(w, http.StatusOK, map[string]any{"roles": body.Roles, "default_role": effectiveDefault})
	h.audit(r.Context(), user.ID, user.Email, "app.roles.update", "app", appID, app.Name, auditMeta, r.RemoteAddr)
}

// ResetAppUserSessions handles POST /dashboard/api/apps/{id}/users/{userId}/reset-sessions
func (h *Handler) ResetAppUserSessions(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	app, role, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "app not found"})
		return
	}
	if !role.CanManage() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	userID := chi.URLParam(r, "userId")
	schema := schemaNameForDB(app.Name)
	h.prov.EnsureAuthUserColumns(r.Context(), schema)
	if err := ResetAppUserSessions(r.Context(), h.pool, schema, userID); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "no active session found for user"})
			return
		}
		h.writeError(w, r, http.StatusInternalServerError, "failed to reset sessions", err)
		return
	}

	h.revoke().RevokeUser(r.Context(), app.Name, userID)

	writeJSON(w, http.StatusOK, map[string]string{"message": "sessions reset"})
	h.audit(r.Context(), user.ID, user.Email, "app.user.sessions.reset", "app_user", appID, app.Name+"/"+userID, nil, r.RemoteAddr)
}

func (h *Handler) ListAuditLog(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if user.Role != "superadmin" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	limit := 50
	if l, err := parseInt(r.URL.Query().Get("limit")); err == nil && l > 0 && l <= 200 {
		limit = l
	}
	offset := 0
	if o, err := parseInt(r.URL.Query().Get("offset")); err == nil && o >= 0 {
		offset = o
	}

	entries, total, err := ListAuditLog(r.Context(), h.pool, AuditLogFilter{
		Action:    r.URL.Query().Get("action"),
		Category:  r.URL.Query().Get("category"),
		UserEmail: r.URL.Query().Get("user_email"),
		Limit:     limit,
		Offset:    offset,
	})
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "internal error", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"data":   entries,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}

func (h *Handler) GetPublicBrandConfig(w http.ResponseWriter, r *http.Request) {
	bc, err := GetBrandConfig(r.Context(), h.pool)
	if err != nil || bc == nil {
		writeJSON(w, http.StatusOK, map[string]any{"logo_url": "", "icon_url": "", "company_name": "Zeep Orbit"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"logo_url":     bc.LogoURL,
		"icon_url":     bc.IconURL,
		"company_name": bc.CompanyName,
	})
}

var tokenExpirationOptions = map[string]*time.Duration{
	"7d":    durationPtr(7 * 24 * time.Hour),
	"30d":   durationPtr(30 * 24 * time.Hour),
	"365d":  durationPtr(365 * 24 * time.Hour),
	"never": nil,
}

func durationPtr(d time.Duration) *time.Duration { return &d }

func (h *Handler) ListAppTokens(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	tokens, err := ListAppTokensForUser(r.Context(), h.pool, user, appID)
	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		case errors.Is(err, ErrAppTokensNotSupported):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": ErrAppTokensNotSupported.Error()})
		default:
			h.writeError(w, r, http.StatusInternalServerError, "failed to list tokens", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, tokens)
}

func (h *Handler) CreateAppToken(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	app, role, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if !role.CanManage() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	if app.AuthEmailEnabled {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "app tokens only available for apps without email auth"})
		return
	}

	var body struct {
		Name       string `json:"name"`
		Expiration string `json:"expiration"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if body.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	if len(body.Name) > 128 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name must be at most 128 characters"})
		return
	}
	dur, ok := tokenExpirationOptions[body.Expiration]
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid expiration"})
		return
	}

	var expiresAt *time.Time
	if dur != nil {
		t := time.Now().Add(*dur)
		expiresAt = &t
	}

	tokenRow, err := CreateAppToken(r.Context(), h.pool, CreateAppTokenInput{
		AppID: appID, Name: body.Name, ExpiresAt: expiresAt,
	})
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to create token", err)
		return
	}

	jwtStr, err := auth.IssueAppTokenJWT(
		[]byte(app.JWTSecret),
		tokenRow.JTI, app.Name, expiresAt,
	)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to issue jwt", err)
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"token": jwtStr,
		"row":   tokenRow,
	})
	h.audit(r.Context(), user.ID, user.Email, "app.token.create", "app", app.ID, app.Name, nil, r.RemoteAddr)
}

func (h *Handler) RevokeAppToken(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	app, role, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if !role.CanManage() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	if app.AuthEmailEnabled {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "app tokens only available for apps without email auth"})
		return
	}

	tokenID := chi.URLParam(r, "tokenId")

	jti, err := RevokeAppToken(r.Context(), h.pool, tokenID, appID)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to revoke token", err)
		return
	}
	// Empty when there was nothing left to revoke; ignored by the revoker.
	if jti != "" {
		h.revoke().RevokeToken(r.Context(), app.Name, jti)
	}
	writeJSON(w, http.StatusOK, map[string]string{"message": "token revoked"})
	h.audit(r.Context(), user.ID, user.Email, "app.token.revoke", "app", appID, "", nil, r.RemoteAddr)
}

func (h *Handler) RegenerateAppSecret(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")

	if _, role, err := GetApp(r.Context(), h.pool, appID, user); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	} else if !role.CanManage() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	var body struct {
		Confirm bool `json:"confirm"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !body.Confirm {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "confirmation required"})
		return
	}

	var newSecret string
	err := h.pool.QueryRow(r.Context(),
		`UPDATE zeep_system.apps SET jwt_secret = encode(gen_random_bytes(32), 'hex') WHERE id = $1 RETURNING jwt_secret`,
		appID,
	).Scan(&newSecret)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to regenerate secret", err)
		return
	}

	jtis, err := RevokeAllAppTokens(r.Context(), h.pool, appID)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to revoke tokens", err)
		return
	}

	appRow, _, err := GetApp(r.Context(), h.pool, appID, user)
	if err == nil {
		h.reg.Register(appRowToRegistryApp(appRow))
		for _, jti := range jtis {
			h.revoke().RevokeToken(r.Context(), appRow.Name, jti)
		}
	}

	writeJSON(w, http.StatusOK, map[string]string{"jwt_secret": newSecret})
	h.audit(r.Context(), user.ID, user.Email, "app.secret.regenerate", "app", appID, "", nil, r.RemoteAddr)
}

func (h *Handler) GetAppSecret(w http.ResponseWriter, r *http.Request) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	appID := chi.URLParam(r, "id")
	app, role, err := GetApp(r.Context(), h.pool, appID, user)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if !role.CanManage() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"jwt_secret": app.JWTSecret})
	h.audit(r.Context(), user.ID, user.Email, "app.secret.view", "app", appID, app.Name, nil, r.RemoteAddr)
}

func parseInt(s string) (int, error) {
	var n int
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, nil
		}
		n = n*10 + int(c-'0')
	}
	return n, nil
}
