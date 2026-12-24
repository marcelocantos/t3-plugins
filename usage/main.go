// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// Command t3-usage is a standalone daemon and T3 Code usage sidebar plugin.
// It continuously ingests provider usage readings from ~/.t3/caches/*.json into
// its own SQLite history database and serves a snapshot encoded when that data
// changes and once a minute as pace moves with the clock, both to the T3 Code panel and at GET /api/plan-usage (for the
// Android widget).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

var version = "dev"

func defaultDBPath() string {
	stateHome := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(stateHome) {
		home, _ := os.UserHomeDir()
		stateHome = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(stateHome, "t3-usage", "usage.sqlite")
}

func defaultCachesDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".t3", "caches")
}

func main() {
	if err := run(); err != nil {
		slog.Error("t3-usage stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	listen := flag.String("listen", "127.0.0.1:13707", "loopback address to listen on")
	dbPath := flag.String("db", defaultDBPath(), "SQLite database path")
	cachesDir := flag.String("caches-dir", defaultCachesDir(), "T3 Code provider caches directory")
	pollInterval := flag.Duration("poll-interval", 15*time.Second, "how often to check T3 provider cache files")
	paceInterval := flag.Duration("pace-interval", time.Minute, "how often to recompute served pace and bands from the clock")
	publicHosts := flag.String("public-host", "jevons.canticode.com", "comma-separated extra Host headers accepted on /api/plan-usage and /health (for ngrok tunnel)")
	advertise := flag.Bool("advertise", true, "advertise to local T3 Code environments")
	importJevons := flag.String("import-jevons-db", "", "optional path to Jevons control-replica.db to import historical usage before serving")
	importOnly := flag.Bool("import-only", false, "exit after --import-jevons-db completes")
	agyPath := flag.String("agy", "", "agy CLI path for Antigravity limits (default: PATH, then ~/.local/bin/agy)")
	agyInterval := flag.Duration("agy-interval", 5*time.Minute, "how often to run `agy -p /usage` while T3 reports no Antigravity limits (0 disables)")
	showVersion := flag.Bool("version", false, "print version and exit")
	helpAgent := flag.Bool("help-agent", false, "print machine-readable usage contract and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return nil
	}
	if *helpAgent {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"name":            "t3-usage",
			"plugin_id":       pluginID,
			"plugin_endpoint": pluginEndpoint,
			"api_endpoint":    "/api/plan-usage",
			"default_listen":  "127.0.0.1:13707",
			"default_db":      defaultDBPath(),
			"default_caches":  defaultCachesDir(),
			"flags":           []string{"--listen", "--db", "--caches-dir", "--poll-interval", "--pace-interval", "--public-host", "--advertise", "--import-jevons-db", "--import-only", "--agy", "--agy-interval", "--version", "--help"},
		})
	}
	if flag.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	if *paceInterval <= 0 {
		return fmt.Errorf("--pace-interval must be positive")
	}

	if *importJevons != "" && *importOnly {
		store, err := OpenStore(*dbPath)
		if err != nil {
			return err
		}
		defer func() { _ = store.Close() }()
		return importJevonsHistory(store, *importJevons)
	}

	host, _, err := net.SplitHostPort(*listen)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("listen address must use a loopback IP")
	}

	var extras []string
	for _, h := range strings.Split(*publicHosts, ",") {
		if h = strings.TrimSpace(h); h != "" {
			extras = append(extras, h)
		}
	}

	// The port comes first, so a second meter fails before it opens the database.
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()

	store, err := OpenStarting(*dbPath, time.Now)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()

	// The advertised baseUrl is the listener's own address, an IP literal as
	// T3 requires. A listener that cannot be advertised, or an advertisement
	// that cannot be written, costs T3 discovery only: the meter keeps
	// serving /api/plan-usage and the failure is logged.
	var ident *Identity
	if *advertise {
		if err := advertisableAddr(listener.Addr()); err != nil {
			slog.Error("T3 plugin not advertised", "error", err)
		} else if ident, err = NewIdentity("http://" + listener.Addr().String() + pluginEndpoint); err != nil {
			slog.Error("T3 plugin not advertised", "error", err)
			ident = nil
		}
	}
	handler, err := NewHandler(ServerOptions{
		Store:       store,
		PublicHosts: extras,
		Identity:    ident,
	})
	if err != nil {
		return err
	}

	if ident != nil {
		cleanup, err := Advertise(ident)
		if err != nil {
			slog.Error("T3 plugin not advertised", "error", err)
		} else {
			defer func() {
				if err := cleanup(); err != nil {
					slog.Error("remove usage advertisement", "error", err)
				}
			}()
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The meter answers from the persisted snapshot while this runs.
	replay := func(ctx context.Context) error {
		began := time.Now()
		if err := store.Load(ctx); err != nil {
			return fmt.Errorf("replay usage history: %w", err)
		}
		if *importJevons != "" {
			if err := importJevonsHistory(store, *importJevons); err != nil {
				return err
			}
		}
		poller := NewPoller(*cachesDir, store, *pollInterval)
		var agy *AgyUsagePoller
		if *agyInterval > 0 {
			if bin := findAgy(*agyPath); bin != "" {
				poller.Deferred = map[string]bool{agyUsageProvider: true}
				agy = &AgyUsagePoller{Binary: bin, CachesDir: *cachesDir, Store: store, Interval: *agyInterval}
			} else {
				slog.Warn("agy not found; Antigravity limits stay as T3 reports them")
			}
		}
		// One scan before the first computed snapshot: the instances' names,
		// badges and pools come from the caches, not the database.
		poller.PollOnce(time.Now().UTC())
		if err := store.Ready(); err != nil {
			return err
		}
		slog.Info("replayed usage history", "elapsed", time.Since(began).Round(time.Millisecond))
		if agy != nil {
			go agy.Run(ctx)
		}
		go poller.Run(ctx)
		// Pace moves with the clock: re-encode the served snapshot (and record
		// band-change samples) between readings, not only when a reading arrives.
		go store.RunClock(ctx, *paceInterval)
		return nil
	}
	start := func(ctx context.Context) error {
		err := replay(ctx)
		if err != nil && ctx.Err() == nil {
			// A stop is not a failure; anything else is shown on the next
			// start's snapshot as well as in the log and the exit status.
			store.FailReplay(err)
		}
		return err
	}
	return serve(ctx, listener, handler, start)
}

func importJevonsHistory(store *Store, path string) error {
	canon, legacy, err := store.ImportJevonsDB(path)
	if err != nil {
		return fmt.Errorf("import jevons db: %w", err)
	}
	slog.Info("imported historical usage", "canonical_rows", canon, "legacy_rows", legacy, "source", path)
	return nil
}

// serve answers on listener at once and runs start beside it. It returns when
// ctx ends, the server fails, or start fails: a meter that cannot replay its
// history stops with the error rather than serve old figures for ever. start
// has always returned by the time serve does.
func serve(ctx context.Context, listener net.Listener, handler http.Handler, start func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener) }()
	started := make(chan error, 1)
	var starting sync.WaitGroup
	starting.Add(1)
	go func() {
		defer starting.Done()
		if err := start(ctx); err != nil {
			started <- err
		}
	}()
	defer starting.Wait()
	defer cancel()

	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
		"type":     "ready",
		"protocol": 1,
		"url":      "ws://" + listener.Addr().String() + pluginEndpoint,
	}); err != nil {
		_ = srv.Close()
		return err
	}

	// Only the stop itself ends a replay cleanly. A replay that fails while
	// the stop is arriving is still a failure.
	failed := func(err error) bool {
		stopped := errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
		return !(ctx.Err() != nil && stopped)
	}

	select {
	case err := <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case err := <-started:
		_ = srv.Close()
		if failed(err) {
			return err
		}
		return nil
	case <-ctx.Done():
		shutdown, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		shutdownErr := srv.Shutdown(shutdown)
		// The stop and a replay's failure can arrive together, and select
		// picks either at random. Let the replay finish and report what it
		// returned, so a failure is never lost to the order they were seen in.
		starting.Wait()
		select {
		case err := <-started:
			if failed(err) {
				return err
			}
		default:
		}
		return shutdownErr
	}
}
