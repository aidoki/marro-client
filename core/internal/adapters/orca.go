package adapters

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// OrcaDirectQuery is also executed on the SSH host. Keep the projection
// limited to visible text from the current chat epoch. Failed Pi launches
// can have a journal entry but no transcript at the adopted filename.
// contextUsage measures context occupancy and is never a billing counter.
const OrcaDirectQuery = `WITH direct AS (
 SELECT a.session_id, CASE WHEN ?3='pi' AND a.adopted_native_id LIKE '%.jsonl'
        THEN substr(a.adopted_native_id,-42,36) ELSE a.adopted_native_id END AS native,
        a.record_json AS meta, s.epoch,
        printf('%s/%s/%s/%s',a.session_id,s.epoch,s.last_sequence,json_extract(a.record_json,'$.updatedAt')) AS version
 FROM agent_session_records a JOIN journal_chat_state s USING(session_id)
 WHERE a.adopted_native_id IS NOT NULL AND json_extract(a.record_json,'$.provider')=?3
   AND ((?3='codex' AND json_extract(a.record_json,'$.lastRunPlacement.kind')='direct')
     OR (?3='pi' AND json_extract(a.record_json,'$.lastTurn.outcome')='failure'))
)
SELECT json_object('native',d.native,'version',d.version,
 'title',json_extract(d.meta,'$.conversationName'),'cwd',json_extract(d.meta,'$.launchDirectory'),
 'model',json_extract(d.meta,'$.options.model'),'created',json_extract(d.meta,'$.createdAt'),
 'updated',json_extract(d.meta,'$.updatedAt'),'item',i.item_id,'role',i.message_role,
 'at',json_extract(i.payload_json,'$.observedAt'),
 'text',(SELECT group_concat(json_extract(b.value,'$.text'),char(10))
         FROM json_each(i.payload_json,'$.body.blocks') b WHERE json_extract(b.value,'$.type')='text'))
FROM direct d JOIN journal_items i ON i.session_id=d.session_id AND i.epoch=d.epoch
WHERE (?2='' OR d.native=?2) AND i.kind='message' AND i.hidden=0 AND i.root=1 AND i.message_role IN ('user','assistant')
 AND (i.codex_thread_id IS NULL OR i.codex_thread_id=d.native)
 AND NOT EXISTS(SELECT 1 FROM json_each(?1) WHERE key=d.native AND value=d.version)
ORDER BY d.native,i.ordinal`

type OrcaJournal struct {
	Versions map[string]string
	Sessions map[string]*Session
}

// ParseOrcaJournal shares the same message identity for ingestion and detail
// reads, including cases where the original Codex rollout was never written.
func ParseOrcaJournal(agent, path string, rows []string) (OrcaJournal, error) {
	out := OrcaJournal{Versions: map[string]string{}, Sessions: map[string]*Session{}}
	for _, row := range rows {
		var m struct {
			Native, Version, Title, Cwd, Model, Item, Role, Text string
			Created, Updated, At                                 int64
		}
		if err := json.Unmarshal([]byte(row), &m); err != nil {
			return OrcaJournal{}, err
		}
		if !orcaUsageName.MatchString(m.Native+".jsonl") || m.Item == "" || (m.Role != "user" && m.Role != "assistant") || strings.TrimSpace(m.Text) == "" {
			continue
		}
		s := out.Sessions[m.Native]
		if s == nil {
			s = &Session{Summary: Summary{Agent: agent, ID: MakeID(agent, m.Native), Title: m.Title,
				Cwd: strPtr(m.Cwd), Model: strPtr(m.Model), SourcePath: path, Structure: Structure{IsSubagent: ptr(false)},
				StartedAt: time.UnixMilli(m.Created), UpdatedAt: time.UnixMilli(m.Updated)}}
			out.Sessions[m.Native], out.Versions[m.Native] = s, m.Version
		}
		if s.Title == "" && m.Role == "user" {
			s.Title = firstLineTitle(m.Text)
		}
		ts := time.UnixMilli(m.At)
		cursor := "orca:" + m.Item
		evidence := MessageEvidenceID(s.ID, cursor)
		s.Records = append(s.Records, Record{ID: evidence, Kind: "message", Role: m.Role, Label: m.Role, Content: m.Text, Timestamp: &ts, EvidenceID: &evidence})
		s.Messages = append(s.Messages, Message{Role: m.Role, Kind: "text", Content: m.Text, Timestamp: &ts,
			EvidenceID: &evidence, SourcePath: &s.SourcePath, SourceCursor: &cursor})
		s.MessageCount = ptr(len(s.Messages))
	}
	return out, nil
}

func ReadOrcaJournal(ctx context.Context, agent, path, known, native string) (OrcaJournal, error) {
	db, err := openReadOnlySQLite(path)
	if err != nil {
		return OrcaJournal{}, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, OrcaDirectQuery, known, native, agent)
	if err != nil {
		return OrcaJournal{}, fmt.Errorf("read Orca direct sessions: %w", err)
	}
	defer rows.Close()
	var data []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return OrcaJournal{}, err
		}
		data = append(data, line)
	}
	if err := rows.Err(); err != nil {
		return OrcaJournal{}, err
	}
	return ParseOrcaJournal(agent, path, data)
}
