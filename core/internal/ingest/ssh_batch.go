package ingest

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"marro/core/internal/index"
)

// Batch new files with tar.
// Read the stream in memory, never extract remote archive paths on disk.
func (p *SSHPuller) fetchNewFiles(ctx context.Context, alias string, files []RemoteFileStat) map[string][]byte {
	const maxBytes = 8 << 20
	var total int64
	var args []string
	for _, f := range files {
		if len(args) == 64 || f.Size < 0 || f.Size > maxBytes-total {
			break
		}
		args = append(args, shellQuote(f.Path))
		total += f.Size
	}
	if len(args) < 2 {
		return nil
	}
	// macOS tar otherwise interleaves AppleDouble metadata with the requested
	// files, invalidating the batch and forcing one SSH request per log.
	raw, err := p.runner.Run(ctx, alias, "COPYFILE_DISABLE=1 tar -cf - -- "+strings.Join(args, " "))
	if err != nil {
		return nil
	}
	tr := tar.NewReader(bytes.NewReader(raw))
	out := map[string][]byte{}
	for _, f := range files[:len(args)] {
		h, err := tr.Next()
		if err != nil || h.Typeflag != tar.TypeReg || h.Size != f.Size || strings.TrimPrefix(h.Name, "/") != strings.TrimPrefix(f.Path, "/") {
			return nil
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return nil
		}
		out[f.Path] = body
	}
	return out
}

type tailChunk struct {
	start int64
	data  []byte
}

// Limit each part to its scanned size. A concurrent append cannot shift the
// next part, and a short read invalidates the entire batch before any writes.
func (p *SSHPuller) fetchTails(ctx context.Context, alias string, files []RemoteFileStat, active map[string][]index.SourceCursor, first int) (map[int]tailChunk, int) {
	const maxBytes = 8 << 20
	var cmd strings.Builder
	var total int64
	type part struct {
		i           int
		start, size int64
	}
	var parts []part
	i := first
build:
	for ; i < len(files) && len(parts) < 64; i++ {
		f := files[i]
		for _, c := range active[f.Path] {
			if c.Inode != f.Inode || c.ByteOffset <= 0 || c.ByteOffset >= f.Size || c.SourceKind == "archive" || isCoarseActiveMtime(f.MtimeNs) {
				continue
			}
			var meta remoteCursorMeta
			_ = json.Unmarshal([]byte(c.CursorToken), &meta)
			if meta.RecheckOnce {
				continue
			}
			start := max(0, c.ByteOffset-512)
			n := f.Size - start
			if n > maxBytes {
				continue
			}
			if n > maxBytes-total || cmd.Len() > 64<<10 {
				break build
			}
			fmt.Fprintf(&cmd, "tail -c +%d %s | head -c %d || exit 1\n", start+1, shellQuote(f.Path), n)
			parts = append(parts, part{i, start, n})
			total += n
			break
		}
	}
	if len(parts) < 2 {
		return nil, i
	}
	raw, err := p.runner.Run(ctx, alias, cmd.String())
	if err != nil || int64(len(raw)) != total {
		return nil, i
	}
	out := make(map[int]tailChunk, len(parts))
	for _, part := range parts {
		out[part.i] = tailChunk{part.start, raw[:part.size:part.size]}
		raw = raw[part.size:]
	}
	return out, i
}
