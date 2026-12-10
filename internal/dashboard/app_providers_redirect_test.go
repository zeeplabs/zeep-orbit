package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/registry"
	"go.uber.org/zap"
)

func TestValidateAuthProviders(t *testing.T) {
	tests := []struct {
		name      string
		in        string
		wantErr   string // substring; "" = no error
		wantList  []string
		checkList bool
	}{
		{name: "no google provider", in: `{"github":{"enabled":true}}`},
		{name: "google without allowlist", in: `{"google":{"enabled":true,"client_id":"x"}}`},
		{name: "null allowlist", in: `{"google":{"redirect_allowlist":null}}`},
		{name: "empty allowlist kept empty", in: `{"google":{"redirect_allowlist":[]}}`, wantList: []string{}, checkList: true},
		{
			name:      "valid list normalized and deduped",
			in:        `{"google":{"redirect_allowlist":[" HTTPS://App.Example.com/x ","https://app.example.com:443/x","http://127.0.0.1:*/cb/*"]}}`,
			wantList:  []string{"https://app.example.com/x", "http://127.0.0.1:*/cb/*"},
			checkList: true,
		},
		{name: "http non-loopback", in: `{"google":{"redirect_allowlist":["http://evil.example/"]}}`, wantErr: `invalid redirect_allowlist entry "http://evil.example/"`},
		{name: "host wildcard", in: `{"google":{"redirect_allowlist":["https://*.example.com/"]}}`, wantErr: "invalid redirect_allowlist entry"},
		{name: "not an array", in: `{"google":{"redirect_allowlist":"https://app.example.com/"}}`, wantErr: "redirect_allowlist must be an array of strings"},
		{name: "non-string item", in: `{"google":{"redirect_allowlist":[42]}}`, wantErr: "redirect_allowlist must be an array of strings"},
		{name: "too many entries", in: `{"google":{"redirect_allowlist":[` + strings.Repeat(`"https://a.example.com/",`, 20) + `"https://a.example.com/"]}}`, wantErr: "at most 20 entries"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := validateAuthProviders(json.RawMessage(tt.in))
			if tt.wantErr != "" {
				var valErr *ValidationError
				if err == nil || !errors.As(err, &valErr) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want *ValidationError containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tt.checkList {
				return
			}
			var decoded map[string]map[string]any
			if err := json.Unmarshal(out, &decoded); err != nil {
				t.Fatal(err)
			}
			raw, _ := decoded["google"]["redirect_allowlist"].([]any)
			got := make([]string, 0, len(raw))
			for _, v := range raw {
				got = append(got, v.(string))
			}
			if strings.Join(got, "|") != strings.Join(tt.wantList, "|") {
				t.Fatalf("redirect_allowlist = %v, want %v", got, tt.wantList)
			}
		})
	}
}

func TestValidateAuthProviders_KeepsOtherFields(t *testing.T) {
	out, err := validateAuthProviders(json.RawMessage(`{"google":{"enabled":true,"client_id":"id","client_secret":"s","allowed_domains":["example.com"],"redirect_allowlist":["https://app.example.com/x"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]map[string]any
	_ = json.Unmarshal(out, &decoded)
	g := decoded["google"]
	if g["client_secret"] != "s" || g["client_id"] != "id" || g["enabled"] != true {
		t.Fatalf("other fields changed: %+v", g)
	}
}

func TestRedactAuthProviderSecrets_KeepsRedirectAllowlist(t *testing.T) {
	out := redactAuthProviderSecrets(json.RawMessage(`{"google":{"enabled":true,"client_secret":"s","redirect_allowlist":["https://app.example.com/x"]}}`))
	var decoded map[string]map[string]any
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded["google"]["client_secret"]; ok {
		t.Fatalf("client_secret leaked: %s", out)
	}
	list, _ := decoded["google"]["redirect_allowlist"].([]any)
	if len(list) != 1 || list[0] != "https://app.example.com/x" {
		t.Fatalf("redirect_allowlist not exposed: %s", out)
	}
}

// --- integration (real Postgres via TEST_DATABASE_URL) ---

type storedAppState struct {
	authEmail bool
	google    map[string]any
}

func readStoredApp(t *testing.T, ctx context.Context, h *Handler, appID string) storedAppState {
	t.Helper()
	var raw []byte
	var st storedAppState
	if err := h.pool.QueryRow(ctx, `SELECT auth_email_enabled, COALESCE(auth_providers, '{}') FROM zeep_system.apps WHERE id = $1`, appID).Scan(&st.authEmail, &raw); err != nil {
		t.Fatalf("read app: %v", err)
	}
	var providers map[string]map[string]any
	if err := json.Unmarshal(raw, &providers); err != nil {
		t.Fatalf("unmarshal providers: %v", err)
	}
	st.google = providers["google"]
	return st
}

func putApp(t *testing.T, h *Handler, user *DashboardUser, appID string, authEmail bool, providers string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(AppRequestBody{
		Name:             "test-app",
		AuthEmailEnabled: authEmail,
		AuthProviders:    json.RawMessage(providers),
	})
	req := httptest.NewRequest(http.MethodPut, "/dashboard/api/apps/"+appID, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = withUser(req, user)
	req = withChiParams(req, map[string]string{"id": appID})
	rr := httptest.NewRecorder()
	h.UpdateApp(rr, req)
	return rr
}

func allowlistOf(st storedAppState) []string {
	raw, ok := st.google["redirect_allowlist"].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		out = append(out, v.(string))
	}
	return out
}

func TestUpdateAppHandler_RedirectAllowlist(t *testing.T) {
	pool := appsStoreTestPool(t)
	ctx := context.Background()
	appID := appsStoreTestApp(t, pool)
	h := NewHandler(pool, registry.New(), zap.NewNop())
	user := &DashboardUser{ID: testUser(t, pool, "redirect-admin@example.com", "superadmin"), Role: "superadmin"}

	if err := UpdateAppAuthProvidersRaw(ctx, pool, appID, json.RawMessage(
		`{"google":{"enabled":true,"client_id":"cid","client_secret":"keep-me","redirect_url":"https://example.com/cb"}}`,
	)); err != nil {
		t.Fatalf("seed: %v", err)
	}
	before := readStoredApp(t, ctx, h, appID)

	// Invalid entry: 400, and nothing at all is written (not even the
	// auth_email_enabled flip carried by the same request).
	rr := putApp(t, h, user, appID, !before.authEmail,
		`{"google":{"enabled":true,"client_id":"cid","client_secret":"","redirect_allowlist":["http://evil.example/"]}}`)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), `invalid redirect_allowlist entry`) {
		t.Fatalf("invalid entry: status = %d body = %s, want 400 with message", rr.Code, rr.Body.String())
	}
	after := readStoredApp(t, ctx, h, appID)
	if after.authEmail != before.authEmail || after.google["redirect_allowlist"] != nil {
		t.Fatalf("rejected request changed the app: before=%+v after=%+v", before, after)
	}

	// Valid list: stored normalized, client_secret survives.
	rr = putApp(t, h, user, appID, before.authEmail,
		`{"google":{"enabled":true,"client_id":"cid","client_secret":"","redirect_allowlist":["HTTPS://App.Example.com/x","http://127.0.0.1:*/cb/*"]}}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("valid list: status = %d body = %s", rr.Code, rr.Body.String())
	}
	st := readStoredApp(t, ctx, h, appID)
	if got := strings.Join(allowlistOf(st), "|"); got != "https://app.example.com/x|http://127.0.0.1:*/cb/*" {
		t.Fatalf("stored allowlist = %q", got)
	}
	if st.google["client_secret"] != "keep-me" {
		t.Fatalf("client_secret lost: %+v", st.google)
	}
	if !strings.Contains(rr.Body.String(), "redirect_allowlist") {
		t.Fatalf("response should expose redirect_allowlist, body = %s", rr.Body.String())
	}

	// Key omitted: stored list kept.
	rr = putApp(t, h, user, appID, before.authEmail,
		`{"google":{"enabled":true,"client_id":"cid","client_secret":""}}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("omitted key: status = %d body = %s", rr.Code, rr.Body.String())
	}
	if got := allowlistOf(readStoredApp(t, ctx, h, appID)); len(got) != 2 {
		t.Fatalf("omitted key should keep stored list, got %v", got)
	}

	// Explicit [] clears.
	rr = putApp(t, h, user, appID, before.authEmail,
		`{"google":{"enabled":true,"client_id":"cid","client_secret":"","redirect_allowlist":[]}}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("clear: status = %d body = %s", rr.Code, rr.Body.String())
	}
	st = readStoredApp(t, ctx, h, appID)
	if got := allowlistOf(st); got == nil || len(got) != 0 {
		t.Fatalf("explicit [] should clear the list, got %#v", st.google["redirect_allowlist"])
	}
}

func TestUpdateAppAuthProviders_RejectsInvalidRedirectAllowlist(t *testing.T) {
	pool := appsStoreTestPool(t)
	ctx := context.Background()
	appID := appsStoreTestApp(t, pool)
	user := &DashboardUser{ID: testUser(t, pool, "redirect-admin2@example.com", "superadmin"), Role: "superadmin"}

	err := UpdateAppAuthProviders(ctx, pool, appID, user, json.RawMessage(
		`{"google":{"enabled":true,"client_id":"cid","redirect_allowlist":["https://app.example.com:*/cb"]}}`))
	var valErr *ValidationError
	if !errors.As(err, &valErr) {
		t.Fatalf("err = %v, want *ValidationError", err)
	}

	if err := UpdateAppAuthProviders(ctx, pool, appID, user, json.RawMessage(
		`{"google":{"enabled":true,"client_id":"cid","redirect_allowlist":["https://App.example.com/ok"]}}`)); err != nil {
		t.Fatalf("valid list: %v", err)
	}
	h := &Handler{pool: pool}
	if got := allowlistOf(readStoredApp(t, ctx, h, appID)); len(got) != 1 || got[0] != "https://app.example.com/ok" {
		t.Fatalf("stored allowlist = %v", got)
	}
}

func TestCreateAppForUser_InvalidRedirectAllowlistCreatesNothing(t *testing.T) {
	pool := appsStoreTestPool(t)
	ctx := context.Background()
	h := NewHandler(pool, registry.New(), zap.NewNop())
	user := &DashboardUser{ID: testUser(t, pool, "redirect-creator@example.com", "superadmin"), Role: "superadmin"}

	const name = "redirect-allowlist-create"
	_, err := h.CreateAppForUser(ctx, user, AppRequestBody{
		Name:          name,
		AuthProviders: json.RawMessage(`{"google":{"enabled":true,"client_id":"cid","redirect_allowlist":["javascript:alert(1)"]}}`),
	}, "127.0.0.1")
	var valErr *ValidationError
	if !errors.As(err, &valErr) {
		t.Fatalf("err = %v, want *ValidationError", err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM zeep_system.apps WHERE name = $1`, name).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("app was created despite invalid redirect_allowlist (count=%d)", count)
	}
}
