// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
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
// readings into the SQLite store. Every cache whose driver the meter tracks is
// an instance to record, so another account of a driver is picked up as soon
// as T3 writes its cache.
type Poller struct {
	CachesDir string
	Store     *Store
	Interval  time.Duration
	// Deferred names providers whose limits another poller records whenever
	// T3's cache carries none.
	Deferred map[string]bool

	stamps map[string]fileStamp // by cache file name
}

// NewPoller constructs a Poller over every tracked T3 cache in cachesDir.
func NewPoller(cachesDir string, store *Store, interval time.Duration) *Poller {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	return &Poller{
		CachesDir: cachesDir,
		Store:     store,
		Interval:  interval,
		stamps:    map[string]fileStamp{},
	}
}

// PollOnce scans the caches directory once and records every changed cache of
// a tracked driver.
func (p *Poller) PollOnce(now time.Time) int {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	entries, err := os.ReadDir(p.CachesDir)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("read caches directory failed", "path", p.CachesDir, "err", err)
		}
		return 0
	}
	ingested := 0
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || filepath.Ext(name) != ".json" {
			continue
		}
		path := filepath.Join(p.CachesDir, name)
		info, err := entry.Info()
		if err != nil {
			continue
		}
		stamp := fileStamp{modTime: info.ModTime(), size: info.Size()}
		if prev, ok := p.stamps[name]; ok && prev == stamp {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			slog.Warn("read cache file failed", "path", path, "err", err)
			continue
		}
		var id t3CacheIdentity
		if err := json.Unmarshal(raw, &id); err != nil {
			// T3 may be mid-write; the next tick retries.
			slog.Warn("parse cache file failed", "path", path, "err", err)
			continue
		}
		provider, tracked := instanceProvider(id.InstanceID, id.Driver)
		if !tracked {
			p.stamps[name] = stamp
			continue
		}
		p.Store.SetInstance(provider, InstanceMeta{
			InstanceID:  id.InstanceID,
			Driver:      id.Driver,
			DisplayName: id.DisplayName,
			AccentColor: id.AccentColor,
			Badge:       id.Badge,
		})
		if p.Deferred[provider] && !cacheHasUsageLimits(raw) {
			// Another source (the agy CLI) supplies this provider's limits while
			// T3 reads none; recording T3's "unavailable" would mask them.
			p.stamps[name] = stamp
			continue
		}
		reading, err := ParseT3Cache(provider, raw, now)
		if err != nil {
			slog.Warn("parse cache file failed", "provider", provider, "path", path, "err", err)
			continue
		}
		changed, err := p.Store.RecordReading(reading)
		if err != nil {
			slog.Warn("record reading failed", "provider", provider, "err", err)
			continue
		}
		p.stamps[name] = stamp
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
