package auth

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/zeeplabs/zeep-orbit/internal/db"
)

const maxDeviceNameRunes = 64

var sessionIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Session is a login session as shown to its owner or to an app manager. The
// refresh token is deliberately not part of it.
type Session struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Current    bool      `json:"current"`
}

// ListSessions returns the unexpired sessions of userID, newest use first.
func ListSessions(ctx context.Context, pool *db.Pool, schema, userID string) ([]Session, error) {
	if !sessionIDRe.MatchString(userID) {
		return []Session{}, nil
	}
	rows, err := pool.Query(ctx, fmt.Sprintf(
		`SELECT id, COALESCE(name, ''), created_at, COALESCE(last_used_at, created_at), expires_at
		 FROM %q."_auth_sessions" WHERE user_id = $1 AND expires_at > now()
		 ORDER BY 4 DESC, id`, schema), userID)
	if err != nil {
		return nil, fmt.Errorf("auth: list sessions: %w", err)
	}
	defer rows.Close()

	sessions := []Session{}
	for rows.Next() {
		var s Session
		if err := rows.Scan(&s.ID, &s.Name, &s.CreatedAt, &s.LastUsedAt, &s.ExpiresAt); err != nil {
			return nil, fmt.Errorf("auth: list sessions: %w", err)
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

// DeleteSession removes one session of userID. It reports false when no such
// session belongs to that user.
func DeleteSession(ctx context.Context, pool *db.Pool, schema, userID, sessionID string) (bool, error) {
	if !sessionIDRe.MatchString(userID) || !sessionIDRe.MatchString(sessionID) {
		return false, nil
	}
	tag, err := pool.Exec(ctx,
		fmt.Sprintf(`DELETE FROM %q."_auth_sessions" WHERE id = $1 AND user_id = $2`, schema),
		sessionID, userID)
	if err != nil {
		return false, fmt.Errorf("auth: delete session: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// ListSessions handles GET /{app}/auth/sessions.
func (h *Handler) ListSessions(w http.ResponseWriter, r *http.Request) {
	schema, user, ok := h.liveSessionCaller(w, r)
	if !ok {
		return
	}
	sessions, err := ListSessions(r.Context(), h.pool, schema, user.ID)
	if err != nil {
		log.Printf("auth: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to list sessions")
		return
	}
	for i := range sessions {
		sessions[i].Current = sessions[i].ID == user.SessionID
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions})
}

// RevokeSession handles DELETE /{app}/auth/sessions/{sessionId}.
func (h *Handler) RevokeSession(w http.ResponseWriter, r *http.Request) {
	schema, user, ok := h.liveSessionCaller(w, r)
	if !ok {
		return
	}
	deleted, err := DeleteSession(r.Context(), h.pool, schema, user.ID, chi.URLParam(r, "sessionId"))
	if err != nil {
		log.Printf("auth: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to revoke session")
		return
	}
	if !deleted {
		writeError(w, http.StatusNotFound, "session not found")
		return
	}
	// The router's app name, which is how connections are keyed.
	h.revoke().RevokeSession(r.Context(), chi.URLParam(r, "app"), chi.URLParam(r, "sessionId"))
	w.WriteHeader(http.StatusNoContent)
}

// liveSessionCaller admits only a caller whose own session still exists and
// whose account is active. A JWT outlives a revoked session by up to TokenTTL,
// and a revoked device must not be able to revoke the remaining ones.
func (h *Handler) liveSessionCaller(w http.ResponseWriter, r *http.Request) (string, *AuthUser, bool) {
	app, ok := h.appWithEndUsers(w, r)
	if !ok {
		return "", nil, false
	}
	user, ok := UserFromContext(r.Context())
	if !ok || !sessionIDRe.MatchString(user.SessionID) || !sessionIDRe.MatchString(user.ID) {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return "", nil, false
	}
	var one int
	err := h.pool.QueryRow(r.Context(), fmt.Sprintf(
		`SELECT 1 FROM %q."_auth_sessions" s JOIN %q."_auth_users" u ON u.id = s.user_id
		 WHERE s.id = $1 AND s.user_id = $2 AND s.expires_at > now() AND u.active`,
		app.SchemaName, app.SchemaName), user.SessionID, user.ID).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return "", nil, false
	}
	if err != nil {
		log.Printf("auth: check caller session: %v", err)
		writeError(w, http.StatusInternalServerError, "failed to query session")
		return "", nil, false
	}
	return app.SchemaName, user, true
}

// cleanDeviceName makes a client-supplied device label safe to store and show.
func cleanDeviceName(name string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name))
	if runes := []rune(name); len(runes) > maxDeviceNameRunes {
		name = string(runes[:maxDeviceNameRunes])
	}
	return name
}

// The two writes below touch columns added after the sessions table shipped.
// They are best effort on purpose: a schema that has not been migrated yet
// must not break sign-in or refresh.

func nameSession(ctx context.Context, pool *db.Pool, schema, sessionID, deviceName string) {
	name := cleanDeviceName(deviceName)
	if name == "" {
		return
	}
	if _, err := pool.Exec(ctx,
		fmt.Sprintf(`UPDATE %q."_auth_sessions" SET name = $1 WHERE id = $2`, schema), name, sessionID); err != nil {
		log.Printf("auth: name session: %v", err)
	}
}

func touchSession(ctx context.Context, pool *db.Pool, schema, sessionID string) {
	if _, err := pool.Exec(ctx,
		fmt.Sprintf(`UPDATE %q."_auth_sessions" SET last_used_at = now() WHERE id = $1`, schema), sessionID); err != nil {
		log.Printf("auth: touch session: %v", err)
	}
}

// LiveSessions returns, of the given session ids, those not expired whose user
// is active, mapped to that user. A malformed id simply matches nothing.
func LiveSessions(ctx context.Context, pool *db.Pool, schema string, sessionIDs []string) (map[string]string, error) {
	// Compared as uuid, so the primary key index is used.
	ids := make([]pgtype.UUID, 0, len(sessionIDs))
	for _, s := range sessionIDs {
		var id pgtype.UUID
		if id.Scan(s) == nil && id.Valid {
			ids = append(ids, id)
		}
	}
	rows, err := pool.Query(ctx, fmt.Sprintf(
		`SELECT s.id::text, s.user_id::text FROM %q."_auth_sessions" s JOIN %q."_auth_users" u ON u.id = s.user_id
		 WHERE s.id = ANY($1) AND s.expires_at > now() AND u.active`, schema, schema), ids)
	if err != nil {
		return nil, fmt.Errorf("auth: live sessions: %w", err)
	}
	defer rows.Close()
	live := map[string]string{}
	for rows.Next() {
		var sessionID, userID string
		if err := rows.Scan(&sessionID, &userID); err != nil {
			return nil, fmt.Errorf("auth: live sessions: %w", err)
		}
		live[sessionID] = userID
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("auth: live sessions: %w", err)
	}
	return live, nil
}
