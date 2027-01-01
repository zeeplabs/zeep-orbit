package realtime

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/maphash"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	defaultQueueMessages = 256
	defaultQueueBytes    = 1 << 20
	defaultPodQueueBytes = 256 << 20
	defaultPingInterval  = 25 * time.Second
	defaultSweepInterval = 30 * time.Second
	// The config itself is reloaded by polling every 2s.
	defaultReconcileInterval = time.Second
	defaultHeartbeatInterval = 5 * time.Second
	defaultPresenceInterval  = 5 * time.Second
	defaultDrainSpread       = 10 * time.Second
	pingTimeout              = 10 * time.Second
	// backendTimeout bounds one call to the bus or the presence store.
	backendTimeout = 10 * time.Second
)

// HubOptions configures a Hub. Zero limits get their defaults.
type HubOptions struct {
	Bus             Bus
	Presence        Presence
	MaxMessageBytes int
	// QueueMessages and QueueBytes bound what waits for one connection,
	// PodQueueBytes what waits for all of them.
	QueueMessages int
	QueueBytes    int
	PodQueueBytes int64
	PingInterval  time.Duration
	// LiveSessions returns, of the given session ids, those that still exist,
	// have not expired and belong to an active user, mapped to that user.
	LiveSessions func(ctx context.Context, app string, sessionIDs []string) (map[string]string, error)
	// LiveTokens reports which app tokens are still active.
	LiveTokens    func(ctx context.Context, app string, jtis []string) (map[string]bool, error)
	SweepInterval time.Duration
	// ReconcileInterval is how often open connections are checked against the
	// current app config.
	ReconcileInterval time.Duration
	// Heartbeat registers this pod and returns how many are alive. Set it only
	// with a bus that cannot reach other pods: more than one alive then stops
	// realtime. Unregister removes the registration.
	Heartbeat  func(ctx context.Context) (alive int, err error)
	Unregister func(ctx context.Context) error
	// PresenceInterval is how often a shared presence store is swept.
	PresenceInterval  time.Duration
	HeartbeatInterval time.Duration
	// DrainSpread is the window over which Drain closes connections.
	DrainSpread time.Duration
	// Limits are the installation's quotas, per app; zero fields take the
	// defaults. An app may only lower them.
	Limits Quotas
	// Shared enforces the per-app quotas across pods; nil counts per pod.
	Shared SharedLimits
	// Logf must never be given payloads, tokens or channel names.
	Logf func(format string, args ...any)
}

// Hub holds this pod's connections and the channels they joined. Every
// delivery, presence included, goes through the bus, so one and many replicas
// share one path.
type Hub struct {
	HubOptions

	queued    atomic.Int64
	draining  atomic.Bool
	crowded   atomic.Bool
	done      chan struct{}
	closeOnce sync.Once

	mu    sync.RWMutex
	conns map[*conn]struct{}
	// appConns counts the connections of each app against its quota.
	appConns map[string]int

	rateMu   sync.Mutex
	appRates map[string]*appBuckets

	topicLocks [64]sync.Mutex

	// channels holds the local members of each channel; the value is whether
	// the member subscribed to its messages.
	channels map[topic]map[*conn]bool
}

// NewHub starts a hub. Close it to stop its dispatcher.
func NewHub(o HubOptions) *Hub {
	if o.MaxMessageBytes <= 0 {
		o.MaxMessageBytes = defaultMaxMessageBytes
	}
	if o.QueueMessages <= 0 {
		o.QueueMessages = defaultQueueMessages
	}
	if o.QueueBytes <= 0 {
		// Room for at least two of the largest messages.
		o.QueueBytes = max(defaultQueueBytes, 2*(o.MaxMessageBytes+headerAllowance))
	}
	if o.PodQueueBytes <= 0 {
		o.PodQueueBytes = defaultPodQueueBytes
	}
	if o.PingInterval <= 0 {
		o.PingInterval = defaultPingInterval
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.SweepInterval <= 0 {
		o.SweepInterval = defaultSweepInterval
	}
	if o.ReconcileInterval <= 0 {
		o.ReconcileInterval = defaultReconcileInterval
	}
	if o.PresenceInterval <= 0 {
		o.PresenceInterval = defaultPresenceInterval
	}
	if o.HeartbeatInterval <= 0 {
		o.HeartbeatInterval = defaultHeartbeatInterval
	}
	if o.DrainSpread <= 0 {
		o.DrainSpread = defaultDrainSpread
	}
	o.Limits.MessageBytes = o.MaxMessageBytes
	o.Limits = o.Limits.WithDefaults()
	h := &Hub{HubOptions: o, appConns: map[string]int{}, appRates: map[string]*appBuckets{}, done: make(chan struct{}), conns: map[*conn]struct{}{}, channels: map[topic]map[*conn]bool{}}
	go h.dispatchLoop()
	go h.every(o.SweepInterval, h.sweep)
	go h.every(o.ReconcileInterval, h.reconcile)
	if _, ok := o.Presence.(sweeper); ok {
		go h.every(o.PresenceInterval, h.sweepPresence)
	}
	if o.Heartbeat != nil {
		// Before the first connection, so a second pod never serves.
		h.beat()
		go h.every(o.HeartbeatInterval, h.beat)
	}
	return h
}

// Close stops the dispatcher and the background loops.
func (h *Hub) Close() { h.closeOnce.Do(func() { close(h.done) }) }

// Serve runs an authenticated connection until it ends. It reads in series, so
// one publisher's messages keep their order.
func (h *Hub) Serve(ctx context.Context, ws *websocket.Conn, s Session) {
	c := &conn{
		hub: h, ws: ws, app: s.App, id: s.ConnectionID, sid: s.SessionID,
		userID: s.Principal.UserID, tokenID: s.TokenID,
		session: s, channels: map[string]Member{},
		out: make(chan outFrame, h.QueueMessages),
	}
	ctx, cancel := context.WithCancel(ctx)
	for _, loop := range []func(context.Context){c.writeLoop, c.pingLoop} {
		c.wg.Add(1)
		go func() {
			defer c.wg.Done()
			defer h.recoverConn(c)
			loop(ctx)
		}()
	}
	c.opMu.Lock()
	cfg := s.Config()
	if cfg == nil {
		cfg = &AppConfig{}
	}
	quota := h.quotasOf(c, cfg).Connections
	c.opMu.Unlock()
	h.mu.Lock()
	h.conns[c] = struct{}{}
	// A refused connection takes no place.
	counted := h.appConns[c.app] < quota
	if counted {
		h.appConns[c.app]++
	}
	// Accepted by the handler just before Drain or a second pod showed up.
	draining, crowded := h.draining.Load(), h.crowded.Load()
	h.mu.Unlock()
	// The places of the whole installation, once this pod's own allows it.
	var sharedErr error
	placed := false
	if counted && h.Shared != nil {
		placeCtx, cancelPlace := context.WithTimeout(ctx, backendTimeout)
		placed, sharedErr = h.Shared.connect(placeCtx, c.app, quota)
		cancelPlace()
		if sharedErr != nil {
			h.Logf("realtime: app %s: connection quota: %v", c.app, sharedErr)
		}
	}
	defer func() {
		if placed {
			ctx, cancel := context.WithTimeout(context.Background(), backendTimeout)
			defer cancel()
			// A release that fails is healed by the next sync.
			if err := h.Shared.disconnect(ctx, c.app); err != nil {
				h.Logf("realtime: app %s: connection quota: %v", c.app, err)
			}
		}
		h.mu.Lock()
		delete(h.conns, c)
		if counted {
			if h.appConns[c.app]--; h.appConns[c.app] == 0 {
				delete(h.appConns, c.app)
			}
		}
		h.mu.Unlock()
		c.opMu.Lock()
		c.expireAt(time.Time{})
		c.release()
		for name := range c.channels {
			h.leaveChannel(c, name)
		}
		c.opMu.Unlock()
		cancel()
		_ = ws.CloseNow()
		c.wg.Wait()
	}()
	c.opMu.Lock()
	c.expireAt(s.ExpiresAt)
	c.opMu.Unlock()
	switch {
	case draining:
		c.shutdown(CloseRestart, "server restarting")
	case crowded:
		c.shutdown(CloseUnavailable, "unavailable")
	case sharedErr != nil:
		c.shutdown(CloseUnavailable, "unavailable")
	case !counted || h.Shared != nil && !placed:
		c.shutdown(CloseQuotaExceeded, "too many connections")
	}
	if h.admit(ctx, c) && !c.isClosing() {
		c.reply(authOK(c.id, s.ExpiresAt))
	}

	for {
		typ, frame, err := ws.Read(ctx)
		if err != nil {
			return
		}
		// Keep reading to finish the close handshake, but a connection being
		// closed (revoked, say) may no longer do anything.
		if c.isClosing() {
			continue
		}
		c.opMu.Lock()
		h.handle(ctx, c, typ == websocket.MessageBinary, frame)
		c.opMu.Unlock()
	}
}

func (h *Hub) handle(ctx context.Context, c *conn, isBinary bool, frame []byte) {
	cfg := c.session.Config()
	if cfg == nil || !cfg.Enabled {
		c.shutdown(CloseDisabled, "realtime disabled")
		return
	}
	quotas := h.quotasOf(c, cfg)

	m, err := DecodeClient(isBinary, frame, h.MaxMessageBytes)
	// An invalid frame is charged too.
	if v := h.allow(c, quotas, m.Type); v != allowed {
		ref := m.Ref
		if err != nil {
			ref = peekRef(isBinary, frame)
		}
		h.overQuota(c, ref, v)
		return
	}
	if err != nil {
		code := CodeInvalidMessage
		if errors.Is(err, ErrPayloadTooLarge) {
			code = CodePayloadTooLarge
		}
		c.reply(ServerMessage{Type: TypeError, Ref: peekRef(isBinary, frame), Code: code})
		return
	}
	if m.Type == TypeAuth {
		h.renew(ctx, c, m.Token)
		return
	}
	if len(m.Payload) > quotas.MessageBytes {
		c.reply(ServerMessage{Type: TypeError, Ref: m.Ref, Code: CodePayloadTooLarge})
		return
	}

	ctx, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()
	switch m.Type {
	case TypeJoin:
		err = h.join(ctx, c, cfg.Policy, quotas, m)
	case TypeLeave:
		err = h.leave(c, m)
	case TypePublish:
		err = h.publish(ctx, c, cfg.Policy, m)
	case TypePresenceUpdate:
		err = h.updatePresence(ctx, c, cfg.Policy, quotas, m)
	}

	var refused refusal
	switch {
	case errors.As(err, &refused):
		c.reply(ServerMessage{Type: TypeError, Ref: m.Ref, Code: string(refused)})
	case err != nil:
		// The bus or the presence store failed: the client has to resync.
		h.Logf("realtime: app %s: %s: %v", c.app, m.Type, err)
		c.shutdown(CloseUnavailable, "unavailable")
	}
}

// refusal is a request answered with an error code; the connection stays.
type refusal string

func (r refusal) Error() string { return string(r) }

func (h *Hub) join(ctx context.Context, c *conn, policy Policy, quotas Quotas, m ClientMessage) error {
	p := c.session.Principal
	if !policy.Allows(p, m.Channel, ActionJoin) || m.Subscribe && !policy.Allows(p, m.Channel, ActionSubscribe) {
		return refusal(CodeForbidden)
	}
	if !ValidState(m.Presence, quotas.PresenceBytes) {
		return refusal(CodePayloadTooLarge)
	}
	// Joining again changes the subscription and, if sent, the state.
	member, rejoin := c.channels[m.Channel]
	if !rejoin {
		if len(c.channels) >= quotas.ChannelsPerConnection {
			return refusal(CodeQuotaExceeded)
		}
		member = Member{ConnectionID: c.id, UserID: p.UserID, SessionID: c.sid, Principal: p.Kind}
	}
	if len(m.Presence) > 0 {
		member.State = m.Presence
	}
	if err := h.snapshotFits(ctx, c.app, m.Channel, member); err != nil {
		return err
	}

	// Receive before reading the snapshot, so no change falls in between. A
	// client may therefore see an event before "joined": it must apply
	// presence by connection_id.
	if err := h.addLocal(ctx, topic{c.app, m.Channel}, c, m.Subscribe); err != nil {
		return err
	}
	c.channels[m.Channel] = member
	snapshot, err := h.Presence.Join(ctx, c.app, m.Channel, member)
	if err != nil {
		return err
	}
	c.reply(ServerMessage{Type: TypeJoined, Ref: m.Ref, Channel: m.Channel, Presence: &snapshot})

	event := PresenceJoin
	if rejoin {
		event = PresenceUpdate
	}
	return h.announce(ctx, c.app, m.Channel, event, member)
}

func (h *Hub) leave(c *conn, m ClientMessage) error {
	if _, ok := c.channels[m.Channel]; !ok {
		return refusal(CodeNotJoined)
	}
	h.leaveChannel(c, m.Channel)
	c.reply(ServerMessage{Type: TypeAck, Ref: m.Ref})
	return nil
}

// leaveChannel removes the connection from a channel and tells the others. It
// runs on disconnect too, so it uses its own context and only logs failures.
func (h *Hub) leaveChannel(c *conn, channel string) {
	ctx, cancel := context.WithTimeout(context.Background(), backendTimeout)
	defer cancel()
	member := c.channels[channel]
	delete(c.channels, channel)
	err := h.removeLocal(ctx, topic{c.app, channel}, c)
	_, was, leaveErr := h.Presence.Leave(ctx, c.app, channel, c.id)
	if was {
		err = errors.Join(err, h.announce(ctx, c.app, channel, PresenceLeave, member))
	}
	if err = errors.Join(err, leaveErr); err != nil {
		h.Logf("realtime: app %s: leave: %v", c.app, err)
	}
}

func (h *Hub) publish(ctx context.Context, c *conn, policy Policy, m ClientMessage) error {
	if _, ok := c.channels[m.Channel]; !ok {
		return refusal(CodeNotJoined)
	}
	p := c.session.Principal
	if !policy.Allows(p, m.Channel, ActionPublish) {
		return refusal(CodeForbidden)
	}
	if m.To != nil {
		members, err := h.Presence.List(ctx, c.app, m.Channel)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(members, func(x Member) bool { return targets(m.To, x.ConnectionID, x.SessionID) }) {
			return refusal(CodeTargetNotFound)
		}
	}
	// From the authenticated connection, never from the frame.
	from := Sender{ConnectionID: c.id, SessionID: c.sid, UserID: p.UserID, Principal: p.Kind}
	// Control characters grow up to six times in a text frame; one that does
	// not fit a queue would disconnect every subscriber.
	if !m.Binary && 6*len(m.Payload) > h.QueueBytes/2 {
		_, frame, err := EncodeDelivery(m.Channel, from, m.Payload, false)
		if err != nil {
			return err
		}
		if len(frame) > h.QueueBytes/2 {
			return refusal(CodePayloadTooLarge)
		}
	}
	if err := h.Bus.Publish(ctx, c.app, m.Channel, Envelope{
		From: from,
		To:   m.To, Self: m.Self, Binary: m.Binary, Payload: m.Payload,
	}); err != nil {
		return err
	}
	c.reply(ServerMessage{Type: TypeAck, Ref: m.Ref})
	return nil
}

func targets(to *Target, connectionID, sessionID string) bool {
	if to.ConnectionID != "" {
		return to.ConnectionID == connectionID
	}
	return to.SessionID != "" && to.SessionID == sessionID
}

func (h *Hub) updatePresence(ctx context.Context, c *conn, policy Policy, quotas Quotas, m ClientMessage) error {
	member, ok := c.channels[m.Channel]
	if !ok {
		return refusal(CodeNotJoined)
	}
	if !policy.Allows(c.session.Principal, m.Channel, ActionJoin) {
		return refusal(CodeForbidden)
	}
	if !ValidState(m.State, quotas.PresenceBytes) {
		return refusal(CodePayloadTooLarge)
	}
	if len(m.State) > len(member.State) {
		grown := member
		grown.State = m.State
		if err := h.snapshotFits(ctx, c.app, m.Channel, grown); err != nil {
			return err
		}
	}
	updated, ok, err := h.Presence.Update(ctx, c.app, m.Channel, c.id, m.State)
	if err != nil {
		return err
	}
	if !ok {
		return refusal(CodeNotJoined)
	}
	member.State = m.State
	c.channels[m.Channel] = member
	c.reply(ServerMessage{Type: TypeAck, Ref: m.Ref})
	return h.announce(ctx, c.app, m.Channel, PresenceUpdate, updated)
}

// memberOverhead bounds the encoded size of a member without its state.
const memberOverhead = 256

// snapshotFits refuses a member that would make the channel's "joined"
// snapshot too big for a queue, which would disconnect whoever joins next.
// Concurrent joins may overshoot, hence only half of the queue.
func (h *Hub) snapshotFits(ctx context.Context, app, channel string, member Member) error {
	members, err := h.Presence.List(ctx, app, channel)
	if err != nil {
		return err
	}
	size := memberOverhead + len(member.State)
	for _, m := range members {
		if m.ConnectionID != member.ConnectionID {
			size += memberOverhead + len(m.State)
		}
	}
	if size > h.QueueBytes/2 {
		return refusal(CodeQuotaExceeded)
	}
	return nil
}

// renew accepts a new token of the same identity and applies what it now
// allows. Anything else ends the connection.
func (h *Hub) renew(ctx context.Context, c *conn, token string) {
	// Bounded: the connection's operations wait on this.
	authCtx, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()
	id, err := c.session.Reauthenticate(authCtx, token)
	old := c.session.Identity
	if err != nil || id.Principal.Kind != old.Principal.Kind || id.Principal.UserID != old.Principal.UserID ||
		id.SessionID != old.SessionID || id.TokenID != old.TokenID {
		c.shutdown(CloseUnauthenticated, "unauthorized")
		return
	}
	cfg := c.session.Config()
	if cfg == nil || !cfg.Enabled {
		c.shutdown(CloseDisabled, "realtime disabled")
		return
	}
	c.session.Identity = id
	c.expireAt(id.ExpiresAt)
	c.reply(authOK(c.id, id.ExpiresAt))

	h.applyPolicy(c, cfg.Policy)
}

// addLocal and removeLocal call the bus outside h.mu, which the dispatcher
// needs: a remote bus waits for a confirmation arriving behind its events.
// The topic's lock keeps its subscribe and unsubscribe in order.
func (h *Hub) addLocal(ctx context.Context, t topic, c *conn, subscribe bool) error {
	lock := h.topicLock(t)
	lock.Lock()
	defer lock.Unlock()
	h.mu.RLock()
	_, here := h.channels[t]
	h.mu.RUnlock()
	if !here {
		ctx, cancel := context.WithTimeout(ctx, backendTimeout)
		defer cancel()
		if err := h.Bus.Subscribe(ctx, t.appID, t.channel); err != nil {
			return err
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.channels[t] == nil {
		h.channels[t] = map[*conn]bool{}
	}
	h.channels[t][c] = subscribe
	return nil
}

func (h *Hub) removeLocal(ctx context.Context, t topic, c *conn) error {
	lock := h.topicLock(t)
	lock.Lock()
	defer lock.Unlock()
	h.mu.Lock()
	delete(h.channels[t], c)
	members, ok := h.channels[t]
	empty := ok && len(members) == 0
	if empty {
		delete(h.channels, t)
	}
	h.mu.Unlock()
	if !empty {
		return nil
	}
	return h.Bus.Unsubscribe(ctx, t.appID, t.channel)
}

func (h *Hub) topicLock(t topic) *sync.Mutex {
	return &h.topicLocks[maphash.Comparable(topicSeed, t)%uint64(len(h.topicLocks))]
}

var topicSeed = maphash.MakeSeed()

// unsubscribe stops deliveries to a member, reporting whether it received any.
func (h *Hub) unsubscribe(t topic, c *conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.channels[t][c] {
		return false
	}
	h.channels[t][c] = false
	return true
}

func (h *Hub) announce(ctx context.Context, app, channel, event string, m Member) error {
	return h.Bus.Publish(ctx, app, channel, Envelope{Presence: &PresenceEvent{Event: event, Member: m}})
}

// dispatchLoop is the only consumer of the bus. It must not publish: with a
// full queue that would deadlock. Sending to a connection never blocks.
func (h *Hub) dispatchLoop() {
	for {
		select {
		case <-h.done:
			return
		case e := <-h.Bus.Receive():
			h.dispatch(e)
		}
	}
}

func (h *Hub) dispatch(e Event) {
	defer func() {
		if p := recover(); p != nil {
			h.Logf("realtime: dispatch panic (%T)\n%s", p, debug.Stack())
		}
	}()
	if e.Lost {
		h.Logf("realtime: bus subscription lost, closing connections")
		for _, c := range h.connections() {
			c.shutdown(CloseUnavailable, "unavailable")
		}
		return
	}
	if e.Control != nil {
		h.control(*e.Control)
		return
	}
	env := e.Envelope
	if env == nil {
		return
	}

	var to []*conn
	h.mu.RLock()
	for c, subscribed := range h.channels[topic{e.AppID, e.Channel}] {
		switch {
		case env.Presence != nil:
			if c.id == env.Presence.Member.ConnectionID {
				continue
			}
		case !subscribed,
			c.id == env.From.ConnectionID && !env.Self,
			env.To != nil && !targets(env.To, c.id, c.sid):
			continue
		}
		to = append(to, c)
	}
	h.mu.RUnlock()
	if len(to) == 0 {
		return
	}

	typ, frame, err := encodeEvent(e.Channel, env)
	if err != nil {
		h.Logf("realtime: app %s: encode: %v", e.AppID, err)
		return
	}
	for _, c := range to {
		c.send(typ, frame)
	}
}

func encodeEvent(channel string, env *Envelope) (websocket.MessageType, []byte, error) {
	if env.Presence != nil {
		frame, err := encodeJSON(ServerMessage{Type: TypePresence, Channel: channel, Event: env.Presence.Event, Member: &env.Presence.Member})
		return websocket.MessageText, frame, err
	}
	isBinary, frame, err := EncodeDelivery(channel, env.From, env.Payload, env.Binary)
	if isBinary {
		return websocket.MessageBinary, frame, err
	}
	return websocket.MessageText, frame, err
}

func (h *Hub) recoverConn(c *conn) {
	if p := recover(); p != nil {
		h.Logf("realtime: panic (%T) in app %s\n%s", p, c.app, debug.Stack())
		c.shutdown(int(websocket.StatusInternalError), "internal error")
	}
}

func (c *conn) reply(m ServerMessage) {
	frame, err := encodeJSON(m)
	if err != nil {
		c.hub.Logf("realtime: app %s: encode reply: %v", c.app, err)
		return
	}
	c.send(websocket.MessageText, frame)
}

// peekRef recovers the ref of a frame that was refused, so the client can
// match the error to its request.
func peekRef(isBinary bool, frame []byte) string {
	if isBinary {
		if len(frame) < 2 || int(binary.BigEndian.Uint16(frame)) > len(frame)-2 {
			return ""
		}
		frame = frame[2 : 2+int(binary.BigEndian.Uint16(frame))]
	}
	var m struct {
		Ref string `json:"ref"`
	}
	if json.Unmarshal(frame, &m) != nil || len(m.Ref) > maxRefLen {
		return ""
	}
	return m.Ref
}
