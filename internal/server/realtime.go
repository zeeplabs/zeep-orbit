package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"

	"github.com/go-chi/chi/v5"
	"go.uber.org/zap"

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
}

// WithRealtime configures /{app}/_realtime. Without it, it answers 404.
func WithRealtime(cfg RealtimeConfig) Option {
	return func(o *serverOptions) { o.realtime = cfg }
}

// newRealtimeHandler wires the realtime package, which cannot import the
// registry or the token verification itself.
func newRealtimeHandler(cfg RealtimeConfig, reg *registry.Registry, pool *db.Pool, logger *zap.Logger) http.Handler {
	var store tokenverify.AppTokens
	if pool != nil {
		store = appTokenStore{pool}
	}
	return realtime.NewHandler(realtime.Options{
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
		Logf: func(format string, args ...any) { logger.Sugar().Errorf(format, args...) },
	})
}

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
	for name, field := range map[string]struct {
		dst      *int
		min, max int
	}{
		"REALTIME_TRUSTED_PROXY_HOPS": {&c.TrustedProxyHops, 0, 16},
		"REALTIME_MAX_MESSAGE_BYTES":  {&c.MaxMessageBytes, 1, maxRealtimeMessageBytes},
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
