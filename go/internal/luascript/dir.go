package luascript

import (
	"os"
	"path/filepath"
	"sort"
)

// DirSources reads every *.lua file of dir (sorted by name) as a live script
// named after the file: the MUDHOST_LUA_DIR development override.
func DirSources(dir string) ([]Source, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.lua"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	out := make([]Source, 0, len(files))
	for _, f := range files {
		code, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		out = append(out, Source{Name: filepath.Base(f), Code: string(code), Mode: ModeLive})
	}
	return out, nil
}
