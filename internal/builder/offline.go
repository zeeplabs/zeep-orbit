package builder

// Offline code steps (builder-network-isolation T2b).
//
// The builder runs code the agent wrote in three steps: typecheck (tsc -b),
// lint (npm run lint) and build (vite build). None of them needs the network:
// the dependencies are already installed. With BUILDER_OFFLINE_STEPS on, those
// three steps run through a helper that first restricts TCP connect and bind
// with Landlock (a Linux security module, no capability and no seccomp
// change needed), then execs the real command. The restriction is inherited
// by every descendant and cannot be removed by it. The install step is never
// wrapped: it must reach the registry proxy.
//
// This is defense in depth, NOT network isolation: Landlock's network rules
// cover TCP only. Every other protocol is untouched (UDP including DNS, SCTP,
// ICMP, Unix sockets), so a step can still send UDP datagrams, and the platform's network isolation
// and the network self-test (netcheck.go) stay necessary. A project whose
// lint or build fetches from the network at step time (for example a Vite
// plugin that downloads a font) fails with EACCES instead of working, which
// is why the default is off.
//
// Go cannot run code between fork and exec, so the restriction is applied by a
// helper process: the same binary re-executed through /proc/self/exe as
// "sandbox-exec -- <command...>". It lives in the executable that embeds the
// builder (cmd/zeep-builder dispatches to RunSandboxExec before it reads any
// configuration, so the helper never sees BUILDER_SHARED_SECRET).

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// OfflineMode is the operator's choice, BUILDER_OFFLINE_STEPS.
type OfflineMode string

const (
	// OfflineOff (default): the steps run as before.
	OfflineOff OfflineMode = "off"
	// OfflineAuto: use the restriction when the host supports it; run the steps
	// unrestricted, with a warning, when it does not.
	OfflineAuto OfflineMode = "auto"
	// OfflineOn: require the restriction; the three steps fail when the host
	// cannot provide it.
	OfflineOn OfflineMode = "on"
)

// ParseOfflineMode reads BUILDER_OFFLINE_STEPS. Empty is off. The error names
// the variable and never echoes the value.
func ParseOfflineMode(s string) (OfflineMode, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "off":
		return OfflineOff, nil
	case "auto":
		return OfflineAuto, nil
	case "on":
		return OfflineOn, nil
	}
	return "", errors.New("BUILDER_OFFLINE_STEPS must be off, auto or on")
}

// OfflineState is what the probe found.
type OfflineState string

const (
	// OfflineStateOff: the mode is off.
	OfflineStateOff OfflineState = "off"
	// OfflineStateActive: the kernel supports the restriction and a self-test
	// proved it blocks a TCP connect.
	OfflineStateActive OfflineState = "active"
	// OfflineStateUnavailable: the mode asked for it and the host cannot
	// provide it (see Reason).
	OfflineStateUnavailable OfflineState = "unavailable"
)

// Reasons accompanying OfflineStateUnavailable. Codes, never free text.
const (
	OfflineReasonLandlock = "landlock_unavailable"  // no Landlock (not built in, disabled, or not Linux amd64/arm64)
	OfflineReasonOldABI   = "landlock_abi_too_old"  // Landlock without network rules (ABI < 4)
	OfflineReasonNotBlock = "self_test_not_blocked" // the helper ran but the connect was not blocked
	OfflineReasonProbe    = "self_test_error"       // the self-test could not run
)

// minLandlockNetABI is the first Landlock ABI with TCP rules.
const minLandlockNetABI = 4

// OfflineStatus is the resolved state of the offline steps.
type OfflineStatus struct {
	Mode   OfflineMode
	State  OfflineState
	Reason string
}

// OfflineConfig configures the executor's offline steps.
type OfflineConfig struct {
	// Mode is BUILDER_OFFLINE_STEPS. The zero value is off.
	Mode OfflineMode
	// Helper is the executable that implements "sandbox-exec". Default
	// /proc/self/exe (the running builder binary).
	Helper string
	// Status is the result of ProbeOffline. The zero value (not probed) counts
	// as unavailable when Mode is auto or on.
	Status OfflineStatus
}

// defaultOfflineHelper re-executes the running binary.
const defaultOfflineHelper = "/proc/self/exe"

// offlineUnavailableMsg is shown to the model. Like registryUnreachableMsg it
// says this is the environment's problem and tells the model to stop, so it
// does not burn turns retrying typecheck, lint and build.
const offlineUnavailableMsg = "This environment requires the code steps to run without network access (BUILDER_OFFLINE_STEPS=on), but this host cannot restrict the network. " +
	"This is an infrastructure problem, not a problem with the project code. " +
	"Do not retry, do not change any file and do not try other build steps: tell the user that the operator must run the builder on a Linux kernel with Landlock network rules (6.7 or newer) or set BUILDER_OFFLINE_STEPS to auto or off."

// ErrOfflineUnavailable is returned by the typecheck, lint and build steps
// when BUILDER_OFFLINE_STEPS=on and the host cannot restrict the network.
var ErrOfflineUnavailable = errors.New("offline steps are required but unavailable on this host")

// Exit codes of the helper entries.
const (
	exitSandboxSetup  = 125 // the restriction could not be applied
	exitExecFailed    = 126 // the command could not be executed
	exitNotFound      = 127 // the command was not found
	exitNetProbeDeny  = 3   // netprobe: the connect was denied (EACCES/EPERM)
	exitNetProbeOther = 4   // netprobe: the connect failed for another reason
)

// RunSandboxExec is the helper entry: args are those after "sandbox-exec" and
// must be "--" then the command. It restricts TCP connect and bind for itself
// and everything it execs, then replaces itself with the command; it only
// returns (with an exit code) when it fails before or during the exec.
//
// It locks its OS thread first: Landlock and no_new_privs attach to the
// thread, and execve keeps the credentials of the thread that calls it, so the
// restriction and the exec must happen on one thread. It reads no
// configuration and no secret.
func RunSandboxExec(args []string) int {
	runtime.LockOSThread()
	if len(args) < 2 || args[0] != "--" {
		fmt.Fprintln(os.Stderr, "sandbox-exec: usage: sandbox-exec -- <command> [args...]")
		return exitSandboxSetup
	}
	argv := args[1:]
	bin := argv[0]
	if !strings.Contains(bin, "/") {
		p, err := exec.LookPath(bin)
		if err != nil {
			fmt.Fprintf(os.Stderr, "sandbox-exec: %s: not found\n", bin)
			return exitNotFound
		}
		bin = p
	}
	if err := applyNoTCP(); err != nil {
		fmt.Fprintf(os.Stderr, "sandbox-exec: cannot restrict the network: %v\n", err)
		return exitSandboxSetup
	}
	if err := syscall.Exec(bin, argv, os.Environ()); err != nil {
		fmt.Fprintf(os.Stderr, "sandbox-exec: exec %s: %v\n", bin, err)
		return exitExecFailed
	}
	return 0 // unreachable: a successful Exec does not return
}

// RunNetProbe is the self-test's probe entry: it tries one TCP connect to
// addr (the self-test's own loopback listener) and exits 0 when it connected,
// exitNetProbeDeny when the kernel refused it with EACCES/EPERM, and
// exitNetProbeOther for any other failure.
func RunNetProbe(args []string) int {
	if len(args) != 1 {
		return exitNetProbeOther
	}
	conn, err := net.DialTimeout("tcp", args[0], 2*time.Second)
	if err == nil {
		_ = conn.Close()
		return 0
	}
	if errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		return exitNetProbeDeny
	}
	return exitNetProbeOther
}

// ProbeOffline decides whether the offline steps can be active on this host.
// With mode off it does nothing. Otherwise it asks the kernel for the
// Landlock ABI (network rules need 4 or newer) and then proves the restriction
// works: it opens a loopback listener and runs the probe twice through the
// helper's netprobe entry, once plain (it must connect, or the test says
// nothing) and once through sandbox-exec (it must be denied). Only then is the
// state active.
func ProbeOffline(ctx context.Context, mode OfflineMode, helper string) OfflineStatus {
	st := OfflineStatus{Mode: mode, State: OfflineStateOff}
	if mode == OfflineOff || mode == "" {
		st.Mode = OfflineOff
		return st
	}
	st.State = OfflineStateUnavailable
	abi, err := landlockABI()
	if err != nil {
		st.Reason = OfflineReasonLandlock
		return st
	}
	if abi < minLandlockNetABI {
		st.Reason = OfflineReasonOldABI
		return st
	}
	if helper == "" {
		helper = defaultOfflineHelper
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		st.Reason = OfflineReasonProbe
		return st
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	addr := ln.Addr().String()

	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if code, ok := runHelper(pctx, helper, "netprobe", addr); !ok || code != 0 {
		st.Reason = OfflineReasonProbe // the control could not connect: the test proves nothing
		return st
	}
	code, ok := runHelper(pctx, helper, "sandbox-exec", "--", helper, "netprobe", addr)
	switch {
	case !ok:
		st.Reason = OfflineReasonProbe
	case code == exitNetProbeDeny:
		st.State = OfflineStateActive
	case code == 0:
		st.Reason = OfflineReasonNotBlock
	default:
		st.Reason = OfflineReasonProbe
	}
	return st
}

// runHelper runs helper with args and returns its exit code; ok is false when
// it could not be started or waited for.
func runHelper(ctx context.Context, helper string, args ...string) (code int, ok bool) {
	cmd := exec.CommandContext(ctx, helper, args...)
	cmd.Env = []string{} // the probe needs nothing
	err := cmd.Run()
	if err == nil {
		return 0, true
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), true
	}
	return 0, false
}

// offlineWrap returns the command to run for one of the code steps: the plain
// one, or, when the restriction is active, the helper that applies it first.
// OfflineMode on without an active restriction returns ErrOfflineUnavailable.
func (e *Executor) offlineWrap(bin string, args []string) (string, []string, error) {
	switch e.cfg.Offline.Mode {
	case OfflineOn:
		if e.cfg.Offline.Status.State != OfflineStateActive {
			return "", nil, &OpError{Err: ErrOfflineUnavailable, Msg: offlineUnavailableMsg}
		}
	case OfflineAuto:
		if e.cfg.Offline.Status.State != OfflineStateActive {
			return bin, args, nil
		}
	default:
		return bin, args, nil
	}
	helper := e.cfg.Offline.Helper
	if helper == "" {
		helper = defaultOfflineHelper
	}
	wrapped := make([]string, 0, len(args)+3)
	wrapped = append(wrapped, "sandbox-exec", "--", bin)
	wrapped = append(wrapped, args...)
	return helper, wrapped, nil
}

// String is for log lines: state and reason, no paths.
func (s OfflineStatus) String() string {
	if s.Reason == "" {
		return string(s.State)
	}
	return fmt.Sprintf("%s (%s)", s.State, s.Reason)
}
