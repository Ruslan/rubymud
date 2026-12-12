package mapper

import (
	"encoding/json"
	"strings"
	"testing"
)

// Fixture note: refusal lines are generic server messages and are used verbatim;
// everything else here (room names, listing targets, items) is invented.

func refuses(t *testing.T, p Profile, line string) bool {
	t.Helper()
	return p.IsRefusal(line)
}

func TestRMUDRefusalsCoverTheServersMoveReplies(t *testing.T) {
	p := BuiltinRMUD()
	for _, line := range []string{
		"Увы, Вы не можете идти в этом направлении.",
		"Вы не можете идти в этом направлении.",
		// Every closed-barrier wording seen from the server: the door's builder
		// keyword with the agreeing participle.
		"Дверь закрыта.",
		"Ворота закрыты.",
		"Решетка закрыта.",
		"Дверца закрыта.",
		"Люк закрыт.",
		"Двери закрыты.",
		"Чтобы передвигаться в этом направлении, Вам необходимо иметь лодку.",
		"Чтобы передвигаться в этом направлении, Вам необходимо уметь дышать под водой.",
		"Там не хватает места для двоих.",
		"Вы слишком устали.",
		"Сделать это во сне, что ли?",
		"Вы слишком расслаблены, и Вам сейчас не до этого.",
		"Для этого необходимо встать на ноги.",
		// Knocked down in a fight: the move (and anything else the position
		// forbids) is answered with this instead of the room.
		"Вам следует встать на ноги!",
		"Не получится, Вы сражаетесь за свою жизнь!",
	} {
		if !refuses(t, p, line) {
			t.Errorf("rmud does not treat %q as a movement refusal", line)
		}
	}
}

func TestRMUDRefusalsIgnoreLookAroundListingAndOrdinaryOutput(t *testing.T) {
	p := BuiltinRMUD()
	for _, line := range []string{
		// The look-around listing: door states on INDENTED continuation lines.
		"            дверь закрыта.",
		"            люк закрыт.",
		"            решетка закрыта.",
		"            ворота закрыты.",
		"     На юге: Тихая аллея.",
		// Narration and replies that are not a refused move.
		"Вы открыли дверь.",
		"Дверь уже открыта.",
		"Вы встали на ноги.",
		"Вы уже стоите.",
		"Кожаный мешок (в руках) закрыт.",
		"Привратник Ольвен закрыл дверь.",
		"..[*]-[ ]... За тяжёлой дверью закрыта кладовая.",
		"[ Exits: N S ]",
		"",
		"Скороход сказал: \"Вы не можете идти туда без меня\"",
	} {
		if refuses(t, p, line) {
			t.Errorf("rmud treats %q as a movement refusal", line)
		}
	}
}

func TestDikuENRefusalsAreTheStockFamilyMessages(t *testing.T) {
	p := BuiltinDikuEN()
	for _, line := range []string{
		"Alas, you cannot go that way...",
		"Alas, you cannot go that way.",
		"The door seems to be closed.",
		"The gate is closed.",
		"It seems to be closed.",
		"You are too exhausted.",
		"You need a boat to go there.",
	} {
		if !refuses(t, p, line) {
			t.Errorf("diku-en does not treat %q as a movement refusal", line)
		}
	}
	for _, line := range []string{
		"You open the door.",
		"The door is open.",
		"  The door is closed.",
		"Вы не можете идти в этом направлении.",
		"Дверь закрыта.",
		"",
	} {
		if refuses(t, p, line) {
			t.Errorf("diku-en treats %q as a movement refusal", line)
		}
	}
}

// legacyJSON is a stored spec written before the refusals field existed.
func legacyJSON(t *testing.T) []byte {
	t.Helper()
	spec := RMUDSpec()
	spec.Name = "stored-before-refusals"
	spec.Refusals = nil
	raw, err := MarshalSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"refusals"`) {
		t.Fatalf("a nil Refusals must marshal as an ABSENT field: %s", raw)
	}
	return raw
}

func TestRefusalsAbsentInJSONKeepsTheLegacyRule(t *testing.T) {
	p, err := CompileJSON(string(legacyJSON(t)))
	if err != nil {
		t.Fatal(err)
	}
	// Exactly the pre-field behaviour: case-insensitive substring of three
	// phrases. That includes its known false positive on an indented listing
	// line — compatibility means the same behaviour, not a silent upgrade.
	for line, want := range map[string]bool{
		"Вы не можете идти в этом направлении.": true,
		"Дверь закрыта.":                        true,
		"Ворота закрыты.":                       true,
		"            дверь закрыта.":            true,
		"Люк закрыт.":                           false,
		"Вы слишком устали.":                    false,
		"Вы открыли дверь.":                     false,
	} {
		if got := refuses(t, p, line); got != want {
			t.Errorf("legacy profile IsRefusal(%q) = %v, want %v", line, got, want)
		}
	}
	// The stored form stays absent through a round trip: only an explicit edit
	// turns it into a list.
	out, err := MarshalSpec(p.Spec())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), `"refusals"`) {
		t.Fatalf("round trip invented a refusals field: %s", out)
	}
	// JSON null is read as absent, too.
	var withNull map[string]any
	_ = json.Unmarshal(legacyJSON(t), &withNull)
	withNull["refusals"] = nil
	nullRaw, _ := json.Marshal(withNull)
	pn, err := CompileJSON(string(nullRaw))
	if err != nil {
		t.Fatal(err)
	}
	if !refuses(t, pn, "Дверь закрыта.") {
		t.Error(`"refusals": null should behave like an absent field`)
	}
}

func TestRefusalsEmptyListInJSONMeansNone(t *testing.T) {
	var spec map[string]any
	_ = json.Unmarshal(legacyJSON(t), &spec)
	spec["refusals"] = []string{}
	raw, _ := json.Marshal(spec)
	p, err := CompileJSON(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"Вы не можете идти в этом направлении.", "Дверь закрыта."} {
		if refuses(t, p, line) {
			t.Errorf("an explicit empty list must refuse nothing, but %q matched", line)
		}
	}
	out, err := MarshalSpec(p.Spec())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"refusals":[]`) {
		t.Fatalf("an explicit empty list must survive the round trip as []: %s", out)
	}
}

func TestRefusalsExplicitListInJSONIsUsedAsIs(t *testing.T) {
	var spec map[string]any
	_ = json.Unmarshal(legacyJSON(t), &spec)
	spec["refusals"] = []string{`^Проход завален\.$`}
	raw, _ := json.Marshal(spec)
	p, err := CompileJSON(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if !refuses(t, p, "Проход завален.") {
		t.Error("the explicit pattern did not match")
	}
	if refuses(t, p, "Дверь закрыта.") {
		t.Error("an explicit list must replace the legacy phrases, not add to them")
	}
	got := p.Spec().Refusals
	if got == nil || len(*got) != 1 || (*got)[0] != `^Проход завален\.$` {
		t.Fatalf("Spec().Refusals = %v", got)
	}
}

func TestRefusalPatternsAreValidated(t *testing.T) {
	cases := []struct {
		name     string
		patterns []string
		want     string
	}{
		{"empty", []string{""}, "must not be empty"},
		{"blank", []string{"   "}, "must not be empty"},
		{"edge space", []string{"^Проход завален "}, "leading or trailing whitespace"},
		{"multiline", []string{"^a\nb"}, "exactly one line"},
		{"bad regex", []string{"^(Проход"}, "refusal pattern"},
		{"matches blank line", []string{"^.*$"}, "matches an empty line"},
		{"duplicate", []string{"^a", "^a"}, "duplicate refusal pattern"},
		{"too many", func() []string {
			out := make([]string, maxRefusalPatterns+1)
			for i := range out {
				out[i] = "^x" + strings.Repeat("y", i)
			}
			return out
		}(), "at most"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := RMUDSpec()
			spec.Refusals = refusalList(tc.patterns...)
			_, err := Compile(spec)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Compile error = %v, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestRefusalsSpecIsDeepCopied(t *testing.T) {
	s := BuiltinRMUD().Spec()
	(*s.Refusals)[0] = "corrupted"
	if got := (*BuiltinRMUD().Spec().Refusals)[0]; got != RMUDRefusalPatterns[0] {
		t.Fatalf("mutating a Spec() copy rewrote the builtin: %q", got)
	}
	p := BuiltinRMUD()
	if !refuses(t, p, "Люк закрыт.") {
		t.Fatal("the builtin's compiled rule changed")
	}
}

func TestZeroProfileAndNonMatchingDetectorRefuseNothing(t *testing.T) {
	var zero Profile
	if zero.IsRefusal("Дверь закрыта.") {
		t.Error("the zero Profile must refuse nothing")
	}
	if DetectorRefuses(nil, "Дверь закрыта.") {
		t.Error("a nil detector must refuse nothing")
	}
	det := NewSpecDetector(BuiltinRMUD(), RMUDDetectorInfo())
	if !DetectorRefuses(det, "Люк закрыт.") {
		t.Error("a declarative detector must answer from its profile")
	}
}

// The refusal check runs on every incoming line, so it must not allocate.
func TestRefusalCheckDoesNotAllocate(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector's instrumentation allocates")
	}
	det := NewSpecDetector(BuiltinRMUD(), RMUDDetectorInfo())
	line := "Скороход Ольвен дремлет тут, привалившись к посоху."
	if n := testing.AllocsPerRun(200, func() { DetectorRefuses(det, line) }); n != 0 {
		t.Fatalf("refusal check allocates %.1f times per line", n)
	}
}

func BenchmarkRefusalOrdinaryLine(b *testing.B) {
	det := NewSpecDetector(BuiltinRMUD(), RMUDDetectorInfo())
	line := "Скороход Ольвен дремлет тут, привалившись к посоху."
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		DetectorRefuses(det, line)
	}
}

// BenchmarkRefusalOrdinaryLineLegacyRule measures a stored profile without the
// field (the original substring rule) on the same line.
func BenchmarkRefusalOrdinaryLineLegacyRule(b *testing.B) {
	spec := RMUDSpec()
	spec.Refusals = nil
	det := NewSpecDetector(MustCompile(spec), RMUDDetectorInfo())
	line := "Скороход Ольвен дремлет тут, привалившись к посоху."
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		DetectorRefuses(det, line)
	}
}

// TestLegacyRefusalRegexEquivalents pins the explicit list the settings form
// pre-fills when a user converts a legacy profile (LEGACY_REFUSAL_PATTERNS in
// ui/src/settings/mapperProfileForm.ts): converting must not change what is
// matched.
func TestLegacyRefusalRegexEquivalents(t *testing.T) {
	legacySpec := RMUDSpec()
	legacySpec.Refusals = nil
	legacy := MustCompile(legacySpec)
	explicitSpec := RMUDSpec()
	explicitSpec.Refusals = refusalList(`(?i)не можете идти`, `(?i)дверь закрыта`, `(?i)ворота закрыты`)
	explicit := MustCompile(explicitSpec)
	if len(legacyRefusalPhrases) != 3 {
		t.Fatalf("the legacy phrase set changed; update LEGACY_REFUSAL_PATTERNS and this test")
	}
	for _, line := range []string{
		"Увы, Вы не можете идти в этом направлении.",
		"ВЫ НЕ МОЖЕТЕ ИДТИ",
		"Дверь закрыта.",
		"            дверь закрыта.",
		"Ворота закрыты.",
		"ВОРОТА ЗАКРЫТЫ",
		"Люк закрыт.",
		"Вы открыли дверь.",
		"",
	} {
		if a, b := legacy.IsRefusal(line), explicit.IsRefusal(line); a != b {
			t.Errorf("%q: legacy=%v explicit=%v", line, a, b)
		}
	}
}

// A "\n\r" server (Merc/ROM) leaves the CR at the start of the next line; `^`
// patterns must still see column 0 there, while spaces stay significant.
func TestRefusalIgnoresALeadingCarriageReturn(t *testing.T) {
	diku := BuiltinDikuEN()
	for _, line := range []string{"\rThe door is closed.", "\r\rAlas, you cannot go that way."} {
		if !refuses(t, diku, line) {
			t.Errorf("diku-en missed %q", line)
		}
	}
	rmud := BuiltinRMUD()
	if !refuses(t, rmud, "\rЛюк закрыт.") {
		t.Error(`rmud missed "\rЛюк закрыт."`)
	}
	if refuses(t, rmud, "\r            дверь закрыта.") {
		t.Error("an indented look-around line must stay out after the CR is dropped")
	}
	if n := testing.AllocsPerRun(100, func() { rmud.IsRefusal("\rЛюк закрыт.") }); n != 0 {
		t.Fatalf("dropping the CR allocates %.1f times", n)
	}
}

func TestRefusalPatternsMatchingOrdinaryLinesAreRejected(t *testing.T) {
	for _, pattern := range []string{`.`, `\w`, `x`, `^\s`, `\s\S`, `\.$`, `^[A-Z]`, `^[А-Я]`, `^\S+\s`, `(?i)river`} {
		spec := RMUDSpec()
		spec.Refusals = refusalList(pattern)
		if _, err := Compile(spec); err == nil || !strings.Contains(err.Error(), "matches the ordinary line") {
			t.Errorf("pattern %q: Compile error = %v, want an ordinary-line rejection", pattern, err)
		}
	}
	// The shipped and legacy-equivalent lists pass the same gate.
	for _, list := range [][]string{RMUDRefusalPatterns, (*DikuENSpec().Refusals), {`(?i)не можете идти`, `(?i)дверь закрыта`, `(?i)ворота закрыты`}} {
		spec := RMUDSpec()
		spec.Refusals = refusalList(list...)
		if _, err := Compile(spec); err != nil {
			t.Errorf("a shipped list is rejected: %v", err)
		}
	}
}
