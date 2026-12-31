package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Register, login and refresh must issue a JWT whose sid is the id of the
// session row backing the refresh token, stable across rotation.
func TestIssuedTokensCarrySessionID(t *testing.T) {
	router := buildAuthRouter()
	const email = "sid-claim@test.com"

	post := func(path string, body map[string]any, want int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/"+testApp+"/auth/"+path, jsonBody(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "192.0.2.78:1234"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s: status = %d, want %d (%s)", path, rec.Code, want, rec.Body.String())
		}
		return decodeJSON(t, rec.Body)
	}

	// sessionOf returns the sid claim of resp after checking it names the
	// session row holding resp's refresh token.
	sessionOf := func(step string, resp map[string]any) string {
		t.Helper()
		token, _ := resp["token"].(string)
		refresh, _ := resp["refresh_token"].(string)
		if token == "" || refresh == "" {
			t.Fatalf("%s: token and refresh_token are required, got %v", step, resp)
		}
		claims, err := ParseUserJWT([]byte(testSecret), token)
		if err != nil {
			t.Fatalf("%s: parse token: %v", step, err)
		}
		var id string
		if err := testPool.QueryRow(context.Background(),
			`SELECT id FROM `+testSchema+`."_auth_sessions" WHERE refresh_token = $1`, refresh,
		).Scan(&id); err != nil {
			t.Fatalf("%s: session row: %v", step, err)
		}
		if claims.SessionID != id {
			t.Fatalf("%s: sid = %q, want %q", step, claims.SessionID, id)
		}
		return id
	}

	creds := map[string]any{"email": email, "password": "pass"}
	registered := sessionOf("register", post("register", creds, http.StatusCreated))
	login := post("login", creds, http.StatusOK)
	loggedIn := sessionOf("login", login)
	if loggedIn == registered {
		t.Fatal("login must open its own session")
	}
	refreshed := sessionOf("refresh", post("refresh", map[string]any{"refresh_token": login["refresh_token"]}, http.StatusOK))
	if refreshed != loggedIn {
		t.Fatalf("sid changed on refresh: %q -> %q", loggedIn, refreshed)
	}
}
