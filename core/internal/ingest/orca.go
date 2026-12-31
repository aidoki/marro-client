package ingest

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"time"

	"marro/core/internal/adapters"
	"marro/core/internal/index"
)

// Filter on the source machine. Neither the SQLite database nor unrelated
// journal entries are copied to the client.
const orcaExport = `
import pathlib,sqlite3,sys
path=pathlib.Path(sys.argv[1])
uri=path.as_uri()+'?mode=ro'
if not pathlib.Path(str(path)+'-wal').exists():
    uri+='&immutable=1'
db=sqlite3.connect(uri,uri=True)
db.execute('PRAGMA query_only=ON')
for row, in db.execute(sys.argv[2],sys.argv[3:]):
    sys.stdout.buffer.write(row.encode('utf-8')+b'\n')
`

type orcaRead func(ctx context.Context, agent, path, known, native string) (adapters.OrcaJournal, error)

const orcaJournalFiles = "orca-journal:"

// One SQLite notification can affect both providers. Each has its own
// configured scope, source cursor and native ID namespace.
func (c *Collector) ingestNotification(ctx context.Context, sr SourceRoot, path string) (bool, int, int, error) {
	if !adapters.IsOrcaJournal(path) {
		return c.IngestFile(ctx, sr.HostID, sr.Agent, path, "")
	}
	updated, records := false, 0
	for _, source := range c.localRoots() {
		if source.Root != path || source.HostID != sr.HostID {
			continue
		}
		changed, n, _, err := c.IngestFile(ctx, source.HostID, source.Agent, path, "")
		if err != nil {
			return false, 0, 0, err
		}
		updated, records = updated || changed, records+n
	}
	return updated, records, 0, nil
}

func (p *SSHPuller) pullOrca(ctx context.Context, target RemoteTarget, agent string, files []RemoteFileStat, seen map[string]bool, stats *IngestStats) error {
	for _, f := range files {
		if !adapters.IsOrcaJournal(f.Path) {
			continue
		}
		seen[f.Path+"\x00"+f.Inode] = true
		stats.FilesScanned++
		cur := index.SourceCursor{HostID: target.HostID, Agent: agent, SourcePath: f.Path, Inode: f.Inode, FileSize: f.Size, MtimeNs: f.MtimeNs}
		for _, wal := range files {
			if wal.Path == f.Path+"-wal" {
				cur.WalMtimeNs, cur.WalSize = wal.MtimeNs, wal.Size
			}
		}
		prev, err := p.store.GetCursor(ctx, cur.HostID, cur.Agent, cur.SourcePath, cur.Inode)
		if err != nil {
			return err
		}
		changed, n, _, err := p.collector.ingestOrca(ctx, cur, prev, p.remoteOrca(target.SSHAlias))
		if err != nil {
			return err
		}
		if changed {
			stats.FilesUpdated++
			stats.RecordsAdded += n
		}
	}
	return nil
}

func (p *SSHPuller) remoteOrca(alias string) orcaRead {
	return func(ctx context.Context, agent, path, known, native string) (adapters.OrcaJournal, error) {
		if len(known) > 96000 {
			known = "{}"
		}
		cmd := "python3 -c " + shellQuote(orcaExport) + " " + shellQuote(path) + " " + shellQuote(adapters.OrcaDirectQuery) + " " + shellQuote(known) + " " + shellQuote(native) + " " + shellQuote(agent)
		raw, err := p.runner.Run(ctx, alias, cmd)
		if err != nil || len(raw) == 0 {
			return adapters.OrcaJournal{}, err
		}
		return adapters.ParseOrcaJournal(agent, path, strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n"))
	}
}

func (c *Collector) localOrca(ctx context.Context, cur index.SourceCursor, prev *index.SourceCursor) (bool, int, int, error) {
	if info, err := os.Lstat(cur.SourcePath); err != nil || !info.Mode().IsRegular() {
		return false, 0, 0, err
	}
	if w, err := os.Stat(cur.SourcePath + "-wal"); err == nil {
		cur.WalMtimeNs, cur.WalSize = w.ModTime().UnixNano(), w.Size()
	}
	return c.ingestOrca(ctx, cur, prev, adapters.ReadOrcaJournal)
}

func (c *Collector) ingestOrca(ctx context.Context, cur index.SourceCursor, prev *index.SourceCursor, read orcaRead) (bool, int, int, error) {
	versions := map[string]string{}
	if prev != nil && prev.Status == "active" {
		if prev.MtimeNs == cur.MtimeNs && prev.FileSize == cur.FileSize && prev.WalSize == cur.WalSize && prev.WalMtimeNs == cur.WalMtimeNs {
			return false, 0, 0, nil
		}
		_ = json.Unmarshal([]byte(prev.CursorToken), &versions)
	}
	known, err := json.Marshal(versions)
	if err != nil {
		return false, 0, 0, err
	}
	data, err := read(ctx, cur.Agent, cur.SourcePath, string(known), "")
	if err != nil {
		return false, 0, 0, err
	}
	batch := index.IngestBatch{ReplaceRecordsOnly: true, AfterRecordsHook: c.afterRecordsHook}
	for native, session := range data.Sessions {
		// Large revision maps can exceed the SSH command budget. The
		// unfiltered export still needs to skip unchanged sessions.
		if versions[native] == data.Versions[native] {
			continue
		}
		id := adapters.MakeHostID(cur.Agent, cur.HostID, native)
		existing, err := c.store.GetSession(ctx, id)
		if err != nil {
			return false, 0, 0, err
		}
		versions[native] = data.Versions[native]
		// A native log already supplies the complete transcript.
		if existing != nil && !adapters.IsOrcaUsage(existing.SourcePath) && existing.SourcePath != cur.SourcePath {
			continue
		}
		b := buildIngestBatch(cur.HostID, cur.Agent, native, id, cur.SourcePath, cur.Inode, "sqlite", 0, 0, 0, 0, "", 0, session, session.UpdatedAt)
		if cur.Agent == "pi" {
			b.Sessions[0].LastOutcome = "error"
		}
		batch.Sessions = append(batch.Sessions, b.Sessions...)
		batch.Records = append(batch.Records, b.Records...)
	}
	token, err := json.Marshal(versions)
	if err != nil {
		return false, 0, 0, err
	}
	cur.SourceKind, cur.ByteOffset, cur.CursorToken = "sqlite", cur.FileSize, string(token)
	batch.Cursors = []index.SourceCursor{cur}
	if err := c.store.IngestBatch(ctx, batch); err != nil {
		return false, 0, 0, err
	}
	return len(batch.Sessions) > 0, len(batch.Records), 0, nil
}

func (p *SSHPuller) orcaTrajectory(ctx context.Context, s *index.SessionRow) *adapters.Session {
	read := orcaRead(adapters.ReadOrcaJournal)
	if s.HostID == "local" {
		configured := false
		for _, src := range p.collector.localRoots() {
			if src.Agent == s.Agent && src.HostID == "local" && src.Root == s.SourcePath {
				configured = true
				break
			}
		}
		info, err := os.Lstat(s.SourcePath)
		if !configured || err != nil || !info.Mode().IsRegular() {
			return nil
		}
	} else {
		var alias string
		err := p.store.DB().QueryRowContext(ctx, `SELECT h.ssh_alias FROM source_cursors c JOIN hosts h USING(host_id)
 WHERE c.host_id=? AND c.agent=? AND c.source_path=? AND c.source_kind='sqlite'
 AND c.status='active' AND h.enabled=1 AND h.kind='ssh' LIMIT 1`, s.HostID, s.Agent, s.SourcePath).Scan(&alias)
		if err != nil || alias == "" {
			return nil
		}
		read = p.remoteOrca(alias)
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	data, err := read(ctx, s.Agent, s.SourcePath, "{}", s.NativeID)
	if err != nil {
		return nil
	}
	return data.Sessions[s.NativeID]
}
