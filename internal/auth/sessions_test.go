package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func sessionsRouter() http.Handler {
	r := chi.NewRouter()
	r.Route("/{app}/auth", func(r chi.Router) {
		r.Post("/register", testH.Register)
		r.Post("/login", testH.Login)
		r.Post("/refresh", testH.Refresh)
		r.With(authJWTMiddleware()).Get("/sessions", testH.ListSessions)
		r.With(authJWTMiddleware()).Delete("/sessions/{sessionId}", testH.RevokeSession)
	})
	return r
}

func sessionsCall(t *testing.T, method, path, bearer string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body != nil {
		req = httptest.NewRequest(method, "/"+testApp+"/auth/"+path, jsonBody(body))
	} else {
		req = httptest.NewRequest(method, "/"+testApp+"/auth/"+path, nil)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	sessionsRouter().ServeHTTP(rec, req)
	return rec
}

type testSession struct{ token, refresh, id string }

func openSession(t *testing.T, path string, body map[string]any) testSession {
	t.Helper()
	rec := sessionsCall(t, http.MethodPost, path, "", body)
	if rec.Code >= 300 {
		t.Fatalf("%s: status %d: %s", path, rec.Code, rec.Body.String())
	}
	m := decodeJSON(t, rec.Body)
	token, _ := m["token"].(string)
	refresh, _ := m["refresh_token"].(string)
	claims, err := ParseUserJWT([]byte(testSecret), token)
	if err != nil {
		t.Fatalf("%s: parse token: %v", path, err)
	}
	return testSession{token: token, refresh: refresh, id: claims.SessionID}
}

func listSessions(t *testing.T, bearer string) map[string]map[string]any {
	t.Helper()
	rec := sessionsCall(t, http.MethodGet, "sessions", bearer, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list: status %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "refresh_token") {
		t.Fatal("list must never expose refresh tokens")
	}
	out := map[string]map[string]any{}
	for _, raw := range decodeJSON(t, rec.Body)["sessions"].([]any) {
		s := raw.(map[string]any)
		out[s["id"].(string)] = s
	}
	return out
}

func TestSessionsListAndRevokeOne(t *testing.T) {
	creds := map[string]any{"email": "sessions-a@test.com", "password": "pass"}
	registered := openSession(t, "register", creds)
	phone := openSession(t, "login", map[string]any{"email": creds["email"], "password": "pass", "device_name": "  Phone\n "})
	desktop := openSession(t, "login", map[string]any{"email": creds["email"], "password": "pass", "device_name": strings.Repeat("d", 80)})

	got := listSessions(t, phone.token)
	if len(got) != 3 || got[registered.id] == nil {
		t.Fatalf("expected the 3 own sessions, got %v", got)
	}
	if got[phone.id]["name"] != "Phone" || got[phone.id]["current"] != true {
		t.Fatalf("phone session = %v", got[phone.id])
	}
	if name := got[desktop.id]["name"].(string); len(name) != 64 || got[desktop.id]["current"] != false {
		t.Fatalf("desktop session = %v", got[desktop.id])
	}

	other := openSession(t, "register", map[string]any{"email": "sessions-b@test.com", "password": "pass"})
	for name, id := range map[string]string{"another user's session": desktop.id, "malformed id": "not-a-uuid"} {
		bearer := other.token
		if rec := sessionsCall(t, http.MethodDelete, "sessions/"+id, bearer, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("revoke %s: status %d, want 404", name, rec.Code)
		}
	}
	if _, leaked := listSessions(t, other.token)[desktop.id]; leaked {
		t.Fatal("another user's session is listed")
	}

	if rec := sessionsCall(t, http.MethodDelete, "sessions/"+desktop.id, phone.token, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("revoke: status %d: %s", rec.Code, rec.Body.String())
	}
	if rec := sessionsCall(t, http.MethodPost, "refresh", "", map[string]any{"refresh_token": desktop.refresh}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session refreshed: status %d", rec.Code)
	}
	if rec := sessionsCall(t, http.MethodPost, "refresh", "", map[string]any{"refresh_token": phone.refresh}); rec.Code != http.StatusOK {
		t.Fatalf("other session must survive: status %d", rec.Code)
	}

	// The revoked device still holds an unexpired JWT: it must not be able
	// to list or revoke the sessions that remain.
	if rec := sessionsCall(t, http.MethodGet, "sessions", desktop.token, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token listed sessions: status %d", rec.Code)
	}
	if rec := sessionsCall(t, http.MethodDelete, "sessions/"+phone.id, desktop.token, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token revoked a session: status %d", rec.Code)
	}

	if _, err := testPool.Exec(context.Background(),
		`UPDATE `+testSchema+`."_auth_users" SET active = false WHERE email = $1`, creds["email"]); err != nil {
		t.Fatal(err)
	}
	if rec := sessionsCall(t, http.MethodGet, "sessions", phone.token, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("deactivated user listed sessions: status %d", rec.Code)
	}
}

func TestSessionsRejectTokenWithoutSessionID(t *testing.T) {
	legacy, err := IssueJWT([]byte(testSecret), "11111111-1111-1111-1111-111111111111", "x@test.com", testApp, "member")
	if err != nil {
		t.Fatal(err)
	}
	if rec := sessionsCall(t, http.MethodGet, "sessions", legacy, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", rec.Code)
	}
}

// A malformed id matches nothing and does not fail the whole check.
func TestLiveSessionsIgnoresMalformedIDs(t *testing.T) {
	s := openSession(t, "register", map[string]any{"email": "sessions-live@test.com", "password": "pass"})
	live, err := LiveSessions(context.Background(), testPool, testSchema, []string{"not-a-uuid", "", s.id})
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 1 || live[s.id] == "" {
		t.Fatalf("live = %v", live)
	}
}
