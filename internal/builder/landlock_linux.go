//go:build linux && (amd64 || arm64)

package builder

import (
	"fmt"
	"syscall"
	"unsafe"
)

// Landlock syscall numbers are the same on every architecture that has
// them (the unified numbering since Linux 5.13), so amd64 and arm64 share
// them; other architectures use the stub in landlock_other.go.
const (
	sysLandlockCreateRuleset = 444
	sysLandlockRestrictSelf  = 446

	landlockCreateRulesetVersion = 1 << 0

	landlockAccessNetBindTCP    = 1 << 0
	landlockAccessNetConnectTCP = 1 << 1

	prSetNoNewPrivs = 38
)

// landlockRulesetAttr is struct landlock_ruleset_attr up to the ABI 4 field
// (handled_access_net); a kernel with a newer ABI accepts the shorter struct.
type landlockRulesetAttr struct {
	handledAccessFS  uint64
	handledAccessNet uint64
}

// landlockABI returns the kernel's Landlock ABI version, or an error when
// Landlock is not available (ENOSYS: not built in; EOPNOTSUPP: disabled at
// boot).
func landlockABI() (int, error) {
	r, _, errno := syscall.Syscall(sysLandlockCreateRuleset, 0, 0, landlockCreateRulesetVersion)
	if errno != 0 {
		return 0, errno
	}
	return int(r), nil
}

// applyNoTCP restricts the calling thread, and everything it execs or forks
// afterwards, from TCP connect and bind. The ruleset handles both network
// accesses and has no rules, so nothing is allowed; the restriction cannot be
// lifted by the process or its children. The caller must have locked its OS
// thread (runtime.LockOSThread) and must exec from the same thread: Landlock
// and no_new_privs attach to the thread, not the process.
func applyNoTCP() error {
	abi, err := landlockABI()
	if err != nil {
		return fmt.Errorf("landlock unavailable: %w", err)
	}
	if abi < minLandlockNetABI {
		return fmt.Errorf("landlock ABI %d is older than %d (no network rules)", abi, minLandlockNetABI)
	}
	attr := landlockRulesetAttr{handledAccessNet: landlockAccessNetBindTCP | landlockAccessNetConnectTCP}
	fd, _, errno := syscall.Syscall(sysLandlockCreateRuleset, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if errno != 0 {
		return fmt.Errorf("landlock_create_ruleset: %w", errno)
	}
	defer syscall.Close(int(fd))
	if _, _, errno := syscall.RawSyscall6(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0, 0, 0, 0); errno != 0 {
		return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", errno)
	}
	if _, _, errno := syscall.Syscall(sysLandlockRestrictSelf, fd, 0, 0); errno != 0 {
		return fmt.Errorf("landlock_restrict_self: %w", errno)
	}
	return nil
}
