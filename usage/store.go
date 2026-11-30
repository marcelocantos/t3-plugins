// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	defaultStaleAfter = 15 * time.Minute
	maxHistoryPoints  = 80
	burnCacheTTL      = 5 * time.Minute
)

// Store persists provider readings and historical traces in SQLite.
type Store struct {
	db *sql.DB

	mu            sync.Mutex
	burnProfiles  map[string]BurnProfile
	burnProfileAt time.Time
}

// OpenStore opens (or creates) the SQLite database at path.
func OpenStore(path string) (*Store, error) {
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	dsn := path
	if path != ":memory:" && !strings.Contains(path, "?") {
		dsn = path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	if err := initSchema(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func initSchema(db *sql.DB) error {
	const schema = `
CREATE TABLE IF NOT EXISTS provider_state (
	provider     TEXT PRIMARY KEY,
	status       TEXT NOT NULL,
	reason       TEXT NOT NULL DEFAULT '',
	plan_type    TEXT NOT NULL DEFAULT '',
	attempted_at TEXT NOT NULL,
	success_at   TEXT NOT NULL DEFAULT '',
	reading_json TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS usage_history (
	id           INTEGER PRIMARY KEY AUTOINCREMENT,
	provider     TEXT NOT NULL,
	observed_at  TEXT NOT NULL,
	reading_json TEXT NOT NULL,
	UNIQUE(provider, observed_at)
);
CREATE INDEX IF NOT EXISTS idx_usage_history_provider_time
	ON usage_history(provider, observed_at);

CREATE TABLE IF NOT EXISTS legacy_history (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	provider   TEXT NOT NULL,
	window     TEXT NOT NULL,
	resets_key TEXT NOT NULL,
	fetched_at TEXT NOT NULL,
	remaining  REAL NOT NULL,
	UNIQUE(provider, window, resets_key, fetched_at)
);
CREATE INDEX IF NOT EXISTS idx_legacy_history_series
	ON legacy_history(provider, window, resets_key, fetched_at);
`
	_, err := db.Exec(schema)
	return err
}

// RecordReading persists a normalized provider observation.
// When status=="available" with windows, it appends to usage_history (deduped by
// provider+observed_at) and updates provider_state.
// When status=="unavailable", it updates provider_state's status/reason/attempted_at
// while retaining the last good reading_json and success_at so clients can render
// hatched last-known bars with the failure reason.
func (s *Store) RecordReading(r StoredReading) (bool, error) {
	if r.Provider == "" {
		return false, fmt.Errorf("provider is required")
	}
	attempted := r.AttemptedAt
	if attempted.IsZero() {
		attempted = r.ObservedAt
	}
	if attempted.IsZero() {
		attempted = time.Now().UTC()
	}
	attemptedISO := attempted.UTC().Format(time.RFC3339Nano)
	observed := r.ObservedAt
	if observed.IsZero() {
		observed = attempted
	}
	observedISO := observed.UTC().Format(time.RFC3339Nano)

	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	if r.Status == "available" && len(r.Windows) > 0 {
		payload, err := json.Marshal(r)
		if err != nil {
			return false, err
		}
		res, err := tx.Exec(
			`INSERT OR IGNORE INTO usage_history (provider, observed_at, reading_json) VALUES (?, ?, ?)`,
			r.Provider, observedISO, string(payload),
		)
		if err != nil {
			return false, err
		}
		inserted, _ := res.RowsAffected()

		// Only overwrite provider_state if this reading is at least as new as the stored success_at
		// (or if no prior success exists).
		var prevSuccess string
		_ = tx.QueryRow(`SELECT success_at FROM provider_state WHERE provider = ?`, r.Provider).Scan(&prevSuccess)
		if prevSuccess != "" {
			if prevT, err := parseRFC3339(prevSuccess); err == nil && observed.Before(prevT) {
				if err := tx.Commit(); err != nil {
					return false, err
				}
				return inserted > 0, nil
			}
		}

		_, err = tx.Exec(`
			INSERT INTO provider_state (provider, status, reason, plan_type, attempted_at, success_at, reading_json)
			VALUES (?, 'available', '', ?, ?, ?, ?)
			ON CONFLICT(provider) DO UPDATE SET
				status = 'available',
				reason = '',
				plan_type = CASE WHEN excluded.plan_type <> '' THEN excluded.plan_type ELSE provider_state.plan_type END,
				attempted_at = excluded.attempted_at,
				success_at = excluded.success_at,
				reading_json = excluded.reading_json
		`, r.Provider, r.PlanType, attemptedISO, observedISO, string(payload))
		if err != nil {
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, err
		}
		return inserted > 0, nil
	}

	// Unavailable reading: keep last-known windows/success_at if any exist.
	emptyJSON, _ := json.Marshal(StoredReading{
		Provider:   r.Provider,
		Status:     "unavailable",
		Reason:     r.Reason,
		ObservedAt: observed,
	})
	_, err = tx.Exec(`
		INSERT INTO provider_state (provider, status, reason, plan_type, attempted_at, success_at, reading_json)
		VALUES (?, 'unavailable', ?, ?, ?, '', ?)
		ON CONFLICT(provider) DO UPDATE SET
			status = 'unavailable',
			reason = excluded.reason,
			attempted_at = excluded.attempted_at
	`, r.Provider, r.Reason, r.PlanType, attemptedISO, string(emptyJSON))
	if err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// ImportJevonsDB copies canonical and legacy usage history from a Jevons
// control-replica.db into this store. Safe to run repeatedly (INSERT OR IGNORE).
func (s *Store) ImportJevonsDB(srcPath string) (canonicalCount, legacyCount int, err error) {
	if _, statErr := os.Stat(srcPath); statErr != nil {
		return 0, 0, statErr
	}
	src, err := sql.Open("sqlite", srcPath+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return 0, 0, fmt.Errorf("open source db %s: %w", srcPath, err)
	}
	defer func() { _ = src.Close() }()

	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	// 1. Canonical history (claudia_plan_usage_history)
	if rows, qErr := src.Query(`SELECT provider, observed_at, reading_json FROM claudia_plan_usage_history WHERE provider <> 'bedrock'`); qErr == nil {
		stmt, err := tx.Prepare(`INSERT OR IGNORE INTO usage_history (provider, observed_at, reading_json) VALUES (?, ?, ?)`)
		if err != nil {
			_ = rows.Close()
			return 0, 0, err
		}
		for rows.Next() {
			var provider, observedAt, readingJSON string
			if err := rows.Scan(&provider, &observedAt, &readingJSON); err != nil {
				continue
			}
			res, err := stmt.Exec(provider, observedAt, readingJSON)
			if err == nil {
				if n, _ := res.RowsAffected(); n > 0 {
					canonicalCount += int(n)
				}
			}
		}
		_ = stmt.Close()
		_ = rows.Close()
	}

	// 2. Legacy history (jv_plan_history_legacy)
	if rows, qErr := src.Query(`SELECT provider, window, resets_key, fetched_at, remaining FROM jv_plan_history_legacy WHERE provider <> 'bedrock'`); qErr == nil {
		stmt, err := tx.Prepare(`INSERT OR IGNORE INTO legacy_history (provider, window, resets_key, fetched_at, remaining) VALUES (?, ?, ?, ?, ?)`)
		if err != nil {
			_ = rows.Close()
			return 0, 0, err
		}
		for rows.Next() {
			var provider, win, resetsKey, fetchedAt string
			var remaining float64
			if err := rows.Scan(&provider, &win, &resetsKey, &fetchedAt, &remaining); err != nil {
				continue
			}
			res, err := stmt.Exec(provider, win, resetsKey, fetchedAt, remaining)
			if err == nil {
				if n, _ := res.RowsAffected(); n > 0 {
					legacyCount += int(n)
				}
			}
		}
		_ = stmt.Close()
		_ = rows.Close()
	}

	// 3. Seed provider_state for any provider not yet present.
	if rows, qErr := src.Query(`SELECT provider, status, reason, attempted_at, success_at, reading_json FROM claudia_plan_usage WHERE provider <> 'bedrock'`); qErr == nil {
		stmt, err := tx.Prepare(`
			INSERT OR IGNORE INTO provider_state (provider, status, reason, plan_type, attempted_at, success_at, reading_json)
			VALUES (?, ?, ?, COALESCE(json_extract(?, '$.plan_type'), ''), ?, ?, ?)
		`)
		if err != nil {
			_ = rows.Close()
			return 0, 0, err
		}
		for rows.Next() {
			var provider, status, reason, attemptedAt, successAt, readingJSON string
			if err := rows.Scan(&provider, &status, &reason, &attemptedAt, &successAt, &readingJSON); err != nil {
				continue
			}
			_, _ = stmt.Exec(provider, status, reason, readingJSON, attemptedAt, successAt, readingJSON)
		}
		_ = stmt.Close()
		_ = rows.Close()
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	s.InvalidateBurnProfiles()
	return canonicalCount, legacyCount, nil
}

func (s *Store) InvalidateBurnProfiles() {
	s.mu.Lock()
	s.burnProfileAt = time.Time{}
	s.mu.Unlock()
}

func (s *Store) cachedBurnProfiles(now time.Time) map[string]BurnProfile {
	s.mu.Lock()
	if !s.burnProfileAt.IsZero() && now.Sub(s.burnProfileAt) < burnCacheTTL {
		out := s.burnProfiles
		s.mu.Unlock()
		return out
	}
	s.mu.Unlock()

	profiles := MineBurnProfiles(s.db, now)

	s.mu.Lock()
	s.burnProfiles = profiles
	s.burnProfileAt = now
	s.mu.Unlock()
	return profiles
}

var providerOrder = map[string]int{
	"claude":      0,
	"codex":       1,
	"grok":        2,
	"cursor":      3,
	"antigravity": 4,
}

// Snapshot builds the complete /api/plan-usage payload from SQLite.
func (s *Store) Snapshot(now time.Time) (PlanSnapshot, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()

	type stateRow struct {
		provider    string
		status      string
		reason      string
		planType    string
		attemptedAt string
		successAt   string
		readingJSON string
	}

	rows, err := s.db.Query(`
		SELECT provider, status, reason, plan_type, attempted_at, success_at, reading_json
		FROM provider_state
		WHERE provider <> 'bedrock'
	`)
	if err != nil {
		return PlanSnapshot{}, err
	}
	var states []stateRow
	for rows.Next() {
		var r stateRow
		if err := rows.Scan(&r.provider, &r.status, &r.reason, &r.planType, &r.attemptedAt, &r.successAt, &r.readingJSON); err != nil {
			continue
		}
		states = append(states, r)
	}
	_ = rows.Close()

	if len(states) == 0 {
		return PlanSnapshot{
			At:       "0001-01-01T00:00:00Z",
			Pending:  true,
			Backends: []PlanBackend{},
		}, nil
	}

	sort.Slice(states, func(i, j int) bool {
		ri, oki := providerOrder[states[i].provider]
		if !oki {
			ri = 50
		}
		rj, okj := providerOrder[states[j].provider]
		if !okj {
			rj = 50
		}
		if ri != rj {
			return ri < rj
		}
		return states[i].provider < states[j].provider
	})

	profiles := s.cachedBurnProfiles(now)
	var latestAttempt time.Time
	backends := make([]PlanBackend, 0, len(states))

	for _, st := range states {
		var reading StoredReading
		_ = json.Unmarshal([]byte(st.readingJSON), &reading)

		attemptedTime, _ := parseRFC3339(st.attemptedAt)
		if attemptedTime.After(latestAttempt) {
			latestAttempt = attemptedTime
		}
		successTime, hasSuccess := parseRFC3339(st.successAt)
		fetchedAt := "0001-01-01T00:00:00Z"
		var ageSeconds int64
		var staleAt time.Time
		stale := st.status != "available"
		if hasSuccess == nil && !successTime.IsZero() {
			fetchedAt = st.successAt
			if d := now.Sub(successTime); d > 0 {
				ageSeconds = int64(d.Seconds())
			}
			staleAt = successTime.Add(defaultStaleAfter)
			if now.Sub(successTime) > defaultStaleAfter {
				stale = true
			}
		} else {
			stale = true
		}

		// Compute earliest observation bound needed for this provider's current windows.
		firstObs := earliestObservationBound(reading.Windows)
		histByKey := s.loadWindowHistory(st.provider, reading.Windows, firstObs)

		planWindows := make([]PlanWindow, 0, len(reading.Windows))
		for _, sw := range reading.Windows {
			wName := canonicalWindowName(st.provider, sw.Name, sw.Model, float64(sw.LimitWindow))
			var resetsPtr *string
			var period int64
			if sw.ResetsAt != nil {
				iso := sw.ResetsAt.UTC().Format(time.RFC3339Nano)
				resetsPtr = &iso
				period = resetBucket(sw.ResetsAt.UTC())
				if sw.ResetsAt.Before(now) {
					stale = true
				}
				if staleAt.IsZero() || sw.ResetsAt.Before(staleAt) {
					staleAt = sw.ResetsAt.UTC()
				}
			}

			band := ""
			var pressure *float64
			if st.status == "available" {
				b := sw.Band
				if wName == "session" && (b == PlanBandUnder || b == PlanBandLocked) {
					b = PlanBandOK
				}
				band = string(b)
				pressure = sw.Pressure
			}

			key := histKey{name: wName, model: sw.Model, period: period}
			series := downsampleHistory(histByKey[key], maxHistoryPoints)
			if series == nil {
				series = []PlanHistoryPoint{}
			}

			bp, ok := profiles[burnKey(st.provider, wName)]
			if !ok {
				bp = BurnProfile{Fallback: true}
			}
			bpCopy := bp

			limitSec := float64(sw.LimitWindow) / 1e9
			planWindows = append(planWindows, PlanWindow{
				Name:               wName,
				Model:              sw.Model,
				RemainingPercent:   sw.RemainingPercent,
				UsedPercent:        sw.UsedPercent,
				ResetsAt:           resetsPtr,
				LimitWindowSeconds: limitSec,
				Band:               band,
				Pressure:           pressure,
				History:            series,
				BurnProfile:        &bpCopy,
			})
		}

		staleAtStr := ""
		if !staleAt.IsZero() {
			staleAtStr = staleAt.UTC().Format(time.RFC3339)
		}

		backends = append(backends, PlanBackend{
			Provider:    st.provider,
			Status:      st.status,
			Reason:      st.reason,
			PlanType:    st.planType,
			FetchedAt:   fetchedAt,
			SuccessAt:   st.successAt,
			AttemptedAt: st.attemptedAt,
			Stale:       stale,
			StaleAt:     staleAtStr,
			AgeSeconds:  ageSeconds,
			Windows:     planWindows,
		})
	}

	atStr := "0001-01-01T00:00:00Z"
	if !latestAttempt.IsZero() {
		atStr = latestAttempt.UTC().Format(time.RFC3339Nano)
	}
	return PlanSnapshot{
		At:       atStr,
		Pending:  false,
		Backends: backends,
	}, nil
}

type histKey struct {
	name   string
	model  string
	period int64
}

func resetBucket(t time.Time) int64 {
	return int64(math.Round(float64(t.Unix()) / 600.0))
}

func earliestObservationBound(windows []StoredWindow) string {
	var minBound time.Time
	hasBound := false
	for _, w := range windows {
		if w.ResetsAt == nil || w.LimitWindow <= 0 {
			return ""
		}
		start := w.ResetsAt.UTC().Add(-time.Duration(w.LimitWindow) - resetsKeyBucket)
		if !hasBound || start.Before(minBound) {
			minBound = start
			hasBound = true
		}
	}
	if !hasBound {
		return ""
	}
	return minBound.UTC().Format("2006-01-02T15:04:05")
}

func (s *Store) loadWindowHistory(provider string, currentWindows []StoredWindow, firstObs string) map[histKey][]PlanHistoryPoint {
	out := map[histKey][]PlanHistoryPoint{}
	if len(currentWindows) == 0 {
		return out
	}

	type target struct {
		name   string
		model  string
		period int64
	}
	targets := make([]target, 0, len(currentWindows))
	for _, cw := range currentWindows {
		wName := canonicalWindowName(provider, cw.Name, cw.Model, float64(cw.LimitWindow))
		var period int64
		if cw.ResetsAt != nil {
			period = resetBucket(cw.ResetsAt.UTC())
		}
		targets = append(targets, target{name: wName, model: cw.Model, period: period})
	}

	matchTarget := func(name, model string, period int64) (histKey, bool) {
		for _, t := range targets {
			if t.name == name && t.period == period && strings.EqualFold(t.model, model) {
				return histKey{name: t.name, model: t.model, period: t.period}, true
			}
		}
		return histKey{}, false
	}

	rows, err := s.db.Query(`
		SELECT observed_at, reading_json
		FROM usage_history
		WHERE provider = ? AND observed_at >= ?
		ORDER BY observed_at ASC
	`, provider, firstObs)
	if err != nil {
		return out
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var observedAt, readingJSON string
		if err := rows.Scan(&observedAt, &readingJSON); err != nil {
			continue
		}
		var r StoredReading
		if err := json.Unmarshal([]byte(readingJSON), &r); err != nil {
			continue
		}
		for _, w := range r.Windows {
			if w.RemainingPercent == nil {
				continue
			}
			wName := canonicalWindowName(provider, w.Name, w.Model, float64(w.LimitWindow))
			var period int64
			if w.ResetsAt != nil {
				period = resetBucket(w.ResetsAt.UTC())
			}
			key, ok := matchTarget(wName, w.Model, period)
			if !ok {
				continue
			}
			band := w.Band
			if wName == "session" && (band == PlanBandUnder || band == PlanBandLocked) {
				band = PlanBandOK
			}
			out[key] = append(out[key], PlanHistoryPoint{
				At:               observedAt,
				RemainingPercent: *w.RemainingPercent,
				Band:             band,
			})
		}
	}
	return out
}

func downsampleHistory(points []PlanHistoryPoint, limit int) []PlanHistoryPoint {
	n := len(points)
	if n <= limit || limit < 2 {
		return points
	}
	out := make([]PlanHistoryPoint, 0, limit)
	prevBucket := -1
	for i := 0; i < n; i++ {
		if i == 0 || i == n-1 {
			out = append(out, points[i])
			prevBucket = (i * (limit - 1)) / (n - 1)
			continue
		}
		bucket := (i * (limit - 1)) / (n - 1)
		if bucket != prevBucket {
			out = append(out, points[i])
			prevBucket = bucket
		}
	}
	return out
}
