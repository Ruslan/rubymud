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
//  2. an ASCII name, or a name with the UTF-8 flag, as is;
//  3. every other name, even one that happens to be valid UTF-8, in one
//     encoding chosen for the whole archive by decodeLegacyZipNames.
//
// archive/zip reports NonUTF8 for a name that is not valid UTF-8 and for a
// non-ASCII name without the UTF-8 flag; it clears it for ASCII names.
func decodeZipEntryNames(files []*zip.File) []string {
	names := make([]string, len(files))
	var legacy []int
	for i, f := range files {
		if name, ok := unicodePathName(f); ok {
			names[i] = name
			continue
		}
		if f.NonUTF8 && !isASCII(f.Name) {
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

// decodeLegacyZipNames decodes the non-ASCII names that lack the UTF-8 flag
// with one encoding for the whole archive, picked by legacyNameScore summed
// over all the names:
//   - CP866 when its readings look more like Russian text than the CP1251 ones,
//     otherwise CP1251, the importer's historical choice (a tie keeps CP1251);
//   - but when every name is also valid UTF-8, UTF-8 itself, unless that legacy
//     reading scores strictly higher. macOS zips store UTF-8 without the flag,
//     and their Cyrillic reads as box drawing in CP866 and as Р/С plus symbols
//     in CP1251, so they stay UTF-8. A CP866 name can be valid UTF-8 by chance
//     (lower case р–я followed by а–п: "сад" is "ᠤ"), and then CP866 wins.
//
// The decision is per archive because one zipper writes every name in the same
// encoding, and pooling the evidence settles names that read as plausible text
// in two encodings (a CP866 name made only of the letters р–я reads as Russian
// letters а–п in CP1251). It also keeps an archive's names consistent with each
// other: half of the zones in one encoding and half in another would silently
// break the seams between them.
//
// Known limit: unflagged UTF-8 names in a script whose bytes read as Russian
// letters in CP866 (CJK ideographs often do) are taken for CP866. Such names
// are not expected in Russian MUD map archives.
func decodeLegacyZipNames(raw []string) []string {
	var score866, score1251, scoreUTF8 int
	allUTF8 := true
	decoded866 := make([]string, len(raw))
	decoded1251 := make([]string, len(raw))
	for i, name := range raw {
		decoded866[i] = decodeCharmap(charmap.CodePage866, name)
		decoded1251[i] = decodeCharmap(charmap.Windows1251, name)
		score866 += legacyNameScore(decoded866[i])
		score1251 += legacyNameScore(decoded1251[i])
		if allUTF8 && utf8.ValidString(name) {
			scoreUTF8 += legacyNameScore(norm.NFC.String(name))
		} else {
			allUTF8 = false
		}
	}
	legacy, scoreLegacy := decoded1251, score1251
	if score866 > score1251 {
		legacy, scoreLegacy = decoded866, score866
	}
	if allUTF8 && scoreUTF8 >= scoreLegacy {
		return raw
	}
	return legacy
}

func decodeCharmap(cm *charmap.Charmap, s string) string {
	out, err := cm.NewDecoder().String(s)
	if err != nil {
		return s
	}
	return out
}

// legacyNameScore rates how much a decoded name looks like Russian text. Only
// non-ASCII runes count: ASCII bytes read the same in every candidate encoding.
//
// A Russian letter scores +2. Another Cyrillic letter (Ukrainian, Belarusian,
// Serbian) scores 0: real names may contain them, but CP866 text read as CP1251
// is full of them (Ѓ Ў Ј Ґ Є Ї). A letter of another script scores 0 as well.
// Anything else scores -3: box drawing and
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
		case unicode.IsLetter(r):
			// A letter of another script (é, ᠤ): only the UTF-8 reading
			// produces these, and it may be a real name.
		default:
			score -= 3
		}
		prevLower = lower
	}
	return score
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func isRussianLetter(r rune) bool {
	return (r >= 'А' && r <= 'я') || r == 'Ё' || r == 'ё'
}
