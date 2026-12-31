package adapters

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

// UsageFact is one deduplicated raw usage event emitted by an adapter source.
type UsageFact struct {
	Speed                   string
	Persistent              bool
	TotalTokens             *int64
	DedupKey                string
	Provider                string
	Model                   string
	Timestamp               time.Time
	InputTokens             *int64
	OutputTokens            *int64
	CacheReadTokens         *int64
	CacheWriteTokens        *int64
	ReasoningTokens         *int64
	InputIncludesCache      *bool
	OutputIncludesReasoning *bool
	RecordedCost            *float64
	RecordedCurrency        string
}

// MakeHostID returns the canonical session id for a local or remote host.
func MakeHostID(agent, hostID, native string) string {
	if hostID == "" || hostID == "local" {
		return MakeID(agent, native)
	}
	return fmt.Sprintf("%s:host=%s:%s", agent, hostID, native)
}

// NativeIDFromPath derives the provider native session id from a session file path.
func NativeIDFromPath(agent, path string) string {
	base := filepath.Base(path)
	base = strings.TrimSuffix(base, ".gz")
	base = strings.TrimSuffix(base, ".zst")
	switch agent {
	case "codex":
		if id := CodexNativeFromFilename(base); id != "" {
			return id
		}
		return strings.TrimSuffix(base, ".jsonl")
	case "pi":
		if m := piFilename.FindStringSubmatch(base); m != nil {
			return m[2]
		}
		return strings.TrimSuffix(base, ".jsonl")
	case "agy":
		// <brain>/<native>/.system_generated/logs/transcript[_full].jsonl
		dir := filepath.Dir(path)
		if filepath.Base(dir) == "logs" {
			parent := filepath.Dir(dir)
			if filepath.Base(parent) == ".system_generated" {
				return filepath.Base(filepath.Dir(parent))
			}
		}
		return strings.TrimSuffix(base, ".jsonl")
	default:
		return strings.TrimSuffix(base, ".jsonl")
	}
}

// ReadAllLinesDecompressed reads complete JSONL lines from a plain, .gz, or .zst file.
// Incomplete trailing bytes without a newline are excluded unless includePartial is true.
func ReadAllLinesDecompressed(path string, includePartial bool) ([][]byte, int64, error) {
	return readLines(path, includePartial, 0)
}

// ReadTrajectoryFile does not perform discovery or read unrelated title databases.
func ReadTrajectoryFile(agent, native, path string) (*Session, error) {
	return ReadMatchingTrajectory(agent, native, path, nil)
}

func ReadMatchingTrajectory(agent, native, path string, matchLegacy func(id, body string) bool) (*Session, error) {
	archived := strings.HasSuffix(path, ".gz") || strings.HasSuffix(path, ".zst")
	const limit = 64 << 20
	if !archived {
		if info, err := os.Stat(path); err == nil && info.Size() > limit {
			return nil, fmt.Errorf("trajectory source exceeds read limit")
		}
	}
	lines, _, err := readLines(path, archived, limit)
	if err != nil {
		return nil, err
	}
	return TrajectoryFromLines(agent, native, path, lines, matchLegacy)
}
func TrajectoryFromLines(agent, native, path string, lines [][]byte, matchLegacy func(string, string) bool) (*Session, error) {
	if agent == "codex" {
		return parseCodex(native, &sourceFile{Path: path, Lines: lines}, nil), nil
	}
	if agent == "agy" && matchLegacy != nil {
		sess, _ := (Agy{}).parseSessionFile(native, &sourceFile{Path: path, Lines: lines, matchLegacy: matchLegacy}, agyReadSessionMeta(path, native), nil)
		return sess, nil
	}
	return ParseSessionLines(agent, native, path, lines, time.Time{}, time.Time{})
}

func readLines(path string, includePartial bool, limit int64) ([][]byte, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	return decodeSource(path, f, limit, includePartial)
}
func RemoteLines(path string, data []byte) ([][]byte, int64, error) {
	if !strings.HasSuffix(path, ".gz") && !strings.HasSuffix(path, ".zst") {
		return SplitCompleteJSONLLines(data, false)
	}
	return decodeSource(path, bytes.NewReader(data), 256<<20, true)
}
func decodeSource(path string, f io.Reader, limit int64, includePartial bool) ([][]byte, int64, error) {
	var r io.Reader = f
	switch {
	case strings.HasSuffix(path, ".gz"):
		gz, err := gzip.NewReader(f)
		if err != nil {
			return nil, 0, err
		}
		defer gz.Close()
		r = gz
	case strings.HasSuffix(path, ".zst"):
		dec, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, 0, err
		}
		defer dec.Close()
		r = dec
	}

	if limit > 0 {
		r = io.LimitReader(r, limit+1)
	}
	data, err := io.ReadAll(r)
	if limit > 0 && int64(len(data)) > limit {
		return nil, 0, fmt.Errorf("trajectory source exceeds read limit")
	}
	if err != nil {
		return nil, 0, err
	}
	return SplitCompleteJSONLLines(data, includePartial)
}

// SplitCompleteJSONLLines splits raw bytes into JSONL lines (preserving blank-line slots so
// absolute 1-indexed source line numbers stay exact) and returns the consumed byte length.
// When includePartial is false, trailing bytes without a terminating '\n' are NOT consumed so
// incremental readers resume cleanly once the writer finishes flushing the line.
func SplitCompleteJSONLLines(data []byte, includePartial bool) ([][]byte, int64, error) {
	if len(data) == 0 {
		return nil, 0, nil
	}
	consumed := int64(len(data))
	slice := data
	if !includePartial {
		lastNL := bytes.LastIndexByte(data, '\n')
		if lastNL < 0 {
			return nil, 0, nil
		}
		consumed = int64(lastNL + 1)
		slice = data[:consumed]
	}
	// Strip the single final newline produced by complete-line framing, while keeping
	// any earlier blank lines intact so line numbers match exact source line indices.
	trimmed := bytes.TrimSuffix(slice, []byte("\n"))
	rawLines := bytes.Split(trimmed, []byte("\n"))
	lines := make([][]byte, 0, len(rawLines))
	for _, line := range rawLines {
		if len(bytes.TrimSpace(line)) > 0 {
			lines = append(lines, bytes.TrimRight(line, "\r"))
		} else {
			lines = append(lines, nil)
		}
	}
	return lines, consumed, nil
}

// ParseSessionLines parses complete JSONL lines starting at absolute 1-indexed line 1.
func ParseSessionLines(agent, native, sourcePath string, lines [][]byte, mtime, ctime time.Time) (*Session, error) {
	return ParseSessionLinesAt(agent, native, sourcePath, lines, 1, mtime, ctime)
}

// ParseSessionLinesAt parses complete JSONL lines starting at 1-indexed absolute source line startLine
// so incremental batches emit identical record_id and evidence_id values to full-file replay.
func ParseSessionLinesAt(agent, native, sourcePath string, lines [][]byte, startLine int, mtime, ctime time.Time) (*Session, error) {
	sess, _, err := ParseSessionLinesWithState(agent, native, sourcePath, lines, startLine, nil, mtime, ctime)
	return sess, err
}

// ParseSessionLinesWithState parses complete JSONL lines at absolute startLine while carrying
// cross-batch AgyPendingCall state so tool results in subsequent incremental chunks keep tool_name/call_id.
func ParseSessionLinesWithState(agent, native, sourcePath string, lines [][]byte, startLine int, pending []AgyPendingCall, mtime, ctime time.Time) (*Session, []AgyPendingCall, error) {
	if startLine <= 0 {
		startLine = 1
	}
	sf := &sourceFile{
		Path:      sourcePath,
		Mtime:     mtime.UTC(),
		Ctime:     ctime.UTC(),
		StartLine: startLine,
		Lines:     lines,
	}
	switch agent {
	case "pi":
		return (Pi{}).parse(native, sf), nil, nil
	case "claude":
		return (Claude{}).parse(native, sf), nil, nil
	case "codex":
		return (Codex{}).parse(native, sf), nil, nil
	case "agy":
		meta := agyReadSessionMeta(sourcePath, native)
		sess, nextPending := (Agy{}).parseSessionFile(native, sf, meta, pending)
		return sess, nextPending, nil
	default:
		return nil, nil, fmt.Errorf("unsupported incremental agent: %s", agent)
	}
}

// ExtractUsageFacts runs the battle-tested adapters/usage.go deduplication and cumulative-diff
// logic against a plain, .gz, or .zst file and emits normalized per-event UsageFacts.
func ExtractUsageFacts(agent, path, native string, fallbackTime time.Time) ([]UsageFact, error) {
	actualPath := path
	if strings.HasSuffix(path, ".gz") {
		lines, _, err := ReadAllLinesDecompressed(path, true)
		if err != nil {
			return nil, err
		}
		tmp, err := os.CreateTemp("", "marro-usage-*.jsonl")
		if err != nil {
			return nil, err
		}
		actualPath = tmp.Name()
		defer os.Remove(actualPath)
		for _, l := range lines {
			if len(l) == 0 {
				continue
			}
			_, _ = tmp.Write(l)
			_, _ = tmp.WriteString("\n")
		}
		_ = tmp.Close()
	}

	return usageFacts(agent, fallbackTime, func(collect func([]usageSample)) (TokenUsage, error) {
		return readUsageChecked(agent, actualPath, native, collect)
	})
}
func RemoteUsage(agent, native string, raw []byte, mtime time.Time) ([]UsageFact, error) {
	return usageFacts(agent, mtime, func(collect func([]usageSample)) (TokenUsage, error) {
		return usageFromReader(agent, native, bytes.NewReader(raw), collect)
	})
}
func usageFacts(agent string, fallbackTime time.Time, read func(func([]usageSample)) (TokenUsage, error)) ([]UsageFact, error) {
	var inInclCache, outInclReason *bool
	switch agent {
	case "codex":
		inInclCache = ptr(true)
		outInclReason = ptr(true)
	case "claude", "pi":
		inInclCache = ptr(false)
		outInclReason = ptr(true)
	case "agy", "dsh", "opencode":
		inInclCache = ptr(false)
	}

	var out []UsageFact
	seenKey := map[string]int{}
	collect := func(samples []usageSample) {
		for idx, s := range samples {
			ts := fallbackTime
			if s.at != nil && !s.at.IsZero() {
				ts = s.at.UTC()
			}
			prov := ""
			if s.provider != nil {
				prov = *s.provider
			}
			model := ""
			if s.model != nil {
				model = *s.model
			}
			var cost *float64
			var currency string
			if v, ok := s.estimate["total"]; ok {
				c := v
				cost = &c
				currency = "USD"
			}
			var baseKey string
			if s.id != "" {
				// Use provider's stable identity (e.g. Claude message.id, Codex response_id/ckpt, Agy step_index)
				// so revised token counts for the same message overwrite in place instead of double-counting.
				baseKey = "id:" + s.id
			} else {
				baseKey = usageSampleFingerprint(idx, ts, prov, model, s)
			}
			seenKey[baseKey]++
			key := baseKey
			if seenKey[baseKey] > 1 {
				key = fmt.Sprintf("%s#%d", baseKey, seenKey[baseKey])
			}
			out = append(out, UsageFact{
				Speed:                   s.speed,
				Persistent:              s.persistent,
				DedupKey:                key,
				Provider:                prov,
				Model:                   model,
				Timestamp:               ts,
				TotalTokens:             copyInt64(s.total),
				InputTokens:             copyInt64(s.in),
				OutputTokens:            copyInt64(s.out),
				CacheReadTokens:         copyInt64(s.cacheRead),
				CacheWriteTokens:        copyInt64(s.cacheWrite),
				ReasoningTokens:         copyInt64(s.reasoning),
				InputIncludesCache:      inInclCache,
				OutputIncludesReasoning: outInclReason,
				RecordedCost:            cost,
				RecordedCurrency:        currency,
			})
		}
	}
	_, err := read(collect)
	return out, err
}

func usageSampleFingerprint(idx int, ts time.Time, prov, model string, s usageSample) string {
	val := func(p *int64) string {
		if p == nil {
			return "-"
		}
		return fmt.Sprintf("%d", *p)
	}
	raw := fmt.Sprintf("%d|%d|%s|%s|%s|%s|%s|%s|%s",
		idx, ts.UnixMilli(), prov, model,
		val(s.in), val(s.out), val(s.cacheRead), val(s.cacheWrite), val(s.reasoning),
	)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:12])
}

func copyInt64(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
