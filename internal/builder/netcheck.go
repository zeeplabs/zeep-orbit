package builder

// Network-isolation self-test (builder-network-isolation T1).
//
// The builder runs untrusted code and its network isolation is created by the
// platform (an internal network, a NetworkPolicy, a security group...), never
// by the builder. This file only OBSERVES it: from inside the builder
// container, which shares its network with the build steps, it tries plain TCP
// connects to destinations that must be blocked ("canaries") and to the one
// destination that must work (the registry proxy, the "positive control").
// It has no platform-specific code: it does not know what creates the isolation.
//
// What a check sends and exposes:
//   - only a TCP handshake: the connection is closed at once, no byte is
//     written, no credential is used, no TLS or HTTP;
//   - addresses never leave this file: logs and results carry canary ids
//     ("public", "orbit", "extra-1", "control"), never a host or a port.
//
// What "verified" means: none of the CONFIGURED canaries was reachable at the
// last check. It does not mean the builder can reach nothing else, and a fully
// compromised builder could misreport it; the check detects misconfiguration.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// IsolationState is the outcome of the self-test.
type IsolationState string

const (
	// IsolationVerified: no canary was reachable, the positive control worked
	// and at least one canary got a definitive negative.
	IsolationVerified IsolationState = "verified"
	// IsolationUnverified: the check could not prove isolation (no canary, the
	// control failed, only local errors, not run yet, or the result is stale).
	IsolationUnverified IsolationState = "unverified"
	// IsolationFailed: at least one canary was reachable.
	IsolationFailed IsolationState = "failed"
)

// Reasons accompanying a state. They are codes, never free text.
const (
	IsolationReasonReachable    = "reachable"      // failed: a canary connected
	IsolationReasonNoCanary     = "no_canary"      // unverified: nothing configured to test
	IsolationReasonNoControl    = "no_control"     // unverified: no registry configured to test the control
	IsolationReasonControlFail  = "control_failed" // unverified: the proxy is unreachable (everything blocked, or proxy down)
	IsolationReasonInconclusive = "inconclusive"   // unverified: only local errors, no definitive negative
	IsolationReasonStale        = "stale"          // unverified: last result older than two intervals
	IsolationReasonNotRun       = "not_run"        // unverified: no check finished yet
)

// Canary ids. Extra canaries are "extra-1", "extra-2", ...
const (
	CanaryPublic  = "public"
	CanaryOrbit   = "orbit"
	CanaryControl = "control"
)

// Defaults and limits of the self-test.
const (
	// DefaultPublicCanaryAddr is the default public canary: a well-known public
	// resolver on 443. Configurable or disabled by the operator.
	DefaultPublicCanaryAddr = "1.1.1.1:443"
	// DefaultNetCheckInterval is the period between checks.
	DefaultNetCheckInterval = 5 * time.Minute
	// MinNetCheckInterval is the smallest accepted period.
	MinNetCheckInterval = 30 * time.Second
	// netCheckRetryBase is the first re-check after a failed result. A pod that
	// has just started can run its first check before the platform has attached
	// its network policy to the new pod IP, so a failure at start is often a
	// race and not a misconfiguration; waiting a whole interval for the next
	// check leaves the banner up for minutes. It doubles on each further
	// failure, up to the interval. A real misconfiguration keeps failing and is
	// reported the same way.
	netCheckRetryBase = 15 * time.Second
	// netCheckTimeout bounds one connect attempt (a constant, not a setting).
	netCheckTimeout = 3 * time.Second
	// maxExtraCanaries bounds the operator-supplied list.
	maxExtraCanaries = 8
)

// canaryOutcome is the classification of one connect attempt.
type canaryOutcome int

const (
	outcomeReachable    canaryOutcome = iota // the TCP handshake completed
	outcomeBlocked                           // refused, unreachable, filtered (timeout) or denied
	outcomeUnresolvable                      // the name did not resolve: not tested
	outcomeError                             // a local error says nothing about the network
)

// definitiveNegative reports whether the attempt proved that the destination
// is blocked. Only a connect that resolved and was then refused, unreachable,
// filtered or denied does. A name that did not resolve proves nothing: from
// inside the container a wrong canary name gives the same answer as isolation
// (Docker's internal-network resolver answers SERVFAIL for both), so counting
// it would let a canary with a typo never fail (issue #156). It is not a
// failure either: on an internal-only network it is the expected answer.
func (o canaryOutcome) definitiveNegative() bool {
	return o == outcomeBlocked
}

// classifyDialError maps the error of a failed connect to an outcome. A DNS
// error is "unresolvable" (the canary was not tested, see definitiveNegative);
// a refusal, an unreachable route, a permission error or a timeout after the
// name resolved is "blocked"; anything else (fd exhaustion, shutdown
// cancellation...) is a local error.
func classifyDialError(err error) canaryOutcome {
	if err == nil {
		return outcomeReachable
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return outcomeUnresolvable
	}
	if errors.Is(err, context.Canceled) {
		return outcomeError
	}
	for _, errno := range []syscall.Errno{
		syscall.ECONNREFUSED, syscall.ENETUNREACH, syscall.EHOSTUNREACH,
		syscall.EACCES, syscall.EPERM, syscall.ENETDOWN, syscall.EHOSTDOWN,
	} {
		if errors.Is(err, errno) {
			return outcomeBlocked
		}
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return outcomeBlocked
	}
	return outcomeError
}

// DialFunc is the dialer the checker uses (net.Dialer.DialContext in production).
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// NetCheckConfig configures a [NetChecker]. Addresses are "host:port".
type NetCheckConfig struct {
	// PublicAddr is the public-internet canary. Empty disables it.
	PublicAddr string
	// OrbitAddr is the Orbit Service canary. Empty disables it.
	OrbitAddr string
	// ExtraAddrs are additional canaries (for example an operator database).
	ExtraAddrs []string
	// ControlAddr is the positive control: the registry proxy. Empty means the
	// state can never be verified (reason no_control).
	ControlAddr string
	// Interval is the period between checks (default 5m, minimum 30s).
	Interval time.Duration
	// Dial is the dialer (default: net.Dialer with the 3 s timeout).
	Dial DialFunc
	// Now is the clock (default time.Now).
	Now func() time.Time
	// Logger receives state transitions and failures, by canary id only.
	Logger *slog.Logger
}

// NetStatus is a snapshot of the last check. It holds no address.
type NetStatus struct {
	State     IsolationState
	Reason    string
	CheckedAt time.Time // zero before the first check finishes
	// FailedCanaries lists the ids of the canaries that were reachable.
	FailedCanaries []string
}

type canary struct {
	id   string
	addr string
}

// NetChecker runs the self-test and keeps the last result. It is safe for
// concurrent use. The state lives in this process on purpose: the builder is a
// single replica, and Orbit derives its decision from the builder's health
// answer on every request, never from a latch of its own.
type NetChecker struct {
	canaries []canary
	control  string
	interval time.Duration
	// retryBase is the first re-check delay after a failure (netCheckRetryBase;
	// tests shorten it).
	retryBase time.Duration
	dial      DialFunc
	now       func() time.Time
	log       *slog.Logger

	mu   sync.Mutex
	last NetStatus
	have bool
	// unresolved holds the ids of the canaries that did not resolve at the
	// last check, to warn only when that set changes.
	unresolved []string
}

// ValidateAddr checks that addr is "host:port" with a numeric port in 1-65535
// and a non-empty host. The returned error never contains addr.
func ValidateAddr(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return errors.New("must be host:port")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	return nil
}

// NewNetChecker validates cfg and builds a checker. Errors never echo an
// address (they may name internal hosts).
func NewNetChecker(cfg NetCheckConfig) (*NetChecker, error) {
	c := &NetChecker{
		control:   cfg.ControlAddr,
		interval:  cfg.Interval,
		retryBase: netCheckRetryBase,
		dial:      cfg.Dial,
		now:       cfg.Now,
		log:       cfg.Logger,
	}
	if c.interval == 0 {
		c.interval = DefaultNetCheckInterval
	}
	if c.interval < MinNetCheckInterval {
		return nil, fmt.Errorf("check interval must be at least %s: %w", MinNetCheckInterval, ErrInvalidArgument)
	}
	if c.dial == nil {
		d := &net.Dialer{Timeout: netCheckTimeout}
		c.dial = d.DialContext
	}
	if c.now == nil {
		c.now = time.Now
	}
	if c.log == nil {
		c.log = slog.Default()
	}
	add := func(id, addr string) error {
		if addr == "" {
			return nil
		}
		if err := ValidateAddr(addr); err != nil {
			return fmt.Errorf("canary %q: %v: %w", id, err, ErrInvalidArgument)
		}
		c.canaries = append(c.canaries, canary{id: id, addr: addr})
		return nil
	}
	if err := add(CanaryPublic, cfg.PublicAddr); err != nil {
		return nil, err
	}
	if err := add(CanaryOrbit, cfg.OrbitAddr); err != nil {
		return nil, err
	}
	if len(cfg.ExtraAddrs) > maxExtraCanaries {
		return nil, fmt.Errorf("at most %d extra canaries: %w", maxExtraCanaries, ErrInvalidArgument)
	}
	for i, a := range cfg.ExtraAddrs {
		if a == "" {
			continue
		}
		if err := add("extra-"+strconv.Itoa(i+1), a); err != nil {
			return nil, err
		}
	}
	if c.control != "" {
		if err := ValidateAddr(c.control); err != nil {
			return nil, fmt.Errorf("control address: %v: %w", err, ErrInvalidArgument)
		}
	}
	return c, nil
}

// ControlAddrFromRegistry derives the positive-control address (host:port)
// from the registry URL handed to npm. Empty in, empty out.
func ControlAddrFromRegistry(registryURL string) (string, error) {
	if registryURL == "" {
		return "", nil
	}
	u, err := url.Parse(registryURL)
	if err != nil || u.Hostname() == "" {
		return "", errors.New("registry URL has no host")
	}
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https":
			port = "443"
		case "http":
			port = "80"
		default:
			return "", errors.New("registry URL must be http or https")
		}
	}
	return net.JoinHostPort(u.Hostname(), port), nil
}

// attempt does one connect: a handshake, then an immediate close.
func (c *NetChecker) attempt(ctx context.Context, addr string) canaryOutcome {
	actx, cancel := context.WithTimeout(ctx, netCheckTimeout)
	defer cancel()
	conn, err := c.dial(actx, "tcp", addr)
	if err != nil {
		return classifyDialError(err)
	}
	_ = conn.Close()
	return outcomeReachable
}

// Check runs every canary and the control once, in parallel, and stores the
// result. It returns the stored status.
func (c *NetChecker) Check(ctx context.Context) NetStatus {
	results := make([]canaryOutcome, len(c.canaries))
	var wg sync.WaitGroup
	for i, cn := range c.canaries {
		wg.Add(1)
		go func(i int, addr string) {
			defer wg.Done()
			results[i] = c.attempt(ctx, addr)
		}(i, cn.addr)
	}
	controlOutcome := outcomeError
	if c.control != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			controlOutcome = c.attempt(ctx, c.control)
		}()
	}
	wg.Wait()

	var unresolved []string
	for i, r := range results {
		if r == outcomeUnresolvable {
			unresolved = append(unresolved, c.canaries[i].id)
		}
	}
	sort.Strings(unresolved)

	st := c.evaluate(results, controlOutcome)
	st.CheckedAt = c.now()
	c.store(st, unresolved)
	return st
}

// evaluate is the pure decision, exposed to the tests through Check.
func (c *NetChecker) evaluate(results []canaryOutcome, control canaryOutcome) NetStatus {
	var failed []string
	definitive := false
	for i, r := range results {
		if r == outcomeReachable {
			failed = append(failed, c.canaries[i].id)
		}
		if r.definitiveNegative() {
			definitive = true
		}
	}
	switch {
	case len(failed) > 0:
		// Certain: something that must be blocked answered. This wins over a
		// failed control.
		sort.Strings(failed)
		return NetStatus{State: IsolationFailed, Reason: IsolationReasonReachable, FailedCanaries: failed}
	case len(c.canaries) == 0:
		return NetStatus{State: IsolationUnverified, Reason: IsolationReasonNoCanary}
	case c.control == "":
		return NetStatus{State: IsolationUnverified, Reason: IsolationReasonNoControl}
	case control != outcomeReachable:
		// Everything blocked, or the proxy is down: "isolated" and "no network
		// at all" cannot be told apart, so do not claim isolation.
		return NetStatus{State: IsolationUnverified, Reason: IsolationReasonControlFail}
	case !definitive:
		return NetStatus{State: IsolationUnverified, Reason: IsolationReasonInconclusive}
	default:
		return NetStatus{State: IsolationVerified}
	}
}

// store keeps st and logs transitions (info), failures (warn) and a change in
// the set of canaries that did not resolve (warn), by id only.
func (c *NetChecker) store(st NetStatus, unresolved []string) {
	c.mu.Lock()
	prev, had := c.last, c.have
	prevUnresolved := c.unresolved
	c.last, c.have, c.unresolved = st, true, unresolved
	c.mu.Unlock()

	if len(unresolved) > 0 && !slices.Equal(unresolved, prevUnresolved) {
		c.log.Warn("network isolation canary did not resolve and was not tested; if its name is wrong it can never fail",
			"canaries", unresolved)
	}

	switch {
	case st.State == IsolationFailed:
		c.log.Warn("network isolation check failed: a canary was reachable",
			"canaries", st.FailedCanaries)
	case !had || prev.State != st.State || prev.Reason != st.Reason:
		c.log.Info("network isolation check", "state", string(st.State), "reason", st.Reason)
	}
}

// Status returns the last result. Before the first check it is unverified
// (not_run); a result older than two intervals is unverified (stale).
func (c *NetChecker) Status() NetStatus {
	c.mu.Lock()
	st, have := c.last, c.have
	c.mu.Unlock()
	if !have {
		return NetStatus{State: IsolationUnverified, Reason: IsolationReasonNotRun}
	}
	if c.now().Sub(st.CheckedAt) > 2*c.interval {
		return NetStatus{State: IsolationUnverified, Reason: IsolationReasonStale, CheckedAt: st.CheckedAt}
	}
	return st
}

// nextCheckDelay is how long Run waits after a check that ended in state. A
// failed result is re-checked sooner (retry doubles from retryBase, capped at
// the interval); any other result resets the backoff and waits a full interval.
// It returns the delay and the retry value to pass in next time.
func nextCheckDelay(state IsolationState, retry, retryBase, interval time.Duration) (wait, nextRetry time.Duration) {
	if state != IsolationFailed {
		return interval, 0
	}
	if retry == 0 {
		retry = retryBase
	} else {
		retry *= 2
	}
	if retry > interval {
		retry = interval
	}
	return retry, retry
}

// Run checks once at once, then every interval (sooner after a failed result,
// see netCheckRetryBase), until ctx ends. It blocks, so start it with go.
func (c *NetChecker) Run(ctx context.Context) {
	var retry time.Duration
	for {
		st := c.Check(ctx)
		var wait time.Duration
		wait, retry = nextCheckDelay(st.State, retry, c.retryBase, c.interval)
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}
