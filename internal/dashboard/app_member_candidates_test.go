package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// The Add member drawer of an app admin who is not a superadmin was empty: it listed users through
// GET /users, which is superadmin-only, although POST .../members lets an app admin add members.
// member-candidates gives the same choice, scoped to one app and limited to id, name and email.
func TestListAppMemberCandidates(t *testing.T) {
	pool, h, actors, backendAppID, frontendAppID := appMembersHandlerTestPool(t)
	defer pool.Close()

	get := func(axis, appID string, actor *DashboardUser) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/dashboard/api/"+axis+"/"+appID+"/member-candidates", nil)
		req = withUser(req, actor)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", appID)
		req = req.WithContext(withCtx(req, rctx))
		w := httptest.NewRecorder()
		h.ListAppMemberCandidates(w, req)
		return w
	}
	decode := func(w *httptest.ResponseRecorder) []map[string]any {
		t.Helper()
		var resp struct {
			Candidates []map[string]any `json:"candidates"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v (%s)", err, w.Body.String())
		}
		return resp.Candidates
	}

	for _, tc := range []struct{ axis, appID string }{{"apps", backendAppID}, {"frontend-apps", frontendAppID}} {
		// An app admin who is not a superadmin, and a superadmin, both see the candidates.
		for _, who := range []string{"appadmin", "super"} {
			w := get(tc.axis, tc.appID, actors[who])
			if w.Code != http.StatusOK {
				t.Fatalf("%s %s: %d %s", tc.axis, who, w.Code, w.Body.String())
			}
			ids := map[string]map[string]any{}
			for _, c := range decode(w) {
				ids[c["id"].(string)] = c
			}
			// Members are not candidates; people who are not members are.
			for _, member := range []string{"appadmin", "appeditor", "appviewer", "loner"} {
				if _, found := ids[actors[member].ID]; found {
					t.Errorf("%s %s: member %s listed as a candidate", tc.axis, who, member)
				}
			}
			out, ok := ids[actors["outsider"].ID]
			if !ok {
				t.Fatalf("%s %s: outsider (not a member) is not a candidate", tc.axis, who)
			}
			if out["email"] != actors["outsider"].Email || out["name"] != actors["outsider"].Name {
				t.Errorf("%s %s: outsider = %v", tc.axis, who, out)
			}
			// Narrow on purpose: no role, sign-in method or creation date.
			for key := range out {
				if key != "id" && key != "name" && key != "email" {
					t.Errorf("%s %s: unexpected field %q in a candidate", tc.axis, who, key)
				}
			}
		}

		// Everyone else is refused and no identity reaches them.
		for _, who := range []string{"appeditor", "appviewer", "outsider", "admin", "auditor"} {
			w := get(tc.axis, tc.appID, actors[who])
			if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "@example.com") {
				t.Errorf("%s %s: %d %s, want 403 with no identities", tc.axis, who, w.Code, w.Body.String())
			}
		}
	}

	// An app that does not exist answers 403, the same as the members list (no existence leak).
	if w := get("apps", "00000000-0000-0000-0000-00000000dead", actors["appadmin"]); w.Code != http.StatusForbidden {
		t.Errorf("unknown app: %d %s, want 403", w.Code, w.Body.String())
	}
}

// Once a candidate is added they stop being a candidate (the drawer refreshes after an add).
func TestListAppMemberCandidates_AddedUserLeavesTheList(t *testing.T) {
	pool, h, actors, backendAppID, _ := appMembersHandlerTestPool(t)
	defer pool.Close()

	list := func() map[string]bool {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/dashboard/api/apps/"+backendAppID+"/member-candidates", nil)
		req = withUser(req, actors["appadmin"])
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", backendAppID)
		req = req.WithContext(withCtx(req, rctx))
		w := httptest.NewRecorder()
		h.ListAppMemberCandidates(w, req)
		var resp struct {
			Candidates []struct {
				ID string `json:"id"`
			} `json:"candidates"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%d %s %v", w.Code, w.Body.String(), err)
		}
		m := map[string]bool{}
		for _, c := range resp.Candidates {
			m[c.ID] = true
		}
		return m
	}

	target := actors["outsider"].ID
	if !list()[target] {
		t.Fatal("outsider should be a candidate before being added")
	}
	if _, err := AddAppMember(t.Context(), pool, AppRef{BackendAppID: backendAppID}, target, AppRoleViewer); err != nil {
		t.Fatalf("AddAppMember: %v", err)
	}
	if list()[target] {
		t.Error("an added member is still listed as a candidate")
	}
}
