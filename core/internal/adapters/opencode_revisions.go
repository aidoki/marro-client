package adapters

import (
	"context"
	"fmt"
)

// Revisions includes message/part edits, even when OpenCode has not yet touched the session row.
// Older schemas without child update timestamps are rescanned on each database/WAL change.
func (a OpenCode) Revisions(ctx context.Context, fingerprint string) (map[string]string, error) {
	versions := map[string]string{}
	err := a.snapshot(ctx, func(db openCodeDB) error {
		for _, v2 := range []bool{false, true} {
			if (v2 && !db.v2) || (!v2 && !db.v1) {
				continue
			}
			tables := []string{"session", "message", "part"}
			if v2 {
				tables = []string{"session_v2", "session_message"}
			}
			for i, table := range tables {
				query := "SELECT id,1,time_updated FROM " + table
				extra := ""
				if i > 0 {
					var hasUpdated bool
					if err := db.tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name='time_updated')", table).Scan(&hasUpdated); err != nil {
						return err
					}
					stamp := "time_updated"
					if !hasUpdated {
						stamp = "time_created"
						extra = fingerprint
					}
					query = "SELECT session_id,count(*),max(" + stamp + ") FROM " + table + " GROUP BY session_id"
				}
				rows, err := db.tx.QueryContext(ctx, query)
				if err != nil {
					return err
				}
				for rows.Next() {
					var id string
					var count, stamp int64
					if err := rows.Scan(&id, &count, &stamp); err != nil {
						rows.Close()
						return err
					}
					if i == 0 {
						versions[id] = table
					}
					if _, ok := versions[id]; ok {
						versions[id] += fmt.Sprintf(":%s:%d:%d%s", table, count, stamp, extra)
					}
				}
				if err := rows.Close(); err != nil {
					return err
				}
				if err := rows.Err(); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return versions, err
}
