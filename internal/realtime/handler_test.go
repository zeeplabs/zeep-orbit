package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

var testIdentities = map[string]Identity{
	"user-token":    {Principal: Principal{Kind: PrincipalUser, UserID: "u1"}, SessionID: "s1", ExpiresAt: time.Unix(4000000000, 0)},
	"service-token": {Principal: Principal{Kind: PrincipalService}, TokenID: "j1"},
	"no-sid-token":  {Principal: Principal{Kind: PrincipalUser, UserID: "u1"}},
}

func testOptions() Options {
	return Options{
		Enabled: true,
		App: func(name string) ([]byte, *AppConfig, bool) {
			switch name {
			case "app1":
				return []byte("secret"), &AppConfig{Enabled: true, AllowedOrigins: []string{"https://app.example.com"}}, true
			case "off":
				return []byte("secret"), &AppConfig{}, true
			case "never":
				return []byte("secret"), nil, true
			}
			return nil, nil, false
		},
		Authenticate: func(_ context.Context, _ []byte, token string) (Identity, error) {
			if id, ok := testIdentities[token]; ok {
				return id, nil
			}
			return Identity{}, errors.New("bad token")
		},
		AppName: func(*http.Request) string { return "" },
	}
}

func startHandler(t *testing.T, o Options) *httptest.Server {
	t.Helper()
	o.AppName = func(r *http.Request) string { return strings.Split(r.URL.Path, "/")[1] }
	srv := httptest.NewServer(NewHandler(o))
	t.Cleanup(srv.Close)
	return srv
}

func dial(t *testing.T, srv *httptest.Server, app string, header http.Header, protocols ...string) (*websocket.Conn, int, error) {
	t.Helper()
	if protocols == nil {
		protocols = []string{Subprotocol}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, srv.URL+"/"+app+"/_realtime", &websocket.DialOptions{HTTPHeader: header, Subprotocols: protocols})
	status := 0
	if resp != nil {
		status = resp.StatusCode
	}
	if c != nil {
		t.Cleanup(func() { c.CloseNow() })
	}
	return c, status, err
}

func bearer(token string) http.Header { return http.Header{"Authorization": {"Bearer " + token}} }

func readServer(t *testing.T, c *websocket.Conn) (ServerMessage, websocket.StatusCode) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, data, err := c.Read(ctx)
	if err != nil {
		return ServerMessage{}, websocket.CloseStatus(err)
	}
	var m ServerMessage
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
	return m, 0
}

func send(t *testing.T, c *websocket.Conn, s string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, []byte(s)); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// RT-01: nothing is upgraded unless both the installation and the app enable
// it, and an unknown app looks the same as a disabled one.
func TestHandlerRefusesWhenDisabled(t *testing.T) {
	srv := startHandler(t, testOptions())
	for _, app := range []string{"off", "never", "ghost"} {
		if _, status, err := dial(t, srv, app, bearer("user-token")); err == nil || status != http.StatusNotFound {
			t.Errorf("%s: status %d, err %v", app, status, err)
		}
	}
	off := testOptions()
	off.Enabled = false
	if _, status, err := dial(t, startHandler(t, off), "app1", bearer("user-token")); err == nil || status != http.StatusNotFound {
		t.Errorf("installation off: status %d, err %v", status, err)
	}
}

// RT-05, RT-11.
func TestHandlerAuthenticates(t *testing.T) {
	srv := startHandler(t, testOptions())

	c, _, err := dial(t, srv, "app1", bearer("user-token"))
	if err != nil {
		t.Fatal(err)
	}
	m, _ := readServer(t, c)
	if m.Type != TypeAuthOK || m.ConnectionID == "" || m.ExpiresAt != 4000000000 || c.Subprotocol() != Subprotocol {
		t.Fatalf("header auth: %+v", m)
	}

	c, _, err = dial(t, srv, "app1", nil)
	if err != nil {
		t.Fatal(err)
	}
	send(t, c, `{"type":"auth","token":"service-token"}`)
	if m, _ := readServer(t, c); m.Type != TypeAuthOK || m.ExpiresAt != 0 {
		t.Fatalf("message auth: %+v", m)
	}

	for _, token := range []string{"nope", "no-sid-token"} {
		if _, status, err := dial(t, srv, "app1", bearer(token)); err == nil || status != http.StatusUnauthorized {
			t.Errorf("header %s: status %d, err %v", token, status, err)
		}
		c, _, err = dial(t, srv, "app1", nil)
		if err != nil {
			t.Fatal(err)
		}
		send(t, c, `{"type":"auth","token":"`+token+`"}`)
		if _, code := readServer(t, c); int(code) != CloseUnauthenticated {
			t.Errorf("message %s: close %d", token, code)
		}
	}
	if _, status, err := dial(t, srv, "app1", http.Header{"Authorization": {"Basic x"}}); err == nil || status != http.StatusUnauthorized {
		t.Errorf("basic auth: status %d, err %v", status, err)
	}

	c, _, err = dial(t, srv, "app1", nil)
	if err != nil {
		t.Fatal(err)
	}
	send(t, c, `{"type":"join","channel":"a"}`)
	if _, code := readServer(t, c); int(code) != CloseUnauthenticated {
		t.Errorf("join before auth: close %d", code)
	}
}

// A token in the URL is ignored: the connection stays unauthenticated.
// RT-06: and it is closed when no auth arrives in time.
func TestHandlerAuthTimeout(t *testing.T) {
	o := testOptions()
	o.AuthTimeout = 50 * time.Millisecond
	srv := startHandler(t, o)
	c, _, err := dial(t, srv, "app1/_realtime?token=user-token&x=", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, code := readServer(t, c); int(code) != CloseAuthTimeout {
		t.Fatalf("close %d", code)
	}
}

func TestHandlerRequiresSubprotocol(t *testing.T) {
	c, _, err := dial(t, startHandler(t, testOptions()), "app1", bearer("user-token"), "other.v1")
	if err != nil {
		t.Fatal(err)
	}
	if m, code := readServer(t, c); code != websocket.StatusPolicyViolation {
		t.Fatalf("message %+v, close %d", m, code)
	}
}

// RT-08.
func TestHandlerOrigin(t *testing.T) {
	srv := startHandler(t, testOptions())
	for origin, ok := range map[string]bool{
		"https://app.example.com":      true,
		"HTTPS://APP.EXAMPLE.COM":      true,
		"https://evil.example.com":     false,
		"http://app.example.com":       false,
		"https://app.example.com:8443": false,
		"null":                         false,
		srv.URL:                        false, // same host is not enough
	} {
		h := bearer("user-token")
		h.Set("Origin", origin)
		_, status, err := dial(t, srv, "app1", h)
		if ok != (err == nil) || !ok && status != http.StatusForbidden {
			t.Errorf("origin %q: status %d, err %v", origin, status, err)
		}
	}
}

// RT-07: unauthenticated connections are capped, per client and in total, and
// authenticating frees the slot.
func TestHandlerPendingLimits(t *testing.T) {
	o := testOptions()
	o.MaxPending, o.MaxPendingPerIP, o.TrustedProxyHops = 3, 2, 1
	srv := startHandler(t, o)
	from := func(ip string) http.Header { return http.Header{"X-Forwarded-For": {"spoofed, " + ip}} }

	first, _, err := dial(t, srv, "app1", from("10.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := dial(t, srv, "app1", from("10.0.0.1")); err != nil {
		t.Fatal(err)
	}
	if _, status, err := dial(t, srv, "app1", from("10.0.0.1")); err == nil || status != http.StatusTooManyRequests {
		t.Fatalf("per ip: status %d, err %v", status, err)
	}
	if _, _, err := dial(t, srv, "app1", from("10.0.0.2")); err != nil {
		t.Fatal(err)
	}
	if _, status, err := dial(t, srv, "app1", from("10.0.0.3")); err == nil || status != http.StatusTooManyRequests {
		t.Fatalf("total: status %d, err %v", status, err)
	}

	send(t, first, `{"type":"auth","token":"user-token"}`)
	readServer(t, first)
	if _, _, err := dial(t, srv, "app1", from("10.0.0.1")); err != nil {
		t.Fatalf("slot not freed: %v", err)
	}
}

// Without a trusted proxy, X-Forwarded-For is whatever the client says.
func TestClientIP(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "192.0.2.1:1234"
	r.Header.Add("X-Forwarded-For", "1.1.1.1, 2.2.2.2")
	r.Header.Add("X-Forwarded-For", "3.3.3.3")
	for hops, want := range map[int]string{0: "192.0.2.1", 1: "3.3.3.3", 2: "2.2.2.2", 3: "1.1.1.1", 4: "192.0.2.1"} {
		if got := clientIP(r, hops); got != want {
			t.Errorf("hops %d: %q, want %q", hops, got, want)
		}
	}
}

func TestHandlerFrameTooLarge(t *testing.T) {
	o := testOptions()
	o.MaxMessageBytes = 16
	c, _, err := dial(t, startHandler(t, o), "app1", nil)
	if err != nil {
		t.Fatal(err)
	}
	// The write may fail: the server can close before taking the whole frame.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"auth","token":"`+strings.Repeat("x", 20000)+`"}`))
	if _, code := readServer(t, c); int(code) != CloseFrameTooLarge {
		t.Fatalf("close %d", code)
	}
}

func TestHandlerServes(t *testing.T) {
	o := testOptions()
	got := make(chan Session, 1)
	o.Serve = func(ctx context.Context, c *websocket.Conn, s Session) {
		got <- s
		_ = writeMessage(ctx, c, authOK(s.ConnectionID, s.ExpiresAt))
		panic("payload must not be logged")
	}
	c, _, err := dial(t, startHandler(t, o), "app1", bearer("user-token"))
	if err != nil {
		t.Fatal(err)
	}
	s := <-got
	if s.App != "app1" || s.ConnectionID == "" || s.SessionID != "s1" || s.Principal.UserID != "u1" {
		t.Fatalf("session = %+v", s)
	}
	readServer(t, c)
	// The panic closes this connection and nothing else.
	if _, code := readServer(t, c); code != websocket.StatusInternalError {
		t.Fatalf("close %d", code)
	}
}
