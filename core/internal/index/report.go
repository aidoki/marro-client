package index

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

type Coverage struct {
	Hosts        []Host   `json:"hosts"`
	OfflineHosts []string `json:"offline_hosts,omitempty"`
	GeneratedAt  int64    `json:"generated_at"`
}

// BriefingUsage covers a single generation, including intermediate model calls.
// Known call counts distinguish missing data from free or local reports.
type BriefingUsage struct {
	Calls            int     `json:"calls"`
	TokenCalls       int     `json:"token_calls"`
	CostCalls        int     `json:"cost_calls"`
	EstimatedCalls   int     `json:"estimated_calls"`
	InputTokens      int64   `json:"input_tokens"` // Excludes cache reads and writes.
	OutputTokens     int64   `json:"output_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	CostUSD          float64 `json:"cost_usd"`
}

func optionalReportJSON[T any](v *T) (sql.NullString, error) {
	if v == nil {
		return sql.NullString{}, nil
	}
	data, err := json.Marshal(v)
	return sql.NullString{String: string(data), Valid: err == nil}, err
}

func (s *Store) Coverage(ctx context.Context) (Coverage, error) {
	hosts, err := s.ListHosts(ctx)
	c := Coverage{Hosts: hosts, GeneratedAt: time.Now().UnixMilli()}
	for _, h := range hosts {
		if h.Enabled && h.Status == "offline" {
			c.OfflineHosts = append(c.OfflineHosts, h.HostID)
		}
	}
	return c, err
}

func (s *Store) currentCoverage(ctx context.Context) (string, error) {
	c, err := s.Coverage(ctx)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(c)
	return string(data), err
}

func migrateReports(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Upgrade independently shipped sets of columns in one transaction.
	var freshness, source, coverage, usage bool
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('briefings') WHERE name='freshness'),
 EXISTS(SELECT 1 FROM pragma_table_info('briefings') WHERE name='body_source'),
 EXISTS(SELECT 1 FROM pragma_table_info('briefings') WHERE name='work_coverage_json'),
 EXISTS(SELECT 1 FROM pragma_table_info('briefings') WHERE name='usage_json')`).Scan(&freshness, &source, &coverage, &usage); err != nil {
		return err
	}
	if !freshness {
		if _, err = tx.Exec(`ALTER TABLE briefings ADD COLUMN freshness TEXT NOT NULL DEFAULT '';
 ALTER TABLE briefings ADD COLUMN omitted_count INTEGER NOT NULL DEFAULT 0;
 ALTER TABLE briefings ADD COLUMN needs_check INTEGER NOT NULL DEFAULT 0;`); err != nil {
			return err
		}
	}
	if !source {
		if _, err = tx.Exec(`ALTER TABLE briefings ADD COLUMN body_source TEXT NOT NULL DEFAULT '';
 ALTER TABLE briefings ADD COLUMN fallback_reason TEXT NOT NULL DEFAULT '';`); err != nil {
			return err
		}
	}
	if !coverage {
		if _, err = tx.Exec("ALTER TABLE briefings ADD COLUMN work_coverage_json TEXT"); err != nil {
			return err
		}
	}
	if !usage {
		if _, err = tx.Exec("ALTER TABLE briefings ADD COLUMN usage_json TEXT"); err != nil {
			return err
		}
	}
	return tx.Commit()
}
