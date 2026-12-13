package vm

import (
	"reflect"
	"strings"
	"testing"

	"rubymud/go/internal/storage"
)

func TestParseColorSpec(t *testing.T) {
	tests := []struct {
		spec     string
		expected storage.HighlightRule
	}{
		{"red bold", storage.HighlightRule{FG: "red", Bold: true}},
		{"light red b light blue", storage.HighlightRule{FG: "light red", BG: "light blue"}},
		{"default b default", storage.HighlightRule{FG: "", BG: ""}},
		{"bold faint italic underline strikethrough blink reverse", storage.HighlightRule{
			Bold: true, Faint: true, Italic: true, Underline: true, Strikethrough: true, Blink: true, Reverse: true,
		}},
		{"COAL b charcoal", storage.HighlightRule{FG: "black", BG: "black"}},
		{"light brown b yellow", storage.HighlightRule{FG: "brown", BG: "brown"}},
		{"256:196 b #ff0000", storage.HighlightRule{FG: "256:196", BG: "#ff0000"}},
	}

	for _, tt := range tests {
		got := parseColorSpec(tt.spec)
		if !reflect.DeepEqual(got, tt.expected) {
			t.Errorf("parseColorSpec(%q) = %+v, want %+v", tt.spec, got, tt.expected)
		}
	}
}

// docs/engine-commands.md documents comma-separated color specs such as
// `#highlight {bold,underline,256:46} {^Ready$}`; they used to be stored whole
// as an unknown foreground color, so the highlight never showed.
func TestParseColorSpecAcceptsCommaSeparatedTokens(t *testing.T) {
	tests := []struct {
		spec     string
		expected storage.HighlightRule
	}{
		{"bold,256:196", storage.HighlightRule{FG: "256:196", Bold: true}},
		{"bold,underline,256:46", storage.HighlightRule{FG: "256:46", Bold: true, Underline: true}},
		{"bold, red", storage.HighlightRule{FG: "red", Bold: true}},
		{"red,b,blue", storage.HighlightRule{FG: "red", BG: "blue"}},
		// An rgb triple keeps its own commas.
		{"rgb255,128,0 bold", storage.HighlightRule{FG: "rgb255,128,0", Bold: true}},
		{"bold,rgb255,128,0,b,rgb0,0,64", storage.HighlightRule{FG: "rgb255,128,0", BG: "rgb0,0,64", Bold: true}},
	}
	for _, tt := range tests {
		got := parseColorSpec(tt.spec)
		if !reflect.DeepEqual(got, tt.expected) {
			t.Errorf("parseColorSpec(%q) = %+v, want %+v", tt.spec, got, tt.expected)
		}
	}
}

func TestHighlightCommandWithCommaSpecColorsTheLine(t *testing.T) {
	v := New(nil, 1)
	v.ProcessInput("#highlight {bold,256:196} {^ALARM}")
	got := v.ApplyHighlights("ALARM at the gate")
	if !strings.Contains(got, "\x1b[1;38;5;196mALARM\x1b[0m") {
		t.Fatalf("comma color spec did not highlight: %q", got)
	}
}

func TestFormatColorSpec(t *testing.T) {
	tests := []struct {
		h        storage.HighlightRule
		expected string
	}{
		{storage.HighlightRule{FG: "red", Bold: true}, "red bold"},
		{storage.HighlightRule{FG: "256:196", BG: "256:21"}, "red b blue"},
		{storage.HighlightRule{FG: "light red", BG: "light blue"}, "light red b light blue"},
		{storage.HighlightRule{FG: "", BG: ""}, ""},
	}

	for _, tt := range tests {
		got := formatColorSpec(tt.h)
		if got != tt.expected {
			t.Errorf("formatColorSpec(%+v) = %q, want %q", tt.h, got, tt.expected)
		}
	}
}
