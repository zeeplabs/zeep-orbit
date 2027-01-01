package realtime

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type hubFixture struct {
	// onAuth runs before each token check; set it before sending the token.
	onAuth func(context.Context, string)
	t      *testing.T
	srv    *httptest.Server
	bus    *MemoryBus
	hub    *Hub
	config atomic.Pointer[AppConfig]
	secret atomic.Pointer[string]
	gone   atomic.Bool
}

func userID(id, sid, role string, ttl time.Duration) Identity {
	return Identity{Principal: Principal{Kind: PrincipalUser, UserID: id, Role: role}, SessionID: sid, ExpiresAt: time.Now().Add(ttl)}
}

func hubRules() []Rule {
	all := []Action{ActionJoin, ActionPublish, ActionSubscribe}
	return []Rule{
		{Pattern: "room:*", Actions: all, Public: true, Principals: []PrincipalKind{PrincipalUser, PrincipalService}},
		{Pattern: "readonly", Actions: []Action{ActionJoin, ActionSubscribe}, Public: true},
		{Pattern: "admins", Actions: all, Roles: []string{"admin"}},
	}
}

func (f *hubFixture) setConfig(enabled bool, rules ...Rule) {
	p, err := CompileRules(rules)
	if err != nil {
		f.t.Fatal(err)
	}
	f.config.Store(&AppConfig{Enabled: enabled, Policy: p})
}

func newHubFixture(t *testing.T, o HubOptions) *hubFixture {
	t.Helper()
	f := &hubFixture{t: t, bus: NewMemoryBus(64)}
	f.setConfig(true, hubRules()...)
	secret := "secret"
	f.secret.Store(&secret)
	// Tests that exercise quotas ask for them.
	if o.Limits == (Quotas{}) {
		const many = 1 << 30
		o.Limits = Quotas{Connections: many, MessagesPerSecond: many, ConnectionMessagesPerSecond: many, ChannelsPerConnection: many}
	}
	// Tests that exercise reconciliation ask for it.
	if o.ReconcileInterval == 0 {
		o.ReconcileInterval = time.Hour
	}
	if o.Bus == nil {
		o.Bus = f.bus
	}
	if o.Presence == nil {
		o.Presence = NewMemoryPresence()
	}
	hub := NewHub(o)
	t.Cleanup(hub.Close)
	f.hub = hub

	tokens := func(token string) (Identity, error) {
		parts := strings.Split(token, "/") // id/sid/role[/ttl]
		if len(parts) < 3 {
			return Identity{}, errors.New("bad token")
		}
		if parts[0] == "svc" {
			return Identity{Principal: Principal{Kind: PrincipalService}, TokenID: parts[1]}, nil
		}
		ttl := time.Hour
		if len(parts) == 4 {
			ttl, _ = time.ParseDuration(parts[3])
		}
		return userID(parts[0], parts[1], parts[2], ttl), nil
	}
	handler := NewHandler(Options{
		Enabled:         true,
		MaxMessageBytes: o.MaxMessageBytes,
		AppName:         func(r *http.Request) string { return strings.Split(r.URL.Path, "/")[1] },
		App: func(name string) ([]byte, *AppConfig, bool) {
			return []byte(*f.secret.Load()), f.config.Load(), (name == "app1" || name == "app2") && !f.gone.Load()
		},
		Authenticate: func(ctx context.Context, _ []byte, token string) (Identity, error) {
			if f.onAuth != nil {
				f.onAuth(ctx, token)
			}
			return tokens(token)
		},
		Serve:     hub.Serve,
		Available: hub.Available,
	})
	f.srv = httptest.NewServer(handler)
	t.Cleanup(f.srv.Close)
	return f
}

type client struct {
	t  *testing.T
	ws *websocket.Conn
	id string
	// listed holds the members each "joined" snapshot already had.
	listed map[string]bool
}

func (f *hubFixture) connect(app, token string) *client {
	f.t.Helper()
	ws, _, err := dial(f.t, f.srv, app, bearer(token))
	if err != nil {
		f.t.Fatal(err)
	}
	ws.SetReadLimit(1 << 21)
	c := &client{t: f.t, ws: ws}
	m := c.next()
	if m.Type != TypeAuthOK {
		f.t.Fatalf("auth: %+v", m)
	}
	c.id = m.ConnectionID
	return c
}

type frame struct {
	ServerMessage
	Data    string
	From    Sender
	Binary  bool
	Payload []byte
	Close   int
}

func (c *client) next() frame {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	typ, data, err := c.ws.Read(ctx)
	if err != nil {
		code := websocket.CloseStatus(err)
		if code == -1 {
			c.t.Fatalf("read: %v", err)
		}
		return frame{Close: int(code)}
	}
	var f frame
	header := data
	if typ == websocket.MessageBinary {
		n := int(binary.BigEndian.Uint16(data))
		header, f.Payload, f.Binary = data[2:2+n], data[2+n:], true
	}
	var d struct {
		Data string `json:"data"`
		From Sender `json:"from"`
	}
	// "presence" is a list on joined and the frame type elsewhere.
	if err := json.Unmarshal(header, &f.ServerMessage); err != nil {
		c.t.Fatalf("decode %s: %v", header, err)
	}
	_ = json.Unmarshal(header, &d)
	f.Data, f.From = d.Data, d.From
	// "joined" is answered before the other members' announcements leave the
	// bus, so a join already in the snapshot may still arrive. As any client
	// must, apply presence by connection_id and skip it.
	switch {
	case f.Type == TypeJoined && f.Presence != nil:
		if c.listed == nil {
			c.listed = map[string]bool{}
		}
		for _, m := range *f.Presence {
			c.listed[f.Channel+" "+m.ConnectionID] = true
		}
	case f.Type == TypePresence && f.Member != nil:
		key := f.Channel + " " + f.Member.ConnectionID
		if f.Event == PresenceJoin && c.listed[key] {
			return c.next()
		}
		if f.Event == PresenceLeave {
			delete(c.listed, key)
		}
	}
	return f
}

func (c *client) send(s string) {
	c.t.Helper()
	send(c.t, c.ws, s)
}

func (c *client) join(channel string, subscribe bool, extra ...string) frame {
	c.t.Helper()
	msg := `{"type":"join","ref":"j","channel":"` + channel + `"`
	if subscribe {
		msg += `,"subscribe":true`
	}
	c.send(msg + strings.Join(extra, "") + `}`)
	m := c.next()
	if m.Type != TypeJoined {
		c.t.Fatalf("join %s: %+v", channel, m)
	}
	return m
}

func (c *client) publish(channel, data, extra string) {
	c.t.Helper()
	c.send(`{"type":"publish","ref":"p","channel":"` + channel + `","data":"` + data + `"` + extra + `}`)
}

func (c *client) expectAck() {
	c.t.Helper()
	if m := c.next(); m.Type != TypeAck {
		c.t.Fatalf("want ack, got %+v", m)
	}
}

func (c *client) expectError(code string) {
	c.t.Helper()
	if m := c.next(); m.Type != TypeError || m.Code != code {
		c.t.Fatalf("want error %s, got %+v", code, m)
	}
}

func (c *client) expectMessage(data string) frame {
	c.t.Helper()
	m := c.next()
	if m.Type != TypeMessage || m.Data != data {
		c.t.Fatalf("want message %q, got %+v", data, m)
	}
	return m
}

func (c *client) expectPresence(event, connID string) frame {
	c.t.Helper()
	m := c.next()
	if m.Type != TypePresence || m.Event != event || m.Member == nil || m.Member.ConnectionID != connID {
		c.t.Fatalf("want presence %s of %s, got %+v (%+v)", event, connID, m, m.Member)
	}
	return m
}

// RT-26, RT-27, RT-29.
func TestHubPresence(t *testing.T) {
	f := newHubFixture(t, HubOptions{})
	a, b := f.connect("app1", "u1/s1/member"), f.connect("app1", "u2/s2/member")

	if m := a.join("room:1", false); len(*m.Presence) != 1 || m.Ref != "j" {
		t.Fatalf("first snapshot %+v", *m.Presence)
	}
	m := b.join("room:1", false, `,"presence":{"n":1}`)
	if len(*m.Presence) != 2 {
		t.Fatalf("second snapshot %+v", *m.Presence)
	}
	ev := a.expectPresence(PresenceJoin, b.id)
	if ev.Member.UserID != "u2" || ev.Member.SessionID != "s2" || string(ev.Member.State) != `{"n":1}` {
		t.Fatalf("member %+v", ev.Member)
	}

	b.send(`{"type":"presence_update","ref":"u","channel":"room:1","state":{"n":2}}`)
	b.expectAck()
	if ev := a.expectPresence(PresenceUpdate, b.id); string(ev.Member.State) != `{"n":2}` {
		t.Fatalf("update %s", ev.Member.State)
	}
	b.send(`{"type":"presence_update","ref":"u","channel":"room:1","state":{"n":"` + strings.Repeat("x", 5000) + `"}}`)
	b.expectError(CodePayloadTooLarge)

	b.send(`{"type":"leave","ref":"l","channel":"room:1"}`)
	b.expectAck()
	a.expectPresence(PresenceLeave, b.id)

	b.join("room:1", false)
	a.expectPresence(PresenceJoin, b.id)
	b.ws.Close(websocket.StatusNormalClosure, "")
	a.expectPresence(PresenceLeave, b.id)
}

// RT-19, RT-20, RT-22.
func TestHubPublish(t *testing.T) {
	f := newHubFixture(t, HubOptions{})
	a, b, quiet := f.connect("app1", "u1/s1/member"), f.connect("app1", "u2/s2/member"), f.connect("app1", "u3/s3/member")
	a.join("room:1", true)
	b.join("room:1", true)
	a.expectPresence(PresenceJoin, b.id)
	quiet.join("room:1", false)
	a.expectPresence(PresenceJoin, quiet.id)
	b.expectPresence(PresenceJoin, quiet.id)

	a.publish("room:1", "one", `,"from":{"user_id":"admin"}`)
	a.expectAck() // no echo without self
	m := b.expectMessage("one")
	if m.Channel != "room:1" || m.From != (Sender{ConnectionID: a.id, SessionID: "s1", UserID: "u1", Principal: PrincipalUser}) {
		t.Fatalf("from %+v", m.From)
	}
	a.publish("room:1", "two", `,"self":true`)
	b.expectMessage("two")
	got := map[string]bool{a.next().Type: true, a.next().Type: true}
	if !got[TypeAck] || !got[TypeMessage] {
		t.Fatalf("self publish: %v", got)
	}

	// Binary stays binary.
	header := `{"type":"publish","channel":"room:1"}`
	raw := append(binary.BigEndian.AppendUint16(nil, uint16(len(header))), header...)
	raw = append(raw, 0, 0xff, 7)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := a.ws.Write(ctx, websocket.MessageBinary, raw); err != nil {
		t.Fatal(err)
	}
	a.expectAck()
	if m := b.next(); !m.Binary || string(m.Payload) != "\x00\xff\x07" {
		t.Fatalf("binary %+v", m)
	}

	// A member that did not subscribe got none of it: its next frame is the
	// answer to its own request.
	quiet.send(`{"type":"leave","ref":"l","channel":"room:1"}`)
	quiet.expectAck()
}

// RT-21.
func TestHubDirected(t *testing.T) {
	f := newHubFixture(t, HubOptions{})
	a := f.connect("app1", "u1/s1/member")
	b1, b2 := f.connect("app1", "u2/s2/member"), f.connect("app1", "u2/s2/member")
	other := f.connect("app1", "u3/s3/member")
	for i, c := range []*client{a, b1, b2, other} {
		c.join("room:1", true)
		for _, prev := range []*client{a, b1, b2, other}[:i] {
			prev.expectPresence(PresenceJoin, c.id)
		}
	}

	a.publish("room:1", "to-conn", `,"to":{"connection_id":"`+b2.id+`"}`)
	a.expectAck()
	b2.expectMessage("to-conn")
	a.publish("room:1", "to-session", `,"to":{"sid":"s2"}`)
	a.expectAck()
	b1.expectMessage("to-session") // its first message: to-conn was not for it
	b2.expectMessage("to-session")
	a.publish("room:1", "nobody", `,"to":{"sid":"gone"}`)
	a.expectError(CodeTargetNotFound)

	a.publish("room:1", "all", "")
	a.expectAck()
	other.expectMessage("all") // and nothing directed before it
}

// RT-12, RT-14.
func TestHubAuthorization(t *testing.T) {
	f := newHubFixture(t, HubOptions{})
	a, b := f.connect("app1", "u1/s1/member"), f.connect("app1", "u2/s2/member")

	for _, channel := range []string{"nope", "admins"} {
		a.send(`{"type":"join","ref":"j","channel":"` + channel + `"}`)
		a.expectError(CodeForbidden)
	}
	a.publish("room:1", "x", "")
	a.expectError(CodeNotJoined)
	a.send(`{"type":"presence_update","ref":"u","channel":"room:1","state":{}}`)
	a.expectError(CodeNotJoined)

	a.join("readonly", true)
	a.publish("readonly", "x", "")
	a.expectError(CodeForbidden)

	a.join("room:1", true)
	b.join("room:1", true)
	a.expectPresence(PresenceJoin, b.id)
	a.publish("room:1", "ok", "")
	a.expectAck()
	b.expectMessage("ok")

	// Removing the rule denies the next publish.
	f.setConfig(true, hubRules()[1:]...)
	a.publish("room:1", "x", "")
	a.expectError(CodeForbidden)

	f.setConfig(false)
	a.publish("room:1", "x", "")
	if m := a.next(); m.Close != CloseDisabled {
		t.Fatalf("disabled app: %+v", m)
	}
}

// RT-18.
func TestHubAppIsolation(t *testing.T) {
	f := newHubFixture(t, HubOptions{})
	a, b := f.connect("app1", "u1/s1/member"), f.connect("app2", "u1/s1/member")
	a.join("room:1", true)
	if m := b.join("room:1", true); len(*m.Presence) != 1 {
		t.Fatalf("app2 sees %+v", *m.Presence)
	}
	a.publish("room:1", "secret", "")
	a.expectAck()
	b.publish("room:1", "own", `,"self":true`)
	got := map[string]string{}
	for range 2 {
		m := b.next()
		got[m.Type] = m.Data
	}
	if got[TypeMessage] != "own" {
		t.Fatalf("app2 received %v", got)
	}
}

func TestHubRejectsWithoutClosing(t *testing.T) {
	f := newHubFixture(t, HubOptions{MaxMessageBytes: 8})
	a := f.connect("app1", "u1/s1/member")
	a.send(`{"type":"nonsense","ref":"r1"}`)
	if m := a.next(); m.Code != CodeInvalidMessage || m.Ref != "r1" {
		t.Fatalf("%+v", m)
	}
	a.join("room:1", false)
	a.publish("room:1", "123456789", "")
	if m := a.next(); m.Code != CodePayloadTooLarge || m.Ref != "p" {
		t.Fatalf("%+v", m)
	}
	a.publish("room:1", "ok", "")
	a.expectAck()
}

// RT-09.
func TestHubRenewsToken(t *testing.T) {
	f := newHubFixture(t, HubOptions{})
	a, b := f.connect("app1", "u1/s1/admin/300ms"), f.connect("app1", "u2/s2/admin")
	a.join("admins", true)
	a.join("room:1", true)
	b.join("admins", true)
	a.expectPresence(PresenceJoin, b.id)

	// Demoted on renewal: loses the admin channel, keeps the rest.
	a.send(`{"type":"auth","token":"u1/s1/member/1h"}`)
	if m := a.next(); m.Type != TypeAuthOK || m.ConnectionID != a.id || m.ExpiresAt < time.Now().Add(time.Minute).Unix() {
		t.Fatalf("renew: %+v", m)
	}
	if m := a.next(); m.Type != TypeError || m.Code != CodeForbidden || m.Channel != "admins" {
		t.Fatalf("revoked channel: %+v", m)
	}
	b.expectPresence(PresenceLeave, a.id)
	time.Sleep(400 * time.Millisecond) // past the first expiry
	a.publish("room:1", "still here", "")
	a.expectAck()

	for _, token := range []string{"u1/other-session/member", "u2/s1/member", "svc/j1/x", "garbage"} {
		c := f.connect("app1", "u1/s1/member")
		c.send(`{"type":"auth","token":"` + token + `"}`)
		if m := c.next(); m.Close != CloseUnauthenticated {
			t.Errorf("renew with %s: %+v", token, m)
		}
	}
}

// RT-10.
func TestHubClosesExpiredToken(t *testing.T) {
	f := newHubFixture(t, HubOptions{})
	b := f.connect("app1", "u2/s2/member")
	b.join("room:1", false)
	a := f.connect("app1", "u1/s1/member/200ms")
	a.join("room:1", false)
	b.expectPresence(PresenceJoin, a.id)
	if m := a.next(); m.Close != CloseTokenExpired {
		t.Fatalf("%+v", m)
	}
	b.expectPresence(PresenceLeave, a.id)
}

// RT-24: a consumer that does not read is dropped; the others are not held up.
func TestHubSlowConsumer(t *testing.T) {
	f := newHubFixture(t, HubOptions{QueueMessages: 4, MaxMessageBytes: 1 << 20, QueueBytes: 1 << 22})
	slow, a := f.connect("app1", "u1/s1/member"), f.connect("app1", "u2/s2/member")
	slow.join("room:1", true)
	a.join("room:1", false)
	slow.expectPresence(PresenceJoin, a.id)

	big := strings.Repeat("x", 1<<19)
	for range 40 {
		a.publish("room:1", big, "")
		if m := a.next(); m.Type == TypePresence {
			a.expectAck()
		} else if m.Type != TypeAck {
			t.Fatalf("publisher got %+v", m)
		}
	}
	for {
		if m := slow.next(); m.Close != 0 {
			if m.Close != CloseSlowConsumer {
				t.Fatalf("close %d", m.Close)
			}
			return
		}
	}
}

// The bus is only subscribed while someone here is in the channel.
func TestHubUnsubscribesEmptyChannels(t *testing.T) {
	f := newHubFixture(t, HubOptions{})
	a := f.connect("app1", "svc/j1/x")
	a.join("room:1", false)
	a.send(`{"type":"leave","channel":"room:1"}`)
	a.expectAck()
	f.bus.mu.RLock()
	defer f.bus.mu.RUnlock()
	if len(f.bus.subs) != 0 {
		t.Fatalf("subscriptions left: %v", f.bus.subs)
	}
}
