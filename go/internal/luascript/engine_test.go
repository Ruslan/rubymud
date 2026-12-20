package luascript

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func load(t *testing.T, src string) (*Engine, *[]string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.lua"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	frames := []string{}
	e, out, err := Load(dir, func(f []byte) { mu.Lock(); frames = append(frames, string(f)); mu.Unlock() }, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, ech := range out.Echoes {
		if strings.Contains(ech, "\x1b[31m") {
			t.Fatalf("load error: %q", ech)
		}
	}
	t.Cleanup(e.Close)
	return e, &frames
}

func TestTriggerSendsAndCaptures(t *testing.T) {
	e, _ := load(t, `
createTrigger("^%1 бьёт %2.", function(v) send("assist " .. v:getParameter(2)) ; echo(v[1]) end)
createTrigger("/^HP (\\d+)$/", function(v) if tonumber(v[1]) < 50 then send("flee") end end)
`)
	out := e.OnLine("Тролль бьёт Ориса.")
	if len(out.Commands) != 1 || out.Commands[0] != "assist Ориса" || out.Echoes[0] != "Тролль" {
		t.Fatalf("got %+v", out)
	}
	if out := e.OnLine("HP 30"); len(out.Commands) != 1 || out.Commands[0] != "flee" {
		t.Fatalf("got %+v", out)
	}
	if out := e.OnLine("HP 90"); len(out.Commands) != 0 {
		t.Fatalf("got %+v", out)
	}
}

func TestWatchAndPanelFrames(t *testing.T) {
	e, frames := load(t, `
local s = state{ hp = 100 }
createTrigger("^HP %1$", function(v) s.hp = tonumber(v[1]) end)
watch(function() return s.hp < 30 end, function(low) if low then send("quaff") end end)
panel("me", function() return grid{ columns = {"", "HP"}, rows = { { "я", bar(s.hp, 100) } } } end)
`)
	if len(*frames) != 1 {
		t.Fatalf("initial frame missing: %v", *frames)
	}
	out := e.OnLine("HP 20")
	if len(out.Commands) != 1 || out.Commands[0] != "quaff" {
		t.Fatalf("watch: %+v", out)
	}
	time.Sleep(250 * time.Millisecond)
	last := (*frames)[len(*frames)-1]
	if !strings.Contains(last, `"v":20`) || !strings.Contains(last, `"level":"bad"`) || !strings.Contains(last, `"block":"grid"`) {
		t.Fatalf("frame: %s", last)
	}
	if out := e.OnLine("HP 25"); len(out.Commands) != 0 {
		t.Fatalf("watch must fire on change only: %+v", out)
	}
}

func TestLoadErrorIsReportedNotFatal(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "a.lua"), []byte("this is not lua"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "b.lua"), []byte(`createTrigger("x", function() send("y") end)`), 0o600)
	e, out, err := Load(dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if !strings.Contains(strings.Join(out.Echoes, "\n"), "a.lua") {
		t.Fatalf("no error echo: %v", out.Echoes)
	}
	if o := e.OnLine("x"); len(o.Commands) != 1 {
		t.Fatalf("b.lua should still run: %+v", o)
	}
}
