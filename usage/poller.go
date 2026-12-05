// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

type fileStamp struct {
	modTime time.Time
	size    int64
}

// Poller periodically checks T3 Code's provider cache files and ingests new
// readings into the SQLite store.
type Poller struct {
	CachesDir string
	Store     *Store
	Sources   []trackedCacheSource
	Interval  time.Duration
	// Deferred names providers whose limits another poller records whenever
	// T3's cache carries none.
	Deferred map[string]bool

	stamps map[string]fileStamp
}

// NewPoller constructs a Poller with the default tracked T3 cache sources.
func NewPoller(cachesDir string, store *Store, interval time.Duration) *Poller {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	return &Poller{
		CachesDir: cachesDir,
		Store:     store,
		Sources:   defaultCacheSources,
		Interval:  interval,
		stamps:    map[string]fileStamp{},
	}
}

// PollOnce scans each configured T3 cache file once and records any changed file.
func (p *Poller) PollOnce(now time.Time) int {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ingested := 0
	for _, src := range p.Sources {
		path := filepath.Join(p.CachesDir, src.File)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		stamp := fileStamp{modTime: info.ModTime(), size: info.Size()}
		if prev, ok := p.stamps[src.Provider]; ok && prev == stamp {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			slog.Warn("read cache file failed", "provider", src.Provider, "path", path, "err", err)
			continue
		}
		if p.Deferred[src.Provider] && !cacheHasUsageLimits(raw) {
			// Another source (the agy CLI) supplies this provider's limits while
			// T3 reads none; recording T3's "unavailable" would mask them.
			p.stamps[src.Provider] = stamp
			continue
		}
		reading, err := ParseT3Cache(src.Provider, raw, now)
		if err != nil {
			slog.Warn("parse cache file failed", "provider", src.Provider, "path", path, "err", err)
			continue
		}
		changed, err := p.Store.RecordReading(reading)
		if err != nil {
			slog.Warn("record reading failed", "provider", src.Provider, "err", err)
			continue
		}
		p.stamps[src.Provider] = stamp
		if changed {
			ingested++
			slog.Info("ingested usage reading",
				"provider", reading.Provider,
				"status", reading.Status,
				"windows", len(reading.Windows),
				"observed_at", reading.ObservedAt.Format(time.RFC3339),
			)
		}
	}
	return ingested
}

// Run polls immediately and then on every Interval tick until ctx is cancelled.
func (p *Poller) Run(ctx context.Context) {
	p.PollOnce(time.Now().UTC())
	ticker := time.NewTicker(p.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.PollOnce(time.Now().UTC())
		}
	}
}
