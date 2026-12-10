package builder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeNet is a dialer driven by a table: address -> error (nil = connects).
type fakeNet struct {
	mu       sync.Mutex
	answers  map[string]error
	dialed   []string
	deadline time.Duration // largest deadline seen on a dial context
	block    map[string]bool
}

func (f *fakeNet) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	f.mu.Lock()
	f.dialed = append(f.dialed, addr)
	if dl, ok := ctx.Deadline(); ok {
		if d := time.Until(dl); d > f.deadline {
			f.deadline = d
		}
	}
	err, known := f.answers[addr]
	block := f.block[addr]
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if !known {
		return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
	}
	if err != nil {
		return nil, err
	}
	c1, c2 := net.Pipe()
	go func() { _, _ = c2.Read(make([]byte, 1)) }() // a write would block: the check must never write
	return c1, nil
}

var (
	errRefused  = &net.OpError{Op: "dial", Err: &os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED}}
	errNoRoute  = &net.OpError{Op: "dial", Err: &os.SyscallError{Syscall: "connect", Err: syscall.ENETUNREACH}}
	errDNS      = &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "internal-host.example", IsNotFound: true}}
	errLocalFDs = &net.OpError{Op: "dial", Err: &os.SyscallError{Syscall: "socket", Err: syscall.EMFILE}}
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

const (
	tPublic  = "198.51.100.7:443"
	tOrbit   = "orbit.internal.example:8080"
	tExtra   = "db.internal.example:5432"
	tControl = "proxy.internal.example:4873"
)

func newChecker(t *testing.T, f *fakeNet, mut func(*NetCheckConfig)) (*NetChecker, *bytes.Buffer, *fakeClock) {
	t.Helper()
	logs := &bytes.Buffer{}
	clock := &fakeClock{t: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
	cfg := NetCheckConfig{
		PublicAddr:  tPublic,
		OrbitAddr:   tOrbit,
		ExtraAddrs:  []string{tExtra},
		ControlAddr: tControl,
		Dial:        f.dial,
		Now:         clock.now,
		Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{
			Level: slog.LevelDebug,
			// No timestamp: random digits would make the no-address checks flaky.
			ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
				if a.Key == slog.TimeKey {
					return slog.Attr{}
				}
				return a
			},
		})),
	}
	if mut != nil {
		mut(&cfg)
	}
	c, err := NewNetChecker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c, logs, clock
}

func TestClassifyDialError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want canaryOutcome
	}{
		{"nil", nil, outcomeReachable},
		{"refused", errRefused, outcomeBlocked},
		{"no route", errNoRoute, outcomeBlocked},
		{"permission denied", &net.OpError{Err: syscall.EACCES}, outcomeBlocked},
		{"deadline", context.DeadlineExceeded, outcomeBlocked},
		{"op timeout", &net.OpError{Op: "dial", Err: &timeoutErr{}}, outcomeBlocked},
		{"dns not found", errDNS, outcomeUnresolvable},
		{"dns temporary", &net.DNSError{Err: "server misbehaving", IsTemporary: true}, outcomeUnresolvable},
		{"fd exhaustion", errLocalFDs, outcomeError},
		{"cancelled by shutdown", context.Canceled, outcomeError},
		{"unknown", errors.New("boom"), outcomeError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyDialError(tt.err); got != tt.want {
				t.Fatalf("classifyDialError(%v) = %d, want %d", tt.err, got, tt.want)
			}
		})
	}
}

type timeoutErr struct{}

func (*timeoutErr) Error() string   { return "i/o timeout" }
func (*timeoutErr) Timeout() bool   { return true }
func (*timeoutErr) Temporary() bool { return true }

func TestNetCheck_States(t *testing.T) {
	ok := map[string]error{tControl: nil}
	tests := []struct {
		name       string
		answers    map[string]error
		mut        func(*NetCheckConfig)
		wantState  IsolationState
		wantReason string
		wantFailed []string
	}{
		{
			name:      "all blocked, control works",
			answers:   map[string]error{tPublic: errNoRoute, tOrbit: errDNS, tExtra: errRefused, tControl: nil},
			wantState: IsolationVerified,
		},
		{
			name:       "public reachable",
			answers:    map[string]error{tPublic: nil, tOrbit: errRefused, tExtra: errRefused, tControl: nil},
			wantState:  IsolationFailed,
			wantReason: IsolationReasonReachable,
			wantFailed: []string{"public"},
		},
		{
			name:       "orbit and extra reachable",
			answers:    map[string]error{tPublic: errNoRoute, tOrbit: nil, tExtra: nil, tControl: nil},
			wantState:  IsolationFailed,
			wantReason: IsolationReasonReachable,
			wantFailed: []string{"extra-1", "orbit"},
		},
		{
			name:       "reachable wins over a failed control",
			answers:    map[string]error{tPublic: nil, tOrbit: errRefused, tExtra: errRefused, tControl: errRefused},
			wantState:  IsolationFailed,
			wantReason: IsolationReasonReachable,
			wantFailed: []string{"public"},
		},
		{
			name:       "everything blocked incl. control: cannot tell isolated from no network",
			answers:    map[string]error{tPublic: errNoRoute, tOrbit: errNoRoute, tExtra: errNoRoute, tControl: errNoRoute},
			wantState:  IsolationUnverified,
			wantReason: IsolationReasonControlFail,
		},
		{
			name:       "only local errors: inconclusive",
			answers:    map[string]error{tPublic: errLocalFDs, tOrbit: errLocalFDs, tExtra: errLocalFDs, tControl: nil},
			wantState:  IsolationUnverified,
			wantReason: IsolationReasonInconclusive,
		},
		{
			name:      "one definitive negative is enough",
			answers:   map[string]error{tPublic: errLocalFDs, tOrbit: errRefused, tExtra: errLocalFDs, tControl: nil},
			wantState: IsolationVerified,
		},
		{
			// A name that does not resolve was never tested: a typo in the
			// canary address gives the same answer as isolation (issue #156).
			name:       "a canary that does not resolve proves nothing",
			answers:    map[string]error{tPublic: errLocalFDs, tOrbit: errDNS, tExtra: errLocalFDs, tControl: nil},
			wantState:  IsolationUnverified,
			wantReason: IsolationReasonInconclusive,
		},
		{
			name:       "only unresolvable canaries: inconclusive",
			answers:    map[string]error{tPublic: errDNS, tOrbit: errDNS, tExtra: errDNS, tControl: nil},
			wantState:  IsolationUnverified,
			wantReason: IsolationReasonInconclusive,
		},
		{
			name:       "no canary configured",
			answers:    ok,
			mut:        func(c *NetCheckConfig) { c.PublicAddr, c.OrbitAddr, c.ExtraAddrs = "", "", nil },
			wantState:  IsolationUnverified,
			wantReason: IsolationReasonNoCanary,
		},
		{
			name:       "no control configured",
			answers:    map[string]error{tPublic: errNoRoute, tOrbit: errDNS, tExtra: errRefused},
			mut:        func(c *NetCheckConfig) { c.ControlAddr = "" },
			wantState:  IsolationUnverified,
			wantReason: IsolationReasonNoControl,
		},
		{
			name:       "no control but a canary is reachable is still failed",
			answers:    map[string]error{tPublic: nil, tOrbit: errDNS, tExtra: errRefused},
			mut:        func(c *NetCheckConfig) { c.ControlAddr = "" },
			wantState:  IsolationFailed,
			wantReason: IsolationReasonReachable,
			wantFailed: []string{"public"},
		},
		{
			name:      "public canary disabled, orbit canary alone proves it",
			answers:   map[string]error{tOrbit: errRefused, tExtra: errRefused, tControl: nil},
			mut:       func(c *NetCheckConfig) { c.PublicAddr = "" },
			wantState: IsolationVerified,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeNet{answers: tt.answers}
			c, _, _ := newChecker(t, f, tt.mut)
			got := c.Check(context.Background())
			if got.State != tt.wantState || got.Reason != tt.wantReason {
				t.Fatalf("state/reason = %s/%q, want %s/%q", got.State, got.Reason, tt.wantState, tt.wantReason)
			}
			if fmt.Sprint(got.FailedCanaries) != fmt.Sprint(tt.wantFailed) {
				t.Fatalf("failed canaries = %v, want %v", got.FailedCanaries, tt.wantFailed)
			}
			if got.CheckedAt.IsZero() {
				t.Fatal("CheckedAt not set")
			}
		})
	}
}

// A connect that never answers is bounded by the 3 s attempt timeout and
// counts as blocked (a filtered destination), not as a hang.
func TestNetCheck_TimeoutIsBlockedAndBounded(t *testing.T) {
	f := &fakeNet{
		answers: map[string]error{tOrbit: errDNS, tExtra: errDNS, tControl: nil},
		block:   map[string]bool{tPublic: true},
	}
	c, _, _ := newChecker(t, f, nil)
	start := time.Now()
	got := c.Check(context.Background())
	if elapsed := time.Since(start); elapsed > netCheckTimeout+2*time.Second {
		t.Fatalf("check took %s, want about %s", elapsed, netCheckTimeout)
	}
	if got.State != IsolationVerified {
		t.Fatalf("a filtered canary must count as blocked: %+v", got)
	}
	if f.deadline > netCheckTimeout || f.deadline <= 0 {
		t.Fatalf("dial context deadline = %s, want at most %s", f.deadline, netCheckTimeout)
	}
}

// Canaries run in parallel: three slow ones take about one timeout, not three.
func TestNetCheck_ParallelAttempts(t *testing.T) {
	f := &fakeNet{
		answers: map[string]error{tControl: nil},
		block:   map[string]bool{tPublic: true, tOrbit: true, tExtra: true},
	}
	c, _, _ := newChecker(t, f, nil)
	start := time.Now()
	c.Check(context.Background())
	if elapsed := time.Since(start); elapsed > netCheckTimeout+2*time.Second {
		t.Fatalf("attempts ran in series: %s", elapsed)
	}
}

// The check opens and closes a connection and never writes a byte (the pipe
// peer would block a write forever, and the test would time out).
func TestNetCheck_SendsNothing(t *testing.T) {
	f := &fakeNet{answers: map[string]error{tPublic: nil, tOrbit: nil, tExtra: nil, tControl: nil}}
	c, _, _ := newChecker(t, f, nil)
	done := make(chan struct{})
	go func() { c.Check(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("check hung: it must close the connection without writing")
	}
}

// Neither the logs nor the status carry a host, port or address: only ids.
func TestNetCheck_NoAddressInLogsOrStatus(t *testing.T) {
	f := &fakeNet{answers: map[string]error{tPublic: nil, tOrbit: nil, tExtra: errRefused, tControl: nil}}
	c, logs, _ := newChecker(t, f, nil)
	st := c.Check(context.Background())
	c.Check(context.Background()) // a second run logs again while still failed
	out := logs.String() + fmt.Sprintf("%+v", st)
	for _, secret := range []string{"198.51.100.7", "443", "internal.example", "8080", "5432", "4873", "orbit.internal", "db."} {
		if strings.Contains(out, secret) {
			t.Fatalf("log/status leaks %q:\n%s", secret, out)
		}
	}
	if !strings.Contains(logs.String(), "public") || !strings.Contains(logs.String(), "orbit") {
		t.Fatalf("log should name the canary ids:\n%s", logs.String())
	}
	// The health JSON is built from the same status.
	b, _ := json.Marshal(NetworkIsolationHealth{State: string(st.State), Reason: st.Reason})
	if strings.Contains(string(b), "198.51") || strings.Contains(string(b), "internal.example") {
		t.Fatalf("health json leaks an address: %s", b)
	}
}

func TestNetCheck_NotRunAndStale(t *testing.T) {
	f := &fakeNet{answers: map[string]error{tPublic: errNoRoute, tOrbit: errDNS, tExtra: errRefused, tControl: nil}}
	c, _, clock := newChecker(t, f, func(cfg *NetCheckConfig) { cfg.Interval = time.Minute })

	if st := c.Status(); st.State != IsolationUnverified || st.Reason != IsolationReasonNotRun {
		t.Fatalf("before the first check: %+v", st)
	}
	c.Check(context.Background())
	if st := c.Status(); st.State != IsolationVerified {
		t.Fatalf("fresh result: %+v", st)
	}
	clock.add(2*time.Minute - time.Second)
	if st := c.Status(); st.State != IsolationVerified {
		t.Fatalf("still within two intervals: %+v", st)
	}
	clock.add(2 * time.Second)
	if st := c.Status(); st.State != IsolationUnverified || st.Reason != IsolationReasonStale {
		t.Fatalf("older than two intervals must be stale: %+v", st)
	}
}

func TestNetCheck_TransitionLogs(t *testing.T) {
	f := &fakeNet{answers: map[string]error{tPublic: errNoRoute, tOrbit: errRefused, tExtra: errRefused, tControl: nil}}
	c, logs, _ := newChecker(t, f, nil)
	c.Check(context.Background())
	c.Check(context.Background())
	if n := strings.Count(logs.String(), "network isolation check"); n != 1 {
		t.Fatalf("an unchanged verified state logs once, got %d:\n%s", n, logs.String())
	}
	f.mu.Lock()
	f.answers[tPublic] = nil
	f.mu.Unlock()
	c.Check(context.Background())
	if !strings.Contains(logs.String(), "level=WARN") {
		t.Fatalf("a failed check must warn:\n%s", logs.String())
	}
}

// A canary that does not resolve is not tested, so a wrong name can never make
// the check fail. The check cannot tell a wrong name from isolation (Docker's
// internal-network resolver answers both the same way), so it says so in the
// log, by id, when the set of unresolved canaries changes (issue #156).
func TestNetCheck_WarnsOnUnresolvedCanary(t *testing.T) {
	f := &fakeNet{answers: map[string]error{tPublic: errNoRoute, tOrbit: errDNS, tExtra: errRefused, tControl: nil}}
	c, logs, _ := newChecker(t, f, nil)
	st := c.Check(context.Background())
	if st.State != IsolationVerified {
		t.Fatalf("the public canary still proves isolation: %+v", st)
	}
	out := logs.String()
	if !strings.Contains(out, "level=WARN") || !strings.Contains(out, "did not resolve") || !strings.Contains(out, "orbit") {
		t.Fatalf("an unresolved canary must be warned about by id:\n%s", out)
	}
	if strings.Contains(out, "internal.example") {
		t.Fatalf("the warning leaks an address:\n%s", out)
	}
	c.Check(context.Background())
	if n := strings.Count(logs.String(), "did not resolve"); n != 1 {
		t.Fatalf("an unchanged set of unresolved canaries warns once, got %d:\n%s", n, logs.String())
	}
	f.mu.Lock()
	f.answers[tOrbit] = errRefused
	f.mu.Unlock()
	c.Check(context.Background())
	f.mu.Lock()
	f.answers[tOrbit] = errDNS
	f.mu.Unlock()
	c.Check(context.Background())
	if n := strings.Count(logs.String(), "did not resolve"); n != 2 {
		t.Fatalf("a canary that stops resolving again warns again, got %d:\n%s", n, logs.String())
	}
}

func TestNetCheck_RunChecksAtOnceAndStops(t *testing.T) {
	f := &fakeNet{answers: map[string]error{tPublic: errNoRoute, tOrbit: errDNS, tExtra: errRefused, tControl: nil}}
	c, _, _ := newChecker(t, f, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	deadline := time.After(5 * time.Second)
	for c.Status().State != IsolationVerified {
		select {
		case <-deadline:
			t.Fatal("Run did not check at start")
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop on cancel")
	}
}

func TestNewNetChecker_Validation(t *testing.T) {
	tests := []struct {
		name string
		cfg  NetCheckConfig
		bad  string // a string the error must not contain (the address)
	}{
		{"bad public", NetCheckConfig{PublicAddr: "secret-host-no-port"}, "secret-host"},
		{"bad port", NetCheckConfig{OrbitAddr: "secret-host:99999"}, "secret-host"},
		{"empty host", NetCheckConfig{ExtraAddrs: []string{":5432"}}, ":5432"},
		{"bad control", NetCheckConfig{ControlAddr: "secret-proxy"}, "secret-proxy"},
		{"interval too short", NetCheckConfig{Interval: time.Second}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewNetChecker(tt.cfg)
			if err == nil {
				t.Fatal("want an error")
			}
			if !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("want ErrInvalidArgument, got %v", err)
			}
			if tt.bad != "" && strings.Contains(err.Error(), tt.bad) {
				t.Fatalf("error echoes the address: %v", err)
			}
		})
	}
	many := make([]string, maxExtraCanaries+1)
	for i := range many {
		many[i] = "h:1"
	}
	if _, err := NewNetChecker(NetCheckConfig{ExtraAddrs: many}); err == nil {
		t.Fatal("too many extra canaries must be refused")
	}
	if c, err := NewNetChecker(NetCheckConfig{}); err != nil || c.interval != DefaultNetCheckInterval {
		t.Fatalf("defaults: %v %v", c, err)
	}
}

func TestControlAddrFromRegistry(t *testing.T) {
	tests := []struct {
		in, want string
		wantErr  bool
	}{
		{"", "", false},
		{"http://registry-proxy:4873", "registry-proxy:4873", false},
		{"http://registry-proxy:4873/", "registry-proxy:4873", false},
		{"https://registry.example", "registry.example:443", false},
		{"http://registry.example", "registry.example:80", false},
		{"ftp://registry.example", "", true},
		{"http://", "", true},
	}
	for _, tt := range tests {
		got, err := ControlAddrFromRegistry(tt.in)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("ControlAddrFromRegistry(%q) = %q, %v; want %q, err=%v", tt.in, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestValidateAddr(t *testing.T) {
	for _, ok := range []string{"1.1.1.1:443", "host:1", "[2001:db8::1]:443", "a.b.example:65535"} {
		if err := ValidateAddr(ok); err != nil {
			t.Errorf("ValidateAddr(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{"", "host", ":80", "host:0", "host:65536", "host:x", "a:b:c"} {
		if err := ValidateAddr(bad); err == nil {
			t.Errorf("ValidateAddr(%q) should fail", bad)
		}
	}
}

func TestNextCheckDelay_BacksOffAfterFailuresAndResetsOnAnythingElse(t *testing.T) {
	const base, interval = 15 * time.Second, 5 * time.Minute
	retry := time.Duration(0)
	var got []time.Duration
	for range 7 {
		var wait time.Duration
		wait, retry = nextCheckDelay(IsolationFailed, retry, base, interval)
		got = append(got, wait)
	}
	want := []time.Duration{15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, interval, interval}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("delays = %v, want %v", got, want)
		}
	}
	for _, st := range []IsolationState{IsolationVerified, IsolationUnverified} {
		wait, next := nextCheckDelay(st, retry, base, interval)
		if wait != interval || next != 0 {
			t.Errorf("%s: wait %v retry %v, want the full interval and a reset backoff", st, wait, next)
		}
	}
}

// A check that fails right after the pod starts (the network policy is not
// attached yet) is re-checked soon: the state turns verified long before the
// 5 minute interval would have run the next check.
func TestNetCheck_RunRechecksSoonAfterAFailure(t *testing.T) {
	f := &fakeNet{answers: map[string]error{tPublic: nil, tOrbit: errDNS, tExtra: errRefused, tControl: nil}}
	c, _, _ := newChecker(t, f, nil) // default interval: 5 minutes
	c.retryBase = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()

	deadline := time.After(5 * time.Second)
	for c.Status().State != IsolationFailed {
		select {
		case <-deadline:
			t.Fatal("the first check did not fail")
		case <-time.After(time.Millisecond):
		}
	}
	// The firewall rules arrive: the public canary is now blocked.
	f.mu.Lock()
	f.answers[tPublic] = errNoRoute
	f.mu.Unlock()
	for c.Status().State != IsolationVerified {
		select {
		case <-deadline:
			t.Fatal("a failed check was not re-checked soon")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop on cancel")
	}
}

// A misconfiguration keeps failing: the retries do not turn it into verified.
func TestNetCheck_RunKeepsReportingARealFailure(t *testing.T) {
	f := &fakeNet{answers: map[string]error{tPublic: nil, tOrbit: errDNS, tExtra: errRefused, tControl: nil}}
	c, _, _ := newChecker(t, f, nil)
	c.retryBase = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	time.Sleep(100 * time.Millisecond)
	if st := c.Status(); st.State != IsolationFailed {
		t.Errorf("state = %s after repeated checks, want failed", st.State)
	}
	cancel()
	<-done
}
