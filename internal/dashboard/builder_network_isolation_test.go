package dashboard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"go.uber.org/zap"

	"github.com/zeeplabs/zeep-orbit/internal/agent/sandbox"
)

// Tests of the network-isolation gate (builder-network-isolation T1, Orbit
// side). The builder's self-test result arrives in its health answer; Orbit
// decides on every request and keeps nothing between requests.

func (e *bhEnv) setIsolation(v sandbox.NetworkIsolation) {
	e.fake.mu.Lock()
	e.fake.health.NetworkIsolation = v
	e.fake.mu.Unlock()
}

// requireIsolation rebuilds the handler with BUILDER_REQUIRE_NETWORK_ISOLATION on.
func (e *bhEnv) requireIsolation() {
	e.h = NewBuilderHandler(e.pool, BuilderHandlerConfig{
		Store: e.st, Sandbox: e.fake, Logger: zap.NewNop(), PublicBaseURL: "https://orbit.test.example",
		RequireNetworkIsolation: true,
	})
}

func (e *bhEnv) status(t *testing.T, u *DashboardUser) (BuilderStatus, string) {
	t.Helper()
	w := e.do(t, e.h.Status, u, http.MethodGet, "/dashboard/api/builder/status", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status: want 200, got %d: %s", w.Code, w.Body.String())
	}
	return decodeJSON[BuilderStatus](t, w), w.Body.String()
}

// With the option off (the default) nothing changes for availability, whatever
// the builder reports, and a superadmin still gets the state to show a banner.
func TestBuilderStatus_NetworkIsolation_OptionOffNeverBlocks(t *testing.T) {
	for _, iso := range []sandbox.NetworkIsolation{"", sandbox.IsolationVerified, sandbox.IsolationUnverified, sandbox.IsolationFailed, "banana"} {
		t.Run(fmt.Sprintf("builder reports %q", iso), func(t *testing.T) {
			e := newBHEnv(t)
			e.setIsolation(iso)
			got, _ := e.status(t, e.super)
			if !got.Available || got.Reason != "" {
				t.Fatalf("option off must not change availability: %+v", got)
			}
			want := string(sandbox.ParseNetworkIsolation(string(iso)))
			if got.NetworkIsolation != want {
				t.Fatalf("superadmin network_isolation = %q, want %q", got.NetworkIsolation, want)
			}
		})
	}
}

// Every authenticated user sees available and reason; only a superadmin gets
// the detailed state (it describes the installation's security posture).
func TestBuilderStatus_NetworkIsolation_DetailOnlyForSuperadmin(t *testing.T) {
	e := newBHEnv(t)
	e.setIsolation(sandbox.IsolationFailed)
	for _, u := range []*DashboardUser{e.owner, e.viewer, e.outsider} {
		got, body := e.status(t, u)
		if got.NetworkIsolation != "" || strings.Contains(body, "network_isolation") {
			t.Fatalf("a non-superadmin must not get the detailed state: %s", body)
		}
		if !got.Available {
			t.Fatalf("available must still be reported: %+v", got)
		}
	}
	got, _ := e.status(t, e.super)
	if got.NetworkIsolation != "failed" {
		t.Fatalf("superadmin: %+v", got)
	}
}

// With the option on, anything but verified makes the builder unavailable, with
// the reason visible to everyone and the state only to a superadmin.
func TestBuilderStatus_NetworkIsolation_RequireGatesAvailability(t *testing.T) {
	tests := []struct {
		reports    sandbox.NetworkIsolation
		wantAvail  bool
		wantReason string
	}{
		{sandbox.IsolationVerified, true, ""},
		{sandbox.IsolationFailed, false, BuilderReasonNetworkIsolationFailed},
		{sandbox.IsolationUnverified, false, BuilderReasonNetworkIsolationUnverified},
		{"", false, BuilderReasonNetworkIsolationUnverified},       // an older builder reports nothing
		{"banana", false, BuilderReasonNetworkIsolationUnverified}, // never trust an unknown value as verified
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("reports %q", tt.reports), func(t *testing.T) {
			e := newBHEnv(t)
			e.requireIsolation()
			e.setIsolation(tt.reports)
			for _, u := range []*DashboardUser{e.viewer, e.super} {
				got, _ := e.status(t, u)
				if got.Available != tt.wantAvail || got.Reason != tt.wantReason {
					t.Fatalf("user %s: available=%v reason=%q, want %v/%q", u.Role, got.Available, got.Reason, tt.wantAvail, tt.wantReason)
				}
			}
		})
	}
}

// The gate evaluates last: an earlier reason (here, the builder is down) is
// reported as before, and without a health answer there is no state to show.
func TestBuilderStatus_NetworkIsolation_EarlierReasonsWin(t *testing.T) {
	e := newBHEnv(t)
	e.requireIsolation()
	e.fake.healthErr = fmt.Errorf("unreachable")
	got, body := e.status(t, e.super)
	if got.Available || got.Reason != BuilderReasonBuilderUnreachable || got.NetworkIsolation != "" {
		t.Fatalf("got %+v (%s)", got, body)
	}
}

// New sessions are refused when the gate is closed, but a session that already
// exists (and with it any running turn) is left alone.
func TestBuilder_NetworkIsolation_BlocksNewWorkNotRunningWork(t *testing.T) {
	e := newBHEnv(t)
	e.requireIsolation()
	e.setIsolation(sandbox.IsolationVerified)
	created := e.createOK(t, e.viewer, e.appA)

	e.setIsolation(sandbox.IsolationFailed)

	// New session: refused with the generic message (the reason is only logged).
	w := e.create(t, e.viewer, fmt.Sprintf(`{"backend_app_id":%q,"title":"x"}`, e.appA))
	if w.Code != http.StatusServiceUnavailable || bhErrorBody(t, w) != "builder unavailable" {
		t.Fatalf("new session while failed: want 503 builder unavailable, got %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "isolation") {
		t.Fatalf("the response must not describe the posture: %s", w.Body.String())
	}
	// The existing session is still readable and its state untouched.
	if w := e.get(t, e.viewer, created.ID); w.Code != http.StatusOK {
		t.Fatalf("an existing session must stay readable: %d %s", w.Code, w.Body.String())
	}
	if st := e.sessionStatus(t, created.ID); st != "idle" {
		t.Fatalf("session status changed to %q", st)
	}
}

// Orbit keeps no latch: the decision follows the builder's latest health
// answer, in both directions, on every call (any replica gives the same answer).
func TestBuilderStatus_NetworkIsolation_FollowsHealthWithoutLatch(t *testing.T) {
	e := newBHEnv(t)
	e.requireIsolation()
	for i, step := range []struct {
		iso   sandbox.NetworkIsolation
		avail bool
	}{
		{sandbox.IsolationVerified, true},
		{sandbox.IsolationFailed, false},
		{sandbox.IsolationVerified, true},
		{sandbox.IsolationUnverified, false},
		{sandbox.IsolationVerified, true},
	} {
		e.setIsolation(step.iso)
		if got, _ := e.status(t, e.viewer); got.Available != step.avail {
			t.Fatalf("step %d (%s): available=%v, want %v", i, step.iso, got.Available, step.avail)
		}
	}
}

// The status body never carries a host, port or address: only fixed codes.
func TestBuilderStatus_NetworkIsolation_NoAddressesInBody(t *testing.T) {
	e := newBHEnv(t)
	e.requireIsolation()
	e.setIsolation(sandbox.IsolationFailed)
	_, body := e.status(t, e.super)
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatal(err)
	}
	for k, v := range m {
		s := fmt.Sprint(v)
		if strings.ContainsAny(s, ":/") && k != "reason" {
			t.Fatalf("field %q looks like an address: %q", k, s)
		}
	}
	if m["reason"] != BuilderReasonNetworkIsolationFailed || m["network_isolation"] != "failed" {
		t.Fatalf("body: %s", body)
	}
}

func TestParseRequireNetworkIsolation(t *testing.T) {
	for in, want := range map[string]bool{"": false, " ": false, "false": false, "0": false, "true": true, "TRUE": true, "1": true, " true ": true} {
		got, err := parseRequireNetworkIsolation(in)
		if err != nil || got != want {
			t.Errorf("parse(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	_, err := parseRequireNetworkIsolation("secret-looking-value")
	if err == nil {
		t.Fatal("an invalid value must fail start-up")
	}
	if strings.Contains(err.Error(), "secret-looking-value") || !strings.Contains(err.Error(), "BUILDER_REQUIRE_NETWORK_ISOLATION") {
		t.Fatalf("error must name the variable and not echo the value: %v", err)
	}
}
