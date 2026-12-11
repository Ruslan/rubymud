package mapperfixture

import (
	"archive/zip"
	"bytes"
)

// The synthetic archive the map-set import E2E uploads through Settings. The
// zone and room names are invented; they never come from a real MUD's maps.
const (
	ImportArchiveName = "synthetic-glade.zip"
	ImportZone        = "Synthetic Glade"
)

// ImportRoomHints are the rooms of ImportZone, in tag order.
var ImportRoomHints = []string{"Glade Gate", "Glade Well"}

// syntheticImportArchive builds a one-zone ZIP holding a tiny .mm2: one
// TMudRoom2 TPF0 stream per room, stacked along Y.
func syntheticImportArchive() []byte {
	var mm2 []byte
	for i, hint := range ImportRoomHints {
		mm2 = append(mm2, tpf0Room(int8(i+1), 0, int8(i), hint)...)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(ImportZone + ".mm2")
	if err != nil {
		panic(err)
	}
	if _, err := w.Write(mm2); err != nil {
		panic(err)
	}
	if err := zw.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// tpf0Room writes a minimal Delphi TPF0 TMudRoom2 object: Tag, X, Y as Int8
// and Hint as a ShortString. Hints are ASCII, so no CP1251 encoding is needed.
func tpf0Room(tag, x, y int8, hint string) []byte {
	var b bytes.Buffer
	shortstr := func(s string) {
		b.WriteByte(byte(len(s)))
		b.WriteString(s)
	}
	int8Prop := func(name string, v int8) {
		shortstr(name)
		b.WriteByte(0x02)
		b.WriteByte(byte(v))
	}
	b.WriteString("TPF0")
	shortstr("TMudRoom2")
	shortstr("")
	int8Prop("Tag", tag)
	int8Prop("X", x)
	int8Prop("Y", y)
	shortstr("Hint")
	b.WriteByte(0x06)
	shortstr(hint)
	b.WriteByte(0) // end of properties
	b.WriteByte(0) // end of children
	return b.Bytes()
}
