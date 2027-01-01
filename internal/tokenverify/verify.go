// Package tokenverify is the one place that decides whether a token signed
// with an app's secret is accepted. The REST API and Realtime both use it, so a
// token revoked for one is refused by the other.
package tokenverify

import (
	"context"
	"errors"
	"time"

	jwtlib "github.com/golang-jwt/jwt/v5"

	"github.com/zeeplabs/zeep-orbit/internal/auth"
	"github.com/zeeplabs/zeep-orbit/internal/tokencache"
)

// Verify fails with one of these. ErrInactive is only for a genuine app token
// that has been revoked or has expired in the database.
var (
	ErrInvalid  = errors.New("invalid token")
	ErrInactive = errors.New("token revoked or expired")
)

const (
	appTokenType = "app_token"
	touchTimeout = 5 * time.Second
)

// AppTokens is the stored state of app tokens.
type AppTokens interface {
	// Lookup fails when there is no token with this jti.
	Lookup(ctx context.Context, jti string) (revokedAt, expiresAt *time.Time, err error)
	// Touch records that the token was used.
	Touch(ctx context.Context, jti string)
}

// Token is what an accepted token says.
type Token struct {
	// Type is the token_type claim: empty for an end user, "app_token" for an
	// app token. Callers that need an end user must check it.
	Type      string
	AppToken  bool
	Subject   string
	Email     string
	App       string
	Role      string
	SessionID string
	JTI       string
	// ExpiresAt is the exp claim, zero when the token has none.
	ExpiresAt time.Time
}

// Verify checks signature and expiry, and for app tokens that the token is
// still active. A nil store skips that last check.
//
// A validly signed token whose claims have unexpected types is accepted with no
// identity (only Type and JTI, which decide the app-token check).
func Verify(ctx context.Context, store AppTokens, secret []byte, raw string) (Token, error) {
	key := func(*jwtlib.Token) (any, error) { return secret, nil }
	methods := jwtlib.WithValidMethods([]string{"HS256"})
	all := jwtlib.MapClaims{}
	parsed, err := jwtlib.ParseWithClaims(raw, all, key, methods)
	if err != nil || !parsed.Valid {
		return Token{}, ErrInvalid
	}

	var tok Token
	tok.Type, _ = all["token_type"].(string)
	tok.AppToken = tok.Type == appTokenType
	tok.JTI, _ = all["jti"].(string)
	// auth.Claims is what zeep-orbit itself issues; a token that does not fit
	// it carries no identity.
	if c, err := auth.ParseJWT(secret, raw); err == nil {
		tok.Subject, tok.Email, tok.App, tok.Role, tok.SessionID = c.Subject, c.Email, c.App, c.Role, c.SessionID
		if c.ExpiresAt != nil {
			tok.ExpiresAt = c.ExpiresAt.Time
		}
	}

	if tok.AppToken && store != nil {
		if err := checkAppToken(ctx, store, tok.JTI); err != nil {
			return Token{}, err
		}
	}
	return tok, nil
}

func checkAppToken(ctx context.Context, store AppTokens, jti string) error {
	if jti == "" {
		return ErrInvalid
	}
	active, cached := tokencache.IsActive(jti)
	if !cached {
		// The generation stops a lookup that raced a revocation from caching
		// the old answer.
		gen := tokencache.Generation()
		revokedAt, expiresAt, err := store.Lookup(ctx, jti)
		if err != nil {
			tokencache.SetIfGeneration(jti, false, gen)
			return ErrInvalid
		}
		active = revokedAt == nil && (expiresAt == nil || !time.Now().After(*expiresAt))
		tokencache.SetIfGeneration(jti, active, gen)
	}
	if !active {
		return ErrInactive
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), touchTimeout)
		defer cancel()
		store.Touch(ctx, jti)
	}()
	return nil
}
