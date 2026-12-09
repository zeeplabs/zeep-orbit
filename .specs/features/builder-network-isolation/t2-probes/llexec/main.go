package main

// llexec: apply a Landlock "no TCP connect/bind" ruleset, then execve argv.
// Usage: llexec <cmd> [args...]   (cmd resolved via PATH)

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

type rulesetAttr struct{ handledFS, handledNet uint64 }

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	attr := rulesetAttr{handledNet: 3} // bind_tcp|connect_tcp
	fd, _, e := syscall.Syscall(444, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if e != 0 {
		fmt.Fprintln(os.Stderr, "landlock_create_ruleset:", e)
		os.Exit(125)
	}
	if _, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, 38, 1, 0, 0, 0, 0); e != 0 {
		fmt.Fprintln(os.Stderr, "no_new_privs:", e)
		os.Exit(125)
	}
	if _, _, e := syscall.Syscall(446, fd, 0, 0); e != 0 {
		fmt.Fprintln(os.Stderr, "landlock_restrict_self:", e)
		os.Exit(125)
	}
	bin, err := exec.LookPath(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(127)
	}
	fmt.Fprintln(os.Stderr, "[llexec] landlock active, exec", bin)
	err = syscall.Exec(bin, os.Args[1:], os.Environ())
	fmt.Fprintln(os.Stderr, "exec:", err)
	os.Exit(126)
}
