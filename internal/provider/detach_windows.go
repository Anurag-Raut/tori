//go:build windows

package provider

import "os/exec"

// detachFromTerminal is a no-op on Windows: with no input and its output
// captured, the command has nothing to show in Tori's console.
func detachFromTerminal(cmd *exec.Cmd) {}
