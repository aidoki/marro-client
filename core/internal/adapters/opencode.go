package adapters

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// OpenCode reads the public native Session schema through a read-only SQLite
// snapshot. Path can point at an explicitly selected native database.
type OpenCode struct{ Path string }

func init() { Register(OpenCode{}) }

func (OpenCode) Agent() string { return "opencode" }

func (a OpenCode) DBPath() string {
	if a.Path != "" {
		return a.Path
	}
	if path := os.Getenv("MARRO_OPENCODE_DB"); path != "" {
		return path
	}
	data := envRoot("XDG_DATA_HOME", ".local", "share")
	return filepath.Join(data, "opencode", "opencode.db")
}

// SourceFiles is empty because many Sessions share this database and its WAL.
func (OpenCode) SourceFiles(string) []string { return nil }

// SourceFingerprint identifies the read-only database and its current WAL.
// It records filesystem facts without reading unrelated Session bodies.
func (a OpenCode) SourceFingerprint() string {
	absolute, err := filepath.Abs(a.DBPath())
	if err != nil {
		return ""
	}
	path, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return ""
	}
	digest := sha256.New()
	for i, filename := range []string{path, path + "-wal"} {
		info, err := os.Stat(filename)
		if i > 0 && errors.Is(err, os.ErrNotExist) {
			fmt.Fprintln(digest, "wal-absent")
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return ""
		}
		fmt.Fprintf(digest, "%q:%d:%d:%s:%s\n", filename, info.Size(), info.Mode(),
			info.ModTime().UTC().Format(time.RFC3339Nano), birthTime(info).Format(time.RFC3339Nano))
	}
	return hex.EncodeToString(digest.Sum(nil))
}

const (
	openCodeRowLimit        = 100000
	openCodeDataLimit       = 256 << 10
	openCodeTotalLimit      = 32 << 20
	openCodePartLimit       = 500
	openCodeTranscriptTypes = "'user','assistant','system','synthetic','skill','compaction','shell'"
)

var errOpenCodeSchema = errors.New("OpenCode Session index schema is unsupported")
var errOpenCodeLimit = errors.New("OpenCode Session source exceeds its read limit")

type openCodeDB struct {
	path   string
	tx     *sql.Tx
	v1, v2 bool
}

func (a OpenCode) snapshot(ctx context.Context, read func(openCodeDB) error) error {
	path, err := filepath.Abs(a.DBPath())
	if err != nil {
		return err
	}
	if info, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	} else if err != nil || !info.Mode().IsRegular() {
		return errOpenCodeSchema
	}
	uriPath := filepath.ToSlash(path)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	uri := (&url.URL{Scheme: "file", Path: uriPath, RawQuery: "mode=ro&_pragma=busy_timeout(1500)&_pragma=query_only(1)&_pragma=trusted_schema(0)"}).String()
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='table'
AND name IN ('session','message','part','session_v2','session_message')`)
	if err != nil {
		return err
	}
	tables := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		tables[name] = true
	}
	err = errors.Join(rows.Err(), rows.Close())
	if err != nil {
		return err
	}
	native := openCodeDB{path: path, tx: tx, v1: tables["session"] && tables["message"] && tables["part"],
		v2: tables["session_v2"] && tables["session_message"]}
	if !native.v1 && !native.v2 {
		return errOpenCodeSchema
	}
	return read(native)
}

func openCodeText(column string, limit int) string {
	return fmt.Sprintf("CASE WHEN length(CAST(%s AS BLOB)) <= %d THEN %s END", column, limit, column)
}

func openCodeOverLimit(column string, limit int) string {
	return fmt.Sprintf("COALESCE(length(CAST(%s AS BLOB)),0) > %d", column, limit)
}

type openCodeSessionRow struct {
	id, parent, fork, boundary, directory, title, model sql.NullString
	created, updated, archived                          sql.NullFloat64
	count                                               int
	over                                                bool
	v2                                                  bool
}

func openCodeSummaryQuery(v2, omitLegacyDuplicates, selectOne bool) string {
	table, message, messageFilter := "session", "message", ""
	fork, boundary, archived := "NULL", "NULL", "NULL"
	model := fmt.Sprintf(`(SELECT json_object(
'id',COALESCE(
  CASE WHEN typeof(json_extract(m.data,'$.modelID'))='text' AND trim(json_extract(m.data,'$.modelID'))<>'' THEN trim(json_extract(m.data,'$.modelID')) END,
  CASE WHEN typeof(json_extract(m.data,'$.model.modelID'))='text' AND trim(json_extract(m.data,'$.model.modelID'))<>'' THEN trim(json_extract(m.data,'$.model.modelID')) END,
  CASE WHEN typeof(json_extract(m.data,'$.model.id'))='text' AND trim(json_extract(m.data,'$.model.id'))<>'' THEN trim(json_extract(m.data,'$.model.id')) END
),
'providerID',COALESCE(
  CASE WHEN typeof(json_extract(m.data,'$.providerID'))='text' AND trim(json_extract(m.data,'$.providerID'))<>'' THEN trim(json_extract(m.data,'$.providerID')) END,
  CASE WHEN typeof(json_extract(m.data,'$.model.providerID'))='text' AND trim(json_extract(m.data,'$.model.providerID'))<>'' THEN trim(json_extract(m.data,'$.model.providerID')) END
))
FROM message m WHERE m.session_id=s.id AND json_valid(m.data) AND length(CAST(m.data AS BLOB))<=%d AND (
  (typeof(json_extract(m.data,'$.modelID'))='text' AND trim(json_extract(m.data,'$.modelID'))<>'') OR
  (typeof(json_extract(m.data,'$.model.modelID'))='text' AND trim(json_extract(m.data,'$.model.modelID'))<>'') OR
  (typeof(json_extract(m.data,'$.model.id'))='text' AND trim(json_extract(m.data,'$.model.id'))<>'')
) ORDER BY m.time_created DESC,m.id DESC LIMIT 1)`, openCodeDataLimit)
	oversized := []string{
		openCodeOverLimit("s.id", 4096), openCodeOverLimit("s.parent_id", 4096),
		openCodeOverLimit("s.directory", 65536), openCodeOverLimit("s.title", 65536),
	}
	if v2 {
		table, message, messageFilter = "session_v2", "session_message", " AND m.type IN ("+openCodeTranscriptTypes+")"
		fork, boundary, model, archived = openCodeText("s.fork_session_id", 4096), openCodeText("s.fork_boundary", 65536), openCodeText("s.model", 65536), "s.time_archived"
		oversized = append(oversized, openCodeOverLimit("s.fork_session_id", 4096), openCodeOverLimit("s.fork_boundary", 65536), openCodeOverLimit("s.model", 65536))
	}
	query := fmt.Sprintf("SELECT %s,%s,%s,%s,%s,%s,%s,s.time_created,s.time_updated,%s,(SELECT COUNT(*) FROM %s m WHERE m.session_id=s.id%s),(%s) FROM %s s",
		openCodeText("s.id", 4096), openCodeText("s.parent_id", 4096), fork, boundary,
		openCodeText("s.directory", 65536), openCodeText("s.title", 65536), model,
		archived, message, messageFilter, strings.Join(oversized, " OR "), table)
	if selectOne {
		return query + " WHERE s.id=?"
	}
	if omitLegacyDuplicates {
		query += " WHERE NOT EXISTS (SELECT 1 FROM session_v2 current WHERE current.id=s.id)"
	}
	return query + " ORDER BY s.time_updated DESC,s.id LIMIT " + strconv.Itoa(openCodeRowLimit+1)
}

type openCodeScanner interface{ Scan(...any) error }

func scanOpenCodeSummary(scanner openCodeScanner, v2 bool) (openCodeSessionRow, error) {
	row := openCodeSessionRow{v2: v2}
	err := scanner.Scan(&row.id, &row.parent, &row.fork, &row.boundary, &row.directory, &row.title,
		&row.model, &row.created, &row.updated, &row.archived, &row.count, &row.over)
	return row, err
}

func openCodeTime(value float64) *time.Time {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < -62135596800000 || value > 253402300799999 {
		return nil
	}
	t := time.UnixMilli(int64(value)).UTC()
	return &t
}

func openCodeDate(value sql.NullFloat64) *time.Time {
	if !value.Valid {
		return nil
	}
	return openCodeTime(value.Float64)
}

func openCodeJSONDate(value any) *time.Time {
	f, ok := value.(float64)
	if !ok {
		return nil
	}
	return openCodeTime(f)
}

func (row openCodeSessionRow) summary(path string) (Summary, error) {
	var s Summary
	if row.over {
		return s, errOpenCodeLimit
	}
	created, updated := openCodeDate(row.created), openCodeDate(row.updated)
	if row.id.String == "" || created == nil || updated == nil {
		return s, errOpenCodeSchema
	}
	id := MakeID("opencode", row.id.String)
	if _, err := ParseID(id); err != nil {
		return s, errOpenCodeSchema
	}
	s = Summary{
		ID: id, Agent: "opencode", Title: row.title.String, Cwd: strPtr(row.directory.String), SourcePath: path,
		StartedAt: *created, UpdatedAt: *updated, MessageCount: &row.count,
	}
	if s.Title == "" {
		s.Title = DefaultTitle
	}
	parent := row.parent.String
	if row.model.Valid {
		model, _ := decodeLine([]byte(row.model.String))
		s.Provider, s.Model = trimmedBoundedString(model, "providerID"), trimmedBoundedString(model, "id")
	}
	if row.v2 {
		s.ProviderArchived = ptr(row.archived.Valid && row.archived.Float64 > 0)
		s.Structure.IsSubagent = ptr(parent != "")
		if parent == "" {
			parent = row.fork.String
		}
	} else if parent != "" {
		// Legacy metadata does not distinguish a fork from the parent of a task.
		s.Structure.IsSubagent = ptr(false)
	}
	if parent != "" {
		id := MakeID("opencode", parent)
		if _, err := ParseID(id); err == nil {
			s.Structure.ParentSessionID = &id
		}
	}
	return s, nil
}

// List reads only Session metadata and message counts.
func (a OpenCode) List() ([]Summary, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out := []Summary{}
	err := a.snapshot(ctx, func(db openCodeDB) error {
		for _, v2 := range []bool{true, false} {
			if (v2 && !db.v2) || (!v2 && !db.v1) {
				continue
			}
			rows, err := db.tx.QueryContext(ctx, openCodeSummaryQuery(v2, !v2 && db.v2, false))
			if err != nil {
				return err
			}
			for rows.Next() {
				if len(out) == openCodeRowLimit {
					rows.Close()
					return errOpenCodeLimit
				}
				row, err := scanOpenCodeSummary(rows, v2)
				if err != nil {
					rows.Close()
					return err
				}
				s, err := row.summary(db.path)
				if err != nil {
					rows.Close()
					return err
				}
				out = append(out, s)
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return err
			}
		}
		return nil
	})
	SortByTime(out)
	if errors.Is(err, ErrNotFound) {
		err = nil
	}
	return out, err
}

func (db openCodeDB) find(ctx context.Context, native string) (openCodeSessionRow, error) {
	for _, v2 := range []bool{true, false} {
		if (v2 && !db.v2) || (!v2 && !db.v1) {
			continue
		}
		row, err := scanOpenCodeSummary(db.tx.QueryRowContext(ctx, openCodeSummaryQuery(v2, false, true), native), v2)
		if !errors.Is(err, sql.ErrNoRows) {
			return row, err
		}
	}
	return openCodeSessionRow{}, ErrNotFound
}

// Get projects one bounded transcript without returning opaque provider data.
func (a OpenCode) Get(native string) (*Session, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return a.GetContext(ctx, native)
}

func (a OpenCode) GetContext(ctx context.Context, native string) (*Session, error) {
	if _, err := ParseID(MakeID(a.Agent(), native)); err != nil {
		return nil, err
	}
	var out *Session
	err := a.snapshot(ctx, func(db openCodeDB) error {
		row, err := db.find(ctx, native)
		if err != nil {
			return err
		}
		summary, err := row.summary(db.path)
		if err != nil {
			return err
		}
		out = &Session{Summary: summary, Messages: []Message{}, Records: []Record{},
			Metadata: map[string]any{"file_path": db.path}}
		if row.v2 {
			out.Metadata["provider_archived"] = *summary.ProviderArchived
			if row.fork.Valid && !row.parent.Valid {
				boundary, _ := decodeLine([]byte(row.boundary.String))
				if msg := boundedString(boundary, "messageID"); msg != nil && boundary["type"] == "through" && summary.Structure.ParentSessionID != nil {
					out.Metadata["fork_point_message_id"] = *msg
				}
			}
		}
		if row.v2 {
			err = db.readV2(ctx, native, out)
		} else {
			err = db.readV1(ctx, native, out)
		}
		if errors.Is(err, errOpenCodeLimit) {
			out.Messages, out.Records = []Message{}, []Record{}
			out.Metadata["source_limited"] = true
			out.Malformed++
			return nil
		}
		if err == nil {
			out.MessageCount = ptr(len(out.Messages))
		}
		return err
	})
	return out, err
}

type openCodePart struct {
	id   string
	ts   *time.Time
	data map[string]any
}

type openCodeMessage struct {
	id, kind string
	ts       *time.Time
	data     map[string]any
	parts    []openCodePart
}

type openCodeBudget struct{ rows, bytes int }

func (b *openCodeBudget) consume(oversized bool, raw ...string) error {
	b.rows++
	for _, text := range raw {
		b.bytes += len(text)
	}
	if oversized || b.rows > openCodeRowLimit || b.bytes > openCodeTotalLimit {
		return errOpenCodeLimit
	}
	return nil
}

func (db openCodeDB) readV2(ctx context.Context, native string, out *Session) error {
	query := fmt.Sprintf(`SELECT %s,type,time_created,%s,(%s OR %s)
FROM session_message WHERE session_id=? AND type IN (%s) ORDER BY seq,id LIMIT %d`,
		openCodeText("id", 4096), openCodeText("data", openCodeDataLimit), openCodeOverLimit("id", 4096),
		openCodeOverLimit("data", openCodeDataLimit), openCodeTranscriptTypes, openCodeRowLimit+1)
	rows, err := db.tx.QueryContext(ctx, query, native)
	if err != nil {
		return err
	}
	defer rows.Close()
	budget := openCodeBudget{}
	for rows.Next() {
		var id, raw sql.NullString
		var kind string
		var stamp sql.NullFloat64
		var over bool
		if err := rows.Scan(&id, &kind, &stamp, &raw, &over); err != nil {
			return err
		}
		if err := budget.consume(over, id.String, raw.String); err != nil {
			return err
		}
		m := openCodeMessage{id: id.String, kind: kind, ts: openCodeDate(stamp)}
		m.data, _ = decodeLine([]byte(raw.String))
		if m.id == "" || m.data == nil {
			out.Malformed++
			continue
		}
		if err := m.v2Parts(); err != nil {
			return err
		}
		m.project(out, true)
	}
	return rows.Err()
}

func (db openCodeDB) readV1(ctx context.Context, native string, out *Session) error {
	query := fmt.Sprintf(`SELECT %s,m.time_created,%s,%s,p.time_created,%s,(%s OR %s OR %s OR %s)
FROM message m LEFT JOIN part p ON p.session_id=m.session_id AND p.message_id=m.id
WHERE m.session_id=? ORDER BY m.time_created,m.id,p.time_created,p.id LIMIT %d`,
		openCodeText("m.id", 4096), openCodeText("m.data", openCodeDataLimit), openCodeText("p.id", 4096),
		openCodeText("p.data", openCodeDataLimit), openCodeOverLimit("m.id", 4096),
		openCodeOverLimit("m.data", openCodeDataLimit), openCodeOverLimit("p.id", 4096),
		openCodeOverLimit("p.data", openCodeDataLimit), openCodeRowLimit+1)
	rows, err := db.tx.QueryContext(ctx, query, native)
	if err != nil {
		return err
	}
	defer rows.Close()
	budget := openCodeBudget{}
	var message openCodeMessage
	for rows.Next() {
		var id, raw, partID, partRaw sql.NullString
		var stamp, partTime sql.NullFloat64
		var over bool
		if err := rows.Scan(&id, &stamp, &raw, &partID, &partTime, &partRaw, &over); err != nil {
			return err
		}
		if err := budget.consume(over, id.String, partID.String, partRaw.String); err != nil {
			return err
		}
		if id.String == "" {
			out.Malformed++
			continue
		}
		if message.id != id.String {
			if message.id != "" {
				message.project(out, false)
			}
			budget.bytes += len(raw.String)
			if budget.bytes > openCodeTotalLimit {
				return errOpenCodeLimit
			}
			data, _ := decodeLine([]byte(raw.String))
			message = openCodeMessage{id: id.String, ts: openCodeDate(stamp), data: data}
		}
		if partID.Valid || partRaw.Valid {
			if len(message.parts) >= openCodePartLimit {
				return errOpenCodeLimit
			}
			part, _ := decodeLine([]byte(partRaw.String))
			message.parts = append(message.parts, openCodePart{id: partID.String, ts: openCodeDate(partTime), data: part})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if message.id != "" {
		message.project(out, false)
	}
	return nil
}

func (m *openCodeMessage) v2Parts() error {
	var parts []any
	switch m.kind {
	case "assistant":
		content, ok := m.data["content"].([]any)
		if !ok {
			parts = []any{nil}
		} else {
			parts = content
		}
	case "shell":
		parts = []any{map[string]any{"type": "text", "text": openCodeShell(m.data)}}
	case "compaction":
		text := m.data["summary"]
		if m.data["status"] == "failed" {
			text = asMap(m.data["error"])["message"]
		}
		parts = []any{map[string]any{"type": "text", "text": text}}
	default:
		parts = []any{map[string]any{"type": "text", "text": m.data["text"]}}
	}
	if len(parts) > openCodePartLimit {
		return errOpenCodeLimit
	}
	for i, part := range parts {
		m.parts = append(m.parts, openCodePart{fmt.Sprintf("%s:%d", m.id, i), m.ts, asMap(part)})
	}
	return nil
}

func openCodeShell(data map[string]any) any {
	command, ok := data["command"].(string)
	status, _ := data["status"].(string)
	if !ok || !slices.Contains([]string{"running", "exited", "timeout", "killed"}, status) {
		return nil
	}
	lines := []string{"Shell command:", command, "Status: " + status}
	if exit := data["exit"]; exit != nil {
		code, ok := exit.(float64)
		if !ok {
			return nil
		}
		lines = append(lines, "Exit code: "+strconv.FormatFloat(code, 'f', -1, 64))
	}
	if output := data["output"]; output != nil {
		obj := asMap(output)
		text, ok := obj["output"].(string)
		if !ok {
			return nil
		}
		label := "Output:"
		if obj["truncated"] == true {
			label = "Output (truncated):"
		}
		lines = append(lines, label, text)
	}
	return strings.Join(lines, "\n")
}

func openCodeTiming(data map[string]any, op, scope string, startKeys []string, endKey string) (*Timing, bool) {
	raw := data["time"]
	if raw == nil {
		raw = asMap(data["state"])["time"]
	}
	if raw == nil {
		return nil, true
	}
	t := asMap(raw)
	if t == nil {
		return nil, false
	}
	var start any
	for _, key := range startKeys {
		if start = t[key]; start != nil {
			break
		}
	}
	if start == nil || t[endKey] == nil {
		return nil, true
	}
	from, to := openCodeJSONDate(start), openCodeJSONDate(t[endKey])
	if from == nil || to == nil || to.Before(*from) {
		return nil, false
	}
	return &Timing{OperationID: op, Scope: scope, StartedAt: *from, CompletedAt: *to}, true
}

func openCodeUsage(data map[string]any) (*Usage, bool) {
	raw := data["tokens"]
	if raw == nil {
		return nil, true
	}
	tokens := asMap(raw)
	if tokens == nil {
		return nil, false
	}
	cache := asMap(tokens["cache"])
	if tokens["cache"] != nil && cache == nil {
		return nil, false
	}
	u := &Usage{}
	inputs := []struct {
		raw any
		dst **int64
	}{
		{tokens["input"], &u.InputTokens}, {tokens["output"], &u.OutputTokens},
		{cache["read"], &u.CacheReadTokens}, {cache["write"], &u.CacheWriteTokens},
		{tokens["reasoning"], &u.ReasoningTokens},
	}
	for _, input := range inputs {
		if input.raw != nil {
			n := jsonCount(input.raw)
			if n == nil {
				return nil, false
			}
			*input.dst = n
		}
	}
	if u.empty() {
		return nil, true
	}
	return u, true
}

func (m openCodeMessage) project(s *Session, v2 bool) {
	if m.data == nil {
		s.Malformed++
		return
	}
	role := m.kind
	if !v2 {
		role = "assistant"
		if m.data["role"] != nil {
			var ok bool
			role, ok = m.data["role"].(string)
			if !ok || strings.TrimSpace(role) == "" {
				s.Malformed++
				return
			}
		}
	} else if m.kind == "shell" {
		role = "user"
	} else if !slices.Contains([]string{"user", "assistant", "system"}, m.kind) {
		role = "context"
	}
	model := asMap(m.data["model"])
	if s.Provider == nil {
		s.Provider = boundedString(m.data, "providerID")
		if s.Provider == nil {
			s.Provider = boundedString(model, "providerID")
		}
	}
	if s.Model == nil {
		s.Model = boundedString(m.data, "modelID")
		if s.Model == nil {
			s.Model = boundedString(model, "modelID", "id")
		}
	}
	cursor := "message:" + m.id
	evidence := MessageEvidenceID(s.ID, cursor)
	hasTool := slices.ContainsFunc(m.parts, func(p openCodePart) bool { return p.data["type"] == "tool" })
	var activity, toolName *string
	if hasTool && role == "assistant" {
		activity = &evidence
	}
	var text []string
	kind := "text"
	messageStart := len(s.Records)
	for i, part := range m.parts {
		r, result, flat, ok := part.project(m, i, role, evidence, activity, v2)
		if !ok {
			s.Malformed++
			continue
		}
		if r.Kind == "" {
			continue
		}
		if flat != "" {
			text = append(text, flat)
		}
		if r.Kind == "tool_call" {
			kind = "tool_use"
			if toolName == nil {
				toolName = r.ToolName
			}
		} else if r.Kind == "reasoning" && kind == "text" {
			kind = "reasoning"
		}
		s.Records = append(s.Records, r)
		if result != nil {
			s.Records = append(s.Records, *result)
		}
	}
	timing, validTiming := openCodeTiming(m.data, m.id, "model", []string{"created"}, "completed")
	usage, validUsage := openCodeUsage(m.data)
	if !validTiming || !validUsage || m.ts == nil {
		s.Malformed++
	}
	if len(s.Records) > messageStart {
		record := &s.Records[messageStart]
		if record.Timing == nil {
			record.Timing = timing
		}
		if record.Usage == nil {
			record.Usage = usage
		}
	} else if timing != nil || usage != nil {
		s.Records = append(s.Records, Record{
			ID: evidence + ":facts", Kind: "boundary", Role: role, Label: "Message facts", Content: "Message facts", Timestamp: m.ts,
			Timing: timing, Usage: usage, EvidenceID: &evidence, Collapsed: true,
		})
	}
	message := Message{Role: role, Content: strings.Join(text, "\n"), Timestamp: m.ts, Kind: kind, ToolName: toolName,
		EvidenceID: &evidence, SourcePath: &s.SourcePath, SourceCursor: &cursor}
	message.SourceRevision = ptr(MessageRevision(message))
	s.Messages = append(s.Messages, message)
}

func (p openCodePart) project(m openCodeMessage, i int, role, evidence string, activity *string, v2 bool) (Record, *Record, string, bool) {
	typ, ok := p.data["type"].(string)
	if !ok {
		return Record{}, nil, "", false
	}
	pid := p.id
	if pid == "" {
		pid = strconv.Itoa(i)
	}
	r := Record{
		ID: evidence + ":part:" + pid, Timestamp: p.ts, ActivityID: activity, EvidenceID: &evidence,
		NativeTurnID: boundedString(p.data, "turnID", "turnId", "turn_id"),
		NativeStepID: boundedString(p.data, "stepID", "stepId", "step_id"),
	}
	if r.Timestamp == nil {
		r.Timestamp = m.ts
	}
	if r.NativeTurnID == nil {
		r.NativeTurnID = boundedString(m.data, "turnID", "turnId", "turn_id")
	}
	start, end, scope := []string{"start"}, "end", "operation"
	if v2 {
		start, end = []string{"ran", "created"}, "completed"
	}
	if typ == "tool" {
		scope = "tool"
	}
	r.Timing, _ = openCodeTiming(p.data, pid, scope, start, end)
	r.Usage, _ = openCodeUsage(p.data)
	switch typ {
	case "text":
		text, ok := p.data["text"].(string)
		if !ok {
			return Record{}, nil, "", false
		}
		r.Kind, r.Role, r.Label, r.Content = "message", role, role, text
		if slices.Contains([]string{"system", "developer", "context"}, role) {
			r.Kind, r.Collapsed = role, true
		}
		return r, nil, text, true
	case "reasoning", "thinking", "summary":
		text := codexText(p.data, "text", "thinking", "summary")
		if text == nil {
			return Record{}, nil, "", false
		}
		r.Kind, r.Role, r.Label, r.Content, r.Collapsed = "reasoning", "assistant", typ, *text, true
		return r, nil, "[reasoning]\n" + *text, true
	case "step-start", "step-finish":
		label := "Step started"
		if typ == "step-finish" {
			label = "Step finished"
		}
		r.Kind, r.Role, r.Label, r.Content, r.Collapsed = "boundary", "assistant", label, label, true
		return r, nil, "", true
	case "tool":
		state := asMap(p.data["state"])
		r.ToolName = boundedString(p.data, "tool", "name")
		r.CallID = boundedString(p.data, "callID", "callId", "call_id", "id")
		r.ParentCallID = boundedString(p.data, "parentCallID", "parentCallId", "parent_call_id")
		if v2 && (state == nil || r.ToolName == nil || r.CallID == nil) {
			return Record{}, nil, "", false
		}
		name := "Tool call"
		if r.ToolName != nil {
			name = *r.ToolName
		}
		r.Kind, r.Role, r.Label, r.Content = "tool_call", "assistant", name, name
		r.ToolInput = toolInput(state["input"])
		output := codexText(state, "output", "error")
		if v2 {
			output = openCodeToolOutput(state)
		}
		var result *Record
		if output != nil {
			fact := r
			fact.ID, fact.Kind, fact.Role, fact.Label, fact.Content = r.ID+":result", "tool_result", "tool", name+" result", *output
			fact.ToolInput, fact.Usage, fact.Timing = nil, nil, nil
			result = &fact
		}
		return r, result, "[tool: " + name + "]", true
	default:
		return Record{}, nil, "", true
	}
}

func openCodeToolOutput(state map[string]any) *string {
	if text := codexText(asMap(state["error"]), "message"); text != nil {
		return text
	}
	var output []string
	parts, _ := state["content"].([]any)
	for _, p := range parts {
		part := asMap(p)
		if text, ok := part["text"].(string); part["type"] == "text" && ok {
			output = append(output, text)
		}
	}
	if len(output) == 0 {
		return nil
	}
	return ptr(strings.Join(output, "\n"))
}

// readTokenUsage reads only bounded numeric counter objects and their timestamps.
// Legacy per-step counters are used only if the parent message has no counters.
func (a OpenCode) readTokenUsage(native string, collect func([]usageSample)) (TokenUsage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	samples, updated, partial := []usageSample{}, (*time.Time)(nil), false
	err := a.snapshot(ctx, func(db openCodeDB) error {
		v2 := false
		if db.v2 {
			if err := db.tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM session_v2 WHERE id=?)", native).Scan(&v2); err != nil {
				return err
			}
		}
		if !v2 && !db.v1 {
			return ErrNotFound
		}
		table, where, order := "message", "CASE WHEN json_valid(data) THEN json_extract(data,'$.role') END='assistant'", "time_created,id"
		if v2 {
			table, where, order = "session_message", "type='assistant'", "seq,id"
		}
		queries := []string{
			"SELECT " + openCodeUsageFields("id", "time_created", "data", "NULL") + " FROM " + table +
				" WHERE session_id=? AND (" + where + ") ORDER BY " + order + " LIMIT " + strconv.Itoa(openCodeRowLimit+1),
		}
		if !v2 {
			queries = append(queries, "SELECT "+openCodeUsageFields("p.id", "p.time_created", "p.data", "p.message_id")+
				" FROM part p WHERE p.session_id=? AND CASE WHEN json_valid(p.data) THEN json_extract(p.data,'$.type') END='step-finish'"+
				" ORDER BY p.time_created,p.id LIMIT "+strconv.Itoa(openCodeRowLimit+1))
		}
		seen, fallback := map[string]bool{}, map[string]bool{}
		budget := openCodeBudget{}
		for i, q := range queries {
			rows, err := db.tx.QueryContext(ctx, q, native)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id, raw, parent, model, provider sql.NullString
				var cost sql.NullFloat64
				var timestamp, completed sql.NullFloat64
				var oversized bool
				if err := rows.Scan(&id, &timestamp, &raw, &completed, &parent, &oversized, &cost, &model, &provider); err != nil {
					rows.Close()
					return err
				}
				if err := budget.consume(false, id.String, raw.String, parent.String); err != nil {
					rows.Close()
					return err
				}
				if i > 0 && !fallback[parent.String] {
					continue
				}
				partial = partial || oversized
				at := openCodeDate(completed)
				if at == nil {
					at = openCodeDate(timestamp)
				}
				sample := usageSample{at: at, model: strPtr(model.String), provider: strPtr(provider.String)}
				if cost.Valid {
					sample.estimate = recordedCost(cost.Float64)
				}
				if raw.Valid {
					tokens, valid := decodeLine([]byte(raw.String))
					if !valid || tokens == nil {
						partial = true
					} else {
						u, valid := openCodeUsage(map[string]any{"tokens": tokens})
						partial = partial || !valid
						sample.total = jsonCount(tokens["total"])
						if u != nil {
							sample.in, sample.out, sample.cacheRead, sample.cacheWrite, sample.reasoning =
								u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens, u.ReasoningTokens
						}
					}
				}
				if nonEmpty(&sample) == nil {
					if i == 0 && !v2 && id.String != "" {
						fallback[id.String] = true
					}
					continue
				}
				if id.String == "" {
					partial = true
					continue
				}
				key := strconv.Itoa(i) + ":" + id.String
				if seen[key] {
					partial = true
					continue
				}
				seen[key] = true
				sample.id = key
				samples = append(samples, sample)
				if at != nil && (updated == nil || at.After(*updated)) {
					updated = at
				}
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return err
			}
			if len(fallback) == 0 {
				break
			}
		}
		return nil
	})
	partial = partial || errors.Is(err, errOpenCodeLimit) || (err != nil && len(samples) > 0)
	if collect != nil {
		collect(samples)
	}
	u := summarizeTokenUsage(a.Agent(), samples, nil, updated, partial)
	u.Daily = dailyTokenUsage(a.Agent(), samples)
	return u, err
}

func openCodeUsageFields(id, stamp, data, parent string) string {
	tokens := "json_extract(" + data + ",'$.tokens')"

	if parent != "NULL" {
		parent = openCodeText(parent, 4096)
	}
	number := func(path string) string {
		return fmt.Sprintf("CASE WHEN json_valid(%[1]s) THEN CASE WHEN json_type(%[1]s,'%[2]s') IN ('integer','real') THEN json_extract(%[1]s,'%[2]s') END END", data, path)
	}
	text := func(path string) string {
		return fmt.Sprintf("CASE WHEN json_valid(%[1]s) THEN CASE WHEN json_type(%[1]s,'%[2]s')='text' THEN substr(json_extract(%[1]s,'%[2]s'),1,512) END END", data, path)
	}
	return fmt.Sprintf("%s,%s,CASE WHEN json_valid(%s) THEN CASE WHEN length(CAST(%s AS BLOB))<=8192 THEN %s END END,"+
		"%s,%s,CASE WHEN json_valid(%s) THEN COALESCE(length(CAST(%s AS BLOB)),0)>8192 ELSE 0 END,%s,%s,%s",
		openCodeText(id, 4096), stamp, data, tokens, tokens, number("$.time.completed"), parent, data, tokens, number("$.cost"),
		"COALESCE("+text("$.modelID")+","+text("$.model.id")+","+text("$.model.modelID")+")",
		"COALESCE("+text("$.providerID")+","+text("$.model.providerID")+")")
}
