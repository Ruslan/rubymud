package mapimport

import (
	"archive/zip"
	"encoding/binary"
	"hash/crc32"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/unicode/norm"
)

// zipExtraUnicodePath is the Info-ZIP Unicode Path extra field. Its payload is
// a version byte (1), the CRC-32 of the header's name field, and the UTF-8 name.
const zipExtraUnicodePath = 0x7075

// decodeZipEntryNames returns every entry's name as NFC UTF-8, in zr.File order.
//
// A ZIP name without the UTF-8 flag is in whatever code page the zipper used.
// For Russian names that is CP866 (the OEM code page, used by Windows Explorer
// and most DOS-era zippers) or CP1251 (the ANSI code page, used by some Windows
// tools). Names are resolved in this order:
//  1. an Info-ZIP Unicode Path extra field whose CRC matches the name field;
//  2. a name that is already valid UTF-8, including every ASCII name, as is;
//  3. the remaining legacy names in one code page chosen for the whole archive
//     by decodeLegacyZipNames.
func decodeZipEntryNames(files []*zip.File) []string {
	names := make([]string, len(files))
	var legacy []int
	for i, f := range files {
		if name, ok := unicodePathName(f); ok {
			names[i] = name
			continue
		}
		if f.NonUTF8 && !utf8.ValidString(f.Name) {
			legacy = append(legacy, i)
			continue
		}
		names[i] = f.Name
	}
	if len(legacy) > 0 {
		raw := make([]string, len(legacy))
		for j, i := range legacy {
			raw[j] = files[i].Name
		}
		for j, name := range decodeLegacyZipNames(raw) {
			names[legacy[j]] = name
		}
	}
	for i := range names {
		names[i] = norm.NFC.String(names[i])
	}
	return names
}

// unicodePathName returns the UTF-8 name of an Info-ZIP Unicode Path extra
// field. The field only counts when its CRC matches the bytes of the name field:
// a mismatch means a tool renamed the entry without updating the field.
func unicodePathName(f *zip.File) (string, bool) {
	extra := f.Extra
	for len(extra) >= 4 {
		tag := binary.LittleEndian.Uint16(extra[0:2])
		size := int(binary.LittleEndian.Uint16(extra[2:4]))
		extra = extra[4:]
		if size > len(extra) {
			return "", false
		}
		field := extra[:size]
		extra = extra[size:]
		if tag != zipExtraUnicodePath || len(field) < 5 || field[0] != 1 {
			continue
		}
		if binary.LittleEndian.Uint32(field[1:5]) != crc32.ChecksumIEEE([]byte(f.Name)) {
			continue
		}
		name := string(field[5:])
		if name != "" && utf8.ValidString(name) {
			return name, true
		}
	}
	return "", false
}

// decodeLegacyZipNames decodes raw non-UTF-8 names with one code page for the
// whole archive: CP866 when its decodings of all names together look more like
// Russian text than the CP1251 ones, otherwise CP1251, the importer's historical
// choice.
//
// The decision is per archive because one zipper writes every name in the same
// code page, and pooling the evidence settles names that read as plausible
// lowercase text in both code pages (a CP866 name made only of the letters р–я
// reads as Russian letters а–п in CP1251). It also keeps an archive's names
// consistent with each other: half of the zones in one code page and half in
// the other would silently break the seams between them.
func decodeLegacyZipNames(raw []string) []string {
	var score866, score1251 int
	decoded866 := make([]string, len(raw))
	decoded1251 := make([]string, len(raw))
	for i, name := range raw {
		decoded866[i] = decodeCharmap(charmap.CodePage866, name)
		decoded1251[i] = decodeCharmap(charmap.Windows1251, name)
		score866 += legacyNameScore(decoded866[i])
		score1251 += legacyNameScore(decoded1251[i])
	}
	if score866 > score1251 {
		return decoded866
	}
	return decoded1251
}

func decodeCharmap(cm *charmap.Charmap, s string) string {
	out, err := cm.NewDecoder().String(s)
	if err != nil {
		return s
	}
	return out
}

// legacyNameScore rates how much a decoded name looks like Russian text. Only
// non-ASCII runes count: ASCII bytes decode the same in both code pages.
//
// A Russian letter scores +2. Another Cyrillic letter (Ukrainian, Belarusian,
// Serbian) scores 0: real names may contain them, but CP866 text read as CP1251
// is full of them (Ѓ Ў Ј Ґ Є Ї). Anything else scores -3: box drawing and
// block characters (CP1251 capitals read as CP866), « ® ¤ § ¦ ©, NBSP and
// typographic punctuation (CP866 letters read as CP1251), and U+FFFD. An upper
// case Cyrillic letter right after a lower case one costs another -3, the mixed
// case garbage of a wrong code page ("вҐбв" for CP866 "тест").
//
// № is neutral: it is a real symbol in both code pages, and in the other one
// it reads as a letter (CP866 0xFC is ь in CP1251) that would skew the score.
func legacyNameScore(s string) int {
	score := 0
	prevLower := false
	for _, r := range s {
		lower := false
		switch {
		case r < utf8.RuneSelf || r == '№':
		case isRussianLetter(r):
			score += 2
			if prevLower && unicode.IsUpper(r) {
				score -= 3
			}
			lower = unicode.IsLower(r)
		case unicode.Is(unicode.Cyrillic, r) && unicode.IsLetter(r):
			if prevLower && unicode.IsUpper(r) {
				score -= 3
			}
			lower = unicode.IsLower(r)
		default:
			score -= 3
		}
		prevLower = lower
	}
	return score
}

func isRussianLetter(r rune) bool {
	return (r >= 'А' && r <= 'я') || r == 'Ё' || r == 'ё'
}
