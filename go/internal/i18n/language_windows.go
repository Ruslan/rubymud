package i18n

import (
	"os"

	"golang.org/x/sys/windows"
)

// DefaultDetector on Windows asks for the user's preferred UI languages
// (GetUserPreferredUILanguages, the list GetUserDefaultUILanguage heads),
// then the locale variables.
func DefaultDetector() Detector {
	return Detector{Getenv: os.Getenv, Platform: preferredUILanguages, PlatformFirst: true}
}

func preferredUILanguages() []string {
	languages, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil {
		return nil
	}
	return languages
}
