//go:build !windows

package session

import "os/exec"

// hideExecConsole only matters on Windows (local_exec_windows.go).
func hideExecConsole(*exec.Cmd) {}
