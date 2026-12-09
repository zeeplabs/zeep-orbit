package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

func main() {
	// 1. clone(CLONE_NEWUSER|CLONE_NEWNET) via os/exec, as exec.go would do.
	cmd := exec.Command("/bin/cat", "/proc/net/dev")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: 1000, HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: 1000, HostID: os.Getgid(), Size: 1}},
	}
	out, err := cmd.CombinedOutput()
	fmt.Printf("clone(NEWUSER|NEWNET): err=%v\n%s\n", err, out)
	// 2. Landlock ABI version (landlock_create_ruleset(NULL,0,VERSION)).
	v, _, e := syscall.Syscall(444, 0, 0, 1)
	fmt.Printf("landlock ABI: v=%d errno=%v\n", int(v), e)
}
