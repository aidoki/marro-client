package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"marro/core/internal/ingest"
	"marro/core/internal/source"
)

type sourceSettings struct {
	Catalog       *source.Catalog          `json:"catalog"`
	Previous      *source.Catalog          `json:"previous,omitempty"`
	Formats       []source.FolderFormat    `json:"formats"`
	DefaultAgents map[string]string        `json:"default_agents"`
	LocalPaths    []ingest.LocalSourcePath `json:"local_paths"`
	Problem       string                   `json:"problem,omitempty"`
}

type sourceManager struct {
	mu     sync.Mutex
	daemon *Instance
	state  sourceSettings
}

func loadSources(d *Instance) *sourceManager {
	m := &sourceManager{daemon: d, state: sourceSettings{
		Catalog: &source.Catalog{Schema: 1, Sources: []source.Definition{}},
		Formats: source.FolderFormats, DefaultAgents: source.DefaultAgents(),
	}}
	read := func(name string) (*source.Catalog, error) {
		file, err := os.Open(filepath.Join(d.dataDir, name))
		if err != nil {
			return nil, err
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, source.MaxBytes+1))
		if err != nil {
			return nil, err
		}
		c, err := m.Parse(raw)
		if err != nil {
			return nil, err
		}
		return &c, nil
	}
	current, err := read("sources.json")
	if errors.Is(err, os.ErrNotExist) {
		return m
	}
	previous, _ := read("sources.previous.json")
	if err == nil {
		err = m.check(context.Background(), current)
	}
	if err != nil {
		m.state.Problem = err.Error()
		if previous != nil && m.check(context.Background(), previous) == nil {
			m.state.Catalog = previous
		}
	} else {
		m.state.Catalog = current
		m.state.Previous = previous
	}
	d.Collector.SetCatalog(m.state.Catalog)
	return m
}

func (m *sourceManager) Settings() any {
	m.mu.Lock()
	defer m.mu.Unlock()
	settings := m.state
	settings.LocalPaths = m.daemon.Collector.LocalSourcePaths()
	return settings
}

func (m *sourceManager) Parse(raw []byte) (source.Catalog, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return source.Catalog{}, err
	}
	return source.Parse(raw, home)
}

func (m *sourceManager) check(ctx context.Context, c *source.Catalog) error {
	d := m.daemon
	d.targetsMu.RLock()
	targets := d.remoteTargets
	d.targetsMu.RUnlock()
	return d.Collector.CheckCatalog(ctx, c, d.dataDir, targets)
}

func (m *sourceManager) Preview(ctx context.Context, c *source.Catalog) (ingest.SourcePreview, error) {
	if err := m.check(ctx, c); err != nil {
		return ingest.SourcePreview{}, err
	}
	return m.daemon.Collector.PreviewCatalog(ctx, c)
}

func (m *sourceManager) Apply(ctx context.Context, c *source.Catalog) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.check(ctx, c); err != nil {
		return err
	}
	d := m.daemon
	if err := writeSources(d.dataDir, "sources.previous.json", m.state.Catalog); err != nil {
		return err
	}
	if err := writeSources(d.dataDir, "sources.json", c); err != nil {
		return err
	}
	m.state.Previous, m.state.Catalog, m.state.Problem = m.state.Catalog, c, ""
	d.Collector.SetCatalog(c)
	if c.ChangedRemoteRoots(m.state.Previous) > 0 {
		select {
		case d.wakeCh <- struct{}{}:
		default:
		}
	}
	select {
	case d.sourceChanges <- struct{}{}:
	default:
	}
	return nil
}

func writeSources(dir, name string, c *source.Catalog) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if len(raw) > source.MaxBytes {
		return fmt.Errorf("source catalog exceeds 512 KiB")
	}
	f, err := os.CreateTemp(dir, ".sources-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}
