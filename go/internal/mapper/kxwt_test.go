package mapper

import (
	"encoding/json"
	"testing"
)

// A frame as the server sends it after a step: ambient lines first, the room
// number with its coordinates, the clean name, the area, the walk direction.
// Synthetic names and numbers with the real shape.
func TestKxwtFramesAssembleAStepFrame(t *testing.T) {
	var f KxwtFrames
	for _, line := range []string{
		"kxwt_audio move/step",
		"kxwt_sky 0 1 0",
		"kxwt_time 600 morning 10:00 am",
		"kxwt_rvnum 71002 1 1 -3100 41 0 0",
		"kxwt_terrain 2",
		"kxwt_rshort A cramped, smoky forge",
		"kxwt_area 7100 You are near the ferry landing.",
		"kxwt_walkdir 0",
		"kxwt_prompt 70 70 60 60 150 150",
	} {
		if !IsKxwtLine(line) {
			t.Fatalf("%q is a kxwt line", line)
		}
		if f.Feed(line) {
			t.Fatalf("%q is not the support announcement", line)
		}
	}
	if !f.Seen || !f.Pending() {
		t.Fatal("no frame assembled")
	}
	got := f.Take()
	want := KxwtRoom{Vnum: 71002, XSize: 1, YSize: 1, X: -3100, Y: 41, Z: 0, Plane: 0, HasPos: true,
		Area: 7100, AreaName: "You are near the ferry landing.", Short: "A cramped, smoky forge", Terrain: 2,
		Walkdir: 0, HasWalkdir: true}
	if *got != want {
		t.Fatalf("frame = %+v\nwant    %+v", *got, want)
	}
	if f.Pending() {
		t.Fatal("Take left the frame pending")
	}
	if d, ok := KxwtWalkDir(got.Walkdir); !ok || d != "N" {
		t.Fatalf("walkdir 0 = %q %v", d, ok)
	}
}

// A recall: no walkdir, the recall sound after the area. A look: the frame
// again, no walkdir, no recall. The announcement is reported.
func TestKxwtFramesRecallLookAndSupport(t *testing.T) {
	var f KxwtFrames
	if !f.Feed("kxwt_supported") {
		t.Fatal("kxwt_supported not reported")
	}
	for _, line := range []string{
		"kxwt_rvnum 71001 1 1 -3101 40 0 0",
		"kxwt_rshort A ring of warded stones",
		"kxwt_waypoint",
		"kxwt_area 7100 You are near the ferry landing.",
		"kxwt_audio move/recall",
	} {
		f.Feed(line)
	}
	r := f.Take()
	if !r.Recall || r.HasWalkdir || !r.Waypoint || r.Vnum != 71001 {
		t.Fatalf("recall frame = %+v", r)
	}
	f.Feed("kxwt_rvnum 71001 1 1 -3101 40 0 0")
	if l := f.Take(); l.Recall || l.HasWalkdir {
		t.Fatalf("look frame = %+v", l)
	}
	// A negative plane: coordinates not to be trusted.
	f.Feed("kxwt_rvnum 9 1 1 5 5 0 -1")
	if f.Take().PositionTrusted() {
		t.Fatal("a negative plane was trusted")
	}
	// Lines before any rvnum fill nothing; a malformed rvnum starts no frame.
	f.Feed("kxwt_rshort Nowhere")
	f.Feed("kxwt_rvnum x")
	if f.Pending() {
		t.Fatal("a frame without a valid rvnum")
	}
	if IsKxwtLine("You say 'kxwt_rvnum 1'") || IsKxwtLine(" kxwt_rvnum 1") || !IsKxwtLine("\rkxwt_rvnum 1") {
		t.Fatal("IsKxwtLine prefix rule")
	}
}

// Only Alter Aeon opts in; RMUD and diku-en carry no kxwt field, so their
// stored JSON is unchanged.
func TestKxwtIsOptIn(t *testing.T) {
	aa := BuiltinAlterAeon()
	if cfg := aa.Kxwt(); cfg == nil || !cfg.AutoEnable || cfg.EnableCommand != "set kxwt on" || !cfg.IsTeleport("recall") || cfg.IsTeleport("enter tree") {
		t.Fatalf("alter-aeon kxwt = %+v", cfg)
	}
	for _, spec := range []ProfileSpec{RMUDSpec(), DikuENSpec()} {
		raw, _ := json.Marshal(spec)
		var generic map[string]any
		_ = json.Unmarshal(raw, &generic)
		if _, ok := generic["kxwt"]; ok {
			t.Errorf("%s spec JSON has a kxwt key", spec.Name)
		}
		p := MustCompile(spec)
		if p.Kxwt() != nil {
			t.Errorf("%s reads kxwt", spec.Name)
		}
	}
	spec := AlterAeonSpec()
	spec.Kxwt.EnableCommand = "set kxwt on\nquit"
	if _, err := Compile(spec); err == nil {
		t.Fatal("a two-line enable command compiled")
	}
	spec = AlterAeonSpec()
	spec.Kxwt.TeleportCommands = []string{"word of recall"}
	if _, err := Compile(spec); err == nil {
		t.Fatal("a multi-word teleport command compiled")
	}
	spec = AlterAeonSpec()
	spec.Kxwt.Enabled = false
	off := MustCompile(spec)
	if off.Kxwt() != nil {
		t.Fatal("a disabled kxwt is read")
	}
}
