package i18n

import (
	"context"
	"os"
	"os/exec"
	"time"
)

// The one `defaults` call made at startup is bounded by the timeout, plus
// the wait delay for its output once it is killed.
const (
	appleLanguagesTimeout   = 2 * time.Second
	appleLanguagesWaitDelay = 500 * time.Millisecond
)

// DefaultDetector on macOS reads the locale variables, then the user's
// preferred languages: an app started from Finder gets no LANG.
func DefaultDetector() Detector {
	return Detector{Getenv: os.Getenv, Platform: appleLanguages}
}

func appleLanguages() []string {
	ctx, cancel := context.WithTimeout(context.Background(), appleLanguagesTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/defaults", "read", "-g", "AppleLanguages")
	// After the timeout kills it, stop waiting for its output pipe too: a
	// child that inherited the pipe must not hold startup any longer.
	cmd.WaitDelay = appleLanguagesWaitDelay
	output, err := cmd.Output()
	if err != nil {
		return nil
	}
	return parseAppleLanguages(string(output))
}
