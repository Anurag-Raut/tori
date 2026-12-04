//go:build !windows

package provider

import (
	"os/exec"
	"syscall"
)

// detachFromTerminal starts cmd in its own session, so a background command
// can never read from or draw on the terminal Tori's picker is using.
func detachFromTerminal(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
