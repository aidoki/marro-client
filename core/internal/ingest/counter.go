package ingest

import (
	"sync"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
)

// Keep only recent working state. Never rewrite a growing set of response IDs
// in SQLite. Cold starts, eviction and failed commits fall back to replay.
type counterCache struct {
	mu     sync.Mutex
	recent []counterEntry
}

type counterEntry struct {
	id, path, inode, tail string
	offset                int64
	base                  *adapters.CodexBaseline
}

func (c *counterCache) take(id string, cur *index.SourceCursor, tail string) *adapters.CodexBaseline {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, x := range c.recent {
		if x.id == id {
			c.recent[i].base = nil
			if x.path == cur.SourcePath && x.inode == cur.Inode && x.offset == cur.ByteOffset && x.tail == tail {
				return x.base
			}
			break
		}
	}
	return nil
}

func (c *counterCache) save(id string, cur index.SourceCursor, tail string, base *adapters.CodexBaseline) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, x := range c.recent {
		if x.id == id {
			c.recent = append(c.recent[:i], c.recent[i+1:]...)
			break
		}
	}
	if len(c.recent) == 16 {
		copy(c.recent, c.recent[1:])
		c.recent = c.recent[:15]
	}
	c.recent = append(c.recent, counterEntry{id, cur.SourcePath, cur.Inode, tail, cur.ByteOffset, base})
}
