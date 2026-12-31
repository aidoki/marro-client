package ingest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
	"marro/core/internal/outcome"
	"marro/core/internal/source"
)

// SourceRoot describes one agent's root directory to collect from.
type SourceRoot struct {
	HostID string
	Agent  string
	Root   string
	Spec   *source.Definition
}

// permanentFileError marks non-retryable parse/corrupt archive errors so watchers do not spin forever.
type permanentFileError struct{ err error }

func (e permanentFileError) Error() string { return e.err.Error() }
func (e permanentFileError) Unwrap() error { return e.err }

func isRetryableIngestError(err error) bool {
	if err == nil {
		return false
	}
	var perm permanentFileError
	return !errors.As(err, &perm)
}

// FileError records one file that failed ingestion without blocking healthy siblings.
type FileError struct {
	Path      string `json:"path"`
	Error     string `json:"error"`
	Retryable bool   `json:"retryable"`
}

// IngestStats summarizes one ingest pass.
type IngestStats struct {
	FilesMatched int
	FilesScanned int
	FilesUpdated int
	RecordsAdded int
	UsageEvents  int
	Errors       int
	FileErrors   []FileError
}

type cursorState struct {
	Reader       string                    `json:"reader,omitempty"`
	Recount      bool                      `json:"recount,omitempty"`
	TailHash     string                    `json:"tail_hash,omitempty"`
	Seq          int                       `json:"seq,omitempty"`
	PendingCalls []adapters.AgyPendingCall `json:"pending_calls,omitempty"`
}

// Collector manages incremental local ingestion and per-path fsnotify watching.
type Collector struct {
	scanMu           sync.Mutex
	catalog          atomic.Pointer[source.Catalog]
	rootsChanged     chan struct{}
	counters         counterCache
	store            *index.Store
	roots            []SourceRoot
	dynamicDefaults  bool
	loc              *time.Location
	onWatchUpdate    func(ctx context.Context)
	afterRecordsHook func() error // Test-only fault injection hook.
}

// NewCollector creates a local incremental collector.
func NewCollector(store *index.Store, roots []SourceRoot) *Collector {
	return &Collector{
		store:        store,
		roots:        roots,
		rootsChanged: make(chan struct{}, 1),
		loc:          time.Local,
	}
}

// SetDynamicDefaultRoots causes the collector to re-evaluate DefaultLocalRoots on each
// scan/query so newly created provider roots (e.g. T3 Code Antigravity dirs) are picked up
// without restarting marro-core.
func (c *Collector) SetDynamicDefaultRoots(enabled bool) { c.dynamicDefaults = enabled }

func (c *Collector) effectiveRoots() []SourceRoot {
	return c.withExtraRoots(c.baseRoots())
}

// SetOnWatchUpdate runs after watcher deliveries and active-file reconciliation.
// SyncAll is synchronous and its caller owns the refresh.
func (c *Collector) SetOnWatchUpdate(fn func(ctx context.Context)) { c.onWatchUpdate = fn }

// SetAfterRecordsHook sets a test hook injected inside IngestBatch.
func (c *Collector) SetAfterRecordsHook(fn func() error) { c.afterRecordsHook = fn }

type LocalSourcePath struct {
	Client string `json:"client"`
	Path   string `json:"path"`
}

// LocalSourcePaths keeps one entry per watched path, even when multiple
// readers share a database. The display name belongs to the client, not the reader.
func (c *Collector) LocalSourcePaths() []LocalSourcePath {
	roots := c.effectiveRoots()
	out := make([]LocalSourcePath, 0, len(roots))
	seen := map[string]bool{}
	for _, sr := range roots {
		if sr.Root == "" || seen[sr.Root] {
			continue
		}
		seen[sr.Root] = true
		client := sr.Agent
		if sr.Spec != nil {
			client = sr.Spec.Client
		}
		out = append(out, LocalSourcePath{Client: client, Path: sr.Root})
	}
	return out
}

func (c *Collector) Roots() []string {
	paths := c.LocalSourcePaths()
	roots := make([]string, len(paths))
	for i, p := range paths {
		roots[i] = p.Path
	}
	return roots
}

// SyncAll scans all configured roots grouped by (HostID, Agent) so multiple roots for
// the same agent (e.g. dual Antigravity roots) never mark each other's cursors missing.
func (c *Collector) SyncAll(ctx context.Context) (IngestStats, error) {
	c.scanMu.Lock()
	defer c.scanMu.Unlock()
	var stats IngestStats
	now := time.Now().UnixMilli()

	type groupKey struct{ hostID, agent string }
	var groupOrder []groupKey
	grouped := map[groupKey][]SourceRoot{}
	for _, sr := range c.effectiveRoots() {
		if sr.Root == "" {
			continue
		}
		gk := groupKey{hostID: sr.HostID, agent: sr.Agent}
		if _, ok := grouped[gk]; !ok {
			groupOrder = append(groupOrder, gk)
		}
		grouped[gk] = append(grouped[gk], sr)
	}

	hostsSynced := map[string]bool{}
	for _, gk := range groupOrder {
		activeCursors, err := c.store.ListActiveCursors(ctx, gk.hostID, gk.agent)
		if err != nil {
			return stats, err
		}
		activeByPath, replay := groupCursors(activeCursors)

		seenActive := map[string]bool{}
		anyRootExists := false
		var paths []RemoteFileStat
		for _, root := range grouped[gk] {
			if _, err := os.Stat(root.Root); err != nil {
				continue
			}
			anyRootExists = true
			paths = append(paths, discoverAgentFiles(root, root.Root)...)
		}
		stats.FilesMatched += len(paths)
		files := preferredSources(gk.agent, paths)
		if err := c.prepareCopies(ctx, gk.hostID, gk.agent, files, activeCursors, replay); err != nil {
			return stats, err
		}
		for _, file := range files {
			if ctx.Err() != nil {
				return stats, ctx.Err()
			}
			path := file.Path
			stats.FilesScanned++
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			inode := fileInode(info)
			seenActive[path+"\x00"+inode] = true

			for _, prev := range activeByPath[path] {
				if prev.Inode != inode {
					_ = c.store.MarkCursorStatus(ctx, gk.hostID, gk.agent, path, prev.Inode, "rotated")
				}
			}

			updated, recCount, usageCount, err := c.ingestFile(ctx, gk.hostID, gk.agent, path, "", replay[path], file)
			if err != nil {
				stats.Errors++
				if len(stats.FileErrors) < 20 {
					stats.FileErrors = append(stats.FileErrors, FileError{Path: path, Error: err.Error(), Retryable: isRetryableIngestError(err)})
				}
				continue
			}
			if updated {
				stats.FilesUpdated++
				stats.RecordsAdded += recCount
				stats.UsageEvents += usageCount
			}
		}

		// Only after scanning EVERY root for this (host, agent), mark vanished files missing
		// while retaining all previously ingested history.
		if anyRootExists {
			for _, cur := range activeCursors {
				if !seenActive[cur.SourcePath+"\x00"+cur.Inode] {
					_ = c.store.MarkCursorStatus(ctx, gk.hostID, gk.agent, cur.SourcePath, cur.Inode, "missing")
				}
			}
			hostsSynced[gk.hostID] = true
		}
	}

	for hostID := range hostsSynced {
		_ = c.store.SetHostStatus(ctx, hostID, "ok", "", &now)
	}

	return stats, nil
}

// IngestFile ingests a single local or mirrored file incrementally.
// - True append: seeks directly to cur.ByteOffset and reads ONLY new complete lines.
// - Same-length rewrite / truncation / prefix modification: re-reads from offset 0 and upserts in place.
// - Archive (.gz/.zst): decompresses once and skips on unchanged subsequent scans.
func (c *Collector) IngestFile(ctx context.Context, hostID, agent, localPath, canonicalSourcePath string) (bool, int, int, error) {
	return c.ingestFile(ctx, hostID, agent, localPath, canonicalSourcePath, false, RemoteFileStat{})
}

// IngestFileForce forces a full re-parse from offset 0 (used when SSH pull verified byte changes
// even though coarse mtime, size, and trailing 512B hash happen to match).
func (c *Collector) IngestFileForce(ctx context.Context, hostID, agent, localPath, canonicalSourcePath string) (bool, int, int, error) {
	return c.ingestFile(ctx, hostID, agent, localPath, canonicalSourcePath, true, RemoteFileStat{})
}

func (c *Collector) ingestFile(ctx context.Context, hostID, agent, localPath, canonicalSourcePath string, forceReparse bool, file RemoteFileStat) (bool, int, int, error) {
	info, err := os.Stat(localPath)
	if err != nil {
		return false, 0, 0, err
	}
	if !info.Mode().IsRegular() {
		return false, 0, 0, nil
	}
	sourcePath := localPath
	if canonicalSourcePath != "" {
		sourcePath = canonicalSourcePath
	}
	if file.Spec == nil {
		r, _ := bindingForPath(c.localRoots(), hostID, agent, sourcePath)
		file.Spec = r.Spec
	}
	spec := file.Spec
	inode := fileInode(info)
	isArchive := strings.HasSuffix(localPath, ".gz") || strings.HasSuffix(localPath, ".zst")
	sourceKind := "jsonl"
	if isArchive {
		sourceKind = "archive"
	}

	cur, err := c.store.GetCursor(ctx, hostID, agent, sourcePath, inode)
	if err != nil {
		return false, 0, 0, err
	}
	mtimeNs := info.ModTime().UnixNano()
	fileSize := info.Size()

	if (agent == "codex" || agent == "pi") && adapters.IsOrcaJournal(sourcePath) {
		if forceReparse {
			cur = nil
		}
		return c.localOrca(ctx, index.SourceCursor{HostID: hostID, Agent: agent, SourcePath: sourcePath, Inode: inode, FileSize: fileSize, MtimeNs: mtimeNs}, cur)
	}

	if agent == "opencode" {
		return c.ingestOpenCode(ctx, localPath, index.SourceCursor{
			HostID: hostID, Agent: agent, SourcePath: sourcePath, Inode: inode, SourceKind: "sqlite", FileSize: fileSize, MtimeNs: mtimeNs,
		}, cur, forceReparse)
	}

	var prevState cursorState
	if cur != nil && cur.Status != "active" {
		forceReparse = true
	}
	if cur != nil && cur.CursorToken != "" {
		_ = json.Unmarshal([]byte(cur.CursorToken), &prevState)
	}

	if prevState.Reader != spec.Revision() || (prevState.Recount && requiresSnapshot(agent, sourcePath, spec)) {
		forceReparse = true
	}
	if prevState.Recount && !forceReparse && cur.FileSize == fileSize && cur.MtimeNs == mtimeNs && cur.ByteOffset >= fileSize {
		return c.recountUsage(ctx, *cur, localPath)
	}

	// Fast path: unchanged size, mtime, and fully consumed offset (bypassed when forceReparse is set).
	if !forceReparse && cur != nil && cur.FileSize == fileSize && cur.MtimeNs == mtimeNs && cur.ByteOffset >= fileSize {
		hasSubSec := mtimeNs%int64(time.Second) != 0
		recentCoarse := !hasSubSec && time.Since(time.Unix(0, mtimeNs)) <= 2*time.Second
		if !recentCoarse || isArchive {
			return false, 0, 0, nil
		}
		if prevState.TailHash != "" {
			if h, herr := computeTailHash(localPath, cur.ByteOffset); herr == nil && h == prevState.TailHash {
				return false, 0, 0, nil
			}
		}
	}
	if !forceReparse && cur != nil && isArchive && cur.ByteOffset == fileSize && cur.FileSize == fileSize && cur.MtimeNs == mtimeNs {
		return false, 0, 0, nil
	}

	if requiresSnapshot(agent, sourcePath, spec) {
		if spec.Kind() == source.JSONL && fileSize > source.MaxLogBytes {
			return false, 0, 0, permanentFileError{fmt.Errorf("mapped log exceeds 64 MiB")}
		}
		raw, err := readRange(localPath, 0, fileSize)
		if err != nil {
			return false, 0, 0, err
		}
		return c.ingestSnapshot(ctx, index.SourceCursor{HostID: hostID, Agent: agent, SourcePath: sourcePath, Inode: inode, FileSize: fileSize, MtimeNs: mtimeNs}, raw, file)
	}
	native := adapters.NativeIDFromPath(agent, sourcePath)
	if native == "" {
		return false, 0, 0, nil
	}
	previous, skip, err := c.previousSource(ctx, hostID, agent, native, sourcePath)
	if err != nil || skip {
		return false, 0, 0, err
	}
	if agent == "codex" && codexArchive(sourcePath) && !strings.HasSuffix(sourcePath, ".gz") {
		return c.ingestCodexArchive(ctx, localPath, index.SourceCursor{HostID: hostID, Agent: agent, SourcePath: sourcePath, Inode: inode}, info, replacesOrca(agent, previous), spec)
	}

	canonicalID := adapters.MakeHostID(agent, hostID, native)
	checks, err := c.store.Checks(ctx, canonicalID)
	if err != nil {
		return false, 0, 0, err
	}
	forceReparse = forceReparse || checks != nil || (previous != "" && previous != sourcePath)
	var lines [][]byte
	var newOffset int64
	var newLineCount int64
	var startLine int = 1
	var seqOffset int
	var tailHash string
	var parsePath string
	var usagePath string
	var baseline *adapters.CodexBaseline
	var appended bool
	var delta []byte
	var cleanupFiles []string
	defer func() {
		for _, f := range cleanupFiles {
			_ = os.Remove(f)
		}
	}()

	if isArchive {
		lines, _, err = adapters.ReadAllLinesDecompressed(localPath, true)
		if err != nil {
			// Corrupt/invalid archive payload is permanent until the file changes; missing/busy I/O remains retryable.
			if !os.IsNotExist(err) && !os.IsPermission(err) {
				return false, 0, 0, permanentFileError{err: err}
			}
			return false, 0, 0, err
		}
		newOffset = fileSize
		newLineCount = int64(len(lines))
		startLine = 1
		parsePath = localPath
		usagePath = localPath
	} else {
		// Determine whether this is a pure append (O(delta bytes)) vs initial read / rewrite / truncation.
		isPureAppend := false
		if !forceReparse && cur != nil && cur.ByteOffset > 0 && fileSize > cur.ByteOffset && prevState.TailHash != "" {
			if h, herr := computeTailHash(localPath, cur.ByteOffset); herr == nil && h == prevState.TailHash {
				isPureAppend = true
			}
		}

		if isPureAppend {
			appended = true
			if agent == "codex" && !prevState.Recount {
				baseline = c.counters.take(canonicalID, cur, prevState.TailHash)
			}
			deltaRaw, derr := readRange(localPath, cur.ByteOffset, fileSize-cur.ByteOffset)
			if derr != nil {
				return false, 0, 0, derr
			}
			var consumedDelta int64
			lines, consumedDelta, err = adapters.SplitCompleteJSONLLines(deltaRaw, false)
			if err != nil {
				return false, 0, 0, err
			}
			if consumedDelta == 0 || len(lines) == 0 {
				// Only partial trailing bytes appended so far; wait for newline flush.
				return false, 0, 0, nil
			}
			newOffset = cur.ByteOffset + consumedDelta
			startLine = int(cur.LineCount) + 1
			newLineCount = cur.LineCount + int64(len(lines))
			seqOffset = prevState.Seq
			tailHash, _ = computeTailHash(localPath, newOffset)

			tmpDelta, terr := writeTempBytes(deltaRaw[:consumedDelta])
			if terr != nil {
				return false, 0, 0, terr
			}
			cleanupFiles = append(cleanupFiles, tmpDelta)
			parsePath = tmpDelta

			// Both Codex checkpoint formats depend on the previous cumulative counter.
			// The response and matching token_count often arrive in separate notifications.
			delta = deltaRaw[:consumedDelta]
			codexCounter := agent == "codex" && (bytes.Contains(delta, []byte("token_count")) || bytes.Contains(delta, []byte("token_usage_record")))
			claudeFork := agent == "claude" && bytes.Contains(delta, []byte("forkedFrom"))
			if prevState.Recount || (codexCounter && baseline == nil) || claudeFork {
				if newOffset < fileSize && agent != "codex" {
					tmpFull, ferr := copyPrefixTemp(localPath, newOffset)
					if ferr != nil {
						return false, 0, 0, ferr
					}
					cleanupFiles = append(cleanupFiles, tmpFull)
					usagePath = tmpFull
				} else {
					usagePath = localPath
				}
			} else {
				usagePath = tmpDelta
			}
		} else {
			// Full read from offset 0 (initial ingest, truncation, or same-length/in-place rewrite).
			raw, rerr := os.ReadFile(localPath)
			if rerr != nil {
				return false, 0, 0, rerr
			}
			var consumed int64
			lines, consumed, err = adapters.SplitCompleteJSONLLines(raw, false)
			if err != nil {
				return false, 0, 0, err
			}
			if consumed == 0 || len(lines) == 0 {
				return false, 0, 0, nil
			}
			newOffset = consumed
			startLine = 1
			newLineCount = int64(len(lines))
			seqOffset = 0
			tailHash, _ = computeTailHash(localPath, newOffset)

			// If size/offset/hash are identical (e.g. touch without content change), skip re-parse unless forced.
			if !forceReparse && cur != nil && newOffset == cur.ByteOffset && cur.FileSize == fileSize && prevState.TailHash != "" && prevState.TailHash == tailHash {
				fullHash, _ := computeFullPrefixHash(localPath, newOffset)
				if fullHash == prevState.TailHash {
					return false, 0, 0, nil
				}
			}

			if newOffset < fileSize {
				tmpClean, terr := writeTempBytes(raw[:newOffset])
				if terr != nil {
					return false, 0, 0, terr
				}
				cleanupFiles = append(cleanupFiles, tmpClean)
				parsePath = tmpClean
				usagePath = tmpClean
			} else {
				parsePath = localPath
				usagePath = localPath
			}
		}
	}

	if startLine == 1 {
		if err := adapters.CheckFolderLog(spec, native, lines); err != nil {
			return false, 0, 0, permanentFileError{err}
		}
	}
	var initPending []adapters.AgyPendingCall
	if startLine > 1 {
		initPending = prevState.PendingCalls
	}
	sess, nextPending, err := adapters.ParseSessionLinesWithState(agent, native, parsePath, lines, startLine, initPending, info.ModTime(), info.ModTime())
	if err != nil {
		return false, 0, 0, err
	}

	nextStateBytes, _ := json.Marshal(cursorState{
		Reader:       spec.Revision(),
		TailHash:     tailHash,
		Seq:          seqOffset + len(sess.Records),
		PendingCalls: nextPending,
	})

	batch := buildIngestBatch(
		hostID, agent, native, canonicalID, sourcePath, inode, sourceKind,
		newOffset, fileSize, mtimeNs, newLineCount, string(nextStateBytes), seqOffset,
		sess, info.ModTime(),
	)

	var usageFacts []adapters.UsageFact
	var next *adapters.CodexBaseline
	replay := usagePath != parsePath
	if agent == "codex" && !isArchive {
		if baseline != nil {
			usageFacts, next, err = adapters.CodexUsage(bytes.NewReader(delta), native, info.ModTime(), baseline)
			if errors.Is(err, adapters.ErrReprice) {
				replay = true
			}
		}
		if replay || !appended {
			f, e := os.Open(localPath)
			if e != nil {
				return false, 0, 0, e
			}
			usageFacts, next, err = adapters.CodexUsage(io.LimitReader(f, newOffset), native, info.ModTime(), nil)
			f.Close()
		}
	} else {
		usageFacts, err = adapters.ExtractUsageFacts(agent, usagePath, native, info.ModTime())
	}
	if err != nil {
		return false, 0, 0, err
	}
	c.appendUsage(&batch, canonicalID, hostID, agent, usageFacts)
	batch.ReplaceSessionData = !appended && (agent == "agy" || agent == "pi" || replacesOrca(agent, previous))
	if checks != nil || prevState.Recount || replay || (agent == "codex" && !appended && len(usageFacts) > 0) {
		batch.ReplaceUsageFor = canonicalID
	}

	batch.AfterRecordsHook = c.afterRecordsHook
	if err := c.store.IngestBatch(ctx, batch); err != nil {
		return false, 0, 0, err
	}
	if next != nil {
		c.counters.save(canonicalID, batch.Cursors[0], tailHash, next)
	}
	return true, len(batch.Records), len(batch.UsageEvents), nil
}

func (c *Collector) recountUsage(ctx context.Context, cur index.SourceCursor, path string) (bool, int, int, error) {
	native := adapters.NativeIDFromPath(cur.Agent, cur.SourcePath)
	canonical := adapters.MakeHostID(cur.Agent, cur.HostID, native)
	facts, err := adapters.ExtractUsageFacts(cur.Agent, path, native, time.Unix(0, cur.MtimeNs))
	if err != nil {
		return false, 0, 0, err
	}
	return c.commitUsageRecount(ctx, cur, canonical, facts)
}
func (c *Collector) commitUsageRecount(ctx context.Context, cur index.SourceCursor, canonical string, facts []adapters.UsageFact) (bool, int, int, error) {
	var token map[string]json.RawMessage
	if err := json.Unmarshal([]byte(cur.CursorToken), &token); err != nil {
		return false, 0, 0, err
	}
	delete(token, "recount")
	_, modesOnly := token["backfill_modes"]
	delete(token, "backfill_modes")
	b, err := json.Marshal(token)
	if err != nil {
		return false, 0, 0, err
	}
	cur.CursorToken = string(b)
	batch := index.IngestBatch{ReplaceUsageFor: canonical, Cursors: []index.SourceCursor{cur}, AfterRecordsHook: c.afterRecordsHook}
	if modesOnly {
		batch.ReplaceUsageFor = ""
		batch.ModeBackfill = &index.SessionRow{SessionID: canonical, HostID: cur.HostID, Agent: cur.Agent}
	} else if cur.Agent == "codex" || cur.Agent == "claude" {
		session, err := c.store.GetSession(ctx, canonical)
		if err != nil {
			return false, 0, 0, err
		}
		if session != nil {
			batch.Sessions = []index.SessionRow{*session}
		}
	}
	c.appendUsage(&batch, canonical, cur.HostID, cur.Agent, facts)
	if err := c.store.IngestBatch(ctx, batch); err != nil {
		return false, 0, 0, err
	}
	return true, 0, len(facts), nil
}

func (c *Collector) appendUsage(batch *index.IngestBatch, canonicalID, hostID, agent string, usageFacts []adapters.UsageFact) {
	// The label follows the last response, not a settings change with no usage.
	// Keep it on the header so daily retention cannot reorder the latest mode.
	header := batch.ModeBackfill
	if len(batch.Sessions) == 1 {
		header = &batch.Sessions[0]
	}
	if (agent == "codex" || agent == "claude") && len(usageFacts) != 0 && header != nil {
		last := usageFacts[len(usageFacts)-1]
		header.Speed, header.Persistent = last.Speed, last.Persistent
		if last.Speed == "" {
			header.Speed = "standard"
		}
	}
	for _, uf := range usageFacts {
		if uf.Speed == "standard" {
			uf.Speed = ""
		}
		tsMs := uf.Timestamp.UnixMilli()
		dateLocal := uf.Timestamp.In(c.loc).Format(time.DateOnly)
		batch.UsageEvents = append(batch.UsageEvents, index.UsageEventRow{
			UsageEventID:            fmt.Sprintf("%s:%s", canonicalID, uf.DedupKey),
			SessionID:               canonicalID,
			HostID:                  hostID,
			Agent:                   agent,
			Provider:                uf.Provider,
			Model:                   uf.Model,
			Speed:                   uf.Speed,
			TS:                      tsMs,
			DateLocal:               dateLocal,
			TotalTokens:             uf.TotalTokens,
			InputTokens:             uf.InputTokens,
			OutputTokens:            uf.OutputTokens,
			CacheReadTokens:         uf.CacheReadTokens,
			CacheWriteTokens:        uf.CacheWriteTokens,
			ReasoningTokens:         uf.ReasoningTokens,
			InputIncludesCache:      uf.InputIncludesCache,
			OutputIncludesReasoning: uf.OutputIncludesReasoning,
			RecordedCost:            uf.RecordedCost,
			RecordedCurrency:        uf.RecordedCurrency,
		})
	}
}

// Watch runs a per-path fsnotify watcher (kqueue on macOS) with 300ms debounce so
// file writes ingest ONLY the modified files instead of rescanning all root trees.
// For configured roots that do not exist yet at startup, Watch monitors their nearest
// existing ancestor directory and reconciles unmounted roots on creation or tick.
func (c *Collector) Watch(ctx context.Context, reconcileInterval time.Duration) (int, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return 0, err
	}
	var watchMu sync.Mutex
	watchedInodes := map[string]string{}
	mountedRootInodes := map[string]string{}

	removeWatchSubtree := func(prefix string) {
		cleanPrefix := filepath.Clean(prefix)
		watchMu.Lock()
		var toRemove []string
		for p := range watchedInodes {
			if p == cleanPrefix || strings.HasPrefix(p, cleanPrefix+string(filepath.Separator)) {
				toRemove = append(toRemove, p)
			}
		}
		for _, p := range toRemove {
			delete(watchedInodes, p)
		}
		watchMu.Unlock()
		for _, p := range toRemove {
			_ = watcher.Remove(p)
		}
	}

	addWatchDir := func(dir string) bool {
		clean := filepath.Clean(dir)
		info, err := os.Stat(clean)
		if err != nil || !info.IsDir() {
			return false
		}
		ino := fileInode(info)
		watchMu.Lock()
		prevIno, exists := watchedInodes[clean]
		watchMu.Unlock()
		if exists && prevIno == ino {
			return false
		}
		if exists {
			_ = watcher.Remove(clean)
		}
		if watcher.Add(clean) != nil {
			return false
		}
		watchMu.Lock()
		watchedInodes[clean] = ino
		watchMu.Unlock()
		return !exists
	}

	addDirTree := func(root string) int {
		added := 0
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			if addWatchDir(path) {
				added++
			}
			return nil
		})
		return added
	}

	watchNearestAncestor := func(targetRoot string) {
		cur := filepath.Dir(filepath.Clean(targetRoot))
		for cur != "" && cur != "/" && cur != "." {
			if info, err := os.Stat(cur); err == nil && info.IsDir() {
				addWatchDir(cur)
				return
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				return
			}
			cur = parent
		}
	}

	watchedDirs := 0
	for _, sr := range c.localRoots() {
		if sr.Root == "" {
			continue
		}
		clean := filepath.Clean(sr.Root)
		// Always watch nearest existing ancestor so rename/remove+recreate of root itself is detected.
		watchNearestAncestor(clean)
		if info, err := os.Stat(clean); err == nil && info.IsDir() {
			watchedDirs += addDirTree(clean)
			mountedRootInodes[clean] = fileInode(info)
		} else {
			mountedRootInodes[clean] = ""
		}
	}

	go func() {
		defer watcher.Close()
		var mu sync.Mutex
		dirtyPaths := map[string]struct{}{}
		var timer *time.Timer

		flushDirty := func() {
			mu.Lock()
			paths := make([]string, 0, len(dirtyPaths))
			for p := range dirtyPaths {
				paths = append(paths, p)
			}
			clear(dirtyPaths)
			timer = nil
			mu.Unlock()

			anyUpdated := false
			for _, p := range paths {
				sr, p, ok := c.matchRootAndNormalize(p)
				if !ok {
					continue
				}
				if sr.Agent == "opencode" {
					if filepath.Dir(p) != sr.Root {
						continue
					}
					p = strings.TrimSuffix(p, "-wal")
				}
				if !matchesAgentPath(sr.Agent, p, sr.Spec) {
					continue
				}
				if _, err := os.Stat(p); err != nil {
					if cursors, cerr := c.store.ListActiveCursors(ctx, sr.HostID, sr.Agent); cerr == nil {
						for _, cur := range cursors {
							if cur.SourcePath == p {
								_ = c.store.MarkCursorStatus(ctx, sr.HostID, sr.Agent, p, cur.Inode, "missing")
							}
						}
					}
					continue
				}
				if updated, _, _, err := c.ingestNotification(ctx, sr, p); err == nil && updated {
					anyUpdated = true
				}
			}
			if anyUpdated && c.onWatchUpdate != nil {
				c.onWatchUpdate(ctx)
			}
		}

		schedulePath := func(path string) {
			mu.Lock()
			defer mu.Unlock()
			dirtyPaths[path] = struct{}{}
			if timer != nil {
				timer.Reset(300 * time.Millisecond)
				return
			}
			timer = time.AfterFunc(300*time.Millisecond, flushDirty)
		}

		reconcileRoots := func() {
			for _, sr := range c.localRoots() {
				if sr.Root == "" {
					continue
				}
				clean := filepath.Clean(sr.Root)
				watchMu.Lock()
				prevIno := mountedRootInodes[clean]
				watchMu.Unlock()

				info, err := os.Stat(clean)
				if err != nil || !info.IsDir() {
					if prevIno != "" {
						// Root was removed or moved away: invalidate stale watches so recreation remounts cleanly.
						removeWatchSubtree(clean)
						watchMu.Lock()
						mountedRootInodes[clean] = ""
						watchMu.Unlock()
					}
					watchNearestAncestor(clean)
					continue
				}

				curIno := fileInode(info)
				if prevIno == curIno {
					continue
				}
				// Root appeared for the first time OR was replaced with a new directory inode!
				if prevIno != "" {
					removeWatchSubtree(clean)
				}
				watchMu.Lock()
				mountedRootInodes[clean] = curIno
				watchMu.Unlock()
				_ = filepath.WalkDir(clean, func(p string, d fs.DirEntry, werr error) error {
					if werr != nil {
						return nil
					}
					if d.IsDir() {
						addWatchDir(p)
					} else if d.Type().IsRegular() && matchesAgentPath(sr.Agent, p, sr.Spec) {
						schedulePath(p)
					}
					return nil
				})
			}
		}

		if reconcileInterval <= 0 {
			reconcileInterval = 5 * time.Minute
		}
		ticker := time.NewTicker(reconcileInterval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-watcher.Events:
				if !ok {
					return
				}
				if ev.Has(fsnotify.Create) || ev.Has(fsnotify.Rename) || ev.Has(fsnotify.Remove) {
					reconcileRoots()
				}
				if ev.Has(fsnotify.Create) {
					if info, err := os.Stat(ev.Name); err == nil && info.IsDir() {
						if _, underRoot := c.matchRootForPath(ev.Name); underRoot {
							_ = filepath.WalkDir(ev.Name, func(p string, d fs.DirEntry, werr error) error {
								if werr != nil {
									return nil
								}
								if d.IsDir() {
									addWatchDir(p)
								} else if d.Type().IsRegular() {
									schedulePath(p)
								}
								return nil
							})
						}
						continue
					}
				}
				if ev.Has(fsnotify.Write) || ev.Has(fsnotify.Create) || ev.Has(fsnotify.Rename) || ev.Has(fsnotify.Remove) {
					if _, underRoot := c.matchRootForPath(ev.Name); underRoot {
						schedulePath(ev.Name)
					}
				}
			case <-watcher.Errors:
			case <-c.rootsChanged:
				keep := map[string]bool{}
				for _, r := range c.localRoots() {
					keep[filepath.Clean(r.Root)] = true
				}
				for path := range mountedRootInodes {
					if !keep[path] {
						removeWatchSubtree(path)
						delete(mountedRootInodes, path)
					}
				}
				reconcileRoots()
			case <-ticker.C:
				reconcileRoots()
				_, _ = c.ReconcileActive(ctx)
			}
		}
	}()
	return watchedDirs, nil
}

// IngestPaths ingests a specific set of changed paths reported by an external watcher
// (such as macOS native FSEventStream) without scanning full root directory trees.
func (c *Collector) IngestPaths(ctx context.Context, paths []string) (IngestStats, error) {
	roots := c.effectiveRoots()
	var stats IngestStats
	seen := map[string]bool{}
	for _, raw := range paths {
		p := filepath.Clean(raw)
		if p == "" || seen[p] {
			continue
		}
		sr, mappedPath, ok := matchRootIn(roots, p)
		if !ok {
			continue
		}
		p = mappedPath
		if sr.Agent == "opencode" {
			if p != sr.Root && filepath.Dir(p) != sr.Root {
				continue
			}
			p = strings.TrimSuffix(p, "-wal")
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		info, err := os.Stat(p)
		if err != nil {
			if cursors, cerr := c.store.ListActiveCursors(ctx, sr.HostID, sr.Agent); cerr == nil {
				for _, cur := range cursors {
					if cur.SourcePath == p {
						_ = c.store.MarkCursorStatus(ctx, sr.HostID, sr.Agent, p, cur.Inode, "missing")
					}
				}
			}
			continue
		}
		if info.IsDir() {
			for _, f := range preferredSources(sr.Agent, discoverAgentFiles(sr, p)) {
				stats.FilesScanned++
				updated, recs, usages, ierr := c.ingestFile(ctx, sr.HostID, sr.Agent, f.Path, "", false, f)
				if ierr != nil {
					stats.Errors++
					stats.FileErrors = append(stats.FileErrors, FileError{
						Path:      f.Path,
						Error:     ierr.Error(),
						Retryable: isRetryableIngestError(ierr),
					})
					continue
				}
				if updated {
					stats.FilesUpdated++
					stats.RecordsAdded += recs
					stats.UsageEvents += usages
				}
			}
			continue
		}
		if !matchesAgentPath(sr.Agent, p, sr.Spec) {
			continue
		}
		stats.FilesScanned++
		updated, recs, usages, ierr := c.ingestNotification(ctx, sr, p)
		if ierr != nil {
			stats.Errors++
			stats.FileErrors = append(stats.FileErrors, FileError{
				Path:      p,
				Error:     ierr.Error(),
				Retryable: isRetryableIngestError(ierr),
			})
			continue
		}
		if updated {
			stats.FilesUpdated++
			stats.RecordsAdded += recs
			stats.UsageEvents += usages
		}
	}
	if stats.FilesUpdated > 0 && c.onWatchUpdate != nil {
		c.onWatchUpdate(ctx)
	}
	return stats, nil
}

// ReconcileActive stats only currently tracked active cursor files without walking full directory trees.
func (c *Collector) ReconcileActive(ctx context.Context) (IngestStats, error) {
	var stats IngestStats
	seenGroup := map[string]bool{}
	roots := c.effectiveRoots()
	for _, sr := range roots {
		key := sr.HostID + "\x00" + sr.Agent
		if seenGroup[key] {
			continue
		}
		seenGroup[key] = true
		cursors, err := c.store.ListActiveCursors(ctx, sr.HostID, sr.Agent)
		if err != nil {
			return stats, err
		}
		for _, cur := range cursors {
			r, ok := bindingForPath(roots, cur.HostID, cur.Agent, cur.SourcePath)
			if !ok || !matchesAgentPath(cur.Agent, cur.SourcePath, r.Spec) || !r.allowsResolvedPath(cur.SourcePath, "") {
				continue
			}
			stats.FilesScanned++
			info, err := os.Stat(cur.SourcePath)
			if err != nil {
				_ = c.store.MarkCursorStatus(ctx, sr.HostID, sr.Agent, cur.SourcePath, cur.Inode, "missing")
				continue
			}
			if cur.SourceKind != "sqlite" && info.Size() == cur.FileSize && info.ModTime().UnixNano() == cur.MtimeNs && cur.ByteOffset >= info.Size() {
				continue
			}
			if updated, recs, usages, err := c.IngestFile(ctx, sr.HostID, sr.Agent, cur.SourcePath, ""); err == nil && updated {
				stats.FilesUpdated++
				stats.RecordsAdded += recs
				stats.UsageEvents += usages
			}
		}
	}
	if stats.FilesUpdated > 0 && c.onWatchUpdate != nil {
		c.onWatchUpdate(ctx)
	}
	return stats, nil
}

func (c *Collector) matchRootForPath(p string) (SourceRoot, bool) {
	sr, _, ok := c.matchRootAndNormalize(p)
	return sr, ok
}

// matchRootAndNormalize matches path p against configured source roots, handling symlinked paths
// (e.g. macOS FSEventStream emitting /private/var/... when a root is configured under /var/...).
// When matched via a symlinked alias, it returns the path rewritten under sr.Root so cursor keys stay canonical.
func (c *Collector) matchRootAndNormalize(p string) (SourceRoot, string, bool) {
	return matchRootIn(c.effectiveRoots(), p)
}

func matchRootIn(roots []SourceRoot, p string) (SourceRoot, string, bool) {
	cleanP := filepath.Clean(p)
	if db := strings.TrimSuffix(cleanP, "-wal"); adapters.IsOrcaJournal(db) {
		cleanP = db
	}
	resolvedP := resolveExistingAncestor(cleanP)
	bestLen := -1
	var best SourceRoot
	bestPath := cleanP
	for _, sr := range roots {
		if sr.Root == "" {
			continue
		}
		root := filepath.Clean(sr.Root)
		if cleanP == root || strings.HasPrefix(cleanP, root+string(filepath.Separator)) {
			if len(root) > bestLen {
				bestLen = len(root)
				best = sr
				bestPath = cleanP
			}
			continue
		}
		resolvedRoot := resolveExistingAncestor(root)
		if resolvedRoot != "" && (resolvedP == resolvedRoot || strings.HasPrefix(resolvedP, resolvedRoot+string(filepath.Separator))) {
			if len(resolvedRoot) > bestLen {
				bestLen = len(resolvedRoot)
				best = sr
				rel := strings.TrimPrefix(resolvedP, resolvedRoot)
				bestPath = filepath.Clean(root + rel)
			}
		}
	}
	if bestLen >= 0 && !best.allowsResolvedPath(bestPath, resolvedP) {
		return SourceRoot{}, "", false
	}
	return best, bestPath, bestLen >= 0
}

// Keep file notifications and cursor reconciliation within the same bounds as
// WalkDir. A symlink below a selected folder must not add another source.
func (r SourceRoot) allowsResolvedPath(path, resolved string) bool {
	if r.Spec.Revision() == "" {
		return true
	}
	if info, err := os.Lstat(r.Root); err != nil || !info.IsDir() {
		return false
	}
	if resolved == "" {
		resolved = resolveExistingAncestor(path)
	}
	return resolved == resolveExistingAncestor(r.Root)+strings.TrimPrefix(path, r.Root)
}

func resolveExistingAncestor(p string) string {
	clean := filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(r)
	}
	var tail []string
	cur := clean
	for cur != "" && cur != string(filepath.Separator) && cur != "." {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{r}, tail...)
			return filepath.Clean(filepath.Join(parts...))
		}
	}
	return clean
}

func buildIngestBatch(
	hostID, agent, native, canonicalID, sourcePath, inode, sourceKind string,
	byteOffset, fileSize, mtimeNs, lineCount int64,
	cursorToken string, seqOffset int,
	sess *adapters.Session, fallbackTime time.Time,
) index.IngestBatch {
	var batch index.IngestBatch
	startedAt := sess.StartedAt.UnixMilli()
	updatedAt := sess.UpdatedAt.UnixMilli()
	if startedAt <= 0 {
		startedAt = fallbackTime.UnixMilli()
	}
	if updatedAt <= 0 {
		updatedAt = startedAt
	}

	cwd := deref(sess.Cwd)
	repoRoot := cwd
	if !strings.HasPrefix(agent, "custom-") {
		repoRoot = detectRepoRoot(cwd)
	}
	parentID := ""
	if sess.Structure.ParentSessionID != nil {
		parentID = qualifySessionRef(hostID, *sess.Structure.ParentSessionID)
	}
	isSub := sess.Structure.IsSubagent != nil && *sess.Structure.IsSubagent

	// Associate FileTouches per tool_call by CallID first (preserving shared line-level EvidenceID
	// without leaking one tool call's file_path onto sibling tool calls, thinking, or prose).
	touchByCallID := map[string]adapters.FileTouch{}
	touchByEvidence := map[string]adapters.FileTouch{}
	touchByEvidenceCount := map[string]int{}
	for _, ft := range sess.FileTouches {
		if ft.CallID != "" {
			touchByCallID[ft.CallID] = ft
		}
		if ft.EvidenceID != "" {
			touchByEvidence[ft.EvidenceID] = ft
			touchByEvidenceCount[ft.EvidenceID]++
		}
	}

	lastOutcome := inferSessionOutcome(sess.Records)
	batch.Sessions = append(batch.Sessions, index.SessionRow{
		SessionID:       canonicalID,
		HostID:          hostID,
		Agent:           agent,
		NativeID:        native,
		Title:           sess.Title,
		Cwd:             cwd,
		RepoRoot:        repoRoot,
		GitBranch:       deref(sess.GitBranch),
		Provider:        deref(sess.Provider),
		Model:           deref(sess.Model),
		ParentSessionID: parentID,
		IsSubagent:      isSub,
		Role:            sess.Structure.Role(),
		StartedAt:       startedAt,
		UpdatedAt:       updatedAt,
		LastOutcome:     lastOutcome,
		SourcePath:      sourcePath,
	})

	for _, e := range sess.Edges {
		batch.Edges = append(batch.Edges, index.SessionEdgeRow{
			EvidenceID:    fmt.Sprintf("%s:%s", hostID, e.EvidenceID),
			FromSessionID: qualifySessionRef(hostID, e.FromSessionID),
			ToSessionID:   qualifySessionRef(hostID, e.ToSessionID),
			EdgeType:      e.EdgeType,
			Confidence:    e.Confidence,
			TS:            timePtrMs(e.Timestamp),
		})
	}

	seenRecID := map[string]int{}
	for i, r := range sess.Records {
		seq := seqOffset + i
		baseID := r.ID
		if baseID == "" {
			baseID = fmt.Sprintf("seq:%d", seq)
		}
		recID := fmt.Sprintf("%s|%s", canonicalID, baseID)
		seenRecID[recID]++
		if seenRecID[recID] > 1 {
			recID = fmt.Sprintf("%s#%d", recID, seenRecID[recID])
		}
		evID := deref(r.EvidenceID)
		if evID != "" && hostID != "" && hostID != "local" {
			evID = hostID + "|" + evID
		}
		filePath := ""
		changeKind := ""
		if r.Kind == "tool_call" {
			if cid := deref(r.CallID); cid != "" {
				if ft, ok := touchByCallID[cid]; ok {
					filePath = ft.Path
					changeKind = ft.ChangeKind
				}
			} else if evKey := deref(r.EvidenceID); evKey != "" && touchByEvidenceCount[evKey] == 1 {
				if ft, ok := touchByEvidence[evKey]; ok {
					filePath = ft.Path
					changeKind = ft.ChangeKind
				}
			}
		}
		content := r.Content
		isErr := outcome.ClassifyTestOutput(r.Kind, r.Kind == "error", content) == "failed"
		batch.Records = append(batch.Records, index.RecordRow{
			Overview:     index.ProjectOverview(r.Kind, deref(r.ToolName), r.ToolInput, r.ToolSchema, r.CallID),
			RecordID:     recID,
			EvidenceID:   evID,
			SessionID:    canonicalID,
			HostID:       hostID,
			Seq:          seq,
			Kind:         r.Kind,
			Role:         r.Role,
			ToolName:     deref(r.ToolName),
			Content:      content,
			TS:           timePtrMs(r.Timestamp),
			IsError:      isErr,
			FilePath:     filePath,
			ChangeKind:   changeKind,
			SourcePath:   sourcePath,
			SourceCursor: fmt.Sprintf("seq:%d", seq),
		})
	}

	batch.Cursors = append(batch.Cursors, index.SourceCursor{
		HostID:      hostID,
		Agent:       agent,
		SourcePath:  sourcePath,
		Inode:       inode,
		SourceKind:  sourceKind,
		ByteOffset:  byteOffset,
		FileSize:    fileSize,
		MtimeNs:     mtimeNs,
		CursorToken: cursorToken,
		LineCount:   lineCount,
		Status:      "active",
		UpdatedAt:   time.Now().UnixMilli(),
	})

	return batch
}

func discoverAgentFiles(sr SourceRoot, root string) []RemoteFileStat {
	agent := sr.Agent
	if agent == "opencode" {
		path := filepath.Join(root, openCodeFilename())
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return []RemoteFileStat{{Path: path, Spec: sr.Spec}}
		}
		return nil
	}
	var out []RemoteFileStat
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == root {
				return filepath.SkipAll
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		if matchesAgentPath(agent, path, sr.Spec) {
			out = append(out, RemoteFileStat{Path: path, Spec: sr.Spec})
		}
		return nil
	})
	return out
}

func readRange(path string, offset, length int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	buf := make([]byte, length)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return nil, err
	}
	return buf[:n], nil
}

func computeTailHash(path string, endOffset int64) (string, error) {
	if endOffset <= 0 {
		return "", nil
	}
	start := max(int64(0), endOffset-512)
	buf, err := readRange(path, start, endOffset-start)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:12]), nil
}

func computeFullPrefixHash(path string, endOffset int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.CopyN(h, f, endOffset); err != nil && err != io.EOF {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)[:12]), nil
}

func writeTempBytes(data []byte) (string, error) {
	tmp, err := os.CreateTemp("", "marro-delta-*.jsonl")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}

func copyPrefixTemp(path string, n int64) (string, error) {
	tmp, err := os.CreateTemp("", "marro-prefix-*.jsonl")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	src, err := os.Open(path)
	if err != nil {
		_ = tmp.Close()
		_ = os.Remove(name)
		return "", err
	}
	_, copyErr := io.CopyN(tmp, src, n)
	_ = src.Close()
	closeErr := tmp.Close()
	if copyErr != nil {
		_ = os.Remove(name)
		return "", copyErr
	}
	if closeErr != nil {
		_ = os.Remove(name)
		return "", closeErr
	}
	return name, nil
}

func fileInode(info os.FileInfo) string {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	}
	return fmt.Sprintf("sz:%d", info.Size())
}

func qualifySessionRef(hostID, ref string) string {
	if hostID == "" || hostID == "local" || ref == "" {
		return ref
	}
	parsed, err := adapters.ParseID(ref)
	if err != nil {
		return ref
	}
	if parsed.Host != "" {
		return ref
	}
	return adapters.MakeHostID(parsed.Agent, hostID, parsed.Native)
}

func detectRepoRoot(cwd string) string {
	if cwd == "" {
		return ""
	}
	cur := filepath.Clean(cwd)
	for {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return filepath.Clean(cwd)
}

func inferSessionOutcome(records []adapters.Record) string {
	res := "unknown"
	for _, r := range records {
		switch outcome.ClassifyTestOutput(r.Kind, r.Kind == "error", r.Content) {
		case "failed":
			res = "error"
		case "passed":
			res = "ok"
		default:
			if r.Kind == "message" && r.Role == "assistant" && res == "unknown" {
				res = "ok"
			}
		}
	}
	return res
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func timePtrMs(t *time.Time) *int64 {
	if t == nil || t.IsZero() {
		return nil
	}
	v := t.UnixMilli()
	return &v
}
