package run

import (
	"os/exec"
	"syscall"
)

// detach puts the child into a group of its own, so that Ctrl+C reaches only the server. The child
// ends by itself when its input does.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}
