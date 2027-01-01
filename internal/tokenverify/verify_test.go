package tokenverify

import (
	"context"
	"errors"
	"testing"
	"time"

	jwtlib "github.com/golang-jwt/jwt/v5"

	"github.com/zeeplabs/zeep-orbit/internal/auth"
	"github.com/zeeplabs/zeep-orbit/internal/tokencache"
)

var secret = []byte("test-secret-test-secret-test-secret")

type fakeStore struct {
	revokedAt, expiresAt *time.Time
	err                  error
	lookups              int
	touched              chan string
}

func (f *fakeStore) Lookup(context.Context, string) (*time.Time, *time.Time, error) {
	f.lookups++
	return f.revokedAt, f.expiresAt, f.err
}

func (f *fakeStore) Touch(_ context.Context, jti string) {
	if f.touched != nil {
		f.touched <- jti
	}
}

func appToken(t *testing.T, jti string) string {
	t.Helper()
	raw, err := auth.IssueAppTokenJWT(secret, jti, "app1", nil)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestVerifyUserToken(t *testing.T) {
	raw, err := auth.IssueSessionJWT(secret, "u1", "a@b.co", "app1", "admin", "s1")
	if err != nil {
		t.Fatal(err)
	}
	store := &fakeStore{}
	tok, err := Verify(context.Background(), store, secret, raw)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AppToken || tok.Subject != "u1" || tok.Email != "a@b.co" || tok.App != "app1" ||
		tok.Role != "admin" || tok.SessionID != "s1" || tok.ExpiresAt.Before(time.Now()) || store.lookups != 0 {
		t.Fatalf("token = %+v, lookups %d", tok, store.lookups)
	}
}

func TestVerifyRejectsBadTokens(t *testing.T) {
	expired := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, jwtlib.MapClaims{"sub": "u1", "exp": time.Now().Add(-time.Hour).Unix()})
	expiredRaw, _ := expired.SignedString(secret)
	otherAlg, _ := jwtlib.NewWithClaims(jwtlib.SigningMethodHS512, jwtlib.MapClaims{"sub": "u1"}).SignedString(secret)
	wrongKey, _ := auth.IssueJWT([]byte("another-secret-another-secret-xx"), "u1", "", "app1", "")

	for name, raw := range map[string]string{
		"empty": "", "garbage": "x.y.z", "expired": expiredRaw, "other alg": otherAlg,
		"wrong key": wrongKey, "app token without jti": appToken(t, ""),
	} {
		if _, err := Verify(context.Background(), &fakeStore{}, secret, raw); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestVerifyAppToken(t *testing.T) {
	past, future := time.Now().Add(-time.Minute), time.Now().Add(time.Hour)
	for name, tc := range map[string]struct {
		store *fakeStore
		want  error
	}{
		"active":        {&fakeStore{}, nil},
		"not yet due":   {&fakeStore{expiresAt: &future}, nil},
		"revoked":       {&fakeStore{revokedAt: &past}, ErrInactive},
		"expired in db": {&fakeStore{expiresAt: &past}, ErrInactive},
		"unknown":       {&fakeStore{err: errors.New("no rows")}, ErrInvalid},
	} {
		tokencache.Clear()
		tok, err := Verify(context.Background(), tc.store, secret, appToken(t, "jti-1"))
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
		if err == nil && (!tok.AppToken || tok.JTI != "jti-1" || tok.Subject != "app1") {
			t.Errorf("%s: token = %+v", name, tok)
		}
	}
}

// The answer is cached, and use is recorded without blocking the request.
func TestVerifyAppTokenCachesAndTouches(t *testing.T) {
	tokencache.Clear()
	store := &fakeStore{touched: make(chan string, 2)}
	raw := appToken(t, "jti-2")
	for range 2 {
		if _, err := Verify(context.Background(), store, secret, raw); err != nil {
			t.Fatal(err)
		}
	}
	if store.lookups != 1 {
		t.Errorf("lookups = %d, want 1", store.lookups)
	}
	for range 2 {
		select {
		case jti := <-store.touched:
			if jti != "jti-2" {
				t.Errorf("touched %q", jti)
			}
		case <-time.After(time.Second):
			t.Fatal("not touched")
		}
	}
}

// Without a database there is nothing to check an app token against; REST
// has always accepted it then.
func TestVerifyWithoutStore(t *testing.T) {
	if _, err := Verify(context.Background(), nil, secret, appToken(t, "jti-3")); err != nil {
		t.Fatal(err)
	}
}

// Whoever holds an app's secret can mint tokens. REST has always accepted a
// validly signed one with unexpected claim types, without a user identity.
// The app-token check must still apply to it.
func TestVerifyUnexpectedClaimTypes(t *testing.T) {
	sign := func(c jwtlib.MapClaims) string {
		raw, err := jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, c).SignedString(secret)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	tok, err := Verify(context.Background(), &fakeStore{}, secret, sign(jwtlib.MapClaims{"sub": "u1", "role": []string{"a"}}))
	if err != nil || tok.Subject != "" || tok.AppToken {
		t.Fatalf("token = %+v, err %v", tok, err)
	}

	tokencache.Clear()
	past := time.Now().Add(-time.Minute)
	raw := sign(jwtlib.MapClaims{"token_type": "app_token", "jti": "jti-4", "role": 7})
	if _, err := Verify(context.Background(), &fakeStore{revokedAt: &past}, secret, raw); !errors.Is(err, ErrInactive) {
		t.Fatalf("err = %v, want ErrInactive", err)
	}
}
