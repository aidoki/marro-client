package adapters

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const workBuddySourceLimit = 32 << 20

var (
	// ErrWorkBuddySource identifies an unavailable WorkBuddy native source.
	ErrWorkBuddySource = errors.New("WorkBuddy source unavailable")
	// ErrWorkBuddySourceLimit identifies an indexed transcript exceeding the read limit.
	ErrWorkBuddySourceLimit      = errors.New("WorkBuddy source limit exceeded")
	workBuddyID                  = regexp.MustCompile(`^[A-Za-z0-9_:.-]+$`)
	workBuddyWorkspaceSeparators = regexp.MustCompile(`[-/\\:]+`)
)

// WorkBuddy reads WorkBuddy's current-account local Session index and JSONL.
type WorkBuddy struct{}

func init() { Register(WorkBuddy{}) }

func (WorkBuddy) Agent() string { return "workbuddy" }

func (WorkBuddy) Root() string {
	for _, variable := range []string{"MARRO_WORKBUDDY_HOME", "WORKBUDDY_CONFIG_DIR"} {
		if root := strings.TrimSpace(os.Getenv(variable)); root != "" {
			return workBuddyPath(root)
		}
	}
	return filepath.Join(home(), ".workbuddy")
}

func workBuddyPath(path string) string {
	if path == "~" {
		return home()
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, "~\\") {
		return filepath.Join(home(), path[2:])
	}
	return path
}

func workBuddyAuthPath() string {
	if path := strings.TrimSpace(os.Getenv("MARRO_WORKBUDDY_AUTH_FILE")); path != "" {
		return workBuddyPath(path)
	}
	base := filepath.Join(home(), ".local", "share")
	switch runtime.GOOS {
	case "darwin":
		base = filepath.Join(home(), "Library", "Application Support")
	case "windows":
		base = filepath.Join(home(), "AppData", "Local")
	}
	return filepath.Join(base, "CodeBuddyExtension", "Data", "Public", "auth", "workbuddy-desktop.info")
}

type workBuddyAccount struct {
	uid, enterprise string
}

func (a workBuddyAccount) directory() string {
	enterprise := a.enterprise
	if enterprise == "" {
		enterprise = "personal"
	}
	return "user-" + a.uid + "-" + enterprise
}

func workBuddySegment(value string) bool {
	return value != "" && value != "." && value != ".." && len(value) <= 255 &&
		!strings.ContainsAny(value, "/\\\x00") && filepath.VolumeName(value) == ""
}

func workBuddyNativeID(value string) bool {
	return workBuddySegment(value) && workBuddyID.MatchString(value)
}

func currentWorkBuddyAccount() (workBuddyAccount, error) {
	path := workBuddyAuthPath()
	root, err := openWorkBuddyRoot(filepath.Dir(path))
	if err != nil {
		return workBuddyAccount{}, ErrWorkBuddySource
	}
	defer root.Close()
	name := filepath.Base(path)
	if _, err := root.Lstat(name + ".logged-out"); !errors.Is(err, os.ErrNotExist) {
		return workBuddyAccount{}, ErrWorkBuddySource
	}
	data, err := readWorkBuddyFile(root, name, 1<<20)
	if err != nil {
		return workBuddyAccount{}, ErrWorkBuddySource
	}
	var record struct {
		Account *struct {
			UID        string `json:"uid"`
			Enterprise string `json:"enterpriseId"`
		} `json:"account"`
	}
	if json.Unmarshal(data, &record) != nil || record.Account == nil {
		return workBuddyAccount{}, ErrWorkBuddySource
	}
	out := workBuddyAccount{uid: strings.TrimSpace(record.Account.UID), enterprise: strings.TrimSpace(record.Account.Enterprise)}
	if !workBuddySegment(out.uid) || (out.enterprise != "" && !workBuddySegment(out.enterprise)) || !workBuddySegment(out.directory()) {
		return workBuddyAccount{}, ErrWorkBuddySource
	}
	if _, err := root.Lstat(name + ".logged-out"); !errors.Is(err, os.ErrNotExist) {
		return workBuddyAccount{}, ErrWorkBuddySource
	}
	return out, nil
}

func verifyWorkBuddyAccount(account workBuddyAccount) error {
	current, err := currentWorkBuddyAccount()
	if err != nil || current != account {
		return ErrWorkBuddySource
	}
	return nil
}

func openWorkBuddyRoot(path string) (*os.Root, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, ErrWorkBuddySource
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	after, err := root.Stat(".")
	if err != nil || !os.SameFile(before, after) {
		root.Close()
		return nil, ErrWorkBuddySource
	}
	return root, nil
}

func workBuddyStat(root *os.Root, name string) (os.FileInfo, error) {
	if !filepath.IsLocal(name) {
		return nil, ErrWorkBuddySource
	}
	var prefix string
	for _, component := range strings.Split(filepath.Dir(name), string(filepath.Separator)) {
		prefix = filepath.Join(prefix, component)
		info, err := root.Lstat(prefix)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, ErrWorkBuddySource
		}
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrWorkBuddySource
	}
	return info, nil
}

func readWorkBuddyFile(root *os.Root, name string, limit int64) ([]byte, error) {
	before, err := workBuddyStat(root, name)
	if err != nil {
		return nil, err
	}
	if before.Size() > limit {
		return nil, ErrWorkBuddySourceLimit
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, ErrWorkBuddySource
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return nil, ErrWorkBuddySource
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, ErrWorkBuddySource
	}
	if int64(len(data)) > limit {
		return nil, ErrWorkBuddySourceLimit
	}
	after, err := workBuddyStat(root, name)
	if err != nil || !sameWorkBuddyFile(before, after) {
		return nil, ErrWorkBuddySource
	}
	return data, nil
}

func sameWorkBuddyFile(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() &&
		a.ModTime().Equal(b.ModTime()) && birthTime(a).Equal(birthTime(b))
}

func (w WorkBuddy) listRows(root *os.Root, account workBuddyAccount, native string) ([]Summary, error) {
	const index = "workbuddy.db"
	before, err := workBuddyStat(root, index)
	if err != nil {
		return nil, ErrWorkBuddySource
	}
	walBefore, err := workBuddyStat(root, index+"-wal")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, ErrWorkBuddySource
	}
	shmBefore, err := workBuddyStat(root, index+"-shm")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, ErrWorkBuddySource
	}
	if _, err := workBuddyStat(root, index+"-journal"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, ErrWorkBuddySource
	}
	absolute, err := filepath.Abs(filepath.Join(root.Name(), index))
	if err != nil {
		return nil, ErrWorkBuddySource
	}
	queryOptions := "mode=ro&_pragma=busy_timeout(1500)&_pragma=query_only(1)&_pragma=trusted_schema(0)"
	if walBefore != nil && walBefore.Size() != 0 {
		// Reading the live WAL uses SQLite's existing shared-memory sidecar.
		// A missing sidecar would require creating provider files.
		if shmBefore == nil {
			return nil, ErrWorkBuddySource
		}
	} else {
		queryOptions += "&immutable=1"
	}
	uri := &url.URL{Scheme: "file", Path: filepath.ToSlash(absolute), RawQuery: queryOptions}
	if runtime.GOOS == "windows" && !strings.HasPrefix(uri.Path, "/") {
		uri.Path = "/" + uri.Path
	}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, ErrWorkBuddySource
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, ErrWorkBuddySource
	}
	defer tx.Rollback()
	query := `SELECT id,cwd,title,custom_title,status,created_at,updated_at,model FROM sessions
		WHERE user_id = ? AND deleted_at IS NULL AND transport = 'local'`
	args := []any{account.uid}
	if native != "" {
		query += " AND id = ?"
		args = append(args, native)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, ErrWorkBuddySource
	}
	defer rows.Close()
	var out []Summary
	for rows.Next() {
		var id, cwd, title, custom, status, model sql.NullString
		var createdAt, updatedAt any
		if err := rows.Scan(&id, &cwd, &title, &custom, &status, &createdAt, &updatedAt, &model); err != nil {
			return nil, ErrWorkBuddySource
		}
		created, updated := workBuddyTime(createdAt), workBuddyTime(updatedAt)
		if !workBuddyNativeID(id.String) || strings.TrimSpace(cwd.String) == "" || created == nil || updated == nil {
			return nil, ErrWorkBuddySource
		}
		summary := Summary{
			ID: MakeID(w.Agent(), id.String), Agent: w.Agent(), Title: strings.TrimSpace(custom.String),
			Cwd: strPtr(strings.TrimSpace(cwd.String)), StartedAt: *created, UpdatedAt: *updated, Model: strPtr(strings.TrimSpace(model.String)),
			Structure: Structure{IsSubagent: ptr(false)}, ProviderArchived: ptr(strings.EqualFold(strings.TrimSpace(status.String), "archived")),
		}
		if summary.Title == "" {
			summary.Title = strings.TrimSpace(title.String)
		}
		if summary.Title == "" {
			summary.Title = DefaultTitle
		}
		out = append(out, summary)
	}
	after, err := workBuddyStat(root, index)
	if rows.Err() != nil || err != nil || !sameWorkBuddyFile(before, after) || verifyWorkBuddyAccount(account) != nil {
		return nil, ErrWorkBuddySource
	}
	walAfter, err := workBuddyStat(root, index+"-wal")
	if (err != nil && !errors.Is(err, os.ErrNotExist)) || (walBefore == nil) != (walAfter == nil) ||
		(walBefore != nil && !sameWorkBuddyFile(walBefore, walAfter)) {
		return nil, ErrWorkBuddySource
	}
	activeRoot, err := os.Lstat(root.Name())
	heldRoot, heldErr := root.Stat(".")
	if err != nil || heldErr != nil || !os.SameFile(activeRoot, heldRoot) {
		return nil, ErrWorkBuddySource
	}
	return out, nil
}

func workBuddyTime(raw any) *time.Time {
	var millis float64
	switch value := raw.(type) {
	case time.Time:
		out := value.UTC()
		return &out
	case int64:
		millis = float64(value)
	case float64:
		millis = value
	case string:
		parsed, err := time.Parse(time.RFC3339Nano, value)
		if err != nil {
			return nil
		}
		return ptr(parsed.UTC())
	default:
		return nil
	}
	if millis <= 0 || millis >= 253402300800000 || math.IsNaN(millis) || math.IsInf(millis, 0) {
		return nil
	}
	seconds, fraction := math.Modf(millis / 1000)
	return ptr(time.Unix(int64(seconds), int64(math.Round(fraction*1e9))).UTC())
}

func (w WorkBuddy) List() ([]Summary, error) {
	root, err := openWorkBuddyRoot(w.Root())
	if errors.Is(err, os.ErrNotExist) {
		return []Summary{}, nil
	}
	if err != nil {
		return nil, ErrWorkBuddySource
	}
	defer root.Close()
	if _, err := workBuddyStat(root, "workbuddy.db"); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Summary{}, nil
		}
		return nil, ErrWorkBuddySource
	}
	account, err := currentWorkBuddyAccount()
	if err != nil {
		return nil, err
	}
	items, err := w.listRows(root, account, "")
	if err != nil {
		return nil, err
	}
	SortByTime(items)
	return items, nil
}

func workBuddyWorkspaceKey(cwd string) string {
	normalized := strings.Trim(workBuddyWorkspaceSeparators.ReplaceAllString(cwd, "-"), "-")
	if len(normalized) <= 255 {
		return normalized
	}
	checksum := uint32(5381)
	for _, b := range []byte(normalized) {
		checksum = (checksum * 33) ^ uint32(b)
	}
	prefix := normalized[:180]
	for !utf8.ValidString(prefix) {
		prefix = prefix[:len(prefix)-1]
	}
	return prefix + "-" + strconv.FormatUint(uint64(checksum), 36)
}

func workBuddyTranscript(root *os.Root, account workBuddyAccount, cwd, native string) (string, error) {
	keys := []string{workBuddyWorkspaceKey(cwd)}
	if canonical, err := filepath.EvalSymlinks(cwd); err == nil {
		if full, err := filepath.Abs(canonical); err == nil {
			keys = slices.Compact([]string{workBuddyWorkspaceKey(full), keys[0]})
		}
	}
	for _, key := range keys {
		if !workBuddySegment(key) {
			return "", ErrWorkBuddySource
		}
	}
	for _, owner := range []string{"", account.directory()} {
		for _, key := range keys {
			project := filepath.Join(owner, "projects", key)
			direct := filepath.Join(project, native+".jsonl")
			if _, err := workBuddyStat(root, direct); err == nil {
				return direct, nil
			} else if !errors.Is(err, os.ErrNotExist) {
				return "", ErrWorkBuddySource
			}
			raw, err := readWorkBuddyFile(root, filepath.Join(project, native+".acp-session.json"), 16<<10)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", ErrWorkBuddySource
			}
			var alias struct {
				ID string `json:"acpSessionId"`
			}
			if json.Unmarshal(raw, &alias) != nil || !workBuddySegment(alias.ID) {
				return "", ErrWorkBuddySource
			}
			linked := filepath.Join(project, alias.ID+".jsonl")
			if _, err := workBuddyStat(root, linked); err == nil {
				return linked, nil
			} else if !errors.Is(err, os.ErrNotExist) {
				return "", ErrWorkBuddySource
			}
		}
	}
	return "", ErrWorkBuddySource
}

func (w WorkBuddy) resolve(native string) (*os.Root, workBuddyAccount, Summary, string, error) {
	if !workBuddyNativeID(native) {
		return nil, workBuddyAccount{}, Summary{}, "", ErrNotFound
	}
	account, err := currentWorkBuddyAccount()
	if err != nil {
		return nil, account, Summary{}, "", err
	}
	root, err := openWorkBuddyRoot(w.Root())
	if err != nil {
		return nil, account, Summary{}, "", ErrWorkBuddySource
	}
	items, err := w.listRows(root, account, native)
	if err != nil || len(items) > 1 {
		root.Close()
		return nil, account, Summary{}, "", ErrWorkBuddySource
	}
	if len(items) == 0 {
		root.Close()
		return nil, account, Summary{}, "", ErrNotFound
	}
	item := items[0]
	path, err := workBuddyTranscript(root, account, *item.Cwd, native)
	if err != nil || verifyWorkBuddyAccount(account) != nil {
		root.Close()
		return nil, account, Summary{}, "", ErrWorkBuddySource
	}
	item.SourcePath = filepath.Join(root.Name(), path)
	return root, account, item, path, nil
}

func (w WorkBuddy) SourceFiles(native string) []string {
	root, _, item, _, err := w.resolve(native)
	if err != nil {
		return nil
	}
	root.Close()
	return []string{item.SourcePath}
}

func (w WorkBuddy) Get(native string) (*Session, error) {
	root, account, item, path, err := w.resolve(native)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	content, err := readWorkBuddyFile(root, path, workBuddySourceLimit)
	if errors.Is(err, ErrWorkBuddySourceLimit) {
		return nil, err
	}
	if err != nil || !utf8.Valid(content) {
		return nil, ErrWorkBuddySource
	}
	if bytes.Count(content, []byte{'\n'}) > workBuddyRowLimit {
		return nil, ErrWorkBuddySourceLimit
	}
	out := &Session{Summary: item, Metadata: map[string]any{}}
	if err := parseWorkBuddyTranscript(out, bytes.Split(content, []byte("\n"))); err != nil {
		return nil, err
	}
	if err := verifyWorkBuddyAccount(account); err != nil {
		return nil, err
	}
	out.MessageCount = ptr(len(out.Messages))
	return out, nil
}
