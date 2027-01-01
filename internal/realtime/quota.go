package realtime

import (
	"context"
	"encoding/json"
	"time"
)

// Quotas are the limits of one app.
type Quotas struct {
	// Connections and MessagesPerSecond are per app and per pod.
	Connections                 int `json:"connections"`
	MessagesPerSecond           int `json:"messages_per_second"`
	ConnectionMessagesPerSecond int `json:"connection_messages_per_second"`
	ChannelsPerConnection       int `json:"channels_per_connection"`
	PresenceBytes               int `json:"presence_bytes"`
	MessageBytes                int `json:"message_bytes"`
}

var defaultQuotas = Quotas{
	Connections:                 1000,
	MessagesPerSecond:           100,
	ConnectionMessagesPerSecond: 10,
	ChannelsPerConnection:       20,
	PresenceBytes:               2048,
	MessageBytes:                defaultMaxMessageBytes,
}

func (q *Quotas) fields() []*int {
	return []*int{&q.Connections, &q.MessagesPerSecond, &q.ConnectionMessagesPerSecond,
		&q.ChannelsPerConnection, &q.PresenceBytes, &q.MessageBytes}
}

// WithDefaults fills the unset limits.
func (q Quotas) WithDefaults() Quotas {
	d := defaultQuotas
	for i, v := range q.fields() {
		if *v <= 0 {
			*v = *d.fields()[i]
		}
	}
	return q
}

// lower applies an app's stored quotas. An app may only lower the
// installation's: a value that is missing, not positive or above is ignored,
// and so is an unreadable document.
func (q Quotas) lower(raw json.RawMessage) Quotas {
	var app Quotas
	if len(raw) == 0 || json.Unmarshal(raw, &app) != nil {
		return q
	}
	for i, v := range q.fields() {
		if own := *app.fields()[i]; own > 0 && own < *v {
			*v = own
		}
	}
	return q
}

// bucket is a token bucket, starting full. Callers serialize access.
type bucket struct {
	tokens float64
	last   time.Time
}

// take spends one token of a bucket refilled at rate per second and holding at
// most burst. Both may change between calls, as an app's quotas do.
func (b *bucket) take(rate, burst int, now time.Time) bool {
	if b.last.IsZero() {
		b.tokens = float64(burst)
	} else {
		b.tokens += now.Sub(b.last).Seconds() * float64(rate)
	}
	b.last = now
	b.tokens = min(b.tokens, float64(burst))
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// maxQuotaRefusals is how many rate refusals a connection may collect, one
// being forgiven each second, before it is closed.
const maxQuotaRefusals = 100

// quotasOf returns the limits a connection lives under. The caller holds
// c.opMu.
func (h *Hub) quotasOf(c *conn, cfg *AppConfig) Quotas {
	if cfg != c.quotasFor {
		c.quotasFor, c.quotas = cfg, h.Limits.lower(cfg.Quotas)
	}
	return c.quotas
}

// verdict says whether a frame may be processed and, if not, whose limit
// refused it: only the connection's own counts towards disconnecting it.
type verdict int

const (
	allowed verdict = iota
	overConnectionRate
	overAppRate
)

// appBuckets are the rates the connections of one app share.
type appBuckets struct{ messages, joins bucket }

// allow charges one client frame. Publishing and presence updates fan out, so
// they count against the connection and the app; anything else against a
// bucket that lets a client join all its channels at once.
func (h *Hub) allow(c *conn, q Quotas, frameType string) verdict {
	now := time.Now()
	rate := q.ConnectionMessagesPerSecond
	if frameType != TypePublish && frameType != TypePresenceUpdate {
		if !c.control.take(rate, 2*q.ChannelsPerConnection+rate, now) {
			return overConnectionRate
		}
		// A join is announced to the whole channel. The burst lets every
		// connection of the app come back at once.
		if frameType == TypeJoin && !h.takeJoin(c.app, q, now) {
			return overAppRate
		}
		return allowed
	}
	if !c.messages.take(rate, rate, now) {
		return overConnectionRate
	}
	if !h.takeMessage(c.app, q, now) {
		return overAppRate
	}
	return allowed
}

// takeJoin and takeMessage spend from the app's rates, shared by the pods when
// there is a shared store and by this pod alone if it fails.
func (h *Hub) takeJoin(app string, q Quotas, now time.Time) bool {
	rate, burst := q.MessagesPerSecond, 2*q.Connections
	if h.Shared != nil {
		ctx, cancel := context.WithTimeout(context.Background(), backendTimeout)
		defer cancel()
		ok, err := h.Shared.join(ctx, app, rate, burst)
		if err == nil {
			return ok
		}
		h.Logf("realtime: app %s: join quota: %v", app, err)
	}
	return h.takeApp(app, func(a *appBuckets) bool { return a.joins.take(rate, burst, now) })
}

func (h *Hub) takeMessage(app string, q Quotas, now time.Time) bool {
	rate := q.MessagesPerSecond
	if h.Shared != nil {
		ctx, cancel := context.WithTimeout(context.Background(), backendTimeout)
		defer cancel()
		ok, err := h.Shared.message(ctx, app, rate)
		if err == nil {
			return ok
		}
		h.Logf("realtime: app %s: message quota: %v", app, err)
	}
	return h.takeApp(app, func(a *appBuckets) bool { return a.messages.take(rate, rate, now) })
}

func (h *Hub) takeApp(app string, take func(*appBuckets) bool) bool {
	h.rateMu.Lock()
	defer h.rateMu.Unlock()
	buckets := h.appRates[app]
	if buckets == nil {
		buckets = &appBuckets{}
		h.appRates[app] = buckets
	}
	return take(buckets)
}

// overQuota refuses a frame, and closes a client that keeps exceeding its own
// rate.
func (h *Hub) overQuota(c *conn, ref string, v verdict) {
	c.reply(ServerMessage{Type: TypeError, Ref: ref, Code: CodeQuotaExceeded})
	if v == overConnectionRate && !c.refusals.take(1, maxQuotaRefusals, time.Now()) {
		c.shutdown(CloseQuotaExceeded, "quota exceeded")
	}
}
