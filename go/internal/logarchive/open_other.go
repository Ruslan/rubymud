//go:build !windows

package logarchive

import "os"

// openShared opens path for reading. On Unix an open file never prevents its
// deletion.
func openShared(path string) (*os.File, error) { return os.Open(path) }
