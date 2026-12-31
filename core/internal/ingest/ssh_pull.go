package ingest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"marro/core/internal/adapters"
	"marro/core/internal/i18n"
	"marro/core/internal/index"
	"marro/core/internal/source"
)

// SSHRunner executes read-only commands on a remote host via system ssh.
type SSHRunner interface {
	Run(ctx context.Context, sshAlias string, remoteCmd string) ([]byte, error)
}

// SystemSSHRunner invokes /usr/bin/ssh reusing ~/.ssh/config, ssh-agent, and ControlMaster.
type SystemSSHRunner struct {
	ControlDir string
}

func (r SystemSSHRunner) Run(ctx context.Context, sshAlias string, remoteCmd string) ([]byte, error) {
	controlDir := r.ControlDir
	if controlDir == "" {
		home, _ := os.UserHomeDir()
		controlDir = filepath.Join(home, ".marro", "run")
	}
	_ = os.MkdirAll(controlDir, 0o700)
	controlPath := filepath.Join(controlDir, "ssh-%C")

	cmd := exec.CommandContext(ctx, "ssh",
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=5",
		"-o", "ServerAliveInterval=10",
		"-o", "ServerAliveCountMax=3",
		"-C",
		"-o", "ControlMaster=auto",
		"-o", "ControlPath="+controlPath,
		"-o", "ControlPersist=120",
		"--", sshAlias,
		remoteCmd,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.Bytes(), fmt.Errorf("ssh %s: %s", sshAlias, msg)
	}
	return stdout.Bytes(), nil
}

// RemoteTarget defines one SSH host and the remote agent roots to pull read-only.
type RemoteTarget struct {
	DiscoverSources bool              `json:"discover_sources,omitempty"`
	HostID          string            `json:"host_id"`
	Label           string            `json:"label"`
	SSHAlias        string            `json:"ssh_alias"`
	Agents          map[string]string `json:"agents"` // agent -> remote path (supports ~/...)
}

// RemoteFileStat describes one remote file entry returned by inventory probing.
type RemoteFileStat struct {
	root      string
	inventory map[string]*source.Definition
	Spec      *source.Definition
	Inode     string
	Size      int64
	MtimeNs   int64
	Path      string
}

type remoteCursorMeta struct {
	Root        string      `json:"root,omitempty"`
	Session     string      `json:"session,omitempty"`
	Reader      string      `json:"reader,omitempty"`
	State       cursorState `json:"parser"`
	Recount     bool        `json:"recount,omitempty"`
	ContentHash string      `json:"content_hash,omitempty"`
	RecheckOnce bool        `json:"recheck_once,omitempty"`
}

func isCoarseActiveMtime(mtimeNs int64) bool {
	if mtimeNs <= 0 || mtimeNs%int64(time.Second) != 0 {
		return false
	}
	diff := time.Since(time.Unix(0, mtimeNs))
	return diff >= -2*time.Second && diff <= 5*time.Second
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

// RemoteSQLiteProbe checks main DB and -wal/-shm metadata together so WAL writes are never missed.
type RemoteSQLiteProbe struct {
	MainMtimeNs int64
	MainSize    int64
	WalMtimeNs  int64
	WalSize     int64
}

// SSHPuller performs zero-install read-only incremental collection from SSH hosts into a local mirror
// and delegates parsing/storage to the exact same Collector pipeline as local files.
type SSHPuller struct {
	store           *index.Store
	collector       *Collector
	mirrorDir       string
	runner          SSHRunner
	OnProgress      func(context.Context)
	onIngested      func(ctx context.Context)
	onStatusChanged func(ctx context.Context, hostID, prevStatus, nextStatus string)
}

// NewSSHPuller creates a lightweight read-only SSH puller.
func NewSSHPuller(store *index.Store, collector *Collector, mirrorDir string, runner SSHRunner) *SSHPuller {
	if runner == nil {
		runner = SystemSSHRunner{}
	}
	return &SSHPuller{
		store:     store,
		collector: collector,
		mirrorDir: mirrorDir,
		runner:    runner,
	}
}

// SetOnIngested registers a post-commit hook fired whenever remote pull ingests new data.
func (p *SSHPuller) SetOnIngested(fn func(ctx context.Context)) { p.onIngested = fn }

// SetOnStatusChanged registers a hook fired whenever a host transitions status (e.g. ok <-> offline/error).
func (p *SSHPuller) SetOnStatusChanged(fn func(ctx context.Context, hostID, prevStatus, nextStatus string)) {
	p.onStatusChanged = fn
}

// PullHost incrementally syncs all configured agents on one SSH host.
// Handles pure append (with 512-byte overlap prefix verification), same-length / in-place rewrite,
// parse errors (never marked ok), and status transition notifications even with 0 new files.
func (p *SSHPuller) PullHost(ctx context.Context, target RemoteTarget) (stats IngestStats, pullErr error) {
	if strings.TrimSpace(target.HostID) == "" || strings.EqualFold(strings.TrimSpace(target.HostID), "local") {
		return stats, fmt.Errorf("invalid remote host_id %q: reserved for local host", target.HostID)
	}
	prevStatus := p.currentHostStatus(ctx, target.HostID)
	_ = p.store.UpsertHost(ctx, index.Host{
		HostID:   target.HostID,
		Label:    target.Label,
		Kind:     "ssh",
		SSHAlias: target.SSHAlias,
		Enabled:  true,
		Status:   "unknown",
	})

	started := time.Now()
	lastReport := started
	progress := func(c context.Context) {
		_, _ = p.store.DB().ExecContext(c, `INSERT OR REPLACE INTO remote_progress(host_id,attempted_at,scanned,updated,records) VALUES(?,?,?,?,?)`,
			target.HostID, started.UnixMilli(), stats.FilesScanned, stats.FilesUpdated, stats.RecordsAdded)
	}
	_ = p.store.SetHostStatus(ctx, target.HostID, "syncing", "", nil)
	progress(ctx)
	if p.OnProgress != nil {
		p.OnProgress(ctx)
	}
	finished := false
	finishStatus := func(nextStatus, errMsg string, syncedAt *int64) {
		// Use a detached short context so a timed-out SSH command still persists offline status cleanly.
		statusCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		finished = true
		if ctx.Err() == context.DeadlineExceeded {
			nextStatus = "offline"
			errMsg = fmt.Sprintf(i18n.Text("SSH 采集超时（%.0f 秒），已提交的记录会保留，下次继续", "SSH sync timed out after %.0f seconds. Saved records are kept. Sync will resume next time."), time.Since(started).Seconds())
			syncedAt = nil
		}
		progress(statusCtx)
		_ = p.store.SetHostStatus(statusCtx, target.HostID, nextStatus, errMsg, syncedAt)
		if nextStatus != prevStatus && p.onStatusChanged != nil {
			p.onStatusChanged(statusCtx, target.HostID, prevStatus, nextStatus)
		}
	}

	defer func() {
		if !finished && pullErr != nil {
			finishStatus("error", pullErr.Error(), nil)
		}
		if p.OnProgress != nil {
			p.OnProgress(context.WithoutCancel(ctx))
		}
	}()
	inventory, err := p.pullPeer(ctx, target, &stats, progress)
	if inventory == nil || err != nil {
		if err != nil {
			finishStatus("offline", err.Error(), nil)
		} else {
			now := time.Now().UnixMilli()
			finishStatus("ok", "", &now)
		}
		if stats.FilesUpdated > 0 && p.onIngested != nil {
			p.onIngested(ctx)
		}
		return stats, err
	}
	var firstIngestErr error
	// Process Pi and OpenCode before the typically larger transcript archives.
	agents := make([]string, 0, len(target.Agents))
	for agent := range target.Agents {
		agents = append(agents, agent)
	}
	for agent := range inventory {
		if _, ok := target.Agents[agent]; !ok && !strings.HasPrefix(agent, orcaJournalFiles) {
			agents = append(agents, agent)
		}
	}
	priority := map[string]int{"pi": 0, "opencode": 1, "codex": 2, "claude": 3, "agy": 4}
	sort.Slice(agents, func(i, j int) bool { return priority[agents[i]] < priority[agents[j]] })
	for _, agent := range agents {
		remoteRoot := target.Agents[agent]
		if agent == "opencode" {
			if err := p.pullOpenCode(ctx, target, remoteRoot, &stats); err != nil {
				stats.Errors++
				if firstIngestErr == nil {
					firstIngestErr = err
				}
			}
			continue
		}
		files := inventory[agent]
		activeCursors, err := p.store.ListActiveCursors(ctx, target.HostID, agent)
		if err != nil {
			return stats, err
		}
		activeByPath, replay := groupCursors(activeCursors)
		if err := p.collector.prepareCopies(ctx, target.HostID, agent, files, activeCursors, replay); err != nil {
			return stats, err
		}
		seen := map[string]bool{}

		sort.SliceStable(files, func(i, j int) bool { return files[i].MtimeNs > files[j].MtimeNs })
		var batch map[string][]byte
		var tails map[int]tailChunk
		var nextBatch int
		for i, rf := range files {
			if rf.Spec.Kind() == source.JSONL && rf.Size > source.MaxLogBytes {
				stats.Errors++
				if firstIngestErr == nil {
					firstIngestErr = fmt.Errorf("mapped log exceeds 64 MiB")
				}
				continue
			}
			if time.Since(lastReport) >= 3*time.Second {
				progress(ctx)
				if p.OnProgress != nil {
					p.OnProgress(ctx)
				}
				lastReport = time.Now()
			}
			stats.FilesScanned++
			seen[rf.Path+"\x00"+rf.Inode] = true

			for _, prev := range activeByPath[rf.Path] {
				if prev.Inode != rf.Inode {
					_ = p.store.MarkCursorStatus(ctx, target.HostID, agent, rf.Path, prev.Inode, "rotated")
				}
			}

			cur, err := p.store.GetCursor(ctx, target.HostID, agent, rf.Path, rf.Inode)
			if err != nil {
				return stats, err
			}
			reactivate := cur != nil && (cur.Status != "active" || replay[rf.Path])
			if reactivate {
				cur = nil
			}
			var rMeta remoteCursorMeta
			if cur != nil && cur.CursorToken != "" {
				_ = json.Unmarshal([]byte(cur.CursorToken), &rMeta)
			}
			if cur != nil && (rMeta.Reader != rf.Spec.Revision() || rMeta.Root != rf.root) {
				reactivate, cur, rMeta = true, nil, remoteCursorMeta{}
			}

			// Pending coarse one-shot recheck takes precedence over both fast-skip AND incremental append,
			// so a same-second front rewrite followed by an append still gets a single full verification.
			pendingRecheck := cur != nil && (rMeta.RecheckOnce || isCoarseActiveMtime(rf.MtimeNs))
			if cur != nil && cur.FileSize == rf.Size && cur.MtimeNs == rf.MtimeNs && cur.ByteOffset >= rf.Size {
				if !pendingRecheck && !rMeta.Recount {
					continue
				}
				if !p.store.CompactRecords() && !pendingRecheck && rMeta.Recount && !requiresSnapshot(agent, rf.Path, rf.Spec) {
					mirror := p.mirrorFilePath(target.HostID, agent, rf.Path, rf.Inode)
					if info, err := os.Stat(mirror); err == nil && info.Size() == rf.Size && info.ModTime().UnixNano() == rf.MtimeNs {
						_, _, n, err := p.collector.recountUsage(ctx, *cur, mirror)
						if err != nil {
							return stats, err
						}
						stats.FilesUpdated++
						stats.UsageEvents += n
						continue
					}
				}
			}

			mirrorPath := p.mirrorFilePath(target.HostID, agent, rf.Path, rf.Inode)
			compact := p.store.CompactRecords()
			var data []byte
			var overlapSize int64
			if !compact {
				if err := os.MkdirAll(filepath.Dir(mirrorPath), 0o755); err != nil {
					return stats, err
				}

			}
			isArchive := strings.HasSuffix(rf.Path, ".gz") || strings.HasSuffix(rf.Path, ".zst")
			needCoarseHash := !isArchive && (isCoarseActiveMtime(rf.MtimeNs) || pendingRecheck)
			// Only attempt incremental append when no pending coarse recheck is active AND remote file grew.
			fetched := false
			forceReparse := rMeta.Recount || reactivate
			var latestContentHash string
			if !isArchive && !pendingRecheck && !requiresSnapshot(agent, rf.Path, rf.Spec) && cur != nil && cur.ByteOffset > 0 && rf.Size > cur.ByteOffset {
				canAppend := rMeta.State.TailHash != "" && !rMeta.Recount
				if !compact {
					info, e := os.Stat(mirrorPath)
					canAppend = e == nil && info.Size() >= cur.ByteOffset
				}
				if compact && canAppend {
					id := adapters.MakeHostID(agent, target.HostID, adapters.NativeIDFromPath(agent, rf.Path))
					checks, err := p.store.Checks(ctx, id)
					if err != nil {
						return stats, err
					}
					canAppend = checks == nil
				}
				if canAppend {
					overlap := min(cur.ByteOffset, int64(512))
					probeStart := cur.ByteOffset - overlap
					if i >= nextBatch {
						tails, nextBatch = p.fetchTails(ctx, target.SSHAlias, files, activeByPath, i)
					}
					part, ok := tails[i]
					raw := part.data
					if !ok || part.start != probeStart {
						raw, err = p.fetchRemoteBytes(ctx, target.SSHAlias, rf.Path, probeStart)
					}
					if err != nil {
						finishStatus("offline", err.Error(), nil)
						return stats, err
					}
					if compact {
						if int64(len(raw)) >= overlap && sha256Hex(raw[:overlap]) == rMeta.State.TailHash {
							data, overlapSize, fetched = raw, overlap, true
						}
					} else {
						localTail, lerr := readRange(mirrorPath, probeStart, overlap)
						if lerr == nil && int64(len(raw)) >= overlap && bytes.Equal(raw[:overlap], localTail) {
							if err := writeMirrorChunk(mirrorPath, cur.ByteOffset, raw[overlap:]); err != nil {
								return stats, err
							}
							fetched = true
						}
					}
				}
			}
			if !fetched {
				if cur == nil && batch[rf.Path] == nil {
					end := i + 1
					for end < len(files) && end-i < 64 && len(activeByPath[files[end].Path]) == 0 {
						end++
					}
					batch = p.fetchNewFiles(ctx, target.SSHAlias, files[i:end])
				}
				chunk, ok := batch[rf.Path]
				if !ok {
					chunk, err = p.fetchRemoteBytes(ctx, target.SSHAlias, rf.Path, 0)
				}
				if err != nil {
					finishStatus("offline", err.Error(), nil)
					return stats, err
				}
				if needCoarseHash {
					latestContentHash = sha256Hex(chunk)
				}
				// Compare against DB-committed ContentHash (never just mirror file bytes, so retries after
				// an interrupted/failed ingest still re-run). If unchanged on a coarse recheck, clear RecheckOnce and skip.
				if !rMeta.Recount && pendingRecheck && cur.FileSize == rf.Size && cur.ByteOffset >= rf.Size && rMeta.ContentHash != "" && latestContentHash == rMeta.ContentHash {
					nextRecheck := isCoarseActiveMtime(rf.MtimeNs)
					if compact {
						if rMeta.RecheckOnce != nextRecheck {
							rMeta.RecheckOnce = nextRecheck
							token, _ := json.Marshal(rMeta)
							if _, err := p.store.DB().ExecContext(ctx, "UPDATE source_cursors SET cursor_token=? WHERE host_id=? AND agent=? AND source_path=? AND inode=?", string(token), target.HostID, agent, rf.Path, rf.Inode); err != nil {
								return stats, err
							}
						}
						continue
					}
					_ = p.syncRemoteCursorMeta(ctx, target.HostID, agent, mirrorPath, rf, remoteCursorMeta{
						ContentHash: latestContentHash,
						RecheckOnce: nextRecheck,
					})
					continue
				}
				if compact {
					data = chunk
				} else if err := writeMirrorChunk(mirrorPath, 0, chunk); err != nil {
					return stats, err
				}
				if pendingRecheck && (rMeta.ContentHash == "" || latestContentHash != rMeta.ContentHash) {
					// Pending coarse recheck found changed content (including front rewrite + append) -> force full reparse.
					forceReparse = true
				}
			}
			if !compact && rf.MtimeNs > 0 {
				mt := time.Unix(0, rf.MtimeNs)
				_ = os.Chtimes(mirrorPath, mt, mt)
			}

			var updated bool
			var recCount, usageCount int
			if compact {
				updated, recCount, usageCount, err = p.ingestRemote(ctx, target, agent, rf, cur, rMeta, data, overlapSize, latestContentHash)
			} else {
				updated, recCount, usageCount, err = p.collector.ingestFile(ctx, target.HostID, agent, mirrorPath, rf.Path, forceReparse, rf)
			}
			if err != nil {
				stats.Errors++
				if firstIngestErr == nil {
					firstIngestErr = err
				}
				continue
			}
			if updated {
				stats.FilesUpdated++
				stats.RecordsAdded += recCount
				stats.UsageEvents += usageCount
			}
			if compact {
				continue
			}
			// Persist remote cursor + committed ContentHash + one-shot coarse recheck flag only AFTER IngestFile succeeds.
			nextMeta := remoteCursorMeta{
				ContentHash: latestContentHash,
				RecheckOnce: !isArchive && isCoarseActiveMtime(rf.MtimeNs),
			}
			_ = p.syncRemoteCursorMeta(ctx, target.HostID, agent, mirrorPath, rf, nextMeta)
		}

		if agent == "codex" || agent == "pi" {
			if err := p.pullOrca(ctx, target, agent, inventory[orcaJournalFiles+agent], seen, &stats); err != nil {
				stats.Errors++
				if firstIngestErr == nil {
					firstIngestErr = err
				}
			}
		}
		for _, cur := range activeCursors {
			if !seen[cur.SourcePath+"\x00"+cur.Inode] {
				_ = p.store.MarkCursorStatus(ctx, target.HostID, agent, cur.SourcePath, cur.Inode, "missing")
			}
		}
	}

	now := time.Now().UnixMilli()
	if stats.Errors > 0 {
		errMsg := fmt.Sprintf("ingest failed for %d file(s): %v", stats.Errors, firstIngestErr)
		finishStatus("error", errMsg, nil)
		if stats.FilesUpdated > 0 && p.onIngested != nil {
			p.onIngested(ctx)
		}
		return stats, fmt.Errorf("%s", errMsg)
	}
	finishStatus("ok", "", &now)
	if stats.FilesUpdated > 0 && p.onIngested != nil {
		p.onIngested(ctx)
	}
	return stats, nil
}

func (p *SSHPuller) currentHostStatus(ctx context.Context, hostID string) string {
	hosts, err := p.store.ListHosts(ctx)
	if err != nil {
		return "unknown"
	}
	for _, h := range hosts {
		if h.HostID == hostID {
			return h.Status
		}
	}
	return "unknown"
}

// ProbeRemoteSQLite checks main DB and -wal files together so WAL-mode writes are detected accurately.
func (p *SSHPuller) ProbeRemoteSQLite(ctx context.Context, sshAlias, remoteDBPath string) (RemoteSQLiteProbe, error) {
	q := shellQuote(remoteDBPath)
	qWal := shellQuote(remoteDBPath + "-wal")
	cmd := fmt.Sprintf(`stat_one() { [ -f "$1" ] && (stat -c '%%s %%Y' "$1" 2>/dev/null || stat -f '%%z %%m' "$1" 2>/dev/null) || echo '0 0'; }; echo "$(stat_one %s) $(stat_one %s)"`, q, qWal)
	out, err := p.runner.Run(ctx, sshAlias, cmd)
	if err != nil {
		return RemoteSQLiteProbe{}, err
	}
	fields := strings.Fields(string(out))
	if len(fields) < 4 {
		return RemoteSQLiteProbe{}, fmt.Errorf("unexpected sqlite probe output: %q", string(out))
	}
	mainSize, _ := strconv.ParseInt(fields[0], 10, 64)
	mainMtime, _ := strconv.ParseInt(fields[1], 10, 64)
	walSize, _ := strconv.ParseInt(fields[2], 10, 64)
	walMtime, _ := strconv.ParseInt(fields[3], 10, 64)
	return RemoteSQLiteProbe{
		MainSize:    mainSize,
		MainMtimeNs: mainMtime * int64(time.Second),
		WalSize:     walSize,
		WalMtimeNs:  walMtime * int64(time.Second),
	}, nil
}

func parseRemoteFileList(out []byte) ([]RemoteFileStat, error) {
	var files []RemoteFileStat
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) != 4 || parts[0] == "" || parts[3] == "" {
			return nil, fmt.Errorf("malformed remote stat line: %q", line)
		}
		sz, err1 := strconv.ParseInt(parts[1], 10, 64)
		mtNs, err2 := parseRemoteMtimeNs(parts[2])
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("invalid remote stat numbers in line: %q", line)
		}
		files = append(files, RemoteFileStat{
			Inode:   parts[0],
			Size:    sz,
			MtimeNs: mtNs,
			Path:    parts[3],
		})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return files, nil
}

func parseRemoteMtimeNs(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, fmt.Errorf("empty mtime")
	}
	secPart, fracPart, hasDot := strings.Cut(raw, ".")
	sec, err := strconv.ParseInt(secPart, 10, 64)
	if err != nil {
		return 0, err
	}
	if !hasDot || fracPart == "" {
		return sec * int64(time.Second), nil
	}
	if len(fracPart) > 9 {
		fracPart = fracPart[:9]
	} else if len(fracPart) < 9 {
		fracPart = fracPart + strings.Repeat("0", 9-len(fracPart))
	}
	ns, err := strconv.ParseInt(fracPart, 10, 64)
	if err != nil {
		return 0, err
	}
	return sec*int64(time.Second) + ns, nil
}

func (p *SSHPuller) fetchRemoteBytes(ctx context.Context, sshAlias, remotePath string, offset int64) ([]byte, error) {
	cmd := fmt.Sprintf(`tail -c +%d %s`, offset+1, shellQuote(remotePath))
	return p.runner.Run(ctx, sshAlias, cmd)
}

func (p *SSHPuller) mirrorFilePath(hostID, agent, remotePath, inode string) string {
	sum := sha256.Sum256([]byte(remotePath + "|" + inode))
	ext := ".jsonl"
	switch {
	case strings.HasSuffix(remotePath, ".jsonl.gz"):
		ext = ".jsonl.gz"
	case strings.HasSuffix(remotePath, ".jsonl.zst"):
		ext = ".jsonl.zst"
	}
	base := filepath.Base(remotePath)
	base = strings.TrimSuffix(base, ".jsonl.gz")
	base = strings.TrimSuffix(base, ".jsonl.zst")
	base = strings.TrimSuffix(base, ".jsonl")
	return filepath.Join(p.mirrorDir, hostID, agent, base+"-"+hex.EncodeToString(sum[:6])+ext)
}

func (p *SSHPuller) syncRemoteCursorMeta(ctx context.Context, hostID, agent, mirrorPath string, rf RemoteFileStat, meta remoteCursorMeta) error {
	// Read back the actual consumed byte_offset from the local mirror cursor so partial lines are never skipped.
	consumedOffset := rf.Size
	if info, err := os.Stat(mirrorPath); err == nil {
		if localCur, err := p.store.GetCursor(ctx, hostID, agent, rf.Path, fileInode(info)); err == nil && localCur != nil {
			consumedOffset = localCur.ByteOffset
			var state remoteCursorMeta
			if json.Unmarshal([]byte(localCur.CursorToken), &state) == nil {
				meta.Session = state.Session
			}
		}
	}
	meta.Reader, meta.Root = rf.Spec.Revision(), rf.root
	tokenBytes, _ := json.Marshal(meta)
	_, err := p.store.DB().ExecContext(ctx, `
INSERT INTO source_cursors(
  host_id, agent, source_path, inode, source_kind, byte_offset, file_size, mtime_ns, cursor_token, status, updated_at
) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?)
ON CONFLICT(host_id, agent, source_path, inode) DO UPDATE SET
  byte_offset = excluded.byte_offset,
  file_size = excluded.file_size,
  mtime_ns = excluded.mtime_ns,
  cursor_token = excluded.cursor_token,
  status = 'active',
  updated_at = excluded.updated_at
`, hostID, agent, rf.Path, rf.Inode, sourceKindFromPath(rf.Path), consumedOffset, rf.Size, rf.MtimeNs, string(tokenBytes), time.Now().UnixMilli())
	return err
}

func writeMirrorChunk(path string, offset int64, data []byte) error {
	flags := os.O_CREATE | os.O_WRONLY
	if offset == 0 {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	if offset > 0 {
		if _, err := f.Seek(offset, 0); err != nil {
			return err
		}
	}
	_, err = f.Write(data)
	return err
}

func sourceKindFromPath(p string) string {
	if strings.HasSuffix(p, ".gz") || strings.HasSuffix(p, ".zst") {
		return "archive"
	}
	return "jsonl"
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
