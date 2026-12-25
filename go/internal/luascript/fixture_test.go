package luascript

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The demo script of the Lua video (e2e/fixtures/lua) loads and drives its macro.
func TestDemoFixtureScript(t *testing.T) {
	srcs, err := DirSources(filepath.Join("..", "..", "..", "e2e", "fixtures", "lua"))
	if err != nil {
		t.Fatal(err)
	}
	clock := NewManualClock(t0)
	var frames []string
	e := New(Options{Clock: clock, OnFrame: func(f []byte) { frames = append(frames, string(f)) }})
	defer e.Close()
	if out := e.Load(srcs); len(out.Texts(KindError)) > 0 {
		t.Fatalf("load: %v", out.Texts(KindError))
	}
	e.OnLine("Отряд: Ворлак 380/400, Эйса 200/220")
	e.OnLine("<412ж 96м> [голем: изранен]")
	o := e.OnLine("Отряд: Ворлак 120/400, Эйса 200/220")
	if c := o.Texts(KindCommand); len(c) != 1 || c[0] != "колдовать исцеление Ворлак" {
		t.Fatalf("macro: %+v", o)
	}
	e.OnLine("Твоё исцеление касается: Ворлак (+150).")
	e.OnLine("Валунный голем повержен!")
	e.AdvanceTo(t0.Add(time.Second))
	last := frames[len(frames)-1]
	for _, want := range []string{`"name":"Группа"`, `"v":120`, `"раунд"`, `Валунный голем повержен`, `+150 Ворлак`} {
		if !strings.Contains(last, want) {
			t.Fatalf("frame lacks %s: %s", want, last)
		}
	}
}
