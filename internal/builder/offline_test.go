package builder

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestMain lets the test binary serve as the helper process: the executor and
// ProbeOffline re-execute it (default /proc/self/exe) as "sandbox-exec" and
// "netprobe", exactly as cmd/zeep-builder does for the real binary.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "sandbox-exec":
			os.Exit(RunSandboxExec(os.Args[2:]))
		case "netprobe":
			os.Exit(RunNetProbe(os.Args[2:]))
		}
	}
	os.Exit(m.Run())
}

func TestParseOfflineMode(t *testing.T) {
	ok := map[string]OfflineMode{"": OfflineOff, "off": OfflineOff, " Auto ": OfflineAuto, "ON": OfflineOn, "on": OfflineOn}
	for in, want := range ok {
		got, err := ParseOfflineMode(in)
		if err != nil || got != want {
			t.Fatalf("ParseOfflineMode(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"yes", "true", "1", "enabled", "autoo"} {
		_, err := ParseOfflineMode(in)
		if err == nil || !strings.Contains(err.Error(), "BUILDER_OFFLINE_STEPS") {
			t.Fatalf("ParseOfflineMode(%q) error = %v, want one naming the variable", in, err)
		}
		if strings.Contains(err.Error(), in) {
			t.Fatalf("the error must not echo the value %q: %v", in, err)
		}
	}
}

func TestProbeOffline_OffDoesNothing(t *testing.T) {
	for _, mode := range []OfflineMode{OfflineOff, ""} {
		st := ProbeOffline(context.Background(), mode, "/nonexistent")
		if st.State != OfflineStateOff || st.Reason != "" {
			t.Fatalf("mode %q: %+v, want off", mode, st)
		}
	}
}

// offlineFixture runs the three code steps and install through fake npm/npx
// scripts that print their argv; the helper is a fake script that prints its
// own argv too, so the wrapping is visible without a kernel feature.
func offlineFixture(t *testing.T, off OfflineConfig) (*execFixture, string, string) {
	t.Helper()
	var helper string
	f := newExecFixture(t, argvScript(0), argvScript(0), func(c *ExecConfig) {
		helperDir := t.TempDir()
		helper = writeExecScript(t, helperDir, "helper", argvScript(0))
		if off.Helper == "fake" {
			off.Helper = helper
		}
		c.Offline = off
	})
	return f, f.ex.cfg.NpmPath, f.ex.cfg.NpxPath
}

func TestExecutor_OfflineWrapsOnlyTheCodeSteps(t *testing.T) {
	active := OfflineStatus{Mode: OfflineAuto, State: OfflineStateActive}
	f, npm, npx := offlineFixture(t, OfflineConfig{Mode: OfflineAuto, Helper: "fake", Status: active})
	helper := f.ex.cfg.Offline.Helper
	_ = npm

	cases := []struct {
		step BuildStep
		want []string
	}{
		{StepTypecheck, []string{"sandbox-exec", "--", npx, "--no-install", "tsc", "-b"}},
		{StepLint, []string{"sandbox-exec", "--", npm, "run", "lint", "--if-present"}},
		{StepBuild, []string{"sandbox-exec", "--", npx, "--no-install", "vite", "build", "--base", "/p/"}},
	}
	for _, tc := range cases {
		res, err := f.ex.Run(context.Background(), f.root, tc.step, "/p/")
		if err != nil {
			t.Fatalf("%s: %v", tc.step, err)
		}
		if got := argvLines(res.OutputTail); !eqStrings(got, tc.want) {
			t.Fatalf("%s through helper %s: argv = %v, want %v", tc.step, helper, got, tc.want)
		}
	}

	// Install is never wrapped: its argv is npm's own, with no helper.
	res, err := f.ex.Run(context.Background(), f.root, StepInstall, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range argvLines(res.OutputTail) {
		if a == "sandbox-exec" {
			t.Fatalf("install must not run through the helper, argv = %v", argvLines(res.OutputTail))
		}
	}
}

func TestExecutor_OfflineModes(t *testing.T) {
	active := OfflineStatus{State: OfflineStateActive}
	unavail := OfflineStatus{State: OfflineStateUnavailable, Reason: OfflineReasonLandlock}
	notProbed := OfflineStatus{}

	t.Run("off never wraps, even if a status says active", func(t *testing.T) {
		f, _, npx := offlineFixture(t, OfflineConfig{Mode: OfflineOff, Helper: "fake", Status: active})
		res, err := f.ex.Run(context.Background(), f.root, StepTypecheck, "")
		if err != nil {
			t.Fatal(err)
		}
		if got := argvLines(res.OutputTail); !eqStrings(got, []string{"--no-install", "tsc", "-b"}) {
			t.Fatalf("argv = %v (npx %s)", got, npx)
		}
	})
	t.Run("auto and unavailable runs the step unrestricted", func(t *testing.T) {
		for _, st := range []OfflineStatus{unavail, notProbed} {
			f, _, _ := offlineFixture(t, OfflineConfig{Mode: OfflineAuto, Helper: "fake", Status: st})
			res, err := f.ex.Run(context.Background(), f.root, StepLint, "")
			if err != nil {
				t.Fatalf("status %+v: %v", st, err)
			}
			if got := argvLines(res.OutputTail); !eqStrings(got, argvLint) {
				t.Fatalf("status %+v: argv = %v, want the plain %v", st, got, argvLint)
			}
		}
	})
	t.Run("on and unavailable fails the three code steps but not install", func(t *testing.T) {
		for _, st := range []OfflineStatus{unavail, notProbed} {
			f, _, _ := offlineFixture(t, OfflineConfig{Mode: OfflineOn, Helper: "fake", Status: st})
			for _, step := range []BuildStep{StepTypecheck, StepLint, StepBuild} {
				_, err := f.ex.Run(context.Background(), f.root, step, "/p/")
				if !errors.Is(err, ErrOfflineUnavailable) {
					t.Fatalf("%s with status %+v: err = %v, want ErrOfflineUnavailable", step, st, err)
				}
				// The model sees this message: it must tell it to stop and report, not retry.
				for _, want := range []string{"Do not retry", "tell the user", "infrastructure problem"} {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("%s: message %q lacks %q", step, err.Error(), want)
					}
				}
			}
			if _, err := f.ex.Run(context.Background(), f.root, StepInstall, ""); err != nil {
				t.Fatalf("install must still run: %v", err)
			}
		}
	})
	t.Run("on and active wraps", func(t *testing.T) {
		f, _, npx := offlineFixture(t, OfflineConfig{Mode: OfflineOn, Helper: "fake", Status: active})
		res, err := f.ex.Run(context.Background(), f.root, StepTypecheck, "")
		if err != nil {
			t.Fatal(err)
		}
		if got := argvLines(res.OutputTail); len(got) < 3 || got[0] != "sandbox-exec" || got[2] != npx {
			t.Fatalf("argv = %v", got)
		}
	})
}

func TestOfflineUnavailableIsAnEnvironmentError(t *testing.T) {
	// Mapped like ErrRegistryUnreachable: a 4xx the agent shows to the user,
	// not a builder outage and not something the model can fix.
	status, code, _ := mapError(&OpError{Err: ErrOfflineUnavailable, Msg: "x"})
	if status != 424 || code != "offline_unavailable" {
		t.Fatalf("classify = %d %q, want 424 offline_unavailable", status, code)
	}
}

// ---- real kernel: skipped where Landlock network rules are unavailable ----

func requireLandlockNet(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Landlock needs Linux")
	}
	abi, err := landlockABI()
	if err != nil || abi < minLandlockNetABI {
		t.Skipf("Landlock network rules unavailable here (abi=%d, err=%v)", abi, err)
	}
}

func loopbackListener(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	return ln.Addr().String()
}

func selfExe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestProbeOffline_ActiveOnThisKernel(t *testing.T) {
	requireLandlockNet(t)
	st := ProbeOffline(context.Background(), OfflineOn, selfExe(t))
	if st.State != OfflineStateActive || st.Reason != "" {
		t.Fatalf("ProbeOffline = %+v, want active", st)
	}
}

func TestProbeOffline_ReasonsWhenTheSelfTestFails(t *testing.T) {
	requireLandlockNet(t)
	dir := t.TempDir()
	// The control (plain netprobe) cannot connect: the test would prove nothing.
	failing := writeExecScript(t, dir, "fail", "exit 4")
	if st := ProbeOffline(context.Background(), OfflineAuto, failing); st.State != OfflineStateUnavailable || st.Reason != OfflineReasonProbe {
		t.Fatalf("control failing: %+v, want unavailable/%s", st, OfflineReasonProbe)
	}
	// A helper that "succeeds" without blocking anything must not count as active.
	open := writeExecScript(t, dir, "open", "exit 0")
	if st := ProbeOffline(context.Background(), OfflineAuto, open); st.State != OfflineStateUnavailable || st.Reason != OfflineReasonNotBlock {
		t.Fatalf("restriction not blocking: %+v, want unavailable/%s", st, OfflineReasonNotBlock)
	}
	// The helper cannot be started at all.
	if st := ProbeOffline(context.Background(), OfflineAuto, filepath.Join(dir, "missing")); st.State != OfflineStateUnavailable || st.Reason != OfflineReasonProbe {
		t.Fatalf("missing helper: %+v", st)
	}
}

// The restriction blocks TCP connect, is inherited by a grandchild, and does
// not touch a process started without the helper.
func TestSandboxExec_BlocksTCPInheritedByDescendants(t *testing.T) {
	requireLandlockNet(t)
	addr := loopbackListener(t)
	exe := selfExe(t)

	if code, ok := runHelper(context.Background(), exe, "netprobe", addr); !ok || code != 0 {
		t.Fatalf("control: netprobe without the helper must connect, got %d ok=%v", code, ok)
	}
	if code, ok := runHelper(context.Background(), exe, "sandbox-exec", "--", exe, "netprobe", addr); !ok || code != exitNetProbeDeny {
		t.Fatalf("netprobe through the helper: exit %d ok=%v, want %d (EACCES)", code, ok, exitNetProbeDeny)
	}
	// helper -> sh -> netprobe: the grandchild inherits the restriction.
	script := fmt.Sprintf(`%q netprobe %q`, exe, addr)
	if code, ok := runHelper(context.Background(), exe, "sandbox-exec", "--", "/bin/sh", "-c", script); !ok || code != exitNetProbeDeny {
		t.Fatalf("netprobe through helper and sh: exit %d ok=%v, want %d", code, ok, exitNetProbeDeny)
	}
}

func TestSandboxExec_UsageAndMissingCommand(t *testing.T) {
	if code := RunSandboxExec(nil); code != exitSandboxSetup {
		t.Fatalf("no args: %d, want %d", code, exitSandboxSetup)
	}
	if code := RunSandboxExec([]string{"not-dash", "x"}); code != exitSandboxSetup {
		t.Fatalf("missing --: %d, want %d", code, exitSandboxSetup)
	}
	if code := RunSandboxExec([]string{"--", "definitely-not-a-command-xyz"}); code != exitNotFound {
		t.Fatalf("unknown command: %d, want %d", code, exitNotFound)
	}
}

// End to end through the real Executor: a code step that tries a TCP connect
// is denied when the offline steps are on, and connects when they are off.
func TestExecutor_OfflineEndToEnd(t *testing.T) {
	requireLandlockNet(t)
	addr := loopbackListener(t)
	exe := selfExe(t)
	body := fmt.Sprintf(`%q netprobe %q
exit $?`, exe, addr)

	run := func(mode OfflineMode, status OfflineStatus, step BuildStep) (BuildResult, error) {
		f := newExecFixture(t, "exit 0", body, func(c *ExecConfig) {
			c.Offline = OfflineConfig{Mode: mode, Helper: exe, Status: status}
		})
		return f.ex.Run(context.Background(), f.root, step, "/p/")
	}
	active := ProbeOffline(context.Background(), OfflineOn, exe)
	if active.State != OfflineStateActive {
		t.Fatalf("probe = %+v", active)
	}
	// With the restriction on, both steps that run npx are denied. (A build that
	// exits 0 without a dist/ is reported as 1 by the executor, so "off" is
	// asserted on typecheck only.)
	for _, step := range []BuildStep{StepTypecheck, StepBuild} {
		res, err := run(OfflineOn, active, step)
		if err != nil {
			t.Fatalf("%s on: %v", step, err)
		}
		if res.ExitCode != exitNetProbeDeny {
			t.Fatalf("%s with offline steps on: exit %d, want %d (connect denied)", step, res.ExitCode, exitNetProbeDeny)
		}
	}
	res, err := run(OfflineOff, OfflineStatus{}, StepTypecheck)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("typecheck with offline steps off: exit %d, want 0 (connect allowed)", res.ExitCode)
	}
}

func TestServerHealth_ReportsOfflineSteps(t *testing.T) {
	f := newSrvFixture(t, srvOpts{})
	var h HealthResponse
	decodeBody(t, f.do(rq{method: "GET", id: HealthSessionID, path: "/v1/health"}), 200, &h)
	if h.OfflineSteps != "" {
		t.Fatalf("no offline config: the field must be absent, got %q", h.OfflineSteps)
	}
	for _, st := range []OfflineState{OfflineStateOff, OfflineStateActive, OfflineStateUnavailable} {
		f = newSrvFixture(t, srvOpts{server: func(c *ServerConfig) {
			c.Offline = OfflineStatus{Mode: OfflineOn, State: st, Reason: OfflineReasonLandlock}
		}})
		decodeBody(t, f.do(rq{method: "GET", id: HealthSessionID, path: "/v1/health"}), 200, &h)
		if h.OfflineSteps != string(st) {
			t.Fatalf("health offline_steps = %q, want %q", h.OfflineSteps, st)
		}
	}
}
