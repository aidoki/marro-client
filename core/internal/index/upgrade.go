package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

// New consumer indexes use the slim layout. Existing archives remain readable
// until an explicit offline conversion has preserved and verified a separate copy.
func OpenClient(path string) (*Store, error) {
	s, err := Open(path)
	if err != nil {
		return nil, err
	}
	if !s.compact {
		var empty bool
		err = s.db.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM records) AND NOT EXISTS(SELECT 1 FROM sessions)").Scan(&empty)
		if err == nil && empty {
			err = s.Compact(context.Background())
			if err == nil {
				err = s.compactUsage(context.Background())
			}
		}
		if err != nil {
			s.Close()
			return nil, err
		}
	}
	return s, nil
}

// BuildCompact never overwrites either input or an existing output. The caller
// must stop the writer before taking the snapshot if the output will be installed.
func BuildCompact(ctx context.Context, source, dest string) error {
	return buildCandidate(ctx, source, dest, false)
}
func BuildRetained(ctx context.Context, source, dest string) error {
	return buildCandidate(ctx, source, dest, true)
}
func buildCandidate(ctx context.Context, source, dest string, retain bool) error {
	abs, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	uri := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro"}
	src, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer src.Close()
	var exists bool
	if err = src.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='usage_events' AND type='table')").Scan(&exists); err != nil {
		return err
	}
	if !exists && !retain {
		return errors.New("expected unconverted usage table")
	}
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	f.Close()
	if _, err = src.ExecContext(ctx, "VACUUM INTO ?", dest); err != nil {
		return fmt.Errorf("snapshot: %w", err)
	}
	candidate, err := Open(dest)
	if err != nil {
		return err
	}
	defer candidate.Close()
	if retain {
		if !candidate.leanUsage {
			return errors.New("requires compact usage")
		}
		if err = candidate.Maintain(ctx, time.Now(), nil); err != nil {
			return err
		}
		if _, err = candidate.db.ExecContext(ctx, "VACUUM"); err != nil {
			return err
		}
	} else {
		if err = candidate.Compact(ctx); err != nil {
			return err
		}
		if err = candidate.compactUsage(ctx); err != nil {
			return err
		}
	}
	var ok string
	if err = candidate.db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&ok); err != nil {
		return err
	}
	if ok != "ok" {
		return errors.New("integrity check failed")
	}
	var n int
	if err = candidate.db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&n); err != nil {
		return err
	}
	if n != 0 {
		return errors.New("foreign key check failed")
	}
	_, err = candidate.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}
