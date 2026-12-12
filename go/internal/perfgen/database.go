package perfgen

import (
	"fmt"

	"rubymud/go/internal/storage"
)

// Database describes what BuildDatabase generated.
type Database struct {
	Store     *storage.Store
	SessionID int64
	// MapSetIDs are the generated sets; the session's active set is the last.
	MapSetIDs []int64
	LogLines  int
}

// BuildDatabase opens (creating and migrating) the SQLite file at path and
// fills it: one session that can only dial 127.0.0.1:4099 (nothing there,
// so a server started on the file never reaches a real game), logLines log
// rows, and mapSets map sets of the DefaultMapOptions shape, the last one
// active for the session.
func BuildDatabase(path string, logLines, mapSets int) (*Database, error) {
	st, err := storage.Open(path)
	if err != nil {
		return nil, err
	}
	sess, err := st.EnsureDefaultSession("127.0.0.1", 4099)
	if err != nil {
		st.Close()
		return nil, err
	}
	out := &Database{Store: st, SessionID: sess.ID, LogLines: logLines}
	if logLines > 0 {
		if err := GenerateLog(st, LogOptions{SessionID: sess.ID, Lines: logLines, Seed: 1}); err != nil {
			st.Close()
			return nil, fmt.Errorf("generate log: %w", err)
		}
	}
	for i := 0; i < mapSets; i++ {
		opts := DefaultMapOptions()
		opts.Name = fmt.Sprintf("Synthetic Atlas %d", i+1)
		opts.Seed += int64(i)
		id, err := GenerateMapSet(st, opts)
		if err != nil {
			st.Close()
			return nil, fmt.Errorf("generate map set: %w", err)
		}
		out.MapSetIDs = append(out.MapSetIDs, id)
	}
	if n := len(out.MapSetIDs); n > 0 {
		if err := st.SetActiveMapSetID(sess.ID, out.MapSetIDs[n-1]); err != nil {
			st.Close()
			return nil, err
		}
	}
	return out, nil
}
