package index

import (
	"encoding/json"
	"path"
	"strings"
)

// SessionFilter is a display preference. It never affects ingestion or accounting.
type SessionFilter struct {
	Minimum int64              `json:"minimum"`
	Paths   []SessionDirectory `json:"paths"`
}

type SessionDirectory struct {
	Host string `json:"host"`
	Path string `json:"path"`
}

// HiddenSQL returns the IDs to suppress before result limits. Unknown totals stay visible.
// Match literal path components, including names containing SQL wildcard characters.
func (f SessionFilter) HiddenSQL() (string, []any) {
	var queries []string
	var args []any
	if f.Minimum > 0 {
		queries = append(queries, "SELECT session_id FROM usage_events GROUP BY session_id HAVING SUM("+EventTokensSQL+") < ?")
		args = append(args, f.Minimum)
	}
	var dirs []SessionDirectory
	for _, dir := range f.Paths {
		if !path.IsAbs(dir.Path) {
			continue
		}
		dir.Path = strings.TrimSuffix(path.Clean(dir.Path), "/") + "/"
		dirs = append(dirs, dir)
	}
	if len(dirs) > 0 {
		data, _ := json.Marshal(dirs)
		queries = append(queries, `SELECT session_id FROM sessions
 WHERE EXISTS (SELECT 1 FROM json_each(?) d
 WHERE (d.value->>'host'='' OR d.value->>'host'=sessions.host_id)
 AND instr(COALESCE(NULLIF(cwd,''),repo_root,'') || '/', d.value->>'path')=1
 AND COALESCE(NULLIF(cwd,''),repo_root,'') <> '')`)
		args = append(args, string(data))
	}
	return strings.Join(queries, " UNION ALL "), args
}

func (f SessionFilter) listingFlag() (string, []any) {
	ids, args := f.HiddenSQL()
	if ids == "" {
		return "0", nil
	}
	return "s.session_id IN (" + ids + ")", args
}
