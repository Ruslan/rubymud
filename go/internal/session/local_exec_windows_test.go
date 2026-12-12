//go:build windows

package session

import (
	"context"
	"testing"
)

// From the desktop app (a GUI program with no console) a console program
// started by #exec would otherwise flash a console window of its own.
func TestLocalExecCommandHidesConsoleWindowOnWindows(t *testing.T) {
	cmd := localExecCommand(context.Background(), `.\items_db_client.exe`, []string{"sword"})
	if cmd.SysProcAttr == nil {
		t.Fatal("SysProcAttr is nil, want HideWindow and CREATE_NO_WINDOW")
	}
	if !cmd.SysProcAttr.HideWindow {
		t.Error("HideWindow = false, want true")
	}
	if cmd.SysProcAttr.CreationFlags&createNoWindow == 0 {
		t.Errorf("CreationFlags = %#x, want CREATE_NO_WINDOW (%#x)", cmd.SysProcAttr.CreationFlags, createNoWindow)
	}
}
