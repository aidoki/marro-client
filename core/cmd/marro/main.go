package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"syscall"
	"time"

	"marro/core/internal/briefing"
	"marro/core/internal/daemon"
	"marro/core/internal/index"
	"marro/core/internal/mcpserver"
	"marro/core/internal/quota"
	"marro/core/internal/snapshot"
	"marro/core/internal/timeline"
)

func main() {
	// Keep Go runtime memory bounded for always-on menu bar usage.
	debug.SetMemoryLimit(48 << 20)
	if home, err := os.UserHomeDir(); err == nil {
		os.Setenv("PATH", os.Getenv("PATH")+":"+home+"/.local/bin:"+home+"/.opencode/bin:"+home+"/.bun/bin:/opt/homebrew/bin:/usr/local/bin:"+home+"/.local/share/mise/shims")
	}

	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	sub := os.Args[1]
	args := os.Args[2:]

	var err error
	switch sub {
	case "compact", "retain":
		fs := flag.NewFlagSet("compact", flag.ExitOnError)
		source := fs.String("source", "", "Legacy database")
		dest := fs.String("output", "", "New compact database")
		_ = fs.Parse(args)
		if *source == "" || *dest == "" {
			err = fmt.Errorf("compact requires -source and -output")
		} else if sub == "retain" {
			err = index.BuildRetained(context.Background(), *source, *dest)
		} else {
			err = index.BuildCompact(context.Background(), *source, *dest)
		}
	case "daemon":
		err = runDaemon(args)
	case "mcp":
		if len(args) != 0 {
			err = fmt.Errorf("usage: marro-core mcp (stdio)")
			break
		}
		err = mcpserver.Run(context.Background(), filepath.Join(defaultDataDir(), "run", "core.sock"))
	case "status":
		err = runStatus(args)
	case "search":
		err = runSearch(args)
	case "quota":
		if len(args) != 1 {
			err = fmt.Errorf("expected provider")
			break
		}
		var key []byte
		if f, _ := os.Stdin.Stat(); f != nil && f.Mode()&os.ModeCharDevice == 0 {
			key, _ = io.ReadAll(io.LimitReader(os.Stdin, 8192))
		}
		err = json.NewEncoder(os.Stdout).Encode(quota.Read(args[0], string(key), defaultDataDir()))
	case "claude-status":
		err = quota.Relay(os.Stdin, os.Stdout, defaultDataDir())
	case "brief-tools":
		err = json.NewEncoder(os.Stdout).Encode(briefing.Tools())
	case "brief":
		err = runBrief(args)
	case "bench":
		err = runBench(args)
	case "doctor":
		err = runDoctor(args)
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "Usage: marro-core <compact|daemon|mcp|status|search|brief|quota|claude-status|bench|doctor> [flags]")
}

func defaultDataDir() string {
	if v := os.Getenv("MARRO_DATA_DIR"); v != "" {
		return v
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".marro")
}

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	dataDir := fs.String("data-dir", defaultDataDir(), "Marro data directory")
	noSocket := fs.Bool("no-socket", false, "Run daemon without binding Unix domain socket")
	externalWatcher := fs.Bool("external-watcher", false, "Disable Go kqueue watcher and accept POST /v1/ingest/notify from native FSEventStream")
	exitOnStdinEOF := fs.Bool("exit-on-stdin-eof", false, "Gracefully shut down when stdin closes (prevents orphan daemon if parent GUI crashes)")
	_ = fs.Parse(args)

	inst, err := daemon.New(daemon.Options{
		DataDir:         *dataDir,
		CompactNew:      true,
		DisableSocket:   *noSocket,
		ExternalWatcher: *externalWatcher,
		UpdatePrices:    true,
	})
	if err != nil {
		return err
	}
	defer inst.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if *exitOnStdinEOF {
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		defer cancel()
		go func() {
			inst.IPC.Agent.ReadGrants(os.Stdin)
			cancel()
		}()
	}
	return inst.Run(ctx)
}

func runStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	dataDir := fs.String("data-dir", defaultDataDir(), "Marro data directory")
	_ = fs.Parse(args)

	store, err := index.Open(filepath.Join(*dataDir, "index.db"))
	if err != nil {
		return err
	}
	defer store.Close()

	snap, err := snapshot.NewBuilder(store, "").Build(context.Background())
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(snap)
}

func runSearch(args []string) error {
	fs := flag.NewFlagSet("search", flag.ExitOnError)
	dataDir := fs.String("data-dir", defaultDataDir(), "Marro data directory")
	host := fs.String("host", "", "Filter by host_id")
	agent := fs.String("agent", "", "Filter by agent")
	limit := fs.Int("limit", 20, "Max hits")
	_ = fs.Parse(args)

	if fs.NArg() == 0 {
		return fmt.Errorf("search query is required")
	}
	store, err := index.Open(filepath.Join(*dataDir, "index.db"))
	if err != nil {
		return err
	}
	defer store.Close()

	hits, err := store.Search(context.Background(), index.SearchQuery{
		Query:  fs.Arg(0),
		HostID: *host,
		Agent:  *agent,
		Limit:  *limit,
	})
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(hits)
}

func runBrief(args []string) error {
	fs := flag.NewFlagSet("brief", flag.ExitOnError)
	dataDir := fs.String("data-dir", defaultDataDir(), "Marro data directory")
	kind := fs.String("kind", "morning", "morning | daily | weekly")
	hours := fs.Int("hours", 24, "Window duration in hours")
	_ = fs.Parse(args)

	store, err := index.Open(filepath.Join(*dataDir, "index.db"))
	if err != nil {
		return err
	}
	defer store.Close()

	tl := timeline.NewEngine(store)
	br := briefing.NewGenerator(store, tl)
	end := time.Now().UnixMilli()
	start := end - int64(time.Duration(*hours)*time.Hour/time.Millisecond)
	row, err := br.Generate(context.Background(), *kind, start, end)
	if err != nil {
		return err
	}
	fmt.Println(row.Markdown)
	return nil
}

// runBench runs the M1 scale benchmark (sessions, messages, FTS5 P95, snapshot latency, RSS).
func runBench(args []string) error {
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	sessionsN := fs.Int("sessions", 1000, "Number of synthetic sessions")
	msgsPerSess := fs.Int("msgs", 100, "Messages per session")
	queriesN := fs.Int("queries", 50, "Search queries for P95 measurement")
	outDir := fs.String("out-dir", "", "Optional persistent data directory to keep the seeded index.db and snapshot")
	_ = fs.Parse(args)

	workDir := *outDir
	if workDir == "" {
		var err error
		workDir, err = os.MkdirTemp("", "marro-bench-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(workDir)
	} else {
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			return err
		}
	}

	dbName := "bench.db"
	if *outDir != "" {
		dbName = "index.db"
	}
	dbPath := filepath.Join(workDir, dbName)
	store, err := index.Open(dbPath)
	if err != nil {
		return err
	}
	defer store.Close()

	ctx := context.Background()
	now := time.Now().UTC()
	today := now.In(time.Local).Format(time.DateOnly)
	_ = store.UpsertHost(ctx, index.Host{
		HostID: "devbox-1", Label: "DevBox 1", Kind: "ssh", SSHAlias: "devbox-1",
		Enabled: true, Status: "ok", LastSyncAt: func() *int64 { v := now.UnixMilli(); return &v }(),
	})

	t0 := time.Now()
	const batchSessions = 100
	for base := 0; base < *sessionsN; base += batchSessions {
		end := min(base+batchSessions, *sessionsN)
		var batch index.IngestBatch
		for s := base; s < end; s++ {
			hostID := "local"
			if s%4 == 0 {
				hostID = "devbox-1"
			}
			agent := "codex"
			if s%3 == 0 {
				agent = "claude"
			}
			sid := fmt.Sprintf("%s:host=%s:bench-%05d", agent, hostID, s)
			if hostID == "local" {
				sid = fmt.Sprintf("%s:bench-%05d", agent, s)
			}
			ts := now.Add(-time.Duration(s) * time.Minute).UnixMilli()
			batch.Sessions = append(batch.Sessions, index.SessionRow{
				SessionID: sid, HostID: hostID, Agent: agent, NativeID: fmt.Sprintf("bench-%05d", s),
				Title: fmt.Sprintf("Bench session %d 排查性能与索引", s), RepoRoot: "/work/marro",
				GitBranch: "main", Model: "gpt-5.4", StartedAt: ts, UpdatedAt: ts, LastOutcome: "ok",
			})
			for m := 0; m < *msgsPerSess; m++ {
				mts := ts + int64(m*1000)
				var content string
				switch {
				case s%50 == 0 && m == 0:
					content = fmt.Sprintf("排查性能与索引: Turn %d investigating parser.test.ts:42 and 内存泄漏 with ECONNREFUSED in session %d", m, s)
				case m%20 == 0:
					content = fmt.Sprintf("Refactored module_%d handler and verified unit tests pass in workspace_%d", s%200, s%30)
				default:
					content = fmt.Sprintf("Step %d reading file src/pkg_%d/service_%d.go and checking response payload", m, s%100, m%10)
				}
				filePath := fmt.Sprintf("src/pkg_%d/service_%d.go", s%100, m%10)
				if s%50 == 0 && m == 0 {
					filePath = "core/internal/index/store.go"
				}
				batch.Records = append(batch.Records, index.RecordRow{
					RecordID: fmt.Sprintf("%s|rec:%d", sid, m), EvidenceID: fmt.Sprintf("%s:msg:%d", sid, m),
					SessionID: sid, HostID: hostID, Seq: m, Kind: "message", Role: "assistant",
					Content: content, TS: &mts, FilePath: filePath,
				})
			}
			inTok, outTok := int64(1200), int64(450)
			cost := 0.012
			batch.UsageEvents = append(batch.UsageEvents, index.UsageEventRow{
				UsageEventID: sid + ":u0", SessionID: sid, HostID: hostID, Agent: agent,
				Model: "gpt-5.4", TS: ts, DateLocal: today, InputTokens: &inTok, OutputTokens: &outTok,
				RecordedCost: &cost, RecordedCurrency: "USD",
			})
		}
		if err := store.IngestBatch(ctx, batch); err != nil {
			return err
		}
	}
	ingestDur := time.Since(t0)

	// Run FTS5 search latency queries (Chinese, file path, error code).
	testQueries := []string{"内存泄漏", "parser.test.ts:42", "ECONNREFUSED", "排查性能", "store.go"}
	searchLat := make([]time.Duration, 0, *queriesN)
	for i := 0; i < *queriesN; i++ {
		q := testQueries[i%len(testQueries)]
		qs := time.Now()
		hits, err := store.Search(ctx, index.SearchQuery{Query: q, Limit: 20})
		if err != nil {
			return err
		}
		if len(hits) == 0 {
			return fmt.Errorf("expected hits for benchmark query %q", q)
		}
		searchLat = append(searchLat, time.Since(qs))
	}
	sort.Slice(searchLat, func(i, j int) bool { return searchLat[i] < searchLat[j] })
	p95Search := searchLat[int(float64(len(searchLat)-1)*0.95)]

	// Snapshot build latency (and when -out-dir is set, pre-populate activities/tasks + morning brief).
	snapPath := filepath.Join(workDir, "menubar-snapshot.json")
	if *outDir != "" {
		snapPath = filepath.Join(workDir, "cache", "menubar-snapshot.json")
		tl := timeline.NewEngine(store)
		_, _ = tl.RebuildTasks(ctx)
		br := briefing.NewGenerator(store, tl)
		_, _ = br.EnsureAutoMorning(ctx, time.Now())
	}
	snapBuilder := snapshot.NewBuilder(store, snapPath)
	snapStart := time.Now()
	if _, err := snapBuilder.WriteAtomic(ctx); err != nil {
		return err
	}
	snapDur := time.Since(snapStart)

	runtime.GC()
	debug.FreeOSMemory()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	dbInfo, _ := os.Stat(dbPath)

	report := map[string]any{
		"sessions":          *sessionsN,
		"total_records":     *sessionsN * *msgsPerSess,
		"ingest_elapsed_ms": ingestDur.Milliseconds(),
		"search_p95_ms":     float64(p95Search.Microseconds()) / 1000.0,
		"snapshot_write_ms": float64(snapDur.Microseconds()) / 1000.0,
		"heap_alloc_mb":     float64(ms.HeapAlloc) / (1024 * 1024),
		"sys_mem_mb":        float64(ms.Sys) / (1024 * 1024),
		"db_size_mb":        float64(dbInfo.Size()) / (1024 * 1024),
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

// runDoctor outputs an M3 operational health & telemetry snapshot (DB integrity, table counts,
// host coverage, and socket/snapshot readiness).
func runDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	dataDir := fs.String("data-dir", defaultDataDir(), "Marro data directory")
	_ = fs.Parse(args)

	dbPath := filepath.Join(*dataDir, "index.db")
	sockPath := filepath.Join(*dataDir, "run", "core.sock")
	snapPath := filepath.Join(*dataDir, "cache", "menubar-snapshot.json")

	report := map[string]any{
		"data_dir":        *dataDir,
		"db_path":         dbPath,
		"socket_present":  false,
		"snapshot_exists": false,
	}
	if info, err := os.Stat(sockPath); err == nil && info.Mode()&os.ModeSocket != 0 {
		report["socket_present"] = true
	}
	if info, err := os.Stat(snapPath); err == nil {
		report["snapshot_exists"] = true
		report["snapshot_bytes"] = info.Size()
	}
	if info, err := os.Stat(dbPath); err == nil {
		report["db_size_mb"] = float64(info.Size()) / (1024 * 1024)
		store, err := index.Open(dbPath)
		if err != nil {
			report["db_error"] = err.Error()
		} else {
			defer store.Close()
			var integrity string
			_ = store.DB().QueryRow("PRAGMA quick_check").Scan(&integrity)
			report["db_quick_check"] = integrity

			counts := map[string]int64{}
			for _, tbl := range []string{"sessions", "records", "usage_events", "activities", "tasks", "briefings", "source_cursors"} {
				var n int64
				_ = store.DB().QueryRow("SELECT COUNT(*) FROM " + tbl).Scan(&n)
				counts[tbl] = n
			}
			report["counts"] = counts
			if hosts, err := store.ListHosts(context.Background()); err == nil {
				report["hosts"] = hosts
			}
		}
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}
