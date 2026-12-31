package source

import (
	"os"
	"path/filepath"
)

// LocalPaths expands only the two known layouts with a per-installation
// directory. Neither an account link nor an arbitrary recursive glob is a root.
func (s *Definition) LocalPaths(home string) []string {
	var paths []string
	for i, raw := range s.Roots {
		path := Expand(home, raw)
		switch s.Format {
		case Accounts, T3:
			entries, _ := os.ReadDir(path)
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				sub := filepath.Join(path, e.Name())
				if s.Format == T3 {
					acp := filepath.Join(sub, "antigravity-acp")
					if regularDir(acp) {
						paths = append(paths, acp)
					}
					continue
				}
				base := filepath.Join(sub, "home")
				if !regularDir(base) {
					continue
				}
				for _, leaf := range []string{"sessions", "archived_sessions"} {
					dir := filepath.Join(base, leaf)
					if regularDir(dir) {
						paths = append(paths, dir)
					}
				}
			}
		case Agy:
			if i == 0 || s.revision != "" || regularDir(path) {
				paths = append(paths, path)
			}
		default:
			paths = append(paths, path)
		}
	}
	return paths
}

func regularDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

func Paths(home string, formats ...string) []string {
	var paths []string
	for i := range Builtin.Sources {
		s := &Builtin.Sources[i]
		for _, format := range formats {
			if s.Format == format {
				paths = append(paths, s.LocalPaths(home)...)
			}
		}
	}
	return paths
}
