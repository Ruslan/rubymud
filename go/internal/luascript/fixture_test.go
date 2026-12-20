package luascript

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The demo script of the Lua video (e2e/fixtures/lua) loads and drives its macro.
func TestDemoFixtureScript(t *testing.T) {
	var frames []string
	e, out, err := Load(filepath.Join("..", "..", "..", "e2e", "fixtures", "lua"), func(f []byte) { frames = append(frames, string(f)) }, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if strings.Contains(strings.Join(out.Echoes, ""), "31m") {
		t.Fatalf("load: %v", out.Echoes)
	}
	e.OnLine("Отряд: Ворлак 380/400, Эйса 200/220")
	e.OnLine("<412ж 96м> [голем: изранен]")
	o := e.OnLine("Отряд: Ворлак 120/400, Эйса 200/220")
	if len(o.Commands) != 1 || o.Commands[0] != "колдовать исцеление Ворлак" {
		t.Fatalf("macro: %+v", o)
	}
	e.OnLine("Твоё исцеление касается: Ворлак (+150).")
	e.OnLine("Валунный голем повержен!")
	time.Sleep(200 * time.Millisecond)
	e.mu.Lock()
	last := string(e.frame)
	e.mu.Unlock()
	for _, want := range []string{`"name":"Группа"`, `"v":120`, `"раунд"`, `Валунный голем повержен`, `+150 Ворлак`} {
		if !strings.Contains(last, want) {
			t.Fatalf("frame lacks %s: %s", want, last)
		}
	}
}
