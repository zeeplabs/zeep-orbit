package builder

import (
	"context"
	"io"
	"strings"
	"testing"
)

// Health carries the self-test result as a state plus a reason code, and no
// address; without a checker the field is absent (an older builder).
func TestServerHealth_NetworkIsolation(t *testing.T) {
	f := newSrvFixture(t, srvOpts{})
	var h HealthResponse
	decodeBody(t, f.do(rq{method: "GET", id: HealthSessionID, path: "/v1/health"}), 200, &h)
	if h.NetworkIsolation != nil {
		t.Fatalf("no checker: the field must be absent, got %+v", h.NetworkIsolation)
	}

	nf := &fakeNet{answers: map[string]error{tPublic: nil, tControl: nil}}
	checker, _, _ := newChecker(t, nf, func(c *NetCheckConfig) { c.OrbitAddr, c.ExtraAddrs = "", nil })
	f = newSrvFixture(t, srvOpts{server: func(c *ServerConfig) { c.NetCheck = checker }})

	// Before the first check: unverified / not_run.
	decodeBody(t, f.do(rq{method: "GET", id: HealthSessionID, path: "/v1/health"}), 200, &h)
	if h.NetworkIsolation == nil || h.NetworkIsolation.State != "unverified" || h.NetworkIsolation.Reason != IsolationReasonNotRun {
		t.Fatalf("before the first check: %+v", h.NetworkIsolation)
	}
	if h.NetworkIsolation.CheckedAt != nil {
		t.Fatal("no check finished yet: checked_at must be absent")
	}

	checker.Check(context.Background())
	resp := f.do(rq{method: "GET", id: HealthSessionID, path: "/v1/health"})
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	body := string(raw)
	for _, leak := range []string{"198.51.100.7", "internal.example", ":443", "4873"} {
		if strings.Contains(body, leak) {
			t.Fatalf("health leaks %q: %s", leak, body)
		}
	}
	if !strings.Contains(body, `"state":"failed"`) || !strings.Contains(body, `"reason":"reachable"`) || !strings.Contains(body, "checked_at") {
		t.Fatalf("health body: %s", body)
	}
}
