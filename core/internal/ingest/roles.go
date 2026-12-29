package ingest

import (
	"context"

	"marro/core/internal/adapters"
)

// Read only the first line of pre-upgrade rollouts, including existing SSH
// mirrors. Never try a remote source path on the local filesystem.
func (p *SSHPuller) BackfillCodexRoles() error {
	rows, err := p.store.DB().Query(`SELECT s.session_id,s.host_id,COALESCE(s.source_path,''),s.is_subagent,COALESCE(c.inode,'')
        FROM sessions s LEFT JOIN source_cursors c USING(host_id,agent,source_path)
        WHERE s.agent='codex' AND s.session_role=''`)
	if err != nil {
		return err
	}
	defer rows.Close()
	roles := map[string]string{}
	for rows.Next() {
		var id, host, path, inode string
		var sub bool
		if err := rows.Scan(&id, &host, &path, &sub, &inode); err != nil {
			return err
		}
		if host != "local" {
			path = p.mirrorFilePath(host, "codex", path, inode)
		}
		role := adapters.CodexHeaderRole(path)
		if role == "unknown" && roles[id] != "" {
			continue
		}
		if role == "unknown" && sub {
			role = "other-subagent"
		}
		roles[id] = role
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return p.store.RestoreRoles(context.Background(), roles)
}
