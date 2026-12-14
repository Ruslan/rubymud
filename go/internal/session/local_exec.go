package session

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	appi18n "rubymud/go/internal/i18n"
)

const (
	localExecTimeout        = 5 * time.Second
	localExecMaxOutputBytes = 64 * 1024
	localExecMaxOutputLines = 200
)

type cappedBuffer struct {
	bytes.Buffer
	limit     int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.Buffer.Len()
	if remaining > 0 {
		if len(p) <= remaining {
			_, _ = b.Buffer.Write(p)
		} else {
			_, _ = b.Buffer.Write(p[:remaining])
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func validateLocalExecPath(path string) error {
	if strings.TrimSpace(path) == "" {
		return newLocalError(appi18n.LocalExecPathEmpty, nil)
	}
	if strings.ContainsRune(path, '\x00') || strings.ContainsAny(path, "\r\n") {
		return newLocalError(appi18n.LocalExecPathControl, nil)
	}
	if filepath.Base(path) == path {
		return newLocalError(appi18n.LocalExecPathBare, nil)
	}
	return nil
}

func splitExecOutputLines(output string) []string {
	output = strings.ReplaceAll(output, "\r\n", "\n")
	output = strings.ReplaceAll(output, "\r", "\n")
	output = strings.TrimRight(output, "\n")
	if output == "" {
		return nil
	}
	rawLines := strings.Split(output, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		sanitized, _ := sanitizeLineControlsAndBEL(line)
		lines = append(lines, sanitized)
	}
	return lines
}

// localExecCommand builds the #exec command; on Windows it never opens a
// console window.
func localExecCommand(ctx context.Context, path string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	hideExecConsole(cmd)
	return cmd
}

func (s *Session) runLocalExec(path string, args []string) []string {
	locale := s.appLocale()
	if err := validateLocalExecPath(path); err != nil {
		return []string{"#exec: " + localErrorText(locale, err)}
	}

	ctx, cancel := context.WithTimeout(context.Background(), localExecTimeout)
	defer cancel()

	cmd := localExecCommand(ctx, path, args)
	var output cappedBuffer
	output.limit = localExecMaxOutputBytes
	cmd.Stdout = &output
	cmd.Stderr = &output

	err := cmd.Run()
	lines := splitExecOutputLines(output.String())
	if output.truncated {
		lines = append(lines, appi18n.Message(locale, appi18n.LocalExecTruncatedBytes, map[string]string{"limit": strconv.Itoa(localExecMaxOutputBytes)}))
	}
	if len(lines) > localExecMaxOutputLines {
		lines = append(lines[:localExecMaxOutputLines], appi18n.Message(locale, appi18n.LocalExecTruncatedLines, map[string]string{"limit": strconv.Itoa(localExecMaxOutputLines)}))
	}
	if ctx.Err() == context.DeadlineExceeded {
		return append(lines, appi18n.Message(locale, appi18n.LocalExecTimedOut, map[string]string{"seconds": strconv.Itoa(int(localExecTimeout / time.Second))}))
	}
	if err != nil {
		lines = append(lines, fmt.Sprintf("#exec: %v", err))
	}
	return lines
}
