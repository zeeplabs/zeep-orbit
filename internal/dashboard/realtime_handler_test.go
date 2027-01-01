package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/zeeplabs/zeep-orbit/internal/realtime"
)

type realtimeAPI struct {
	t      *testing.T
	h      *Handler
	appID  string
	actors map[string]*DashboardUser
}

func newRealtimeAPI(t *testing.T) *realtimeAPI {
	pool, h, actors, appID, _ := appsHandlerTestPool(t)
	t.Cleanup(pool.Close)
	return &realtimeAPI{t: t, h: h, appID: appID, actors: actors}
}

func (a *realtimeAPI) call(actor string, handler http.HandlerFunc, ruleID, body string) (int, string) {
	req := withUser(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)), a.actors[actor])
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", a.appID)
	if ruleID != "" {
		rctx.URLParams.Add("ruleId", ruleID)
	}
	w := httptest.NewRecorder()
	handler(w, req.WithContext(withCtx(req, rctx)))
	return w.Code, w.Body.String()
}

func (a *realtimeAPI) ok(status int, handler http.HandlerFunc, ruleID, body string, out any) {
	a.t.Helper()
	code, got := a.call("appadmin", handler, ruleID, body)
	if code != status {
		a.t.Fatalf("status %d, want %d: %s", code, status, got)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(got), out); err != nil {
			a.t.Fatalf("decode %s: %v", got, err)
		}
	}
}

const publicRule = `{"pattern":"room:*","actions":["join","publish"],"public":true}`

func TestRealtimeAPIRequiresManager(t *testing.T) {
	a := newRealtimeAPI(t)
	h := a.h
	endpoints := map[string]http.HandlerFunc{
		"get": h.GetRealtime, "put": h.UpdateRealtime, "templates": h.ListRealtimeTemplates,
		"list": h.ListRealtimeRules, "create": h.CreateRealtimeRule, "update": h.UpdateRealtimeRule, "delete": h.DeleteRealtimeRule,
	}
	for name, handler := range endpoints {
		for actor, want := range map[string]int{"appeditor": 403, "appviewer": 403, "outsider": 404} {
			if code, body := a.call(actor, handler, "00000000-0000-0000-0000-000000000000", publicRule); code != want {
				t.Errorf("%s by %s: %d %s, want %d", name, actor, code, body, want)
			}
		}
	}
}

type realtimeView struct {
	Enabled        bool           `json:"enabled"`
	AllowedOrigins []string       `json:"allowed_origins"`
	Quotas         map[string]int `json:"quotas"`
	Installation   RealtimeStatus `json:"installation"`
}

// RT-02: a present key replaces, so an empty value clears; an absent one keeps.
func TestRealtimeSettingsAPI(t *testing.T) {
	a := newRealtimeAPI(t)
	var v realtimeView
	get := func() realtimeView {
		t.Helper()
		v = realtimeView{}
		a.ok(200, a.h.GetRealtime, "", "", &v)
		return v
	}

	got := get()
	if got.Enabled || got.AllowedOrigins == nil || len(got.AllowedOrigins) != 0 || got.Quotas == nil || len(got.Quotas) != 0 {
		t.Fatalf("defaults %+v", got)
	}
	if got.Installation.Enabled || got.Installation.Available || got.Installation.Limits != (realtime.Quotas{}).WithDefaults() {
		t.Fatalf("without a hub %+v", got.Installation)
	}
	a.h.SetRealtimeStatus(func() RealtimeStatus {
		return RealtimeStatus{Enabled: true, Limits: realtime.Quotas{Connections: 5}.WithDefaults()}
	})
	if got := get(); !got.Installation.Enabled || got.Installation.Available {
		t.Fatalf("status %+v", got.Installation)
	}

	a.ok(200, a.h.UpdateRealtime, "", `{"enabled":true,"allowed_origins":["https://App.Example.com/","http://localhost:3000"],"quotas":{"connections":5}}`, &v)
	want := []string{"https://app.example.com", "http://localhost:3000"}
	if !v.Enabled || !slices.Equal(v.AllowedOrigins, want) || v.Quotas["connections"] != 5 {
		t.Fatalf("saved %+v", v)
	}
	a.ok(200, a.h.UpdateRealtime, "", `{"enabled":false}`, nil)
	if got := get(); got.Enabled || !slices.Equal(got.AllowedOrigins, want) || got.Quotas["connections"] != 5 {
		t.Fatalf("absent keys changed: %+v", got)
	}
	a.ok(200, a.h.UpdateRealtime, "", `{}`, nil)
	a.ok(200, a.h.UpdateRealtime, "", `{"allowed_origins":[],"quotas":{}}`, nil)
	if got := get(); len(got.AllowedOrigins) != 0 || len(got.Quotas) != 0 {
		t.Fatalf("not cleared: %+v", got)
	}

	for _, bad := range []string{
		``, `[]`, `null`, `{"other":1}`, `{"enabled":null}`, `{"enabled":"yes"}`,
		`{"allowed_origins":["*"]}`, `{"allowed_origins":["https://*.example.com"]}`,
		`{"allowed_origins":["https://a.com/path"]}`, `{"allowed_origins":["https://u@a.com"]}`,
		`{"allowed_origins":["https://a.com?x=1"]}`, `{"allowed_origins":["ftp://a.com"]}`,
		`{"allowed_origins":["a.com"]}`, `{"allowed_origins":["null"]}`, `{"allowed_origins":null}`,
		`{"quotas":{"connections":6}}`, `{"quotas":{"connections":0}}`, `{"quotas":{"other":1}}`,
		`{"quotas":{"connections":"1"}}`, `{"quotas":null}`,
		`{"enabled":true,"quotas":{"connections":6}}`,
	} {
		if code, body := a.call("appadmin", a.h.UpdateRealtime, "", bad); code != 400 {
			t.Errorf("%s: %d %s", bad, code, body)
		}
	}
	if got := get(); got.Enabled {
		t.Fatal("a refused request changed the settings")
	}
}

type ruleView struct {
	ID         string   `json:"id"`
	Pattern    string   `json:"pattern"`
	Actions    []string `json:"actions"`
	Principals []string `json:"principals"`
	Roles      []string `json:"roles"`
	Public     bool     `json:"public"`
}

func TestRealtimeRulesAPI(t *testing.T) {
	a := newRealtimeAPI(t)
	list := func() []ruleView {
		t.Helper()
		var out struct {
			Rules []ruleView `json:"rules"`
		}
		a.ok(200, a.h.ListRealtimeRules, "", "", &out)
		if out.Rules == nil {
			t.Fatal("rules is not a list")
		}
		return out.Rules
	}
	list()

	var created ruleView
	a.ok(201, a.h.CreateRealtimeRule, "", publicRule, &created)
	if created.ID == "" || !slices.Equal(created.Principals, []string{"user"}) || created.Roles == nil {
		t.Fatalf("created %+v", created)
	}
	if code, body := a.call("appadmin", a.h.CreateRealtimeRule, "", `{"pattern":"x","actions":["join"]}`); code != 400 || !strings.Contains(body, "exactly one of") {
		t.Fatalf("no scope: %d %s", code, body)
	}
	for _, bad := range []string{``, `{"pattern":"x","actions":["join"],"public":true,"extra":1}`} {
		if code, body := a.call("appadmin", a.h.CreateRealtimeRule, "", bad); code != 400 {
			t.Errorf("%s: %d %s", bad, code, body)
		}
	}

	a.ok(200, a.h.UpdateRealtimeRule, created.ID, `{"pattern":"staff:*","actions":["join"],"roles":["admin"]}`, nil)
	if got := list(); len(got) != 1 || got[0].Pattern != "staff:*" || got[0].Public || !slices.Equal(got[0].Roles, []string{"admin"}) {
		t.Fatalf("updated %+v", got)
	}
	for _, id := range []string{"00000000-0000-0000-0000-000000000000", "not-a-uuid"} {
		if code, body := a.call("appadmin", a.h.UpdateRealtimeRule, id, publicRule); code != 404 {
			t.Errorf("update %s: %d %s", id, code, body)
		}
		if code, body := a.call("appadmin", a.h.DeleteRealtimeRule, id, ""); code != 404 {
			t.Errorf("delete %s: %d %s", id, code, body)
		}
	}
	a.ok(204, a.h.DeleteRealtimeRule, created.ID, "", nil)
	if got := list(); len(got) != 0 {
		t.Fatalf("not deleted %+v", got)
	}
	a.ok(200, a.h.UpdateRealtime, "", `{"enabled":true}`, nil)

	var actions []string
	rows, err := a.h.pool.Query(context.Background(),
		`SELECT action FROM zeep_system.audit_log WHERE resource_id = $1 AND action LIKE 'app.realtime.%' ORDER BY action`, a.appID)
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var action string
		if err := rows.Scan(&action); err != nil {
			t.Fatal(err)
		}
		actions = append(actions, action)
	}
	wantActions := []string{"app.realtime.rule.create", "app.realtime.rule.delete", "app.realtime.rule.update", "app.realtime.update"}
	if !slices.Equal(actions, wantActions) {
		t.Fatalf("audit %v", actions)
	}
}

// RT-17: every template is a rule set that can be saved and does what it says.
func TestRealtimeTemplates(t *testing.T) {
	a := newRealtimeAPI(t)
	var out struct {
		Templates []struct {
			ID    string            `json:"id"`
			Rules []json.RawMessage `json:"rules"`
		} `json:"templates"`
	}
	a.ok(200, a.h.ListRealtimeTemplates, "", "", &out)
	var ids []string
	policies := map[string]realtime.Policy{}
	for _, tpl := range out.Templates {
		ids = append(ids, tpl.ID)
		var rules []realtime.Rule
		for _, raw := range tpl.Rules {
			var created ruleView
			a.ok(201, a.h.CreateRealtimeRule, "", string(raw), &created)
			var in ruleInput
			if err := json.Unmarshal(raw, &in); err != nil {
				t.Fatal(err)
			}
			rules = append(rules, in.rule())
		}
		policy, err := realtime.CompileRules(rules)
		if err != nil {
			t.Fatalf("%s: %v", tpl.ID, err)
		}
		policies[tpl.ID] = policy
	}
	if !slices.Equal(ids, []string{"own_channel", "role", "public", "service_to_user"}) {
		t.Fatalf("templates %v", ids)
	}
	user := realtime.Principal{Kind: realtime.PrincipalUser, UserID: "u1", Role: "member"}
	service := realtime.Principal{Kind: realtime.PrincipalService}
	p := policies["service_to_user"]
	if !p.Allows(service, "notify:u1", realtime.ActionPublish) || !p.Allows(service, "notify:u1", realtime.ActionJoin) {
		t.Error("the service cannot publish to the user")
	}
	if !p.Allows(user, "notify:u1", realtime.ActionSubscribe) || p.Allows(user, "notify:u2", realtime.ActionJoin) || p.Allows(user, "notify:u1", realtime.ActionPublish) {
		t.Error("the user is not limited to reading their own channel")
	}
}
