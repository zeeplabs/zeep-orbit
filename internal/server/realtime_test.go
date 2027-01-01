package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	jwtlib "github.com/golang-jwt/jwt/v5"
	"go.uber.org/zap"

	"github.com/zeeplabs/zeep-orbit/internal/auth"
	"github.com/zeeplabs/zeep-orbit/internal/config"
	"github.com/zeeplabs/zeep-orbit/internal/dashboard"
	"github.com/zeeplabs/zeep-orbit/internal/provisioner"
	"github.com/zeeplabs/zeep-orbit/internal/realtime"
	"github.com/zeeplabs/zeep-orbit/internal/registry"
)

const realtimeSecret = "realtime-secret-realtime-secret-32"

func realtimeRegistry() *registry.Registry {
	reg := registry.New()
	app := &registry.App{Config: config.AppConfig{Name: "rtapp"}, Realtime: &realtime.AppConfig{Enabled: true}}
	app.Config.Auth.JWTSecret = realtimeSecret
	reg.Register(app)
	return reg
}

func realtimeServer(t *testing.T, cfg RealtimeConfig) *httptest.Server {
	t.Helper()
	s, err := New(realtimeRegistry(), nil, 0, WithRealtime(cfg))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(s.Router())
	// Like the real server, only far shorter: an upgraded connection must not
	// inherit them.
	ts.Config.ReadTimeout, ts.Config.WriteTimeout = 200*time.Millisecond, 200*time.Millisecond
	ts.Start()
	t.Cleanup(ts.Close)
	return ts
}

func realtimeDial(t *testing.T, url, token string) (*websocket.Conn, int, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		Subprotocols: []string{realtime.Subprotocol},
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + token}},
	})
	status := 0
	if resp != nil {
		status = resp.StatusCode
	}
	if c != nil {
		t.Cleanup(func() { c.CloseNow() })
	}
	return c, status, err
}

func TestRealtimeThroughRouter(t *testing.T) {
	ts := realtimeServer(t, RealtimeConfig{Enabled: true})
	token, err := auth.IssueSessionJWT([]byte(realtimeSecret), "u1", "a@b.co", "rtapp", "member", "s1")
	if err != nil {
		t.Fatal(err)
	}

	c, _, err := realtimeDial(t, ts.URL+"/rtapp/_realtime", token)
	if err != nil {
		t.Fatalf("upgrade through the router: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, data, err := c.Read(ctx); err != nil || !strings.Contains(string(data), `"auth_ok"`) {
		t.Fatalf("auth_ok: %s %v", data, err)
	}
	reading := c.CloseRead(ctx)
	time.Sleep(500 * time.Millisecond)
	if err := c.Ping(reading); err != nil {
		t.Fatalf("connection did not outlive the server timeouts: %v", err)
	}

	odd, _ := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, jwtlib.MapClaims{
		"sub": "u1", "sid": "s1", "token_type": "preview",
	}).SignedString([]byte(realtimeSecret))
	if _, status, err := realtimeDial(t, ts.URL+"/rtapp/_realtime", odd); err == nil || status != http.StatusUnauthorized {
		t.Errorf("unknown token type: status %d, err %v", status, err)
	}

	// A table called "realtime" is still a REST table.
	resp, err := http.Get(ts.URL + "/rtapp/realtime")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET /rtapp/realtime = %d, want the REST 401", resp.StatusCode)
	}
}

func TestRealtimeOffByDefault(t *testing.T) {
	s, err := New(realtimeRegistry(), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.Router().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/rtapp/_realtime", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

// A client that wrongly puts its token in the URL must not get it logged.
func TestLogMiddlewareRealtimeQuery(t *testing.T) {
	buf := dashboard.NewRingBuffer(10)
	handler := logMiddleware(zap.NewNop(), buf)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusSwitchingProtocols)
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/rtapp/_realtime?token=secret-marker", nil))
	e := buf.Recent(1, "", nil)[0]
	if e.Query != "" || e.Status != http.StatusSwitchingProtocols || e.Path != "/rtapp/_realtime" {
		t.Fatalf("entry = %+v", e)
	}
}

func TestRealtimeConfigFromEnv(t *testing.T) {
	set := func(enabled, hops, size string) {
		t.Setenv("REALTIME_ENABLED", enabled)
		t.Setenv("REALTIME_TRUSTED_PROXY_HOPS", hops)
		t.Setenv("REALTIME_MAX_MESSAGE_BYTES", size)
	}
	t.Setenv("REALTIME_MAX_CONNECTIONS_PER_APP", "")
	set("", "", "")
	if c, err := RealtimeConfigFromEnv(); err != nil || c != (RealtimeConfig{}) {
		t.Fatalf("unset: %+v, %v", c, err)
	}
	t.Setenv("REALTIME_REDIS_URL", "rediss://user:secret@cache.example.com:6380")
	if c, err := RealtimeConfigFromEnv(); err != nil || c.RedisURL == "" {
		t.Fatalf("redis: %+v, %v", c, err)
	}
	for _, bad := range []string{"cache.example.com:6379", "redis://user:secret@[bad"} {
		t.Setenv("REALTIME_REDIS_URL", bad)
		if _, err := RealtimeConfigFromEnv(); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("redis %q: %v", bad, err)
		}
	}
	t.Setenv("REALTIME_REDIS_URL", "")
	set("true", "2", "1024")
	if c, err := RealtimeConfigFromEnv(); err != nil || c != (RealtimeConfig{Enabled: true, TrustedProxyHops: 2, MaxMessageBytes: 1024}) {
		t.Fatalf("set: %+v, %v", c, err)
	}
	t.Setenv("REALTIME_MAX_CONNECTIONS_PER_APP", "5000")
	if c, err := RealtimeConfigFromEnv(); err != nil || c.MaxConnectionsPerApp != 5000 {
		t.Fatalf("connections: %+v, %v", c, err)
	}
	for _, bad := range []string{"0", "many", "100001"} {
		t.Setenv("REALTIME_MAX_CONNECTIONS_PER_APP", bad)
		if _, err := RealtimeConfigFromEnv(); err == nil {
			t.Errorf("connections %q accepted", bad)
		}
	}
	t.Setenv("REALTIME_MAX_CONNECTIONS_PER_APP", "")
	for _, bad := range [][3]string{{"yes please", "", ""}, {"", "-1", ""}, {"", "x", ""}, {"", "", "0"}, {"", "", "99999999999"}} {
		set(bad[0], bad[1], bad[2])
		if _, err := RealtimeConfigFromEnv(); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// Two clients of the same app exchange a message through the real server.
func TestRealtimeMessagingThroughRouter(t *testing.T) {
	reg := realtimeRegistry()
	policy, err := realtime.CompileRules([]realtime.Rule{{
		Pattern: "lobby", Public: true,
		Actions: []realtime.Action{realtime.ActionJoin, realtime.ActionPublish, realtime.ActionSubscribe},
	}})
	if err != nil {
		t.Fatal(err)
	}
	app, _ := reg.Get("rtapp")
	app.Realtime.Policy = policy
	s, err := New(reg, nil, 0, WithRealtime(RealtimeConfig{Enabled: true}))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Router())
	t.Cleanup(ts.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	readUntil := func(c *websocket.Conn, want string) string {
		t.Helper()
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				t.Fatalf("waiting for %s: %v", want, err)
			}
			if strings.Contains(string(data), `"type":"`+want+`"`) {
				return string(data)
			}
		}
	}
	var clients []*websocket.Conn
	for _, user := range []string{"u1", "u2"} {
		token, err := auth.IssueSessionJWT([]byte(realtimeSecret), user, user+"@b.co", "rtapp", "member", "s-"+user)
		if err != nil {
			t.Fatal(err)
		}
		c, _, err := realtimeDial(t, ts.URL+"/rtapp/_realtime", token)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Write(ctx, websocket.MessageText, []byte(`{"type":"join","channel":"lobby","subscribe":true}`)); err != nil {
			t.Fatal(err)
		}
		readUntil(c, "joined")
		clients = append(clients, c)
	}

	if err := clients[0].Write(ctx, websocket.MessageText, []byte(`{"type":"publish","channel":"lobby","data":"hello"}`)); err != nil {
		t.Fatal(err)
	}
	if got := readUntil(clients[1], "message"); !strings.Contains(got, `"data":"hello"`) || !strings.Contains(got, `"user_id":"u1"`) {
		t.Fatalf("message = %s", got)
	}
}

// RT-30, RT-31, RT-33 with the real auth routes and database.
func TestRealtimeRevocationEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	aloneInDatabase(t)
	const schema = "rtrevoke"
	for _, sql := range []string{`DROP SCHEMA IF EXISTS rtrevoke CASCADE`, `CREATE SCHEMA rtrevoke`} {
		if _, err := testPool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	prov := provisioner.New(testPool)
	if err := prov.EnsureAuthTables(ctx, schema); err != nil {
		t.Fatal(err)
	}
	reg := registry.New()
	app := &registry.App{Config: config.AppConfig{Name: schema}, SchemaName: schema, Realtime: &realtime.AppConfig{Enabled: true}}
	app.Config.Auth.JWTSecret = realtimeSecret
	app.Config.Auth.Providers.Email = true
	reg.Register(app)

	var stop func()
	serve := func(sweep time.Duration) *httptest.Server {
		s, err := New(reg, testPool, 0, WithRealtime(RealtimeConfig{Enabled: true, sweepInterval: sweep}))
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(s.Router())
		t.Cleanup(ts.Close)
		// Only one instance may be alive, so each server has to leave.
		stop = func() { s.runShutdownTasks(ctx) }
		t.Cleanup(stop)
		return ts
	}
	// No sweep here, so only the revocation calls can close anything.
	ts := serve(time.Hour)

	type tokens struct {
		Token string `json:"token"`
	}
	call := func(method, path, token, body string, want int) tokens {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, method, ts.URL+"/"+schema+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s %s = %d, want %d", method, path, resp.StatusCode, want)
		}
		var out tokens
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out
	}
	credentials := `{"email":"rt@example.com","password":"correct-horse-battery"}`
	call(http.MethodPost, "/auth/register", "", credentials, http.StatusCreated)
	login := func() string { return call(http.MethodPost, "/auth/login", "", credentials, http.StatusOK).Token }

	connect := func(token string) *websocket.Conn {
		t.Helper()
		c, _, err := realtimeDial(t, ts.URL+"/"+schema+"/_realtime", token)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	accepted := func(token string) *websocket.Conn {
		t.Helper()
		c := connect(token)
		if _, data, err := c.Read(ctx); err != nil || !strings.Contains(string(data), "auth_ok") {
			t.Fatalf("auth_ok: %s %v", data, err)
		}
		return c
	}
	revoked := func(what string, c *websocket.Conn) {
		t.Helper()
		within, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		_, data, err := c.Read(within)
		if websocket.CloseStatus(err) != realtime.CloseRevoked {
			t.Fatalf("%s: got %s %v", what, data, err)
		}
	}
	sid := func(token string) string {
		claims, err := auth.ParseJWT([]byte(realtimeSecret), token)
		if err != nil {
			t.Fatal(err)
		}
		return claims.SessionID
	}

	first, second := login(), login()
	a, b := accepted(first), accepted(second)
	call(http.MethodDelete, "/auth/sessions/"+sid(second), first, "", http.StatusNoContent)
	revoked("session revoked", b)
	revoked("reconnect with the revoked JWT", connect(second))

	third := login()
	c := accepted(third)
	call(http.MethodPost, "/auth/logout", first, "", http.StatusNoContent)
	revoked("logout, first", a)
	revoked("logout, third", c)

	// Changes made straight in the database are caught by the sweep.
	token := login()
	stop()
	ts = serve(100 * time.Millisecond)
	byHand := accepted(token)
	if _, err := testPool.Exec(ctx, `UPDATE rtrevoke."_auth_users" SET active = false`); err != nil {
		t.Fatal(err)
	}
	revoked("deactivated by hand", byHand)
}

// RT-03, RT-38: with the in-memory bus a second instance must not serve, and
// one that leaves cleanly frees its place.
func TestRealtimeSecondInstanceRefused(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	aloneInDatabase(t)
	start := func() (*httptest.Server, func()) {
		s, err := New(realtimeRegistry(), testPool, 0, WithRealtime(RealtimeConfig{Enabled: true}))
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(s.Router())
		t.Cleanup(ts.Close)
		stop := func() { s.runShutdownTasks(ctx) }
		t.Cleanup(stop)
		return ts, stop
	}
	status := func(ts *httptest.Server) int {
		resp, err := http.Get(ts.URL + "/rtapp/_realtime")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	_, stopFirst := start()
	second, stopSecond := start()
	if got := status(second); got != http.StatusServiceUnavailable {
		t.Fatalf("second instance: %d", got)
	}
	// Both leave; a new one is alone again.
	stopSecond()
	stopFirst()
	third, _ := start()
	if got := status(third); got == http.StatusServiceUnavailable {
		t.Fatal("still refusing after the others left")
	}
}

// aloneInDatabase forgets instances registered by other tests.
func aloneInDatabase(t *testing.T) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(), `DELETE FROM zeep_system.instances`); err != nil {
		t.Fatal(err)
	}
}

// The dashboard API is registered, behind the login, and told what the
// installation can do (RT-03).
func TestRealtimeDashboardWiring(t *testing.T) {
	ts := realtimeServer(t, RealtimeConfig{Enabled: true})
	for _, route := range []string{"GET /realtime", "PUT /realtime", "GET /realtime/templates", "GET /realtime/rules",
		"POST /realtime/rules", "PUT /realtime/rules/x", "DELETE /realtime/rules/x"} {
		method, path, _ := strings.Cut(route, " ")
		req, _ := http.NewRequest(method, ts.URL+"/dashboard/api/apps/x"+path, strings.NewReader("{}"))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s without a session: %d", route, resp.StatusCode)
		}
	}

	offParts, err := newRealtimeHandler(RealtimeConfig{}, realtimeRegistry(), nil, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	off := offParts.status()
	if off.Enabled || off.Available || off.Limits.Connections != 1000 {
		t.Errorf("off: %+v", off)
	}
	parts, err := newRealtimeHandler(RealtimeConfig{Enabled: true, MaxConnectionsPerApp: 7, MaxMessageBytes: 1 << 19}, realtimeRegistry(), nil, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	defer parts.close(context.Background())
	on := parts.status()
	if !on.Enabled || !on.Available || on.Limits.Connections != 7 || on.Limits.MessageBytes != 1<<19 || on.Limits.MessagesPerSecond != 100 {
		t.Errorf("on: %+v", on)
	}
}
