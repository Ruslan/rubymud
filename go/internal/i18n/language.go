package i18n

import (
	"strings"
	"sync/atomic"
)

// The interface language is one app setting (LanguageSettingKey) holding
// "auto", "en" or "ru". Auto, and an unset or empty value, follows the
// operating system of the machine RubyMUD runs on; ResolveLanguage turns the
// stored value into the locale that server-authored text and the UI use.
const (
	LanguageSettingKey = "language"
	LanguageAuto       = "auto"
)

// ParseLanguageSetting accepts a value the API may store: auto, en or ru.
func ParseLanguageSetting(value string) (string, bool) {
	switch value {
	case LanguageAuto, string(English), string(Russian):
		return value, true
	}
	return "", false
}

// NormalizeLanguageSetting reads a stored value: unset, empty or auto is
// auto; a locale tag is its locale; anything else is English, as it was
// before auto existed.
func NormalizeLanguageSetting(value string) string {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if trimmed == "" || trimmed == LanguageAuto {
		return LanguageAuto
	}
	return string(NormalizeLocale(trimmed))
}

// ResolveLanguage is the effective locale of a stored language setting: the
// system's for auto, otherwise the stored one. It never blocks: the system
// locale is detected once at startup (InitSystemLocale).
func ResolveLanguage(stored string) Locale {
	return ResolveLanguageFor(stored, SystemLocale())
}

// ResolveLanguageFor is ResolveLanguage with the system locale given.
func ResolveLanguageFor(stored string, system Locale) Locale {
	setting := NormalizeLanguageSetting(stored)
	if setting == LanguageAuto {
		if system == Russian {
			return Russian
		}
		return English
	}
	return Locale(setting)
}

// systemLocaleCode caches the detected system locale: 1 is Russian, 0
// English. It stays English until InitSystemLocale (or SetSystemLocale)
// runs, so code that never detects, tests included, is deterministic.
var systemLocaleCode atomic.Uint32

// SystemLocale is the cached system locale that auto resolves to.
func SystemLocale() Locale {
	if systemLocaleCode.Load() == 1 {
		return Russian
	}
	return English
}

// SetSystemLocale replaces the cached system locale (startup and tests).
func SetSystemLocale(locale Locale) {
	if locale == Russian {
		systemLocaleCode.Store(1)
		return
	}
	systemLocaleCode.Store(0)
}

// InitSystemLocale detects the system locale with this platform's detector
// and caches it. The binaries call it once at startup, before serving.
func InitSystemLocale() Locale {
	locale := DefaultDetector().Detect()
	SetSystemLocale(locale)
	return locale
}

// Detector finds the user's language. Tests build one with a fake
// environment and a fake platform answer.
type Detector struct {
	// Getenv reads the environment (os.Getenv); nil means none.
	Getenv func(string) string
	// Platform returns the user's preferred languages from the OS
	// (AppleLanguages on macOS, the preferred UI languages on Windows),
	// most preferred first; nil, or an empty answer, means none.
	Platform func() []string
	// PlatformFirst asks the OS before the environment (Windows).
	PlatformFirst bool
}

// localeEnvVars name one locale each and are read in this order: the first
// that names a language decides, English when it is not one RubyMUD has.
// LANGUAGE, a preference list, comes after them (languageListVar).
var localeEnvVars = []string{"LC_ALL", "LC_MESSAGES", "LANG"}

const languageListVar = "LANGUAGE"

// Detect returns the detected locale, English when nothing is found.
func (d Detector) Detect() Locale {
	sources := []func() (Locale, bool){d.fromEnv, d.fromPlatform}
	if d.PlatformFirst {
		sources[0], sources[1] = sources[1], sources[0]
	}
	for _, source := range sources {
		if locale, ok := source(); ok {
			return locale
		}
	}
	return English
}

func (d Detector) fromEnv() (Locale, bool) {
	if d.Getenv == nil {
		return English, false
	}
	for _, name := range localeEnvVars {
		if tag, ok := envLanguageTag(d.Getenv(name)); ok {
			if locale, supported := supportedLocaleOfTag(tag); supported {
				return locale, true
			}
			return English, true
		}
	}
	// A priority list such as "uk:ru:en": its first language RubyMUD has;
	// a list with none of them leaves the decision to the next source.
	for _, value := range strings.Split(d.Getenv(languageListVar), ":") {
		if tag, ok := envLanguageTag(value); ok {
			if locale, supported := supportedLocaleOfTag(tag); supported {
				return locale, true
			}
		}
	}
	return English, false
}

// fromPlatform takes the first preferred language RubyMUD has; a list with
// none of them leaves the decision to the next source.
func (d Detector) fromPlatform() (Locale, bool) {
	if d.Platform == nil {
		return English, false
	}
	for _, value := range d.Platform() {
		if locale, ok := supportedLocaleOfTag(value); ok {
			return locale, true
		}
	}
	return English, false
}

// envLanguageTag returns the language part of a POSIX locale value
// ("ru_RU.UTF-8@euro" -> "ru_RU"), or false for an empty value and for the
// C and POSIX locales, which name no language.
func envLanguageTag(value string) (string, bool) {
	tag := strings.TrimSpace(value)
	if i := strings.IndexAny(tag, ".@"); i >= 0 {
		tag = tag[:i]
	}
	switch strings.ToLower(tag) {
	case "", "c", "posix":
		return "", false
	}
	return tag, true
}

// supportedLocaleOfTag reads the language of a tag (ru, ru_RU, ru-RU,
// ru.UTF-8, or Russian_Russia.1251 as Windows C runtimes write it) and
// reports whether RubyMUD has it. Only the whole language subtag counts:
// rue_UA (Rusyn) is neither Russian nor English.
func supportedLocaleOfTag(tag string) (Locale, bool) {
	language := strings.ToLower(strings.TrimSpace(tag))
	if i := strings.IndexAny(language, "_-.@"); i >= 0 {
		language = language[:i]
	}
	switch language {
	case "ru", "russian":
		return Russian, true
	case "en", "english":
		return English, true
	}
	return English, false
}

// parseAppleLanguages reads the output of `defaults read -g AppleLanguages`,
// a property list array such as
//
//	(
//	    "ru-RU",
//	    en
//	)
func parseAppleLanguages(output string) []string {
	body := strings.TrimSpace(output)
	body = strings.TrimPrefix(body, "(")
	body = strings.TrimSuffix(body, ")")
	var languages []string
	for _, item := range strings.FieldsFunc(body, func(r rune) bool { return r == ',' || r == '\n' }) {
		if item = strings.Trim(strings.TrimSpace(item), `"`); item != "" {
			languages = append(languages, item)
		}
	}
	return languages
}
