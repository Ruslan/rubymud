package fiveroom

import (
	"testing"
	"time"
)

func TestWorldWalksFiveRoomLoopAndRefusesInvalidMoves(t *testing.T) {
	w := NewWorld()
	if got := w.Current().ID; got != 1 {
		t.Fatalf("start room = %d, want 1", got)
	}

	wantRooms := []int{2, 3, 4, 5, 1}
	for i, command := range []string{"E", "E", "S", "W", "N"} {
		room, moved := w.Apply(command)
		if !moved || room.ID != wantRooms[i] {
			t.Fatalf("step %d %s = room %d moved=%v, want %d/true", i, command, room.ID, moved, wantRooms[i])
		}
	}

	room, moved := w.Apply("N")
	if moved || room.ID != 1 {
		t.Fatalf("invalid N = room %d moved=%v, want room 1/false", room.ID, moved)
	}
}

func TestDeathTrapWorldWarnsOnScanAndKillsNorthOfTheLedge(t *testing.T) {
	w := NewWorldWithOptions(WorldOptions{DeathTrap: true})
	if room, moved := w.Apply("север"); !moved || room.Hint != DeathTrapLedgeHint {
		t.Fatalf("север from the yard = %+v moved=%v", room, moved)
	}
	if got := w.ScanLines(); len(got) == 0 || got[0] != DeathTrapWarning {
		t.Fatalf("ledge scan = %q, want the warning first", got)
	}
	if room, moved := w.Apply("юг"); !moved || room.ID != 1 || w.Dead() {
		t.Fatalf("юг = %+v moved=%v dead=%v", room, moved, w.Dead())
	}
	w.Apply("с")
	if _, moved := w.Apply("north"); !moved || !w.Dead() {
		t.Fatalf("north from the ledge must kill: moved=%v dead=%v", moved, w.Dead())
	}
}

func TestDeathTrapDetourLeadsRoundToTheTargetBeyondTheTrap(t *testing.T) {
	w := NewWorldWithOptions(WorldOptions{DeathTrap: true})
	detour := DeathTrapDetour()
	if len(detour) != DeathTrapDetourLen {
		t.Fatalf("detour has %d rooms, want %d", len(detour), DeathTrapDetourLen)
	}
	hints := map[string]bool{DeathTrapYardHint: true, DeathTrapLedgeHint: true, DeathTrapTargetHint: true}
	for i, move := range DeathTrapDetourMoves() {
		room, moved := w.Apply(move)
		if !moved || w.Dead() {
			t.Fatalf("detour step %d %s: moved=%v dead=%v", i, move, moved, w.Dead())
		}
		if i < len(detour) {
			if room.ID != detour[i].ID || hints[room.Hint] {
				t.Fatalf("detour step %d reached %+v, want a new room %+v", i, room, detour[i])
			}
			hints[room.Hint] = true
			if want := [2]int{detour[i].X, detour[i].Y}; i == len(detour)-1 && want != [2]int{-4, 0} {
				t.Fatalf("the last detour room is at %v, want (-4,0) above the target", want)
			}
		}
	}
	if w.Current().ID != DeathTrapTargetRoom {
		t.Fatalf("the detour ends in %+v, want the target", w.Current())
	}
	if _, moved := w.Apply("ю"); !moved || !w.Dead() {
		t.Fatal("south of the target is the deadly cell")
	}
}

func TestRoomsExposeDistinctRMUDBlocks(t *testing.T) {
	seen := map[string]bool{}
	for id := 1; id <= 5; id++ {
		room, ok := RoomByID(id)
		if !ok {
			t.Fatalf("room %d missing", id)
		}
		if room.Hint == "" || room.Desc == "" || room.Exits == "" {
			t.Fatalf("room %d has incomplete block: %+v", id, room)
		}
		if seen[room.Hint+"\x00"+room.Desc+"\x00"+room.Exits] {
			t.Fatalf("room %d duplicates a fingerprint", id)
		}
		seen[room.Hint+"\x00"+room.Desc+"\x00"+room.Exits] = true
	}
}

func TestWorldCanReplayRavineOneWayPassage(t *testing.T) {
	w := NewWorldWithOptions(WorldOptions{OneWayRavine: true})

	if room := w.Current(); room.Hint != "Над промоиной" || room.Exits != "N W" {
		t.Fatalf("start room = %+v", room)
	}
	if got := w.ScanLines(); len(got) != 1 || got[0] != "На западе: Сосновый уступ." {
		t.Fatalf("start scan = %#v", got)
	}

	room, moved := w.Apply("W")
	if !moved || room.ID != 2 {
		t.Fatalf("W = room %d moved=%v, want room 2/true", room.ID, moved)
	}
	if room.Hint != "Сосновый уступ" || room.Exits != "N S W" {
		t.Fatalf("target room = %+v", room)
	}

	room, moved = w.Apply("E")
	if moved || room.ID != 2 {
		t.Fatalf("E = room %d moved=%v, want room 2/false", room.ID, moved)
	}
}

func TestWorldRevealsCrateDownExitOnlyAfterRussianAction(t *testing.T) {
	w := NewWorldWithOptions(WorldOptions{DynamicCrate: true})
	if got := w.Current().Exits; got != "N" {
		t.Fatalf("initial exits=%q", got)
	}
	if w.ApplyAction("двигать ящик") == false || w.Current().Exits != "N D" {
		t.Fatalf("crate action did not reveal D: %+v", w.Current())
	}
	if got := w.ScanLines(); len(got) != 2 || got[1] != "Внизу: Низкий лаз уходит под доски." {
		t.Fatalf("revealed scan=%#v", got)
	}
	if room, moved := w.Apply("D"); !moved || room.ID != 3 {
		t.Fatalf("D room=%+v moved=%v", room, moved)
	}
}

func TestWorldHiddenHatchNeedsItsDirectedActionAndDelay(t *testing.T) {
	w := NewWorldWithOptions(WorldOptions{HiddenHatch: true, HatchDelay: 20 * time.Millisecond})
	if got := w.Current().Hint; got != HatchTurnHint {
		t.Fatalf("start=%q", got)
	}
	if room, moved := w.Apply("W"); !moved || room.Hint != HatchGazeboHint {
		t.Fatalf("hidden W room=%+v moved=%v", room, moved)
	}
	if _, moved := w.Apply("D"); moved {
		t.Fatal("hatch moved before lever")
	}
	if !w.ApplyAction("повернуть рычаг") {
		t.Fatal("lever not accepted")
	}
	if _, moved := w.Apply("D"); moved {
		t.Fatal("hatch moved before delay elapsed")
	}
	time.Sleep(25 * time.Millisecond)
	if room, moved := w.Apply("D"); !moved || room.Hint != HatchDeadEndHint {
		t.Fatalf("delayed D room=%+v moved=%v", room, moved)
	}
	if !w.ApplyAction("нажать кнопку") {
		t.Fatal("button not accepted")
	}
	time.Sleep(25 * time.Millisecond)
	if room, moved := w.Apply("U"); !moved || room.Hint != HatchGazeboHint {
		t.Fatalf("delayed U room=%+v moved=%v", room, moved)
	}
}

func TestWorldDoorCorridorRefusesUntilOpenedAndShutsBehindThePlayer(t *testing.T) {
	w := NewWorldWithOptions(WorldOptions{DoorCorridor: true})
	if room := w.Current(); room.Hint != DoorCourtHint || room.Exits != "(E)" {
		t.Fatalf("start room = %+v", room)
	}
	if room, moved := w.Apply("E"); moved || room.ID != 1 {
		t.Fatalf("closed door E = room %d moved=%v, want 1/false", room.ID, moved)
	}
	if w.ApplyAction("откр две запад") {
		t.Fatal("the far side's opener must not open the door from the court")
	}
	if !w.ApplyAction("откр две восток") {
		t.Fatal("court opener refused")
	}
	if room, moved := w.Apply("e"); !moved || room.Hint != DoorVaultHint || room.Exits != "(W)" {
		t.Fatalf("open door e = %+v moved=%v", room, moved)
	}
	if room, moved := w.Apply("W"); moved || room.ID != 2 {
		t.Fatalf("door must shut behind the player: room %d moved=%v", room.ID, moved)
	}
	if !w.ApplyAction("откр две запад") {
		t.Fatal("vestibule opener refused")
	}
	if room, moved := w.Apply("w"); !moved || room.ID != 1 {
		t.Fatalf("open door w = room %d moved=%v", room.ID, moved)
	}
	if got := w.ScanLines(); got != nil {
		t.Fatalf("scan beyond a closed door = %#v", got)
	}
}
