package storage

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
	"gorm.io/gorm"

	"rubymud/go/internal/mapimport"
)

// TopoAddRoom («Добавить комнату…», mud_room_add) creates a PLACEHOLDER room in
// a direction from an existing room, optionally at the far end of a long
// passage drawn as legacy pipe cells.
//
// A legacy .mm2 map draws a passage that is long in the game as a chain of pipe
// cells: rooms with pipe=1, no hint, no description, no edirs, the corridor axis
// in `ch` and the axis letters in `exits` ("NS" for a north–south corridor, "EW"
// for an east–west one — mapimport keeps the raw text, which no direction word
// matches, so edirs stays empty). The renderer draws such a cell as a bar along
// the axis `ch` names (renderer.ts pipeAxis), the derivation connects it through
// the `ch` bits (RoomExitsInDir: ch is authoritative), the tracker skips the run
// as one physical step (Tracker.skipPipeRun) and routes collapse it into one hop
// (collapsePipeRuns). The cells this op writes are byte-for-byte that format, so
// none of those consumers can tell a created corridor from an imported one.
//
// The new room is a placeholder: verification_state "provisional" (the state a
// room the player has not confirmed already has) and record_source "manual"
// (placed by hand, not recorded from room text). See Room.IsPlaceholder.
const TopoAddRoom TopologyOpKind = "add_room"

const (
	// AddRoomMaxLength bounds a created passage. A passage of n cells is the
	// target plus n-1 pipe cells; the tracker skips at most maxPipeSkip (32)
	// consecutive pipe cells, so every created run stays inside that skip.
	AddRoomMaxLength = 30
	// AddRoomMaxHint matches the other hand-written room text fields.
	AddRoomMaxHint = 2048
	// AddRoomMaxCommand matches the autorecord command bound.
	AddRoomMaxCommand = autorecordMaxCommand

	// RoomVerificationVerified / RoomVerificationProvisional are the two
	// verification states rooms already carry (migration 032): imported rooms
	// are verified, rooms nobody has confirmed are provisional.
	RoomVerificationVerified    = "verified"
	RoomVerificationProvisional = "provisional"
	// RoomRecordSourceManual marks a room placed by hand from the map, not
	// recorded from a room block. Together with the provisional state it is a
	// placeholder (Room.IsPlaceholder).
	RoomRecordSourceManual = "manual"
)

// Refusals of TopoAddRoom. They are sentinel errors so REST and MCP can name
// the reason (and REST can localize it) without parsing prose; the wrapped
// message carries the coordinates or the limit.
var (
	ErrAddRoomSourceMissing = errors.New("source room not found")
	ErrAddRoomSourcePipe    = errors.New("source cell is a pipe corridor")
	ErrAddRoomOccupied      = errors.New("a cell on the line already holds a room")
	ErrAddRoomBadDirection  = errors.New("direction is not N, S, E, W, U, D, NE, NW, SE or SW")
	ErrAddRoomLength        = errors.New("passage length must be between 1 and 30")
	ErrAddRoomLongNotFlat   = errors.New("a passage longer than one cell needs N, S, E or W")
	ErrAddRoomLongCommand   = errors.New("a traversal command needs a passage of one cell")
	ErrAddRoomHint          = errors.New("room name is too long or contains a control character")
	ErrAddRoomCommand       = errors.New("traversal command is too long or contains a control character")
	ErrAddRoomStaleRevision = errors.New("stale topology revision")
	ErrAddRoomFaceTaken     = errors.New("the source room's passage in this direction already leads elsewhere or is marked as no passage")

	// ErrAddRoomNoSeamReader is a programming error: every TopoAddRoom must
	// say how seam commands read as directions, or the seam guard is skipped.
	ErrAddRoomNoSeamReader = errors.New("add room needs a seam command reader (SeamDir)")
)

// AddRoomRefusal names the cell a refusal is about; it unwraps to one of the
// ErrAddRoom* sentinels.
type AddRoomRefusal struct {
	Err  error
	Cell EdgeCell
	Dir  string
}

func (e *AddRoomRefusal) Error() string {
	if e.Dir != "" {
		return fmt.Sprintf("%v (%s %s)", e.Err, cellText(e.Cell), e.Dir)
	}
	return fmt.Sprintf("%v: %s", e.Err, cellText(e.Cell))
}

func (e *AddRoomRefusal) Unwrap() error { return e.Err }

// AddRoomInput is the TopoAddRoom payload. Source is the existing room the
// passage leaves; the new room lands at Source + Length·delta(Dir).
type AddRoomInput struct {
	Source EdgeCell
	Dir    string
	Length int
	// Hint is the optional room name. Empty leaves the placeholder unnamed.
	Hint string
	// Command, when set, is the traversal phrase of the new passage: the route
	// sends it instead of the direction word (EdgeAttrs.Phrase). The passage is
	// then a hand-drawn hidden exit and the source room's exits line is left as
	// the game prints it — as it is without a command for a direction the room
	// does not print.
	Command string
	// RecordOrigin names who placed the room ("session:N"), like autorecord.
	RecordOrigin string
	// ExpectedRevision, when set, refuses the write if the map set's topology
	// revision is no longer this value (ErrAddRoomStaleRevision).
	ExpectedRevision *int64
	// Result is filled inside the transaction (optional).
	Result *AddRoomResult
	// SeamDir reads an imported seam's command as a direction (mapper.SeamDir;
	// storage cannot import the mapper). Required: nil is refused
	// (ErrAddRoomNoSeamReader). A passable seam of
	// the source room that reads as Dir already is the passage that way — the
	// tracker predicts it before the grid — so the write is refused
	// (ErrAddRoomFaceTaken) rather than leaving a grid face the router takes
	// and the tracker never confirms.
	SeamDir func(command string) string `json:"-"`
}

// AddRoomResult reports what one TopoAddRoom wrote.
type AddRoomResult struct {
	Target EdgeCell   `json:"target"`
	Pipes  []EdgeCell `json:"pipes"`
	// SourceExitAdded is always false now: the source room's exits line is
	// never changed (a direction it does not print becomes a hidden exit).
	// Kept on the wire for older clients.
	SourceExitAdded bool `json:"source_exit_added"`
	// HiddenExit reports that the passage was written as a hand-drawn hidden
	// exit: it carries the traversal command, or the source room does not
	// print the direction.
	HiddenExit bool `json:"hidden_exit"`
}

// IsPlaceholder reports whether the room is a placeholder TopoAddRoom left:
// placed by hand, never confirmed by room text. Such a cell is fillable: the
// first real room block observed on it (OBS, «Обновить комнату из живого
// стейта», mud_room_upsert with a description) becomes its text instead of a
// conflict. Pipe cells are never placeholders.
func (r Room) IsPlaceholder() bool {
	return !r.Pipe && r.VerificationState == RoomVerificationProvisional && r.RecordSource == RoomRecordSourceManual
}

// pipeAxisCh returns the legacy `ch` of a pipe cell on a corridor in dir: both
// ends of the axis, as imported pipes carry them (N|S = 3, E|W = 12), and the
// axis letters an imported pipe keeps in `exits`.
func pipeAxisCh(dir string) (ch int, exits string, ok bool) {
	switch dir {
	case "N", "S":
		return 1<<chBitOrder["N"] | 1<<chBitOrder["S"], "NS", true
	case "E", "W":
		return 1<<chBitOrder["E"] | 1<<chBitOrder["W"], "EW", true
	}
	return 0, "", false
}

// AddRoomLine returns the cells a TopoAddRoom of the given shape would write:
// the pipe cells between source and target, in walking order, and the target.
func AddRoomLine(source EdgeCell, dir string, length int) (pipes []EdgeCell, target EdgeCell) {
	d := dirDelta[dir]
	cur := source
	for i := 1; i < length; i++ {
		cur = EdgeCell{cur.Zone, cur.X + d.dx, cur.Y + d.dy, cur.L + d.dl}
		pipes = append(pipes, cur)
	}
	target = EdgeCell{source.Zone, source.X + length*d.dx, source.Y + length*d.dy, source.L + length*d.dl}
	return pipes, target
}

// NormalizeAddRoomShape validates and canonicalizes the shape of a TopoAddRoom
// that does not need the database: direction, length, name and command. REST
// and MCP call it before the session write so a malformed request is refused
// with the same reason the storage arm would give.
func NormalizeAddRoomShape(in AddRoomInput) (AddRoomInput, error) {
	in.Dir = strings.ToUpper(strings.TrimSpace(in.Dir))
	if _, ok := dirDelta[in.Dir]; !ok {
		return in, ErrAddRoomBadDirection
	}
	if in.Length < 1 || in.Length > AddRoomMaxLength {
		return in, fmt.Errorf("%w (got %d)", ErrAddRoomLength, in.Length)
	}
	if in.Length > 1 {
		if _, _, ok := pipeAxisCh(in.Dir); !ok {
			return in, ErrAddRoomLongNotFlat
		}
	}
	in.Hint = norm.NFC.String(strings.TrimSpace(in.Hint))
	if !boundedPlainText(in.Hint, AddRoomMaxHint) {
		return in, ErrAddRoomHint
	}
	in.Command = strings.TrimSpace(in.Command)
	if !boundedPlainText(in.Command, AddRoomMaxCommand) {
		return in, ErrAddRoomCommand
	}
	if in.Command != "" && in.Length > 1 {
		// A traversal phrase is a hop's OWN command and never folds a pipe run
		// into one step (collapsePipeRuns), so a phrase on a long corridor would
		// route as the phrase followed by one step per pipe cell.
		return in, ErrAddRoomLongCommand
	}
	if len([]rune(in.RecordOrigin)) > autorecordMaxOrigin {
		in.RecordOrigin = string([]rune(in.RecordOrigin)[:autorecordMaxOrigin])
	}
	return in, nil
}

func boundedPlainText(s string, max int) bool {
	if utf8.RuneCountInString(s) > max {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// addRoomWithSnapshotTx is the TopoAddRoom arm. It runs inside
// ApplyTopologyOp's outer transaction (s.db is that transaction), so the
// revision read, every room, the edges and the revision bump commit together,
// and the one TopologyBefore it returns restores every cell it touched.
func (s *Store) addRoomWithSnapshotTx(mapSetID int64, in AddRoomInput) (before TopologyBefore, found bool, err error) {
	tx := s.db
	in, err = NormalizeAddRoomShape(in)
	if err != nil {
		return before, false, err
	}
	if in.Source.Zone, err = NormalizeZoneName(in.Source.Zone); err != nil {
		return before, false, err
	}
	if in.ExpectedRevision != nil {
		current, rerr := topologyRevisionTx(tx, mapSetID)
		if rerr != nil {
			return before, false, rerr
		}
		if current != *in.ExpectedRevision {
			return before, false, fmt.Errorf("%w: expected %d, current %d", ErrAddRoomStaleRevision, *in.ExpectedRevision, current)
		}
	}

	sourceSnap, err := snapshotRoom(tx, mapSetID, in.Source.Zone, in.Source.X, in.Source.Y, in.Source.L)
	if err != nil {
		return before, false, err
	}
	if !sourceSnap.Existed {
		return before, false, &AddRoomRefusal{Err: ErrAddRoomSourceMissing, Cell: in.Source}
	}
	if sourceSnap.Room.Pipe {
		return before, false, &AddRoomRefusal{Err: ErrAddRoomSourcePipe, Cell: in.Source}
	}
	pipes, target := AddRoomLine(in.Source, in.Dir, in.Length)
	line := append(append([]EdgeCell(nil), pipes...), target)

	before.Rooms = []RoomSnapshot{sourceSnap}
	for _, c := range line {
		snap, serr := snapshotRoom(tx, mapSetID, c.Zone, c.X, c.Y, c.L)
		if serr != nil {
			return before, false, serr
		}
		if snap.Existed {
			return TopologyBefore{}, false, &AddRoomRefusal{Err: ErrAddRoomOccupied, Cell: c}
		}
		before.Rooms = append(before.Rooms, snap)
	}
	// The face the new passage leaves by must be free for it: an exact corridor
	// already names another endpoint, and a hand-drawn wall is the player's own
	// statement that there is no way. A derived row (a dangling exit, a grid
	// edge) is re-derived below and a passable hand-drawn exit to this very
	// cell already is the passage.
	if face, has, ferr := directionalFaceTx(tx, mapSetID, in.Source, in.Dir); ferr != nil {
		return TopologyBefore{}, false, ferr
	} else if has && !addRoomFaceFree(face, line[0]) {
		return TopologyBefore{}, false, &AddRoomRefusal{Err: ErrAddRoomFaceTaken, Cell: in.Source, Dir: in.Dir}
	}
	if in.SeamDir == nil {
		return TopologyBefore{}, false, ErrAddRoomNoSeamReader
	}
	{
		var seams []MapEdge
		if err = tx.Where("map_set_id = ? AND kind = ? AND passable = ? AND from_zone = ? AND from_x = ? AND from_y = ? AND from_l = ?",
			mapSetID, EdgeKindSeam, true, in.Source.Zone, in.Source.X, in.Source.Y, in.Source.L).Find(&seams).Error; err != nil {
			return TopologyBefore{}, false, err
		}
		for _, seam := range seams {
			if in.SeamDir(seam.Command) == in.Dir {
				return TopologyBefore{}, false, &AddRoomRefusal{Err: ErrAddRoomFaceTaken, Cell: in.Source, Dir: in.Dir}
			}
		}
	}
	touched := append([]EdgeCell{in.Source}, line...)
	if before.Manual, err = captureManualEdgesTx(tx, mapSetID, touched); err != nil {
		return before, false, err
	}

	recordedAt := nowSQLiteTime()
	newRoom := func(c EdgeCell) Room {
		return Room{
			MapSetID: mapSetID, Zone: c.Zone, X: c.X, Y: c.Y, L: c.L,
			EDirs: "[]", Doors: "[]", MutableExits: "[]",
			VerificationState: RoomVerificationProvisional,
			RecordSource:      RoomRecordSourceManual,
			RecordedAt:        &recordedAt,
			RecordOrigin:      in.RecordOrigin,
		}
	}
	if len(pipes) > 0 {
		ch, axis, _ := pipeAxisCh(in.Dir)
		rows := make([]Room, 0, len(pipes))
		for _, c := range pipes {
			r := newRoom(c)
			r.Pipe = true
			r.Ch = ch
			r.Exits = axis
			r.Fingerprint = mapimport.Fingerprint("", "", axis)
			rows = append(rows, r)
		}
		if err = tx.Create(&rows).Error; err != nil {
			return before, false, err
		}
	}
	// The placeholder carries the reverse exit, so the way back exists whatever
	// the source room says, and a route can be planned both ways at once.
	reverse := oppositeDir[in.Dir]
	ex := buildExitFields([]string{reverse}, nil)
	placeholder := newRoom(target)
	placeholder.Hint = in.Hint
	placeholder.EDirs = ex.edirs
	placeholder.Ch = ex.ch
	placeholder.Exits = ex.exits
	placeholder.Fingerprint = mapimport.Fingerprint(placeholder.Hint, placeholder.Desc, placeholder.Exits)
	if err = tx.Create(&placeholder).Error; err != nil {
		return before, false, err
	}

	result := AddRoomResult{Target: target, Pipes: pipes}
	// A source room whose printed exits lack the direction does not get it in
	// its exits line: the game does not print it, so the tracker would count
	// the room's exits as diverged from the map for good. The passage is a
	// hidden exit — the hand-drawn layer — as with a traversal command, only
	// without the phrase. A room that prints the direction keeps its parsed
	// passage; a permissive room (no exit data at all) already connects
	// through the placeholder/pipe's own explicit exit.
	src := sourceSnap.Room
	edirs := DecodeJSONStrArray(src.EDirs)
	hidden := in.Command != "" || (RoomHasExplicitExits(src.Ch, edirs) && !RoomExitsInDir(src.Ch, edirs, in.Dir))
	if err = recomputeEdgesTx(tx, mapSetID, touched, false); err != nil {
		return before, false, err
	}
	if hidden {
		// A passage taken by a special command (or reached by a trigger) is not
		// in the room's printed exits: writing it there would change the source
		// room's text identity, and the tracker would stop recognising it. It is
		// a hidden exit — the hand-drawn layer — carrying the command as its
		// traversal phrase, the same row the edge editor writes.
		inner := &Store{db: tx}
		if _, ok, merr := inner.manualEdgeWithSnapshot(mapSetID, in.Source.Zone, in.Source.X, in.Source.Y, in.Source.L, in.Dir, manualMarkPassable, true); merr != nil || !ok {
			if merr == nil {
				merr = fmt.Errorf("add room: hidden exit was not written")
			}
			return before, false, merr
		}
		if in.Command != "" {
			phrase := in.Command
			if _, ok, perr := inner.setEdgeAttrsWithSnapshot(mapSetID, in.Source.Zone, in.Source.X, in.Source.Y, in.Source.L, in.Dir, EdgeAttrPatch{Phrase: &phrase}); perr != nil || !ok {
				if perr == nil {
					perr = fmt.Errorf("add room: traversal command was not written")
				}
				return before, false, perr
			}
		}
		result.HiddenExit = true
	}
	if in.Result != nil {
		*in.Result = result
	}
	return before, true, nil
}

func addRoomFaceFree(face MapEdge, first EdgeCell) bool {
	if face.Kind != EdgeKindGrid {
		return false
	}
	if face.Source != EdgeSourceManual {
		return true
	}
	if !face.Passable {
		return false
	}
	to, ok := face.To()
	return !ok || to == first
}

func cellText(c EdgeCell) string {
	return fmt.Sprintf("{%s %d,%d,%d}", c.Zone, c.X, c.Y, c.L)
}

// fillPlaceholderTx is the OBS arm of a placeholder: the room keeps its cell
// and its edges, and takes the observed room block plus the autorecord
// provenance of the batch that observed it. Re-deriving the neighbourhood is
// the same rule every room write uses.
func fillPlaceholderTx(tx *gorm.DB, mapSetID int64, target EdgeCell, in AutorecordInput) error {
	inner := &Store{db: tx}
	if _, _, err := inner.upsertRoomWithSnapshot(mapSetID, target.Zone, target.X, target.Y, target.L, in.Fields); err != nil {
		return err
	}
	return tx.Model(&Room{}).Where("map_set_id=? AND zone=? AND x=? AND y=? AND l=?", mapSetID, target.Zone, target.X, target.Y, target.L).Updates(map[string]any{
		"verification_state": in.VerificationState,
		"record_source":      in.RecordSource,
		"record_batch_id":    in.RecordBatchID,
		"recorded_at":        nowSQLiteTime(),
		"record_origin":      in.RecordOrigin,
	}).Error
}
