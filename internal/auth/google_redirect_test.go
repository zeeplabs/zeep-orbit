package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/zeeplabs/zeep-orbit/internal/config"
	"github.com/zeeplabs/zeep-orbit/internal/db"
	"github.com/zeeplabs/zeep-orbit/internal/registry"
)

const redirectTestSecret = "redirect-allowlist-test-secret"

// failingTransport fails the test if the handler tries to reach Google.
type failingTransport struct{ calls atomic.Int32 }

func (f *failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	f.calls.Add(1)
	return nil, errors.New("network disabled in test")
}

func newRedirectTestHandler(t *testing.T, appName string, allowlist any) (*AppGoogleHandler, *failingTransport, *registry.Registry) {
	t.Helper()
	return newRedirectTestHandlerWithPool(t, appName, allowlist, nil)
}

func newRedirectTestHandlerWithPool(t *testing.T, appName string, allowlist any, pool *db.Pool) (*AppGoogleHandler, *failingTransport, *registry.Registry) {
	t.Helper()
	google := map[string]any{
		"enabled":      true,
		"client_id":    "test-client-id",
		"redirect_url": "https://orbit.example.com/" + appName + "/auth/google/callback",
	}
	if allowlist != nil {
		google["redirect_allowlist"] = allowlist
	}
	reg := registry.New()
	reg.Register(&registry.App{
		Config: config.AppConfig{
			Name: appName,
			Auth: config.AuthConfig{JWTSecret: redirectTestSecret},
		},
		SchemaName:    appName,
		AuthProviders: map[string]any{"google": google},
	})
	tr := &failingTransport{}
	h := NewAppGoogleHandler(pool, reg)
	h.httpClient = &http.Client{Transport: tr}
	return h, tr, reg
}

func serveGoogle(h *AppGoogleHandler, target string) *httptest.ResponseRecorder {
	r := chi.NewRouter()
	r.Get("/{app}/auth/google/login", h.Login)
	r.Get("/{app}/auth/google/callback", h.Callback)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, nil))
	return rec
}

func loginURL(app, redirect string) string {
	u := "/" + app + "/auth/google/login"
	if redirect != "" {
		u += "?redirect=" + url.QueryEscape(redirect)
	}
	return u
}

func TestGoogleLogin_RedirectAllowlist(t *testing.T) {
	const app = "redirect_test_app"
	allow := []any{"https://app.example.com/auth/done", "http://127.0.0.1:*/cb/*"}

	tests := []struct {
		name      string
		allowlist any
		redirect  string
		wantCode  int
	}{
		{"allowed https", allow, "https://app.example.com/auth/done", http.StatusFound},
		{"allowed loopback random port", allow, "http://127.0.0.1:53127/cb/Zx9_aB-3", http.StatusFound},
		{"no redirect keeps JSON flow", allow, "", http.StatusFound},
		{"no redirect with no allowlist", nil, "", http.StatusFound},
		{"not listed", allow, "https://orbit-redirect-test.invalid/", http.StatusBadRequest},
		{"userinfo bypass", allow, "https://app.example.com@evil.example/auth/done", http.StatusBadRequest},
		{"loopback other host", allow, "http://localhost:5000/cb/abc", http.StatusBadRequest},
		{"loopback empty nonce", allow, "http://127.0.0.1:5000/cb/", http.StatusBadRequest},
		{"fragment", allow, "https://app.example.com/auth/done#x", http.StatusBadRequest},
		{"absent allowlist denies", nil, "https://app.example.com/auth/done", http.StatusBadRequest},
		{"empty allowlist denies", []any{}, "https://app.example.com/auth/done", http.StatusBadRequest},
		{"malformed allowlist denies", "https://app.example.com/auth/done", "https://app.example.com/auth/done", http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, tr, _ := newRedirectTestHandler(t, app, tt.allowlist)
			rec := serveGoogle(h, loginURL(app, tt.redirect))
			if rec.Code != tt.wantCode {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tt.wantCode, rec.Body.String())
			}
			loc := rec.Header().Get("Location")
			if tt.wantCode == http.StatusFound {
				if !strings.HasPrefix(loc, "https://accounts.google.com/o/oauth2/v2/auth?") {
					t.Fatalf("Location = %q, want Google authorize URL", loc)
				}
			} else {
				if loc != "" {
					t.Fatalf("rejected request must not redirect, Location = %q", loc)
				}
				if got := strings.TrimSpace(rec.Body.String()); got != errRedirectNotAllowed {
					t.Fatalf("body = %q, want %q", got, errRedirectNotAllowed)
				}
			}
			if n := tr.calls.Load(); n != 0 {
				t.Fatalf("login made %d outbound calls, want 0", n)
			}
		})
	}
}

func TestGoogleLogin_StateCarriesAllowedRedirect(t *testing.T) {
	const app = "redirect_test_app"
	const redirect = "http://127.0.0.1:53127/cb/nonce123"
	h, _, _ := newRedirectTestHandler(t, app, []any{"http://127.0.0.1:*/cb/*"})
	rec := serveGoogle(h, loginURL(app, redirect))
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse Location: %v", err)
	}
	got, ok := verifyState([]byte(redirectTestSecret), loc.Query().Get("state"))
	if !ok || got != redirect {
		t.Fatalf("state redirect = %q (ok=%v), want %q", got, ok, redirect)
	}
}

func TestGoogleCallback_RevalidatesRedirect(t *testing.T) {
	const app = "redirect_test_app"

	t.Run("redirect removed from allowlist after login is rejected before code exchange", func(t *testing.T) {
		// The state is validly signed (as if issued when the URL was still
		// allowed), but the current allowlist no longer lists it.
		h, tr, _ := newRedirectTestHandler(t, app, []any{"https://other.example.com/"})
		state, err := signState([]byte(redirectTestSecret), "https://app.example.com/auth/done")
		if err != nil {
			t.Fatal(err)
		}
		rec := serveGoogle(h, "/"+app+"/auth/google/callback?code=abc&state="+url.QueryEscape(state))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body %q)", rec.Code, rec.Body.String())
		}
		if loc := rec.Header().Get("Location"); loc != "" {
			t.Fatalf("must not redirect, Location = %q", loc)
		}
		if n := tr.calls.Load(); n != 0 {
			t.Fatalf("callback contacted Google %d times, want 0", n)
		}
	})

	t.Run("disallowed redirect with error param is rejected without redirect", func(t *testing.T) {
		h, tr, _ := newRedirectTestHandler(t, app, nil)
		state, err := signState([]byte(redirectTestSecret), "https://evil.example/")
		if err != nil {
			t.Fatal(err)
		}
		rec := serveGoogle(h, "/"+app+"/auth/google/callback?error=access_denied&state="+url.QueryEscape(state))
		if rec.Code != http.StatusBadRequest || rec.Header().Get("Location") != "" {
			t.Fatalf("status = %d, Location = %q; want 400 and no Location", rec.Code, rec.Header().Get("Location"))
		}
		if n := tr.calls.Load(); n != 0 {
			t.Fatalf("callback contacted Google %d times, want 0", n)
		}
	})

	t.Run("allowed redirect keeps error redirect behavior", func(t *testing.T) {
		h, _, _ := newRedirectTestHandler(t, app, []any{"https://app.example.com/auth/done"})
		state, err := signState([]byte(redirectTestSecret), "https://app.example.com/auth/done")
		if err != nil {
			t.Fatal(err)
		}
		rec := serveGoogle(h, "/"+app+"/auth/google/callback?error=access_denied&state="+url.QueryEscape(state))
		if rec.Code != http.StatusFound {
			t.Fatalf("status = %d, want 302", rec.Code)
		}
		if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "https://app.example.com/auth/done#error=") {
			t.Fatalf("Location = %q, want allowed redirect with #error=", loc)
		}
	})

	t.Run("allowed redirect proceeds to code exchange", func(t *testing.T) {
		h, tr, _ := newRedirectTestHandler(t, app, []any{"https://app.example.com/auth/done"})
		state, err := signState([]byte(redirectTestSecret), "https://app.example.com/auth/done")
		if err != nil {
			t.Fatal(err)
		}
		rec := serveGoogle(h, "/"+app+"/auth/google/callback?code=abc&state="+url.QueryEscape(state))
		if n := tr.calls.Load(); n != 1 {
			t.Fatalf("callback contacted Google %d times, want 1 (exchange attempted)", n)
		}
		// The fake transport fails, so the handler reports the failure to
		// the allowed redirect.
		if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "https://app.example.com/auth/done#error=") {
			t.Fatalf("Location = %q, want allowed redirect with #error=", loc)
		}
	})
}

// googleTokenTransport answers Google's token endpoint with a token
// response whose id_token carries the given subject and email.
type googleTokenTransport struct{ sub, email string }

func (g googleTokenTransport) RoundTrip(*http.Request) (*http.Response, error) {
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"sub":%q,"email":%q}`, g.sub, g.email)))
	body := fmt.Sprintf(`{"access_token":"at","token_type":"Bearer","expires_in":3600,"id_token":"e30.%s.sig"}`, payload)
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

// The success path: an allowed redirect gets the app JWT in the fragment
// (query preserved), and the token identifies the signed-in end user.
func TestGoogleCallback_DeliversTokenToAllowedRedirect(t *testing.T) {
	const app = testSchema // _auth_users lives in the shared test schema
	for _, tc := range []struct {
		name, redirect, wantPrefix string
	}{
		{"https", "https://app.example.com/auth/done", "https://app.example.com/auth/done#token="},
		{"query preserved", "https://app.example.com/auth/done?next=%2Fhome", "https://app.example.com/auth/done?next=%2Fhome#token="},
		{"loopback", "http://127.0.0.1:53127/cb/Zx9_aB-3", "http://127.0.0.1:53127/cb/Zx9_aB-3#token="},
	} {
		t.Run(tc.name, func(t *testing.T) {
			email := "happy-" + strings.ReplaceAll(tc.name, " ", "-") + "@test.com"
			h, _, _ := newRedirectTestHandlerWithPool(t, app, []any{
				"https://app.example.com/auth/done", "http://127.0.0.1:*/cb/*",
			}, testPool)
			h.httpClient = &http.Client{Transport: googleTokenTransport{sub: "g-" + tc.name, email: email}}
			state, err := signState([]byte(redirectTestSecret), tc.redirect)
			if err != nil {
				t.Fatal(err)
			}
			rec := serveGoogle(h, "/"+app+"/auth/google/callback?code=abc&state="+url.QueryEscape(state))
			if rec.Code != http.StatusFound {
				t.Fatalf("status = %d, want 302 (body %q)", rec.Code, rec.Body.String())
			}
			loc := rec.Header().Get("Location")
			if !strings.HasPrefix(loc, tc.wantPrefix) {
				t.Fatalf("Location = %q, want prefix %q", loc[:min(len(loc), 80)], tc.wantPrefix)
			}
			fragment, err := url.ParseQuery(loc[strings.Index(loc, "#")+1:])
			if err != nil {
				t.Fatalf("parse fragment: %v", err)
			}
			token := fragment.Get("token")
			claims, err := ParseUserJWT([]byte(redirectTestSecret), token)
			if err != nil {
				t.Fatalf("delivered token does not parse as a user token: %v", err)
			}
			if claims.Email != email || claims.App != app || claims.Subject == "" {
				t.Fatalf("claims = %+v, want email %q app %q and a user id", claims, email, app)
			}
		})
	}
}

// A deactivated user must not get a token through Google, whether the
// account is found by google_id or by email (first Google sign-in).
func TestGoogleCallback_DeactivatedUserGetsNoToken(t *testing.T) {
	const app = testSchema
	const redirect = "https://app.example.com/auth/done"
	for _, tc := range []struct {
		name, email, sub string
		linked           bool
	}{
		{"linked google_id", "inactive-linked@test.com", "g-inactive-linked", true},
		{"email match only", "inactive-email@test.com", "g-inactive-email", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var googleID *string
			if tc.linked {
				googleID = &tc.sub
			}
			if _, err := testPool.Exec(context.Background(),
				`INSERT INTO `+testSchema+`."_auth_users" (email, password_hash, google_id, active) VALUES ($1, '', $2, false)`,
				tc.email, googleID,
			); err != nil {
				t.Fatalf("insert user: %v", err)
			}

			h, _, _ := newRedirectTestHandlerWithPool(t, app, []any{redirect}, testPool)
			h.httpClient = &http.Client{Transport: googleTokenTransport{sub: tc.sub, email: tc.email}}
			state, err := signState([]byte(redirectTestSecret), redirect)
			if err != nil {
				t.Fatal(err)
			}
			rec := serveGoogle(h, "/"+app+"/auth/google/callback?code=abc&state="+url.QueryEscape(state))

			want := redirect + "#error=" + url.QueryEscape("account is deactivated")
			if loc := rec.Header().Get("Location"); loc != want {
				t.Fatalf("Location = %q, want %q", loc[:min(len(loc), 80)], want)
			}

			var touched bool
			if err := testPool.QueryRow(context.Background(),
				`SELECT last_sign_in_at IS NOT NULL OR google_id IS DISTINCT FROM $2 FROM `+testSchema+`."_auth_users" WHERE email = $1`,
				tc.email, googleID,
			).Scan(&touched); err != nil {
				t.Fatalf("read user: %v", err)
			}
			if touched {
				t.Fatal("deactivated user row was modified")
			}
		})
	}
}

// Google sign-in opens a session like email login does (#76): both delivery
// formats carry a refresh token, the JWT names the session, and /refresh
// works even for an app with no email provider.
func TestGoogleCallback_OpensRefreshableSession(t *testing.T) {
	const app = testSchema
	const redirect = "https://app.example.com/auth/done"

	for _, tc := range []struct{ name, redirect string }{
		{"redirect fragment", redirect},
		{"json", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub := "g-session-" + tc.name
			email := "session-" + strings.ReplaceAll(tc.name, " ", "-") + "@test.com"
			h, _, reg := newRedirectTestHandlerWithPool(t, app, []any{redirect}, testPool)
			h.httpClient = &http.Client{Transport: googleTokenTransport{sub: sub, email: email}}
			state, err := signState([]byte(redirectTestSecret), tc.redirect)
			if err != nil {
				t.Fatal(err)
			}
			rec := serveGoogle(h, "/"+app+"/auth/google/callback?code=abc&state="+url.QueryEscape(state))

			var token, refresh string
			if tc.redirect == "" {
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200 (%s)", rec.Code, rec.Body.String())
				}
				body := decodeJSON(t, rec.Body)
				token, _ = body["token"].(string)
				refresh, _ = body["refresh_token"].(string)
			} else {
				loc := rec.Header().Get("Location")
				fragment, err := url.ParseQuery(loc[strings.Index(loc, "#")+1:])
				if err != nil {
					t.Fatalf("parse fragment: %v", err)
				}
				token, refresh = fragment.Get("token"), fragment.Get("refresh_token")
			}
			if token == "" || refresh == "" {
				t.Fatalf("token and refresh_token are required (token %t, refresh %t)", token != "", refresh != "")
			}

			claims, err := ParseUserJWT([]byte(redirectTestSecret), token)
			if err != nil {
				t.Fatalf("parse token: %v", err)
			}
			var sessionID string
			if err := testPool.QueryRow(context.Background(),
				`SELECT id FROM `+testSchema+`."_auth_sessions" WHERE refresh_token = $1`, refresh,
			).Scan(&sessionID); err != nil {
				t.Fatalf("session row: %v", err)
			}
			if claims.SessionID != sessionID {
				t.Fatalf("sid = %q, want %q", claims.SessionID, sessionID)
			}

			router := chi.NewRouter()
			router.Post("/{app}/auth/refresh", New(testPool, reg).Refresh)
			req := httptest.NewRequest(http.MethodPost, "/"+app+"/auth/refresh", jsonBody(map[string]any{"refresh_token": refresh}))
			refreshRec := httptest.NewRecorder()
			router.ServeHTTP(refreshRec, req)
			if refreshRec.Code != http.StatusOK {
				t.Fatalf("refresh status = %d, want 200 (%s)", refreshRec.Code, refreshRec.Body.String())
			}
			rotated := decodeJSON(t, refreshRec.Body)
			if rotated["refresh_token"] == refresh || rotated["refresh_token"] == nil {
				t.Fatal("refresh_token was not rotated")
			}
			newToken, _ := rotated["token"].(string)
			newClaims, err := ParseUserJWT([]byte(redirectTestSecret), newToken)
			if err != nil || newClaims.SessionID != sessionID {
				t.Fatalf("refreshed token must keep sid %q (err %v)", sessionID, err)
			}
		})
	}
}
