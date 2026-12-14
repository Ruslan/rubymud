//go:build !darwin && !windows

package i18n

import "os"

// DefaultDetector on Linux and the BSDs reads the locale variables.
func DefaultDetector() Detector {
	return Detector{Getenv: os.Getenv}
}
