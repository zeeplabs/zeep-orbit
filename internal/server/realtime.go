package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"github.com/zeeplabs/zeep-orbit/internal/auth"
	"github.com/zeeplabs/zeep-orbit/internal/dashboard"
	"github.com/zeeplabs/zeep-orbit/internal/db"
	"github.com/zeeplabs/zeep-orbit/internal/realtime"
	"github.com/zeeplabs/zeep-orbit/internal/registry"
	"github.com/zeeplabs/zeep-orbit/internal/tokenverify"
)

// RealtimeConfig is the installation-wide realtime configuration.
type RealtimeConfig struct {
	Enabled          bool
	TrustedProxyHops int
	MaxMessageBytes  int
	// MaxConnectionsPerApp is per pod; zero takes the default.
	MaxConnectionsPerApp int
	// RedisURL shares messages and presence between replicas; without it only
	// one replica may serve.
	RedisURL string
	// sweepInterval overrides how often sessions are rechecked, for tests.
	sweepInterval time.Duration
}

// WithRealtime configures /{app}/_realtime. Without it, it answers 404.
func WithRealtime(cfg RealtimeConfig) Option {
	return func(o *serverOptions) { o.realtime = cfg }
}

// newRealtimeHandler wires the realtime package, which cannot import the
// registry or the token verification itself.
//
// close drains and stops the hub; it is nil when realtime is off.
func newRealtimeHandler(cfg RealtimeConfig, reg *registry.Registry, pool *db.Pool, logger *zap.Logger) (realtimeParts, error) {
	var store tokenverify.AppTokens
	if pool != nil {
		store = appTokenStore{pool}
	}
	logf := func(format string, args ...any) { logger.Sugar().Errorf(format, args...) }
	var (
		serve     func(context.Context, *websocket.Conn, realtime.Session)
		closeHub  func(context.Context)
		available func() bool
		revoker   realtime.Revoker = realtime.NopRevoker{}
	)
	if cfg.Enabled {
		bus, presence, shared, closeBus, err := newRealtimeBus(cfg.RedisURL, pool)
		if err != nil {
			return realtimeParts{}, err
		}
		options := realtime.HubOptions{
			Bus:             bus,
			Presence:        presence,
			Shared:          shared,
			MaxMessageBytes: cfg.MaxMessageBytes,
			Limits:          realtime.Quotas{Connections: cfg.MaxConnectionsPerApp},
			Logf:            logf,
			SweepInterval:   cfg.sweepInterval,
		}
		if pool != nil {
			options.LiveSessions = func(ctx context.Context, name string, ids []string) (map[string]string, error) {
				app, ok := reg.Get(name)
				if !ok {
					return nil, nil
				}
				return auth.LiveSessions(ctx, pool, app.SchemaName, ids)
			}
			options.LiveTokens = func(ctx context.Context, name string, jtis []string) (map[string]bool, error) {
				return dashboard.LiveAppTokens(ctx, pool, name, jtis)
			}
		}
		if pool != nil {
			var id [16]byte
			_, _ = rand.Read(id[:]) // never fails
			instance := hex.EncodeToString(id[:])
			options.Heartbeat = func(ctx context.Context) (int, error) {
				kind := "memory"
				if cfg.RedisURL != "" {
					kind = "redis"
				}
				return dashboard.HeartbeatRealtimeInstance(ctx, pool, instance, kind)
			}
			options.Unregister = func(ctx context.Context) error {
				return dashboard.RemoveRealtimeInstance(ctx, pool, instance)
			}
		}
		hub := realtime.NewHub(options)
		serve, revoker, available = hub.Serve, hub, hub.Available
		closeHub = func(ctx context.Context) { hub.Drain(ctx); hub.Close(); closeBus() }
	}
	handler := realtime.NewHandler(realtime.Options{
		Serve:            serve,
		Available:        available,
		Enabled:          cfg.Enabled,
		TrustedProxyHops: cfg.TrustedProxyHops,
		MaxMessageBytes:  cfg.MaxMessageBytes,
		AppName:          func(r *http.Request) string { return chi.URLParam(r, "app") },
		App: func(name string) ([]byte, *realtime.AppConfig, bool) {
			app, ok := reg.Get(name)
			if !ok {
				return nil, nil, false
			}
			return []byte(app.Config.Auth.JWTSecret), app.Realtime, true
		},
		Authenticate: func(ctx context.Context, secret []byte, token string) (realtime.Identity, error) {
			tok, err := tokenverify.Verify(ctx, store, secret, token)
			if err != nil {
				return realtime.Identity{}, err
			}
			id := realtime.Identity{ExpiresAt: tok.ExpiresAt}
			switch {
			case tok.AppToken:
				id.Principal = realtime.Principal{Kind: realtime.PrincipalService}
				id.TokenID = tok.JTI
			case tok.Type == "":
				id.Principal = realtime.Principal{Kind: realtime.PrincipalUser, UserID: tok.Subject, Role: tok.Role}
				id.SessionID = tok.SessionID
			default:
				return realtime.Identity{}, errors.New("unsupported token type")
			}
			return id, nil
		},
		Logf: logf,
	})
	limits := realtime.Quotas{Connections: cfg.MaxConnectionsPerApp, MessageBytes: cfg.MaxMessageBytes}.WithDefaults()
	status := func() dashboard.RealtimeStatus {
		return dashboard.RealtimeStatus{Enabled: cfg.Enabled, Available: available != nil && available(), Limits: limits}
	}
	return realtimeParts{handler: handler, revoker: revoker, close: closeHub, status: status}, nil
}

type realtimeParts struct {
	handler http.Handler
	revoker realtime.Revoker
	close   func(context.Context)
	status  func() dashboard.RealtimeStatus
}

// newRealtimeBus returns the bus and presence store of one replica, or those
// shared through Redis, which also counts the quotas.
func newRealtimeBus(url string, pool *db.Pool) (realtime.Bus, realtime.Presence, realtime.SharedLimits, func(), error) {
	if url == "" {
		bus := realtime.NewMemoryBus(realtimeBusBuffer)
		return bus, realtime.NewMemoryPresence(), nil, bus.Close, nil
	}
	var installation string
	if pool != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		id, err := dashboard.InstallationID(ctx, pool)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		installation = id
	}
	bus, err := realtime.NewRedisBus(url, installation, realtimeBusBuffer)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	presence := realtime.NewRedisPresence(bus)
	return bus, presence, realtime.NewRedisLimits(presence), func() { presence.Close(); bus.Close() }, nil
}

// realtimeBusBuffer is how many events may wait for the hub's dispatcher.
const realtimeBusBuffer = 1024

// maxRealtimeMessageBytes bounds REALTIME_MAX_MESSAGE_BYTES: every subscriber
// of a channel buffers the whole message.
const maxRealtimeMessageBytes = 1 << 20

// RealtimeConfigFromEnv reads the REALTIME_* variables. An unset variable
// keeps its default; an invalid one is an error, so boot fails loudly.
func RealtimeConfigFromEnv() (RealtimeConfig, error) {
	var c RealtimeConfig
	if v := os.Getenv("REALTIME_ENABLED"); v != "" {
		enabled, err := strconv.ParseBool(v)
		if err != nil {
			return RealtimeConfig{}, fmt.Errorf("REALTIME_ENABLED: %q is not a boolean", v)
		}
		c.Enabled = enabled
	}
	if v := os.Getenv("REALTIME_REDIS_URL"); v != "" {
		// The parse error may quote the URL, password included.
		if _, err := redis.ParseURL(v); err != nil {
			return RealtimeConfig{}, errors.New("REALTIME_REDIS_URL: not a valid redis:// or rediss:// URL")
		}
		c.RedisURL = v
	}
	for name, field := range map[string]struct {
		dst      *int
		min, max int
	}{
		"REALTIME_TRUSTED_PROXY_HOPS": {&c.TrustedProxyHops, 0, 16},
		"REALTIME_MAX_MESSAGE_BYTES":  {&c.MaxMessageBytes, 1, maxRealtimeMessageBytes},
		// Bounds memory: each connection may queue up to 1 MB.
		"REALTIME_MAX_CONNECTIONS_PER_APP": {&c.MaxConnectionsPerApp, 1, 100000},
	} {
		v := os.Getenv(name)
		if v == "" {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < field.min || n > field.max {
			return RealtimeConfig{}, fmt.Errorf("%s: %q must be a number from %d to %d", name, v, field.min, field.max)
		}
		*field.dst = n
	}
	return c, nil
}
