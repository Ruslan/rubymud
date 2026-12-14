package mapimport

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// rawZipEntry is one archive member written the way a legacy zipper does:
// name holds the exact bytes of the header's name field.
type rawZipEntry struct {
	name    string
	body    []byte
	nonUTF8 bool
	extra   []byte
}

func buildZipRaw(t *testing.T, entries []rawZipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: entry.name, Method: zip.Deflate, NonUTF8: entry.nonUTF8, Extra: entry.extra})
		if err != nil {
			t.Fatalf("zip create %q: %v", entry.name, err)
		}
		if _, err := w.Write(entry.body); err != nil {
			t.Fatalf("zip write %q: %v", entry.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

// cp866Name encodes name in the DOS/OEM Russian code page, which Windows
// Explorer and many old zippers use for non-UTF-8 entry names.
func cp866Name(t *testing.T, name string) string {
	t.Helper()
	raw, err := charmap.CodePage866.NewEncoder().String(name)
	if err != nil {
		t.Fatalf("encode CP866 filename %q: %v", name, err)
	}
	return raw
}

func cp1251Name(t *testing.T, name string) string {
	t.Helper()
	raw, err := charmap.Windows1251.NewEncoder().String(name)
	if err != nil {
		t.Fatalf("encode CP1251 filename %q: %v", name, err)
	}
	return raw
}

// unicodePathExtraField builds an Info-ZIP Unicode Path extra field (0x7075)
// whose CRC covers rawName, the bytes in the header's name field.
func unicodePathExtraField(rawName, unicodeName string) []byte {
	field := make([]byte, 0, 9+len(unicodeName))
	field = binary.LittleEndian.AppendUint16(field, 0x7075)
	field = binary.LittleEndian.AppendUint16(field, uint16(5+len(unicodeName)))
	field = append(field, 1)
	field = binary.LittleEndian.AppendUint32(field, crc32.ChecksumIEEE([]byte(rawName)))
	return append(field, unicodeName...)
}

func seamRoom(tag int8, hint, seam string) []byte {
	b := newTPF0("TMudRoom2")
	b.int8("Tag", tag)
	b.shortStrProp("Hint", hint)
	b.set("AutoMaps.Strings", []string{seam})
	return b.bytes()
}

func TestParseZipDecodesCP866EntryNames(t *testing.T) {
	data := buildZipRaw(t, []rawZipEntry{
		{name: cp866Name(t, "Тихая Заводь.mm2"), body: seamRoom(1, "у воды", "Сырой Овраг 2|на север|5"), nonUTF8: true},
		{name: cp866Name(t, "карты/Сырой Овраг 2.mm2"), body: synthRoom(5, "овраг"), nonUTF8: true},
	})
	pa, err := ParseZip(data, "cp866.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if got, want := pa.Summary.Zones, []string{"Сырой Овраг 2", "Тихая Заводь"}; !strSliceEq(got, want) {
		t.Fatalf("zones = %q, want %q", got, want)
	}
	if pa.Summary.SeamCount != 1 || len(pa.Summary.Unresolved) != 0 {
		t.Fatalf("seams = %d unresolved = %q, want the CP1251 seam to reach the CP866-named zone", pa.Summary.SeamCount, pa.Summary.Unresolved)
	}
}

// A name built only from the letters р–я is valid text in both code pages
// ("уют" in CP866 reads "гов" in CP1251). The archive's other names decide.
func TestParseZipDecidesCodePageOncePerArchive(t *testing.T) {
	data := buildZipRaw(t, []rawZipEntry{
		{name: cp866Name(t, "уют.mm2"), body: synthRoom(1, "a"), nonUTF8: true},
		{name: cp866Name(t, "Тихая Заводь.mm2"), body: synthRoom(1, "b"), nonUTF8: true},
	})
	pa, err := ParseZip(data, "cp866-pooled.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if got, want := pa.Summary.Zones, []string{"Тихая Заводь", "уют"}; !strSliceEq(got, want) {
		t.Fatalf("zones = %q, want %q", got, want)
	}
}

func TestParseZipStillDecodesCP1251EntryNames(t *testing.T) {
	data := buildZipRaw(t, []rawZipEntry{
		{name: cp1251Name(t, "Северный Тракт.mm2"), body: synthRoom(1, "a"), nonUTF8: true},
		{name: cp1251Name(t, "Цель.mm2"), body: synthRoom(1, "b"), nonUTF8: true},
		{name: cp1251Name(t, "сырой овраг.mm2"), body: synthRoom(1, "c"), nonUTF8: true},
		{name: cp1251Name(t, "Старая Мельница №3.mm2"), body: synthRoom(1, "d"), nonUTF8: true},
	})
	pa, err := ParseZip(data, "cp1251-many.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if got, want := pa.Summary.Zones, []string{"Северный Тракт", "Старая Мельница №3", "Цель", "сырой овраг"}; !strSliceEq(got, want) {
		t.Fatalf("zones = %q, want %q", got, want)
	}
}

func TestLegacyNameCodePageForSingleNames(t *testing.T) {
	for _, name := range []string{"Тихая Заводь", "Сырой Овраг 2", "Лес", "ёлки-палки", "Замок (старый)", "Мельница №3"} {
		if got := decodeLegacyZipNames([]string{cp866Name(t, name)}); got[0] != name {
			t.Errorf("CP866 %q decoded as %q", name, got[0])
		}
		if got := decodeLegacyZipNames([]string{cp1251Name(t, name)}); got[0] != name {
			t.Errorf("CP1251 %q decoded as %q", name, got[0])
		}
	}
}

// Names whose two readings score the same: every byte is a Russian letter in
// both code pages. CP1251 keeps the tie, the importer's historical choice.
func TestLegacyNameTieKeepsCP1251(t *testing.T) {
	for _, name := range []string{"сад", "лес", "сырой овраг"} {
		if got := decodeLegacyZipNames([]string{cp1251Name(t, name)}); got[0] != name {
			t.Errorf("CP1251 %q decoded as %q", name, got[0])
		}
	}
}

// CP866 "тир" reads "вЁа" in CP1251: Russian letters only, so without the
// mixed-case penalty the two readings tie and CP1251 would win.
func TestLegacyNameMixedCasePenaltyDecides(t *testing.T) {
	if got := decodeLegacyZipNames([]string{cp866Name(t, "тир")}); got[0] != "тир" {
		t.Fatalf("CP866 тир decoded as %q", got[0])
	}
}

// № is a symbol in both code pages, but CP866 № is the byte of CP1251 ь.
// Scoring № as foreign would hand "тир №1" to CP1251 ("вЁа ь1").
func TestLegacyNameNumeroSignIsNeutral(t *testing.T) {
	for _, name := range []string{"тир №1", "№1 тир"} {
		if got := decodeLegacyZipNames([]string{cp866Name(t, name)}); got[0] != name {
			t.Errorf("CP866 %q decoded as %q", name, got[0])
		}
	}
	if got := decodeLegacyZipNames([]string{cp1251Name(t, "сад №2")}); got[0] != "сад №2" {
		t.Errorf("CP1251 сад №2 decoded as %q", got[0])
	}
}

// CP866 lowercase р–я followed by а–п forms valid three-byte UTF-8, so a CP866
// name can pass for UTF-8 ("сад" reads "ᠤ"). Without the UTF-8 flag such a
// name is still scored against the legacy code pages.
func TestParseZipDecodesCP866NamesThatAreValidUTF8(t *testing.T) {
	for _, name := range []string{"сад", "сон 2"} {
		if raw := cp866Name(t, name); !utf8.ValidString(raw) {
			t.Fatalf("CP866 %q is not valid UTF-8; the test needs one that is", name)
		}
	}
	data := buildZipRaw(t, []rawZipEntry{
		{name: cp866Name(t, "сад.mm2"), body: synthRoom(1, "a"), nonUTF8: true},
		{name: cp866Name(t, "maps/сон 2.mm2"), body: synthRoom(1, "b"), nonUTF8: true},
	})
	pa, err := ParseZip(data, "cp866-valid-utf8.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if got, want := pa.Summary.Zones, []string{"сад", "сон 2"}; !strSliceEq(got, want) {
		t.Fatalf("zones = %q, want %q", got, want)
	}
}

// A macOS zip stores UTF-8 names without the UTF-8 flag. They stay UTF-8:
// CP866 reads their Cyrillic lead bytes as box drawing, CP1251 as Р/С plus
// symbols. Accented Latin names stay UTF-8 too.
func TestParseZipKeepsUnflaggedUTF8Names(t *testing.T) {
	names := []string{"Тихая Заводь", "сад", "лес", "Сырой Овраг 2", "café", "Ёлка", "тир №1"}
	var entries []rawZipEntry
	for _, name := range names {
		entries = append(entries, rawZipEntry{name: name + ".mm2", body: synthRoom(1, "room"), nonUTF8: true})
	}
	pa, err := ParseZip(buildZipRaw(t, entries), "macos.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	got := map[string]bool{}
	for _, zone := range pa.Summary.Zones {
		got[zone] = true
	}
	for _, name := range names {
		if !got[name] {
			t.Errorf("zone %q missing from %q", name, pa.Summary.Zones)
		}
	}
	for _, name := range names {
		if got := decodeLegacyZipNames([]string{name}); got[0] != name {
			t.Errorf("unflagged UTF-8 %q decoded as %q", name, got[0])
		}
	}
}

func TestParseZipPrefersUnicodePathExtraField(t *testing.T) {
	raw := cp866Name(t, "Тихая Заводь.mm2")
	data := buildZipRaw(t, []rawZipEntry{
		// The extra field names the file differently from its legacy bytes; the
		// field is authoritative when its CRC matches the legacy name.
		{name: raw, body: synthRoom(1, "a"), nonUTF8: true, extra: unicodePathExtraField(raw, "Шуврина Тропа.mm2")},
	})
	pa, err := ParseZip(data, "unicode-path.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if got, want := pa.Summary.Zones, []string{"Шуврина Тропа"}; !strSliceEq(got, want) {
		t.Fatalf("zones = %q, want %q", got, want)
	}
}

func TestParseZipIgnoresUnicodePathExtraFieldWithStaleCRC(t *testing.T) {
	raw := cp866Name(t, "Тихая Заводь.mm2")
	// A tool renamed the entry without updating the extra field: the CRC was
	// computed over another name, so the field must be ignored.
	stale := unicodePathExtraField(cp866Name(t, "Старое Имя.mm2"), "Старое Имя.mm2")
	data := buildZipRaw(t, []rawZipEntry{
		{name: raw, body: synthRoom(1, "a"), nonUTF8: true, extra: stale},
	})
	pa, err := ParseZip(data, "stale-unicode-path.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if got, want := pa.Summary.Zones, []string{"Тихая Заводь"}; !strSliceEq(got, want) {
		t.Fatalf("zones = %q, want %q", got, want)
	}
}

// The Info-ZIP spec defines only version 1 of the Unicode Path field; a field
// of another version is not understood and must be ignored.
func TestParseZipIgnoresUnicodePathExtraFieldOfUnknownVersion(t *testing.T) {
	raw := cp866Name(t, "Тихая Заводь.mm2")
	field := unicodePathExtraField(raw, "Шуврина Тропа.mm2")
	field[4] = 2 // version byte, after the 4-byte field header
	data := buildZipRaw(t, []rawZipEntry{
		{name: raw, body: synthRoom(1, "a"), nonUTF8: true, extra: field},
	})
	pa, err := ParseZip(data, "unicode-path-v2.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if got, want := pa.Summary.Zones, []string{"Тихая Заводь"}; !strSliceEq(got, want) {
		t.Fatalf("zones = %q, want %q", got, want)
	}
}

func TestParseZipKeepsASCIINamesAmongLegacyNames(t *testing.T) {
	data := buildZipRaw(t, []rawZipEntry{
		{name: "Plain Zone.mm2", body: synthRoom(1, "a"), nonUTF8: true},
		{name: cp866Name(t, "Тихая Заводь.mm2"), body: synthRoom(1, "b"), nonUTF8: true},
		{name: "maps/zone-2.mm2", body: synthRoom(1, "c")},
	})
	pa, err := ParseZip(data, "ascii.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if got, want := pa.Summary.Zones, []string{"Plain Zone", "zone-2", "Тихая Заводь"}; !strSliceEq(got, want) {
		t.Fatalf("zones = %q, want %q", got, want)
	}
}

func TestParseZipSkipsEmptyZoneWithWarning(t *testing.T) {
	data := buildZipRaw(t, []rawZipEntry{
		{name: "Пустошь.mm2", body: []byte("no rooms here")},
		{name: "Тихая Заводь.mm2", body: synthRoom(1, "a")},
		{name: "Сырой Овраг.mm2", body: synthRoom(2, "b")},
	})
	pa, err := ParseZip(data, "empty-one.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if got, want := pa.Summary.Zones, []string{"Сырой Овраг", "Тихая Заводь"}; !strSliceEq(got, want) {
		t.Fatalf("zones = %q, want %q", got, want)
	}
	if pa.Summary.ZoneCount != 2 || pa.Summary.RoomCount != 2 || len(pa.Rooms) != 2 {
		t.Fatalf("summary = %+v, want two zones with two rooms", pa.Summary)
	}
	if len(pa.Summary.Conflicts) != 0 {
		t.Fatalf("conflicts = %+v, want none", pa.Summary.Conflicts)
	}
	if len(pa.Summary.Warnings) != 1 {
		t.Fatalf("warnings = %+v, want one empty-zone warning", pa.Summary.Warnings)
	}
	w := pa.Summary.Warnings[0]
	if w.Kind != "empty_zone" || w.Zone != "Пустошь" || !strings.HasPrefix(w.Source, "Пустошь.mm2 [entry 1 ") || w.OtherSource != "" {
		t.Fatalf("warning = %+v, want empty_zone for Пустошь.mm2", w)
	}
}

func TestParseZipCollapsesIdenticalDuplicateZones(t *testing.T) {
	body := append(synthRoomAt(1, 0, 0, "a"), synthRoomAt(2, 1, 0, "b")...)
	data := buildZipRaw(t, []rawZipEntry{
		{name: "Тихая Заводь.mm2", body: body},
		{name: "Тихая Заводь .mm2", body: body},
	})
	pa, err := ParseZip(data, "identical.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if got, want := pa.Summary.Zones, []string{"Тихая Заводь"}; !strSliceEq(got, want) {
		t.Fatalf("zones = %q, want %q", got, want)
	}
	if pa.Summary.RoomCount != 2 || len(pa.Rooms) != 2 {
		t.Fatalf("rooms = %d, want the copy imported once", pa.Summary.RoomCount)
	}
	if len(pa.Summary.Warnings) != 1 {
		t.Fatalf("warnings = %+v, want one identical-copy note", pa.Summary.Warnings)
	}
	w := pa.Summary.Warnings[0]
	if w.Kind != "identical_zone" || w.Zone != "Тихая Заводь" ||
		!strings.HasPrefix(w.Source, "Тихая Заводь.mm2 [") || !strings.HasPrefix(w.OtherSource, "Тихая Заводь .mm2 [") {
		t.Fatalf("warning = %+v, want identical_zone keeping the canonical name", w)
	}
}

func TestParseZipKeepsCanonicalNameOfDifferingDuplicateZones(t *testing.T) {
	data := buildZipRaw(t, []rawZipEntry{
		// "Тихая Заводь .mm2" sorts before "Тихая Заводь.mm2" (space < dot), so
		// the canonical name wins over the earlier position.
		{name: "Тихая Заводь .mm2", body: synthRoom(7, "лишняя")},
		{name: "Тихая Заводь.mm2", body: append(synthRoomAt(7, 0, 0, "главная"), synthRoomAt(8, 1, 0, "вторая")...)},
		{name: "Сырой Овраг.mm2", body: seamRoom(1, "овраг", "Тихая Заводь|на восток|8")},
	})
	pa, err := ParseZip(data, "differing.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if got, want := pa.Summary.Zones, []string{"Сырой Овраг", "Тихая Заводь"}; !strSliceEq(got, want) {
		t.Fatalf("zones = %q, want %q", got, want)
	}
	if pa.Summary.RoomCount != 3 {
		t.Fatalf("rooms = %d, want 1 + 2 from the canonical file", pa.Summary.RoomCount)
	}
	for _, room := range pa.Rooms {
		if room.Hint == "лишняя" {
			t.Fatalf("room %+v came from the skipped file", room)
		}
	}
	if pa.Summary.SeamCount != 1 || len(pa.Summary.Unresolved) != 0 {
		t.Fatalf("seams = %d unresolved = %q, want the seam to resolve in the kept file", pa.Summary.SeamCount, pa.Summary.Unresolved)
	}
	if len(pa.Summary.Warnings) != 1 {
		t.Fatalf("warnings = %+v, want one duplicate warning", pa.Summary.Warnings)
	}
	w := pa.Summary.Warnings[0]
	if w.Kind != "duplicate_zone" || w.Zone != "Тихая Заводь" ||
		!strings.HasPrefix(w.Source, "Тихая Заводь.mm2 [") || !strings.HasPrefix(w.OtherSource, "Тихая Заводь .mm2 [") {
		t.Fatalf("warning = %+v, want kept Тихая Заводь.mm2 and skipped Тихая Заводь .mm2", w)
	}
	if w.Rooms != 2 || w.OtherRooms != 1 {
		t.Fatalf("warning rooms = %d/%d, want 2 kept and 1 skipped", w.Rooms, w.OtherRooms)
	}
}

// When canonicality does not decide, differing copies of a zone refuse the
// archive: picking one by path order could silently import the wrong copy.
func TestParseZipRefusesUndecidableDifferingDuplicateZones(t *testing.T) {
	cases := map[string][]rawZipEntry{
		"both canonical": {
			{name: "Болото.mm2", body: synthRoom(1, "новое")},
			{name: "old/Болото.mm2", body: synthRoom(1, "старое")},
		},
		"none canonical": {
			{name: "Болото .mm2", body: synthRoom(1, "новое")},
			{name: " Болото.mm2", body: synthRoom(1, "старое")},
		},
		"whitespace variant in another folder": {
			{name: "Болото.mm2", body: synthRoom(1, "новое")},
			{name: "old/Болото .mm2", body: synthRoom(1, "старое")},
		},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseZip(buildZipRaw(t, entries), "undecidable.zip")
			if err == nil {
				t.Fatal("ParseZip picked one of two differing copies")
			}
			validation := importValidation(t, err)
			if len(validation.Summary.Conflicts) != 1 {
				t.Fatalf("conflicts = %+v, want one duplicate_zone", validation.Summary.Conflicts)
			}
			c := validation.Summary.Conflicts[0]
			if c.Kind != "duplicate_zone" || c.Zone != "Болото" || c.Source == "" || c.OtherSource == "" || c.Source == c.OtherSource {
				t.Fatalf("conflict = %+v", c)
			}
		})
	}
}

// Identical copies collapse wherever they are: there is nothing to choose.
func TestParseZipCollapsesIdenticalCopiesInOtherFolders(t *testing.T) {
	body := synthRoom(1, "одна")
	data := buildZipRaw(t, []rawZipEntry{
		{name: "Болото.mm2", body: body},
		{name: "old/Болото.mm2", body: body},
	})
	pa, err := ParseZip(data, "identical-folders.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if len(pa.Rooms) != 1 || len(pa.Summary.Warnings) != 1 || pa.Summary.Warnings[0].Kind != "identical_zone" {
		t.Fatalf("rooms = %d warnings = %+v, want one room and an identical_zone note", len(pa.Rooms), pa.Summary.Warnings)
	}
}

// An empty copy never displaces a copy with rooms.
func TestParseZipPrefersDuplicateWithRoomsOverEmptyCanonicalCopy(t *testing.T) {
	data := buildZipRaw(t, []rawZipEntry{
		{name: "Тихая Заводь.mm2", body: []byte("empty")},
		{name: "Тихая Заводь .mm2", body: synthRoom(1, "единственная")},
	})
	pa, err := ParseZip(data, "empty-canonical.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if len(pa.Rooms) != 1 || pa.Rooms[0].Zone != "Тихая Заводь" {
		t.Fatalf("rooms = %+v, want the room of the non-empty copy", pa.Rooms)
	}
	if len(pa.Summary.Warnings) != 1 || pa.Summary.Warnings[0].Kind != "empty_zone" {
		t.Fatalf("warnings = %+v, want one empty_zone warning", pa.Summary.Warnings)
	}
}

func TestParseZipBoundsWarningList(t *testing.T) {
	entries := []rawZipEntry{{name: "full.mm2", body: synthRoom(1, "a")}}
	for i := 0; i < maxImportWarnings+5; i++ {
		entries = append(entries, rawZipEntry{name: "empty" + strings.Repeat("x", i) + ".mm2", body: []byte("none")})
	}
	pa, err := ParseZip(buildZipRaw(t, entries), "many-empty.zip")
	if err != nil {
		t.Fatalf("ParseZip: %v", err)
	}
	if len(pa.Summary.Warnings) != maxImportWarnings || !pa.Summary.WarningsTruncated {
		t.Fatalf("warnings = %d truncated = %v, want cap %d and truncated", len(pa.Summary.Warnings), pa.Summary.WarningsTruncated, maxImportWarnings)
	}
}
