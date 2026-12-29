package adapters

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

type compressedUsageSource struct {
	*zstd.Decoder
	file *os.File
}

func (s *compressedUsageSource) Close() error {
	s.Decoder.Close()
	return s.file.Close()
}

func openUsageSource(path string) (io.ReadCloser, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(path, ".jsonl.zst") {
		return file, nil
	}
	decoder, err := zstd.NewReader(file, zstd.WithDecoderConcurrency(1))
	if err != nil {
		file.Close()
		return nil, err
	}
	return &compressedUsageSource{decoder, file}, nil
}

// ReadCodexArchiveSummary returns reporting metadata without exposing a
// compressed rollout as a writable or browsable session.
func ReadCodexArchiveSummary(path string) (*Summary, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	source, err := openUsageSource(path)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	return CodexSummaryFromReader(source, path, info.ModTime())
}
func CodexSummaryFromReader(source io.Reader, path string, mtime time.Time) (*Summary, error) {
	scanner := bufio.NewScanner(source)
	scanner.Buffer(make([]byte, 64<<10), maxLineBytes)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return nil, err
		}
		return nil, io.ErrUnexpectedEOF
	}
	var header struct {
		Type    string
		Payload struct {
			ID        string
			Cwd       *string
			Model     *string
			Provider  *string `json:"model_provider"`
			Timestamp string
		}
	}
	if err := json.Unmarshal(scanner.Bytes(), &header); err != nil {
		return nil, err
	}
	if header.Type != "session_meta" {
		return nil, nil
	}
	id := header.Payload.ID
	if id == "" {
		id = CodexNativeFromFilename(strings.TrimSuffix(filepath.Base(path), ".zst"))
	}
	if id == "" {
		return nil, nil
	}
	summary := &Summary{ID: MakeID("codex", id), Agent: "codex", Cwd: header.Payload.Cwd, SourcePath: path,
		Provider: header.Payload.Provider, Model: header.Payload.Model, UpdatedAt: mtime}
	if start := ParseTime(header.Payload.Timestamp); start != nil {
		summary.StartedAt = *start
	}
	// Older rollouts store the model in turn_context rather than session_meta.
	for summary.Model == nil && scanner.Scan() {
		line := scanner.Bytes()
		if !bytes.Contains(line, []byte(`"turn_context"`)) {
			continue
		}
		record, _ := decodeLine(line)
		if record["type"] == "turn_context" {
			summary.Model = codexTurnModel(asMap(record["payload"]))
		}
	}
	return summary, scanner.Err()
}
