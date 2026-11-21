//go:build race

package session

// raceEnabled reports that the race detector is on. Under -race sync.Pool
// deliberately drops pooled objects (regexp machines among them), so
// allocation-count tests skip; the plain run still asserts zero.
const raceEnabled = true
