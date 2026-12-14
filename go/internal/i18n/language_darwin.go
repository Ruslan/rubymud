package i18n

import (
	"context"
	"os"
	"os/exec"
	"time"
)

// appleLanguagesTimeout bounds the one `defaults` call made at startup.
const appleLanguagesTimeout = 2 * time.Second

// DefaultDetector on macOS reads the locale variables, then the user's
// preferred languages: an app started from Finder gets no LANG.
func DefaultDetector() Detector {
	return Detector{Getenv: os.Getenv, Platform: appleLanguages}
}

func appleLanguages() []string {
	ctx, cancel := context.WithTimeout(context.Background(), appleLanguagesTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, "/usr/bin/defaults", "read", "-g", "AppleLanguages").Output()
	if err != nil {
		return nil
	}
	return parseAppleLanguages(string(output))
}
