package github

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

// The secondary (abuse) limit answers 403 or 429 with Retry-After and leaves
// X-RateLimit-Remaining above zero. It must become a rate limit with a reset
// time (the sync then backs off globally), not a permission failure.
func TestSecondaryRateLimit(t *testing.T) {
	future := time.Now().Add(90 * time.Second).UTC()
	cases := []struct {
		name       string
		status     int
		headers    map[string]string
		wantLimit  bool
		wantPerm   bool
		wantWithin [2]time.Duration // bounds for ResetAt-now; zero means no reset time expected
	}{
		{"403 with Retry-After seconds", http.StatusForbidden,
			map[string]string{"Retry-After": "60", "X-RateLimit-Remaining": "4000"}, true, false, [2]time.Duration{55 * time.Second, 65 * time.Second}},
		{"429 with Retry-After seconds", http.StatusTooManyRequests,
			map[string]string{"Retry-After": "30"}, true, false, [2]time.Duration{25 * time.Second, 35 * time.Second}},
		{"403 with Retry-After HTTP date", http.StatusForbidden,
			map[string]string{"Retry-After": future.Format(http.TimeFormat)}, true, false, [2]time.Duration{80 * time.Second, 95 * time.Second}},
		{"429 without any header", http.StatusTooManyRequests, nil, true, false, [2]time.Duration{}},
		{"429 with an unusable Retry-After", http.StatusTooManyRequests,
			map[string]string{"Retry-After": "soon"}, true, false, [2]time.Duration{}},
		{"403 without a rate signal stays a permission error", http.StatusForbidden,
			map[string]string{"X-RateLimit-Remaining": "4000"}, false, true, [2]time.Duration{}},
		{"403 with a negative Retry-After stays a permission error", http.StatusForbidden,
			map[string]string{"Retry-After": "-5"}, false, true, [2]time.Duration{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client := newTestClient(t, func(req *http.Request) (*http.Response, error) {
				resp := mockJSONResponse(c.status, `{"message":"secret text from github"}`)
				for k, v := range c.headers {
					resp.Header.Set(k, v)
				}
				return resp, nil
			})
			_, _, _, err := client.BranchCommit(context.Background(), "acme", "my-app", "main")
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := errors.Is(err, ErrRateLimited); got != c.wantLimit {
				t.Fatalf("rate limited = %v, want %v (err %v)", got, c.wantLimit, err)
			}
			if got := errors.Is(err, ErrPermission); got != c.wantPerm {
				t.Fatalf("permission = %v, want %v (err %v)", got, c.wantPerm, err)
			}
			var rl *RateLimitError
			if c.wantLimit && errors.As(err, &rl) {
				d := time.Until(rl.ResetAt)
				if c.wantWithin == [2]time.Duration{} {
					if !rl.ResetAt.IsZero() {
						t.Errorf("ResetAt = %v, want none", rl.ResetAt)
					}
				} else if d < c.wantWithin[0] || d > c.wantWithin[1] {
					t.Errorf("ResetAt in %v, want between %v and %v", d, c.wantWithin[0], c.wantWithin[1])
				}
			}
		})
	}
}
