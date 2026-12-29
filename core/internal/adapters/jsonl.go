package adapters

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// maxLineBytes bounds a single provider JSONL record.
const maxLineBytes = 64 << 20

// sourceFile is one provider JSONL file (or contiguous incremental slice starting at StartLine).
type sourceFile struct {
	// Only detail reads may request the earlier user-message representation.
	matchLegacy func(id, body string) bool
	Path        string
	Mtime       time.Time
	Ctime       time.Time
	Size        int64
	StartLine   int // 1-indexed absolute line number of Lines[0]; 0 defaults to 1.
	Lines       [][]byte
}

func readSourceFile(path string) (*sourceFile, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	f := &sourceFile{Path: path, Mtime: info.ModTime().UTC(), Ctime: birthTime(info), Size: info.Size()}
	for _, line := range bytes.Split(data, []byte("\n")) {
		if len(bytes.TrimSpace(line)) > 0 {
			f.Lines = append(f.Lines, line)
		} else {
			f.Lines = append(f.Lines, nil)
		}
	}
	// Drop the trailing empty element produced by a final newline.
	for len(f.Lines) > 0 && f.Lines[len(f.Lines)-1] == nil {
		f.Lines = f.Lines[:len(f.Lines)-1]
	}
	return f, nil
}

// readFirstLine returns the first line of a file without reading the rest.
func readFirstLine(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	var buf []byte
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return buf, nil
		}
		buf = append(buf, chunk...)
		if !isPrefix || len(buf) > maxLineBytes {
			return buf, nil
		}
	}
}

// decodeLine parses one JSON object line; nil for blank or malformed lines.
func decodeLine(line []byte) (map[string]any, bool) {
	if len(bytes.TrimSpace(line)) == 0 {
		return nil, true
	}
	var v any
	if err := json.Unmarshal(line, &v); err != nil {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}

// findFiles walks root for regular files whose base name matches pattern.
func findFiles(root, pattern string) []string {
	var out []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return filepath.SkipAll
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if ok, _ := filepath.Match(pattern, d.Name()); ok {
			out = append(out, path)
		}
		return nil
	})
	return out
}

func home() string {
	h, _ := os.UserHomeDir()
	return h
}

// envRoot returns $env or a default below HOME.
func envRoot(env string, parts ...string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	return filepath.Join(append([]string{home()}, parts...)...)
}

func nativeSessionRoot(override, nativeHome, leaf string, defaults ...string) string {
	if path := os.Getenv(override); path != "" {
		return path
	}
	if path := os.Getenv(nativeHome); path != "" {
		return filepath.Join(path, leaf)
	}
	return filepath.Join(append([]string{home()}, defaults...)...)
}

// gitBranch reports the current branch of a directory, best-effort.
func gitBranch(cwd string) *string {
	if cwd == "" {
		return nil
	}
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", cwd, "branch", "--show-current").Output()
	if err != nil {
		return nil
	}
	return strPtr(strings.TrimSpace(string(out)))
}

// FindFiles walks root for regular files whose base name matches pattern.
func FindFiles(root, pattern string) []string { return findFiles(root, pattern) }

// FirstLine returns the first line of a file.
func FirstLine(path string) ([]byte, error) { return readFirstLine(path) }

// ReadLines returns the lines of a provider JSONL file.
func ReadLines(path string) ([][]byte, error) {
	f, err := readSourceFile(path)
	if err != nil {
		return nil, err
	}
	return f.Lines, nil
}
