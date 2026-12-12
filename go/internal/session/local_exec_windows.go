//go:build windows

package session

import (
	"os/exec"
	"syscall"
)

// createNoWindow is CREATE_NO_WINDOW from the Windows process creation flags.
const createNoWindow = 0x08000000

// hideExecConsole keeps a console program started by #exec from opening a
// console window: the desktop app is a GUI program with no console of its
// own to share, so Windows would flash a new one for every call.
func hideExecConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}
