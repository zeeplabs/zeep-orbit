package main

// Probe: Landlock network restriction (TCP connect) applied to self, then
// inherited by an exec'd child. Run under the chart's container flags.

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"
)

const (
	sysCreate  = 444
	sysRestrict = 446
	accessBindTCP    = 1 << 0
	accessConnectTCP = 1 << 1
)

type rulesetAttr struct {
	handledFS  uint64
	handledNet uint64
}

func dial(label, addr string) {
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		fmt.Printf("%s tcp %s: BLOCKED/failed: %v\n", label, addr, err)
		return
	}
	c.Close()
	fmt.Printf("%s tcp %s: reachable\n", label, addr)
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "child" {
		dial("child(after landlock)", "1.1.1.1:443")
		// UDP is not covered by Landlock net rules.
		c, err := net.Dial("udp", "1.1.1.1:53")
		fmt.Printf("child udp 1.1.1.1:53 socket/connect: err=%v\n", err)
		if c != nil {
			c.Close()
		}
		return
	}
	dial("self(before landlock)", "1.1.1.1:443")
	abi, _, _ := syscall.Syscall(sysCreate, 0, 0, 1)
	fmt.Printf("landlock ABI=%d\n", int(abi))
	attr := rulesetAttr{handledNet: accessBindTCP | accessConnectTCP}
	fd, _, e := syscall.Syscall(sysCreate, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if e != 0 {
		fmt.Println("create_ruleset failed:", e)
		os.Exit(1)
	}
	if _, _, e := syscall.RawSyscall6(syscall.SYS_PRCTL, 38 /*PR_SET_NO_NEW_PRIVS*/, 1, 0, 0, 0, 0); e != 0 {
		fmt.Println("no_new_privs failed:", e)
	}
	if _, _, e := syscall.Syscall(sysRestrict, fd, 0, 0); e != 0 {
		fmt.Println("restrict_self failed:", e)
		os.Exit(1)
	}
	dial("self(after landlock)", "1.1.1.1:443")
	cmd := exec.Command(os.Args[0], "child")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	_ = cmd.Run()
}
