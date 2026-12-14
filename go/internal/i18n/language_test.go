package i18n

import "testing"

func envOf(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

func platformOf(languages ...string) func() []string {
	return func() []string { return languages }
}

func TestDetectorEnvironmentPrecedence(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want Locale
	}{
		{"LC_ALL wins over everything", map[string]string{"LC_ALL": "ru_RU.UTF-8", "LC_MESSAGES": "en_US.UTF-8", "LANG": "en_US.UTF-8"}, Russian},
		{"LC_ALL English wins over a Russian LANG", map[string]string{"LC_ALL": "en_GB.UTF-8", "LANG": "ru_RU.UTF-8"}, English},
		{"LC_MESSAGES before LANG", map[string]string{"LC_MESSAGES": "ru_RU.UTF-8", "LANG": "en_US.UTF-8"}, Russian},
		{"LANG before LANGUAGE", map[string]string{"LANG": "en_US.UTF-8", "LANGUAGE": "ru"}, English},
		{"LANGUAGE alone, first of its list", map[string]string{"LANGUAGE": "ru:en"}, Russian},
		{"LANGUAGE list headed by English", map[string]string{"LANGUAGE": "en_US:ru"}, English},
		{"C is ignored", map[string]string{"LC_ALL": "C", "LANG": "ru_RU.UTF-8"}, Russian},
		{"C.UTF-8 is ignored", map[string]string{"LANG": "C.UTF-8", "LC_MESSAGES": "", "LANGUAGE": "ru"}, Russian},
		{"POSIX is ignored", map[string]string{"LC_ALL": "POSIX", "LC_MESSAGES": "ru_RU"}, Russian},
		{"ru_RU.UTF-8", map[string]string{"LANG": "ru_RU.UTF-8"}, Russian},
		{"ru_UA with a modifier", map[string]string{"LANG": "ru_UA.KOI8-U@euro"}, Russian},
		{"bare ru", map[string]string{"LANG": "ru"}, Russian},
		{"uk_UA is not Russian", map[string]string{"LANG": "uk_UA.UTF-8"}, English},
		{"de_DE", map[string]string{"LANG": "de_DE.UTF-8"}, English},
		{"nothing set", map[string]string{}, English},
		{"only C", map[string]string{"LC_ALL": "C", "LANG": "POSIX"}, English},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := (Detector{Getenv: envOf(tc.env)}).Detect(); got != tc.want {
				t.Fatalf("Detect(%v) = %q, want %q", tc.env, got, tc.want)
			}
		})
	}
}

// macOS: the environment first; an app started from Finder has none, so the
// preferred languages decide.
func TestDetectorFallsBackToThePlatform(t *testing.T) {
	d := Detector{Getenv: envOf(nil), Platform: platformOf("ru-RU", "en-US")}
	if got := d.Detect(); got != Russian {
		t.Fatalf("Finder start = %q, want ru", got)
	}
	d.Getenv = envOf(map[string]string{"LANG": "en_US.UTF-8"})
	if got := d.Detect(); got != English {
		t.Fatalf("terminal LANG = %q, want the environment's en", got)
	}
	d.Getenv = envOf(map[string]string{"LANG": "C"})
	if got := d.Detect(); got != Russian {
		t.Fatalf("LANG=C = %q, want the platform's ru", got)
	}
}

// Windows: the OS answer first, the environment only when it fails.
func TestDetectorPlatformFirst(t *testing.T) {
	d := Detector{Getenv: envOf(map[string]string{"LANG": "en_US.UTF-8"}), Platform: platformOf("ru-RU"), PlatformFirst: true}
	if got := d.Detect(); got != Russian {
		t.Fatalf("Detect = %q, want the platform's ru", got)
	}
	d.Platform = platformOf()
	if got := d.Detect(); got != English {
		t.Fatalf("failed platform = %q, want the environment's en", got)
	}
	d.Getenv = envOf(map[string]string{"LANG": "ru_RU.UTF-8"})
	if got := d.Detect(); got != Russian {
		t.Fatalf("failed platform = %q, want the environment's ru", got)
	}
}

func TestDetectorFailureIsEnglish(t *testing.T) {
	for name, d := range map[string]Detector{
		"no sources":           {},
		"platform fails":       {Platform: func() []string { return nil }},
		"blank platform entry": {Platform: platformOf("", "  ")},
		"platform other":       {Platform: platformOf("uk-UA", "ru-RU")},
	} {
		if got := d.Detect(); got != English {
			t.Fatalf("%s: Detect = %q, want en", name, got)
		}
	}
}

func TestParseAppleLanguages(t *testing.T) {
	got := parseAppleLanguages("(\n    \"ru-RU\",\n    en,\n    \"uk-UA\"\n)\n")
	if len(got) != 3 || got[0] != "ru-RU" || got[1] != "en" || got[2] != "uk-UA" {
		t.Fatalf("parseAppleLanguages = %q", got)
	}
	if got := parseAppleLanguages(""); len(got) != 0 {
		t.Fatalf("empty output = %q", got)
	}
}

func TestLanguageSetting(t *testing.T) {
	for _, value := range []string{"auto", "en", "ru"} {
		if got, ok := ParseLanguageSetting(value); !ok || got != value {
			t.Fatalf("ParseLanguageSetting(%q) = %q, %v", value, got, ok)
		}
	}
	for _, value := range []string{"", "de", "AUTO", "ru-RU", "system"} {
		if _, ok := ParseLanguageSetting(value); ok {
			t.Fatalf("ParseLanguageSetting(%q) accepted", value)
		}
	}
	for stored, want := range map[string]string{
		"": "auto", "  ": "auto", "auto": "auto", "Auto": "auto",
		"en": "en", "ru": "ru", "ru-RU": "ru", "de": "en", "garbage": "en",
	} {
		if got := NormalizeLanguageSetting(stored); got != want {
			t.Fatalf("NormalizeLanguageSetting(%q) = %q, want %q", stored, got, want)
		}
	}
}

func TestResolveLanguage(t *testing.T) {
	cases := []struct {
		stored string
		system Locale
		want   Locale
	}{
		{"", Russian, Russian},
		{"auto", Russian, Russian},
		{"auto", English, English},
		{"", English, English},
		{"en", Russian, English},
		{"ru", English, Russian},
		{"de", Russian, English},
	}
	for _, tc := range cases {
		if got := ResolveLanguageFor(tc.stored, tc.system); got != tc.want {
			t.Fatalf("ResolveLanguageFor(%q, %q) = %q, want %q", tc.stored, tc.system, got, tc.want)
		}
	}
}

func TestSystemLocaleCache(t *testing.T) {
	t.Cleanup(func() { SetSystemLocale(English) })
	if SystemLocale() != English {
		t.Fatalf("undetected system locale = %q, want en", SystemLocale())
	}
	SetSystemLocale(Russian)
	if SystemLocale() != Russian || ResolveLanguage("auto") != Russian || ResolveLanguage("en") != English {
		t.Fatalf("cached ru: system=%q auto=%q", SystemLocale(), ResolveLanguage("auto"))
	}
}
