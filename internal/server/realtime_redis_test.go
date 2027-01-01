package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/zeeplabs/zeep-orbit/internal/config"
	"github.com/zeeplabs/zeep-orbit/internal/provisioner"
	"github.com/zeeplabs/zeep-orbit/internal/realtime"
	"github.com/zeeplabs/zeep-orbit/internal/registry"
)

// Two replicas with Redis serve together: messages and presence cross, and a
// logout on one closes the connection on the other.
func TestRealtimeTwoReplicas(t *testing.T) {
	url := os.Getenv("TEST_REDIS_URL")
	if url == "" {
		t.Skip("TEST_REDIS_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	aloneInDatabase(t)
	const schema = "rtredis"
	for _, sql := range []string{`DROP SCHEMA IF EXISTS rtredis CASCADE`, `CREATE SCHEMA rtredis`} {
		if _, err := testPool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	if err := provisioner.New(testPool).EnsureAuthTables(ctx, schema); err != nil {
		t.Fatal(err)
	}
	policy, err := realtime.CompileRules([]realtime.Rule{{
		Pattern: "lobby", Public: true,
		Actions: []realtime.Action{realtime.ActionJoin, realtime.ActionPublish, realtime.ActionSubscribe},
	}})
	if err != nil {
		t.Fatal(err)
	}
	reg := registry.New()
	app := &registry.App{Config: config.AppConfig{Name: schema}, SchemaName: schema, Realtime: &realtime.AppConfig{Enabled: true, Policy: policy}}
	app.Config.Auth.JWTSecret = realtimeSecret
	app.Config.Auth.Providers.Email = true
	reg.Register(app)

	serve := func() *httptest.Server {
		s, err := New(reg, testPool, 0, WithRealtime(RealtimeConfig{Enabled: true, RedisURL: url}))
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(s.Router())
		t.Cleanup(ts.Close)
		t.Cleanup(func() { s.runShutdownTasks(ctx) })
		return ts
	}
	one, two := serve(), serve()

	post := func(ts *httptest.Server, path, token string, want int) string {
		t.Helper()
		body := `{"email":"rt@example.com","password":"correct-horse-battery"}`
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL+"/"+schema+path, strings.NewReader(body))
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
			t.Fatalf("%s = %d, want %d", path, resp.StatusCode, want)
		}
		var out struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out.Token
	}
	post(one, "/auth/register", "", http.StatusCreated)
	first, second := post(one, "/auth/login", "", http.StatusOK), post(one, "/auth/login", "", http.StatusOK)

	readUntil := func(c *websocket.Conn, want string) {
		t.Helper()
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				t.Fatalf("waiting for %s: %v", want, err)
			}
			if strings.Contains(string(data), want) {
				return
			}
		}
	}
	join := func(ts *httptest.Server, token string) *websocket.Conn {
		t.Helper()
		// The bus subscribes just after boot.
		var c *websocket.Conn
		for {
			var status int
			var err error
			c, status, err = realtimeDial(t, ts.URL+"/"+schema+"/_realtime", token)
			if err == nil {
				break
			}
			if status != http.StatusServiceUnavailable || ctx.Err() != nil {
				t.Fatalf("connect: %d %v", status, err)
			}
			time.Sleep(20 * time.Millisecond)
		}
		readUntil(c, `"auth_ok"`)
		if err := c.Write(ctx, websocket.MessageText, []byte(`{"type":"join","channel":"lobby","subscribe":true}`)); err != nil {
			t.Fatal(err)
		}
		readUntil(c, `"joined"`)
		return c
	}
	a, b := join(one, first), join(two, second)
	readUntil(a, `"event":"join"`)
	if err := a.Write(ctx, websocket.MessageText, []byte(`{"type":"publish","channel":"lobby","data":"across"}`)); err != nil {
		t.Fatal(err)
	}
	readUntil(b, `"data":"across"`)

	post(one, "/auth/logout", first, http.StatusNoContent)
	for {
		if _, _, err := b.Read(ctx); err != nil {
			if websocket.CloseStatus(err) != realtime.CloseRevoked {
				t.Fatalf("other replica: %v", err)
			}
			return
		}
	}
}
