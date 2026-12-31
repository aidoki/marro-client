package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"marro/core/internal/briefing"
	"marro/core/internal/i18n"
	"marro/core/internal/index"
	"marro/core/internal/ingest"
	"marro/core/internal/ipc"
	"marro/core/internal/snapshot"
	"marro/core/internal/source"
	"marro/core/internal/timeline"
)

// Config defines persistent daemon configuration loaded from <dataDir>/config.json.
type Config struct {
	RemoteTargets     []ingest.RemoteTarget `json:"remote_targets,omitempty"`
	RemotePollSeconds int                   `json:"remote_poll_seconds,omitempty"`
	ReconcileSeconds  int                   `json:"reconcile_seconds,omitempty"`
}

// Options configures a daemon Instance (supporting test overrides).
type Options struct {
	CompactNew         bool // Use the consumer storage policy when creating a new index.
	DataDir            string
	LocalRoots         []ingest.SourceRoot
	RemoteTargets      []ingest.RemoteTarget
	SSHRunner          ingest.SSHRunner
	RemotePollInterval time.Duration
	RemoteHostTimeout  time.Duration
	IdleThreshold      time.Duration
	IdlePollInterval   time.Duration
	ReconcileInterval  time.Duration
	DisableSocket      bool
	UpdatePrices       bool
	ExternalWatcher    bool // When true, skip Go fsnotify kqueue watcher and rely on POST /v1/ingest/notify (e.g. macOS FSEventStream).
}

// Instance runs the full Marro Core background daemon:
// local per-path watcher + adaptive SSH read-only puller + automatic timeline/briefing/snapshot refresh + Unix IPC.
type Instance struct {
	Store     *index.Store
	Collector *ingest.Collector
	SSHPuller *ingest.SSHPuller
	Timeline  *timeline.Engine
	Briefing  *briefing.Generator
	Snapshot  *snapshot.Builder
	IPC       *ipc.Server

	dataDir            string
	sockPath           string
	snapPath           string
	remoteTargets      []ingest.RemoteTarget
	remotePollInterval time.Duration
	remoteHostTimeout  time.Duration
	idleThreshold      time.Duration
	idlePollInterval   time.Duration
	reconcileInterval  time.Duration
	disableSocket      bool
	updatePrices       bool
	externalWatcher    bool

	refreshRunning  atomic.Bool
	pulling         sync.Map
	targetsMu       sync.RWMutex
	refreshMu       sync.Mutex
	sleeping        atomic.Bool
	lastActivityAt  atomic.Int64
	sourceChanges   chan struct{}
	wakeCh          chan struct{}
	localChanges    chan struct{}
	progressChanges chan struct{}
}

// LoadConfig reads <dataDir>/config.json when present; missing file returns an empty default Config.
func LoadConfig(dataDir string) (Config, error) {
	p := filepath.Join(dataDir, "config.json")
	data, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, err
	}
	// Extend the previous macOS default set without expanding custom allowlists.
	for _, target := range cfg.RemoteTargets {
		a := target.Agents
		if len(a) == 3 && a["codex"] == "~/.codex/sessions" && a["claude"] == "~/.claude/projects" && a["agy"] == "~/.gemini/antigravity-cli" {
			defaults := source.DefaultAgents()
			a["pi"], a["opencode"] = defaults["pi"], defaults["opencode"]
		}
	}
	return cfg, nil
}

// New constructs a wired daemon Instance.
func New(opts Options) (*Instance, error) {
	if opts.DataDir == "" {
		h, _ := os.UserHomeDir()
		opts.DataDir = filepath.Join(h, ".marro")
	}
	cfg, err := LoadConfig(opts.DataDir)
	if err != nil {
		return nil, err
	}
	targets := opts.RemoteTargets
	if len(targets) == 0 {
		targets = cfg.RemoteTargets
	}
	var invalidTargetMsgs []string
	targets, invalidTargetMsgs = SanitizeRemoteTargets(targets)
	for _, msg := range invalidTargetMsgs {
		fmt.Fprintf(os.Stderr, "marro: ignoring invalid remote target in config: %s\n", msg)
	}
	pollInterval := opts.RemotePollInterval
	if pollInterval <= 0 {
		if cfg.RemotePollSeconds > 0 {
			pollInterval = time.Duration(cfg.RemotePollSeconds) * time.Second
		} else {
			pollInterval = 2 * time.Minute
		}
	}
	reconcileInterval := opts.ReconcileInterval
	if reconcileInterval <= 0 {
		if cfg.ReconcileSeconds > 0 {
			reconcileInterval = time.Duration(cfg.ReconcileSeconds) * time.Second
		} else {
			reconcileInterval = 5 * time.Minute
		}
	}
	idleThreshold := opts.IdleThreshold
	if idleThreshold <= 0 {
		idleThreshold = 15 * time.Minute
	}
	idlePollInterval := opts.IdlePollInterval
	if idlePollInterval <= 0 {
		idlePollInterval = 10 * time.Minute
	}
	remoteHostTimeout := opts.RemoteHostTimeout
	if remoteHostTimeout <= 0 {
		remoteHostTimeout = 15 * time.Minute
	}
	roots := opts.LocalRoots
	useDynamicDefaults := roots == nil
	if useDynamicDefaults {
		roots = ingest.DefaultLocalRoots()
	}

	dbPath := filepath.Join(opts.DataDir, "index.db")
	snapPath := filepath.Join(opts.DataDir, "cache", "menubar-snapshot.json")
	sockPath := filepath.Join(opts.DataDir, "run", "core.sock")
	mirrorDir := filepath.Join(opts.DataDir, "remote-mirror")

	open := index.Open
	if opts.CompactNew {
		open = index.OpenClient
	}
	store, err := open(dbPath)
	if err != nil {
		return nil, err
	}
	// An interrupted refresh must never hide the last successful report.
	if _, err := store.DB().Exec("UPDATE briefings SET freshness='failed' WHERE freshness='updating'"); err != nil {
		store.Close()
		return nil, err
	}
	tl := timeline.NewEngine(store)
	br := briefing.NewGenerator(store, tl)
	br.SchedulePath = filepath.Join(opts.DataDir, "brief-schedule.json")
	snap := snapshot.NewBuilder(store, snapPath)
	br.EstimateCost = snap.EstimateBriefingCost
	col := ingest.NewCollector(store, roots)
	if useDynamicDefaults {
		col.SetDynamicDefaultRoots(true)
	}
	puller := ingest.NewSSHPuller(store, col, mirrorDir, opts.SSHRunner)
	if err := puller.BackfillCodexRoles(); err != nil {
		store.Close()
		return nil, fmt.Errorf("restore Codex roles: %w", err)
	}

	inst := &Instance{
		Store:              store,
		Collector:          col,
		SSHPuller:          puller,
		Timeline:           tl,
		Briefing:           br,
		Snapshot:           snap,
		dataDir:            opts.DataDir,
		sockPath:           sockPath,
		snapPath:           snapPath,
		remoteTargets:      targets,
		remotePollInterval: pollInterval,
		remoteHostTimeout:  remoteHostTimeout,
		idleThreshold:      idleThreshold,
		idlePollInterval:   idlePollInterval,
		reconcileInterval:  reconcileInterval,
		disableSocket:      opts.DisableSocket,
		externalWatcher:    opts.ExternalWatcher,
		updatePrices:       opts.UpdatePrices,
		sourceChanges:      make(chan struct{}, 1),
		wakeCh:             make(chan struct{}, 1),
		localChanges:       make(chan struct{}, 1),
		progressChanges:    make(chan struct{}, 1),
	}
	inst.lastActivityAt.Store(time.Now().UnixMilli())

	// Register configured SSH targets in hosts table immediately so briefings report offline hosts accurately.
	for _, t := range targets {
		if strings.TrimSpace(t.HostID) == "" || strings.EqualFold(strings.TrimSpace(t.HostID), "local") {
			continue
		}
		_ = store.UpsertHost(context.Background(), index.Host{
			HostID:   t.HostID,
			Label:    t.Label,
			Kind:     "ssh",
			SSHAlias: t.SSHAlias,
			Enabled:  true,
			Status:   "unknown",
		})
	}

	queueRefresh := func(context.Context) {
		select {
		case inst.localChanges <- struct{}{}:
		default:
		}
	}
	col.SetOnWatchUpdate(func(ctx context.Context) {
		inst.MarkActivity()
		queueRefresh(ctx)
	})
	puller.SetOnIngested(func(ctx context.Context) {
		// Direct pulls have no background loop to drain the refresh queue.
		if !inst.refreshRunning.Load() {
			inst.afterIngest(ctx)
			return
		}
		queueRefresh(ctx)
	})
	puller.OnProgress = func(context.Context) {
		select {
		case inst.progressChanges <- struct{}{}:
		default:
		}
	}
	puller.SetOnStatusChanged(func(ctx context.Context, _, previous, _ string) {
		_ = inst.Store.MarkAllActiveBriefingsStale(ctx)
		// Recovery changes report coverage immediately, including zero-file pulls.
		if previous != "unknown" || !inst.refreshRunning.Load() {
			inst.afterIngest(ctx)
			inst.IPC.Notify("briefing_updated")
			return
		}
		queueRefresh(ctx)
	})

	srv := ipc.NewServer(store, tl, br, snap, inst.SyncNow)
	srv.SetLocalSyncNow(inst.SyncLocalNow)
	srv.SetOnPresence(func(ctx context.Context, event string) {
		switch event {
		case "sleep":
			inst.sleeping.Store(true)
		case "wake", "unlock":
			inst.sleeping.Store(false)
			inst.lastActivityAt.Store(time.Now().UnixMilli())
			now := time.Now()
			_, errM := inst.Briefing.EnsureAutoMorning(ctx, now)
			_, _ = inst.Briefing.EnsureAutoPeriodBriefings(ctx, now)
			if errM == nil {
				_, _ = inst.Snapshot.WriteAtomic(ctx)
				srv.Notify("snapshot_updated")
				srv.Notify("briefing_updated")
			}
			select {
			case inst.wakeCh <- struct{}{}:
			default:
			}
		}
	})
	srv.TrajectorySources = puller
	srv.Agent.LocalReply = puller.LocalReply
	srv.Sources = loadSources(inst)
	srv.SetGetRoots(inst.Collector.Roots)
	srv.SetOnIngestPaths(func(ctx context.Context, paths []string) (ipc.IngestNotifyResult, error) {
		stats, err := inst.Collector.IngestPaths(ctx, paths)
		res := ipc.IngestNotifyResult{
			FilesScanned: stats.FilesScanned,
			FilesUpdated: stats.FilesUpdated,
		}
		for _, fe := range stats.FileErrors {
			res.Errors = append(res.Errors, ipc.IngestFileError{
				Path:      fe.Path,
				Error:     fe.Error,
				Retryable: fe.Retryable,
			})
		}
		return res, err
	})
	srv.SetConfigHandlers(
		func() (any, error) { return LoadConfig(inst.dataDir) },
		func(raw []byte) error {
			var cfg Config
			if err := json.Unmarshal(raw, &cfg); err != nil {
				return err
			}
			if err := ValidateConfig(cfg); err != nil {
				return err
			}
			if err := SaveConfig(inst.dataDir, cfg); err != nil {
				return err
			}
			inst.targetsMu.Lock()
			inst.remoteTargets = cfg.RemoteTargets
			inst.targetsMu.Unlock()
			activeIDs := map[string]bool{}
			for _, t := range cfg.RemoteTargets {
				activeIDs[t.HostID] = true
				_ = inst.Store.UpsertHost(context.Background(), index.Host{
					HostID: t.HostID, Label: t.Label, Kind: "ssh", SSHAlias: t.SSHAlias, Enabled: true, Status: "unknown",
				})
			}
			if hosts, herr := inst.Store.ListHosts(context.Background()); herr == nil {
				for _, h := range hosts {
					if h.HostID != "local" && h.Kind == "ssh" && !activeIDs[h.HostID] && h.Enabled {
						h.Enabled = false
						_ = inst.Store.UpsertHost(context.Background(), h)
					}
				}
			}
			inst.afterIngest(context.Background())
			select {
			case inst.wakeCh <- struct{}{}:
			default:
			}
			return nil
		},
	)
	inst.IPC = srv
	return inst, nil
}

// SanitizeRemoteTargets filters out invalid/reserved/duplicate remote targets on startup
// and reports human-readable rejection reasons so bad legacy config never overrides the local host.
func SanitizeRemoteTargets(targets []ingest.RemoteTarget) ([]ingest.RemoteTarget, []string) {
	seen := map[string]bool{}
	valid := make([]ingest.RemoteTarget, 0, len(targets))
	var invalid []string
	for _, t := range targets {
		id := strings.TrimSpace(t.HostID)
		if id == "" {
			invalid = append(invalid, "remote target host_id must not be empty")
			continue
		}
		lower := strings.ToLower(id)
		if lower == "local" {
			invalid = append(invalid, fmt.Sprintf("host_id %q is reserved for the local host", id))
			continue
		}
		if seen[lower] {
			invalid = append(invalid, fmt.Sprintf("duplicate remote target host_id %q", id))
			continue
		}
		if strings.TrimSpace(t.SSHAlias) == "" {
			invalid = append(invalid, fmt.Sprintf("remote target %q ssh_alias must not be empty", id))
			continue
		}
		seen[lower] = true
		t.HostID = id
		valid = append(valid, t)
	}
	return valid, invalid
}

// ValidateConfig enforces invariants on daemon configuration before persistence or state mutation.
func ValidateConfig(cfg Config) error {
	_, invalid := SanitizeRemoteTargets(cfg.RemoteTargets)
	if len(invalid) > 0 {
		return fmt.Errorf("%s", invalid[0])
	}
	return nil
}

// SaveConfig atomically persists <dataDir>/config.json.
func SaveConfig(dataDir string, cfg Config) error {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	p := filepath.Join(dataDir, "config.json")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Close releases SQLite resources.
func (d *Instance) Close() error {
	if d.Store != nil {
		return d.Store.Close()
	}
	return nil
}

// SyncLocalNow runs a fast local-only sync pass + derived refresh without blocking on remote SSH hosts.
func (d *Instance) SyncLocalNow(ctx context.Context) error {
	stats, err := d.Collector.SyncAll(ctx)
	if err != nil {
		return err
	}
	if stats.FilesUpdated > 0 {
		d.MarkActivity()
	}
	d.afterIngest(ctx)
	return nil
}

// Queue SSH work on the daemon lifetime. Initial backfills can outlast an IPC request.
func (d *Instance) SyncNow(ctx context.Context) error {
	select {
	case d.wakeCh <- struct{}{}:
	default:
	}
	return d.SyncLocalNow(ctx)
}

// Run starts local sync, per-path watcher, non-blocking async SSH pull loop, and Unix Socket server.
// Slow or unreachable SSH hosts never block local watcher or snapshot readiness.
func (d *Instance) Run(ctx context.Context) error {
	// 1. Local sync + snapshot + watcher FIRST so local readiness is never blocked by slow SSH.
	if err := d.SyncLocalNow(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	d.refreshRunning.Store(true)
	defer d.refreshRunning.Store(false)
	var refresh sync.WaitGroup
	refresh.Go(func() {
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		idle := func() bool {
			return ctx.Err() == nil && !d.sleeping.Load() && time.Since(time.UnixMilli(d.lastActivityAt.Load())) >= d.idleThreshold
		}
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				if idle() {
					if err := d.Store.Maintain(ctx, now, idle); err != nil && ctx.Err() == nil {
						fmt.Fprintf(os.Stderr, "storage maintenance: %v\n", err)
					}
				}
			}
		}
	})
	refresh.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-d.sourceChanges:
				if err := d.SyncLocalNow(ctx); err != nil && ctx.Err() == nil {
					fmt.Fprintf(os.Stderr, "marro: sync sources: %v\n", err)
				}
			}
		}
	})
	refresh.Go(func() { d.runLocalRefresh(ctx, time.Second, 5*time.Minute) })
	defer func() {
		cancel()
		refresh.Wait()
	}()

	if !d.externalWatcher {
		if _, err := d.Collector.Watch(ctx, d.reconcileInterval); err != nil {
			return err
		}
	} else if d.reconcileInterval > 0 {
		go func() {
			ticker := time.NewTicker(d.reconcileInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					_, _ = d.Collector.ReconcileActive(ctx)
				}
			}
		}()
	}

	// 2. Adaptive remote SSH polling loop (initial pull runs asynchronously in background).
	d.IPC.SyncHost = func(id string) error {
		d.targetsMu.RLock()
		defer d.targetsMu.RUnlock()
		for _, target := range d.remoteTargets {
			if target.HostID == id {
				go d.pullRemote(ctx, target, true)
				return nil
			}
		}
		return fmt.Errorf(i18n.Text("未配置主机 %q", "Host %q is not configured"), id)
	}
	go d.runRemoteLoop(ctx)
	go func() {
		if err := d.SSHPuller.BackfillOverview(ctx); err != nil && ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "marro: failed to rebuild session insights: %v\n", err)
		}
	}()
	go func() {
		last := time.Now()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				if last.YearDay() != now.YearDay() || d.Briefing.HourlyStyle() {
					_, _ = d.Snapshot.WriteAtomic(ctx)
					d.IPC.Notify("snapshot_updated")
				}
				last = now
			}
		}
	}()
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			d.Briefing.RunDue(ctx, time.Now(), func() {
				_, _ = d.Snapshot.WriteAtomic(ctx)
				d.IPC.Notify("snapshot_updated")
				d.IPC.Notify("briefing_updated")
			})
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	if d.updatePrices {
		go d.Snapshot.RunPriceUpdates(ctx, d.publishSnapshot)
	}

	if d.disableSocket {
		<-ctx.Done()
		return nil
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- d.IPC.ListenAndServe(d.sockPath)
	}()

	select {
	case <-ctx.Done():
		shCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = d.IPC.Shutdown(shCtx)
		return nil
	case err := <-errCh:
		return err
	}
}

// MarkActivity records user/local activity to keep remote polling at active cadence.
func (d *Instance) MarkActivity() {
	d.lastActivityAt.Store(time.Now().UnixMilli())
}

// SetLastActivityForTest shifts the last activity timestamp for deterministic idle backoff tests.
func (d *Instance) SetLastActivityForTest(ts time.Time) {
	d.lastActivityAt.Store(ts.UnixMilli())
}

func (d *Instance) nextRemoteInterval() time.Duration {
	last := time.UnixMilli(d.lastActivityAt.Load())
	if time.Since(last) >= d.idleThreshold && d.idlePollInterval > d.remotePollInterval {
		return d.idlePollInterval
	}
	return d.remotePollInterval
}

func (d *Instance) runRemoteLoop(ctx context.Context) {
	// Immediate initial pull asynchronously (non-blocking startup).
	if !d.sleeping.Load() {
		d.pullAllRemotes(ctx)
	}
	timer := time.NewTimer(d.nextRemoteInterval())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.wakeCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			d.pullAllRemotes(ctx)
			timer.Reset(d.nextRemoteInterval())
		case <-timer.C:
			if !d.sleeping.Load() {
				d.pullAllRemotes(ctx)
			}
			timer.Reset(d.nextRemoteInterval())
		}
	}
}

func (d *Instance) pullAllRemotes(ctx context.Context) {
	d.targetsMu.RLock()
	targets := append([]ingest.RemoteTarget(nil), d.remoteTargets...)
	d.targetsMu.RUnlock()
	for _, target := range targets {
		if ctx.Err() != nil {
			return
		}
		d.pullRemote(ctx, target, false)
	}
}

func (d *Instance) pullRemote(ctx context.Context, target ingest.RemoteTarget, manual bool) {
	// The last snapshot may already be visible while PullHost finishes its callbacks.
	// Keep one explicit retry in that interval, but skip overlapping periodic polls.
	done := make(chan struct{})
	if active, busy := d.pulling.LoadOrStore(target.HostID, done); busy {
		if manual {
			select {
			case <-active.(chan struct{}):
				d.pullRemote(ctx, target, false)
			case <-ctx.Done():
			}
		}
		return
	}
	defer close(done)
	defer d.pulling.Delete(target.HostID)
	hostCtx, cancel := context.WithTimeout(ctx, d.remoteHostTimeout)
	defer cancel()
	_, _ = d.SSHPuller.PullHost(hostCtx, target)
}

// Local commits are already searchable. Start the two deadlines on the first
// change, never reset them on later events, and leave both timers off when idle.
func (d *Instance) runLocalRefresh(ctx context.Context, menuDelay, analysisDelay time.Duration) {
	var menu, analysis <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.progressChanges:
			if menu == nil {
				menu = time.After(menuDelay)
			}
		case <-d.localChanges:
			if menu == nil {
				menu = time.After(menuDelay)
			}
			if analysis == nil {
				analysis = time.After(analysisDelay)
			}
		case <-menu:
			menu = nil
			d.publishSnapshot(ctx)
		case <-analysis:
			// Wait for a quiet interval between batches. Interactive reads remain immediate.
			if d.sleeping.Load() || time.Since(time.UnixMilli(d.lastActivityAt.Load())) < min(30*time.Second, analysisDelay/2) {
				analysis = time.After(min(time.Minute, analysisDelay))
				continue
			}
			analysis = nil
			d.refreshMu.Lock()
			changed := d.refreshBriefings(ctx)
			d.refreshMu.Unlock()
			if changed {
				menu = nil
				d.publishSnapshot(ctx)
				d.IPC.Notify("briefing_updated")
			}
		}
	}
}

func (d *Instance) publishSnapshot(ctx context.Context) {
	if _, err := d.Snapshot.WriteAtomic(ctx); err == nil {
		d.IPC.Notify("snapshot_updated")
	}
}

func (d *Instance) refreshBriefings(ctx context.Context) bool {
	refreshed, _ := d.Briefing.RefreshStale(ctx)
	autoUpdated, _ := d.Briefing.EnsureAutoPeriodBriefings(ctx, time.Now())
	return refreshed+autoUpdated > 0
}

// Explicit local sync and startup retain their synchronous contract.
func (d *Instance) afterIngest(ctx context.Context) {
	d.refreshMu.Lock()
	defer d.refreshMu.Unlock()
	_, _ = d.Timeline.RebuildTasksIfNeeded(ctx)
	changed := d.refreshBriefings(ctx)
	d.publishSnapshot(ctx)
	if changed {
		d.IPC.Notify("briefing_updated")
	}
}

// ProcessSample reports real OS-level RSS (KB) and CPU percentage for a live PID.
type ProcessSample struct {
	PID     int     `json:"pid"`
	RSSKB   int64   `json:"rss_kb"`
	RSSMB   float64 `json:"rss_mb"`
	CPUPct  float64 `json:"cpu_pct"`
	OpenFDs int     `json:"open_fds"`
}

// SampleProcess reads real OS RSS and CPU% via `ps` (never relying solely on Go MemStats).
func SampleProcess(pid int) (ProcessSample, error) {
	out, err := exec.Command("ps", "-o", "rss=,%cpu=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ProcessSample{}, err
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 {
		return ProcessSample{}, os.ErrNotExist
	}
	rssKB, _ := strconv.ParseInt(fields[0], 10, 64)
	cpuPct, _ := strconv.ParseFloat(fields[1], 64)
	return ProcessSample{
		PID:    pid,
		RSSKB:  rssKB,
		RSSMB:  float64(rssKB) / 1024.0,
		CPUPct: cpuPct,
	}, nil
}
