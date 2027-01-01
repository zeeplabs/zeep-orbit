package realtime

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// Running over the app's shared rate is not the connection's fault: it is
// refused, never disconnected.
func TestHubAppRateDoesNotDisconnect(t *testing.T) {
	f := limited(t, Quotas{MessagesPerSecond: 1, ConnectionMessagesPerSecond: 1000})
	a := f.connect("app1", "u1/s1/member")
	a.join("room:1", false)
	for range maxQuotaRefusals + 20 {
		a.publish("room:1", "x", "")
		if m := a.next(); m.Close != 0 {
			t.Fatalf("closed with %d", m.Close)
		}
	}
}

// A channel whose snapshot would not fit a member's queue refuses more state
// instead of disconnecting whoever joins.
func TestHubPresenceSnapshotBounded(t *testing.T) {
	f := newHubFixture(t, HubOptions{QueueBytes: 4096})
	state := `,"presence":{"n":"` + strings.Repeat("x", 600) + `"}`
	a, b, c := f.connect("app1", "u1/s1/member"), f.connect("app1", "u2/s2/member"), f.connect("app1", "u3/s3/member")
	a.join("room:1", false, state)
	b.join("room:1", false, state)
	c.send(`{"type":"join","ref":"j","channel":"room:1"` + state + `}`)
	c.expectError(CodeQuotaExceeded)
	c.join("room:1", false) // without state it still fits
	c.send(`{"type":"presence_update","ref":"u","channel":"room:1","state":{"n":"` + strings.Repeat("x", 600) + `"}}`)
	c.expectError(CodeQuotaExceeded)
}

// Joins announce to the whole channel, so the app's rate covers them, including
// leaving and joining again.
func TestHubJoinsAreMetered(t *testing.T) {
	f := limited(t, Quotas{Connections: 2, MessagesPerSecond: 1})
	a := f.connect("app1", "u1/s1/member")
	for range 2 * 2 {
		a.join("room:1", false)
		a.send(`{"type":"leave","ref":"l","channel":"room:1"}`)
		a.expectAck()
	}
	a.send(`{"type":"join","ref":"j","channel":"room:1"}`)
	a.expectError(CodeQuotaExceeded)
}

// A payload within the limit is accepted however much JSON escaping grows it.
func TestHubEscapedPayloadFits(t *testing.T) {
	f := newHubFixture(t, HubOptions{MaxMessageBytes: 2000})
	a := f.connect("app1", "u1/s1/member")
	a.join("room:1", false)
	a.publish("room:1", strings.Repeat(`\u0001`, 1900), "")
	a.expectAck()
}

// A delivery too big for a subscriber's queue is refused to the sender.
func TestHubOversizedDeliveryRefused(t *testing.T) {
	f := newHubFixture(t, HubOptions{MaxMessageBytes: 2000, QueueBytes: 8192})
	a, b := f.connect("app1", "u1/s1/member"), f.connect("app1", "u2/s2/member")
	a.join("room:1", true)
	b.join("room:1", true)
	a.expectPresence(PresenceJoin, b.id)
	a.publish("room:1", strings.Repeat(`\u0001`, 1000), "")
	a.expectError(CodePayloadTooLarge)
	a.publish("room:1", strings.Repeat("<&>", 600), "")
	a.expectAck()
	b.expectMessage(strings.Repeat("<&>", 600))
}

func TestDeliveryKeepsHTMLCharacters(t *testing.T) {
	_, frame, err := EncodeDelivery("room:1", Sender{}, []byte("<a&b>"), false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(frame), `"<a&b>"`) || strings.HasSuffix(string(frame), "\n") {
		t.Fatalf("frame %q", frame)
	}
}

// A slow token renewal is bounded and holds back nobody else.
func TestHubSlowRenewal(t *testing.T) {
	f := newHubFixture(t, HubOptions{ReconcileInterval: 20 * time.Millisecond})
	a := f.connect("app1", "u1/s1/member")
	var others []*client
	for i := range 8 {
		others = append(others, f.connect("app1", fmt.Sprintf("o%d/os%d/member", i, i)))
	}
	release := make(chan struct{})
	defer close(release)
	entered, bounded := make(chan struct{}), false
	f.onAuth = func(ctx context.Context, token string) {
		if token != "slow" {
			return
		}
		_, bounded = ctx.Deadline()
		close(entered)
		<-release
	}
	a.send(`{"type":"auth","token":"slow"}`)
	<-entered
	if !bounded {
		t.Error("renewal has no deadline")
	}
	f.setConfig(false)
	for _, c := range others {
		if m := c.next(); m.Close != CloseDisabled {
			t.Fatalf("want close %d, got %+v", CloseDisabled, m)
		}
	}
}

func TestHandlerWarnsAboutProxy(t *testing.T) {
	var mu sync.Mutex
	var logs []string
	o := testOptions()
	o.Logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		logs = append(logs, fmt.Sprintf(format, args...))
	}
	srv := startHandler(t, o)
	for range 2 {
		header := http.Header{"X-Forwarded-For": {"203.0.113.9"}, "Authorization": {"Bearer user-token"}}
		if _, _, err := dial(t, srv, "app1", header); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(logs) != 1 || !strings.Contains(logs[0], "REALTIME_TRUSTED_PROXY_HOPS") || strings.Contains(logs[0], "203.0.113.9") {
		t.Fatalf("logs %q", logs)
	}
}
