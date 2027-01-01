package realtime

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Subprotocol is the version of the wire protocol a client must offer.
const Subprotocol = "orbit.realtime.v1"

const (
	defaultAuthTimeout     = 5 * time.Second
	defaultMaxPending      = 500
	defaultMaxPendingPerIP = 20
	defaultMaxMessageBytes = 64 * 1024
	// headerAllowance is what a frame may carry besides its payload.
	headerAllowance = 4096
)

// Identity is who a token says the caller is.
type Identity struct {
	Principal Principal
	// SessionID is the login session of a user token.
	SessionID string
	// TokenID is the jti of an app token.
	TokenID string
	// ExpiresAt is zero for a token that never expires.
	ExpiresAt time.Time
}

// Session is an authenticated connection.
type Session struct {
	ConnectionID string
	App          string
	Identity

	// Config returns the app's current realtime config, nil once it is gone.
	Config func() *AppConfig
	// Origin is the browser origin the connection came from, if any.
	Origin string
	// Stale reports that the app's signing secret changed since the connect.
	Stale func() bool
	// Reauthenticate validates a new token against the app's current secret.
	Reauthenticate func(ctx context.Context, token string) (Identity, error)
}

// Options configures the handler. The functions are injected because this
// package sits below the registry and auth packages.
type Options struct {
	// Enabled is the installation switch (REALTIME_ENABLED).
	Enabled bool
	// AppName extracts the app from the request path.
	AppName func(*http.Request) string
	// App returns an app's signing secret and realtime config (nil when never
	// configured).
	App func(name string) (secret []byte, config *AppConfig, ok bool)
	// Authenticate validates a token signed for the app.
	Authenticate func(ctx context.Context, secret []byte, token string) (Identity, error)
	// Serve runs an authenticated connection until it ends. It sends auth_ok
	// once it accepts the connection.
	Serve func(context.Context, *websocket.Conn, Session)
	// Available reports whether this pod may take connections now.
	Available func() bool

	AuthTimeout time.Duration
	// MaxPending and MaxPendingPerIP cap unauthenticated connections per pod.
	MaxPending      int
	MaxPendingPerIP int
	// TrustedProxyHops is how many reverse proxies append to X-Forwarded-For.
	TrustedProxyHops int
	// MaxMessageBytes is the installation cap on a payload.
	MaxMessageBytes int
	// Logf must never be given payloads, tokens or channel names.
	Logf func(format string, args ...any)
}

type handler struct {
	Options
	pending   *pendingLimiter
	proxyHint sync.Once
}

// NewHandler serves GET /{app}/_realtime.
func NewHandler(o Options) http.Handler {
	if o.AuthTimeout <= 0 {
		o.AuthTimeout = defaultAuthTimeout
	}
	if o.MaxPending <= 0 {
		o.MaxPending = defaultMaxPending
	}
	if o.MaxPendingPerIP <= 0 {
		o.MaxPendingPerIP = defaultMaxPendingPerIP
	}
	if o.MaxMessageBytes <= 0 {
		o.MaxMessageBytes = defaultMaxMessageBytes
	}
	if o.Serve == nil {
		o.Serve = discard
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	return &handler{Options: o, pending: newPendingLimiter(o.MaxPending, o.MaxPendingPerIP)}
}

// discard accepts a connection and ignores what it sends.
func discard(ctx context.Context, c *websocket.Conn, s Session) {
	if writeMessage(ctx, c, authOK(s.ConnectionID, s.ExpiresAt)) != nil {
		return
	}
	for {
		if _, _, err := c.Read(ctx); err != nil {
			return
		}
	}
}

// ServeHTTP refuses as much as it can before upgrading: disabled, foreign
// origin, too many unauthenticated connections, bad Authorization header. A
// token is never read from the URL, which ends up in access logs.
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	app := h.AppName(r)
	secret, config, ok := h.App(app)
	// One answer for unknown and disabled, so apps cannot be enumerated.
	if !h.Enabled || !ok || config == nil || !config.Enabled {
		http.Error(w, "realtime is not enabled", http.StatusNotFound)
		return
	}
	if !originAllowed(r.Header.Values("Origin"), config.AllowedOrigins) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	if h.Available != nil && !h.Available() {
		http.Error(w, "realtime is unavailable", http.StatusServiceUnavailable)
		return
	}
	if h.TrustedProxyHops == 0 && r.Header.Get("X-Forwarded-For") != "" {
		h.proxyHint.Do(func() {
			h.Logf("realtime: request has X-Forwarded-For but REALTIME_TRUSTED_PROXY_HOPS is 0: " +
				"behind a proxy all clients share one limit of pending connections")
		})
	}
	release, ok := h.pending.acquire(clientIP(r, h.TrustedProxyHops))
	if !ok {
		http.Error(w, "too many pending connections", http.StatusTooManyRequests)
		return
	}
	defer release()

	var identity *Identity
	if header := r.Header.Get("Authorization"); header != "" {
		token, found := strings.CutPrefix(header, "Bearer ")
		id, err := h.identify(r.Context(), secret, token)
		if !found || err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		identity = &id
	}

	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{Subprotocol},
		// Origin is checked above: the library's default allows the server's
		// own host, and here an empty list must refuse every browser.
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer c.CloseNow()
	defer func() {
		if p := recover(); p != nil {
			// The value may carry payload: log only its type.
			h.Logf("realtime: panic (%T) in app %s\n%s", p, app, debug.Stack())
			_ = c.Close(websocket.StatusInternalError, "internal error")
		}
	}()
	if c.Subprotocol() != Subprotocol {
		_ = c.Close(websocket.StatusPolicyViolation, "subprotocol "+Subprotocol+" required")
		return
	}
	// Small until authenticated: a token needs little.
	c.SetReadLimit(int64(h.MaxMessageBytes) + headerAllowance)

	// The connection outlives the request context.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if identity == nil {
		if identity = h.authenticateByMessage(ctx, c, secret); identity == nil {
			return
		}
	}
	release()
	// A text payload arrives JSON escaped, up to six times its size; the
	// payload itself is checked after decoding.
	c.SetReadLimit(6*int64(h.MaxMessageBytes) + headerAllowance)

	s := Session{ConnectionID: newConnectionID(), App: app, Identity: *identity, Origin: r.Header.Get("Origin")}
	s.Stale = func() bool {
		current, _, ok := h.App(app)
		return ok && !bytes.Equal(current, secret)
	}
	s.Config = func() *AppConfig {
		_, config, ok := h.App(app)
		if !ok {
			return nil
		}
		return config
	}
	s.Reauthenticate = func(ctx context.Context, token string) (Identity, error) {
		secret, _, ok := h.App(app)
		if !ok {
			return Identity{}, ErrInvalidMessage
		}
		return h.identify(ctx, secret, token)
	}
	h.Serve(ctx, c, s)
}

// identify authenticates a token and requires what a connection needs to be
// revocable later: a session for users, a jti for app tokens.
func (h *handler) identify(ctx context.Context, secret []byte, token string) (Identity, error) {
	id, err := h.Authenticate(ctx, secret, token)
	if err != nil {
		return Identity{}, err
	}
	switch p := id.Principal; {
	case p.Kind == PrincipalUser && p.UserID != "" && id.SessionID != "":
	case p.Kind == PrincipalService && id.TokenID != "":
	default:
		return Identity{}, ErrInvalidMessage
	}
	return id, nil
}

// authenticateByMessage waits for the first frame to be a valid auth. It
// closes the connection and returns nil otherwise.
func (h *handler) authenticateByMessage(ctx context.Context, c *websocket.Conn, secret []byte) *Identity {
	// A timer, not a context deadline: cancelling a read would drop the
	// connection without the close code.
	timer := time.AfterFunc(h.AuthTimeout, func() {
		_ = c.Close(websocket.StatusCode(CloseAuthTimeout), "authentication timeout")
	})
	typ, frame, err := c.Read(ctx)
	if !timer.Stop() || err != nil {
		return nil
	}
	m, err := DecodeClient(typ == websocket.MessageBinary, frame, h.MaxMessageBytes)
	if err == nil && m.Type == TypeAuth {
		if id, err := h.identify(ctx, secret, m.Token); err == nil {
			return &id
		}
	}
	_ = c.Close(websocket.StatusCode(CloseUnauthenticated), "unauthorized")
	return nil
}

const writeTimeout = 10 * time.Second

func writeMessage(ctx context.Context, c *websocket.Conn, m ServerMessage) error {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	frame, err := encodeJSON(m)
	if err != nil {
		return err
	}
	return c.Write(ctx, websocket.MessageText, frame)
}

// originAllowed accepts a request with no Origin (not a browser) and otherwise
// requires an exact entry of the app's list.
func originAllowed(origins, allowed []string) bool {
	switch len(origins) {
	case 0:
		return true
	case 1:
		return slices.ContainsFunc(allowed, func(a string) bool { return strings.EqualFold(a, origins[0]) })
	default:
		return false
	}
}

// clientIP is the peer address, or the X-Forwarded-For entry appended by the
// outermost trusted proxy. Entries further left are whatever the client sent.
func clientIP(r *http.Request, trustedHops int) string {
	if trustedHops > 0 {
		entries := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		if len(entries) >= trustedHops {
			if ip := net.ParseIP(strings.TrimSpace(entries[len(entries)-trustedHops])); ip != nil {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func newConnectionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails
	return hex.EncodeToString(b[:])
}

func authOK(connectionID string, expiresAt time.Time) ServerMessage {
	m := ServerMessage{Type: TypeAuthOK, ConnectionID: connectionID}
	if !expiresAt.IsZero() {
		m.ExpiresAt = expiresAt.Unix()
	}
	return m
}
