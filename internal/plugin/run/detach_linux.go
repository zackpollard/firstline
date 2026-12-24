package run

import (
	"os/exec"
	"syscall"
)

// detach puts the child into a group of its own, so that Ctrl+C reaches only the server, which then
// ends in order. If the server is killed, the kernel ends the child.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
}
