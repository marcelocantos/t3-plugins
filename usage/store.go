// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

const (
	// minStaleAfter is the shortest a reading may stay current, and the
	// allowance for a window whose length is unknown.
	minStaleAfter = 15 * time.Minute
	// staleWindowFraction is how much of a window's length may pass before a
	// reading of it is stale: 1/28 gives 6 h for a week.
	staleWindowFraction = 28
	maxHistoryPoints    = 80
	// persistServedEvery bounds how old the persisted copy of the served
	// snapshot can be after a crash. A clean stop writes the latest one.
	persistServedEvery = 5 * time.Minute
)

// staleAfter is how long a provider's reading stays current. The reading is one
// fetch, so one deadline covers all its windows; it is set by the shortest
// window, the one whose figures move fastest, as a fraction of that window's
// length with a floor of minStaleAfter. A 5-hour session window gets the floor
// (15 min), a week 6 h, a month about 27 h. T3 refreshes an idle provider's
// cache rarely, so a flat 15 minutes made every idle provider with only slow
// windows look stale. A reading with no known window length gets the floor.
func staleAfter(windows []StoredWindow) time.Duration {
	var shortest time.Duration
	for _, w := range windows {
		if d := time.Duration(w.LimitWindow); d > 0 && (shortest == 0 || d < shortest) {
			shortest = d
		}
	}
	return max(minStaleAfter, shortest/staleWindowFraction)
}

// providerMem is one provider_state row kept in memory.
type providerMem struct {
	provider    string
	status      string
	reason      string
	planType    string
	attemptedAt string
	successAt   string
	reading     StoredReading
}

// histRow is one usage_history row, in observed_at order per provider.
type histRow struct {
	observedAt string
	reading    StoredReading
}

// Store persists provider readings in SQLite and serves the usage snapshot
// from memory. SQLite is the audit trail and the image a restart reloads.
type Store struct {
	db *sql.DB

	mu       sync.Mutex
	states   map[string]*providerMem
	history  map[string][]histRow
	canon    []burnSample
	legacy   []burnSample
	profiles map[string]BurnProfile
	// instances is each provider's T3 presentation from its latest cache. It
	// is not persisted: the first poll after a restart fills it.
	instances map[string]InstanceMeta

	// now is the clock served pace, bands and band-change samples are computed
	// at. OpenStore uses time.Now; tests pin it.
	now func() time.Time

	// served is the pre-encoded snapshot. Readers load the pointer and write
	// the bytes; a publisher stores a new slice and never mutates the old one.
	served atomic.Pointer[[]byte]

	// starting is true from OpenStarting until Ready. Until then the served
	// snapshot stays the previous run's, marked starting, and nothing computed
	// from half-loaded memory is published.
	starting bool
	// persistedAt is the clock instant of the last persisted served snapshot.
	persistedAt time.Time
}

// OpenStore opens (or creates) the SQLite database at path.
func OpenStore(path string) (*Store, error) {
	return OpenStoreWithClock(path, time.Now)
}

// OpenStoreWithClock is OpenStore with the clock that served pace, bands and
// band-change samples are computed at.
func OpenStoreWithClock(path string, now func() time.Time) (*Store, error) {
	s, err := OpenStarting(path, now)
	if err != nil {
		return nil, err
	}
	if err := s.Load(context.Background()); err != nil {
		_ = s.db.Close()
		return nil, err
	}
	if err := s.Ready(); err != nil {
		_ = s.db.Close()
		return nil, err
	}
	return s, nil
}

// OpenStarting opens the database without replaying its history, so the meter
// can answer at once. Until Load and Ready, ServedSnapshot is the last snapshot
// the previous run persisted, or an empty pending one, with "starting" set.
// Nothing else may write to the store before Load returns.
func OpenStarting(path string, now func() time.Time) (*Store, error) {
	if now == nil {
		now = time.Now
	}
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
	s := &Store{db: db, now: now, starting: true}
	if err := s.serveStarting(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// serveStarting publishes what the meter answers until Ready. The persisted
// snapshot keeps its own computed_at and stale_at, so a client judges its age
// as it does any other.
func (s *Store) serveStarting() error {
	var body []byte
	err := s.db.QueryRow(`SELECT body FROM served_snapshot WHERE id = 1`).Scan(&body)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read the persisted snapshot: %w", err)
	}
	var snap PlanSnapshot
	if err == nil {
		err = json.Unmarshal(body, &snap)
		if err != nil {
			slog.Warn("persisted snapshot is unreadable; starting without it", "err", err)
		}
	}
	if err != nil {
		// With no provider states in memory this is the empty pending snapshot.
		snap = s.snapshotLocked(s.now().UTC())
	}
	snap.Starting = true
	return s.serve(snap)
}

// FailReplay records why the replay failed on the served snapshot and persists
// it, so the next start, which serves that snapshot, shows the failure instead
// of an endless "starting". The meter is expected to stop with the error.
func (s *Store) FailReplay(cause error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var snap PlanSnapshot
	if err := json.Unmarshal(s.ServedSnapshot(), &snap); err != nil {
		slog.Warn("record replay failure failed", "err", err)
		return
	}
	snap.Starting = true
	snap.ReplayError = cause.Error()
	if err := s.serve(snap); err != nil {
		slog.Warn("record replay failure failed", "err", err)
		return
	}
	s.persistServedLocked()
}

// Load replays the stored history into memory. It stops early when ctx ends.
func (s *Store) Load(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reloadMemory(ctx)
}

// Ready ends the starting state and publishes the first computed snapshot.
func (s *Store) Ready() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starting = false
	return s.publishLocked(s.now().UTC())
}

// Close persists the served snapshot, for the next start to serve at once, and
// closes the database.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.starting {
		s.persistServedLocked()
	}
	return s.db.Close()
}

// persistServedLocked stores the served bytes. A failure costs only a warm
// start, so it is reported and not returned.
func (s *Store) persistServedLocked() {
	if _, err := s.db.Exec(`INSERT INTO served_snapshot (id, body) VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET body = excluded.body`, s.ServedSnapshot()); err != nil {
		slog.Warn("persist served snapshot failed", "err", err)
	}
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

CREATE TABLE IF NOT EXISTS served_snapshot (
	id   INTEGER PRIMARY KEY CHECK (id = 1),
	body BLOB NOT NULL
);
`
	_, err := db.Exec(schema)
	return err
}

// RecordReading persists a normalized provider observation.
// The bool is true when a usage_history row was inserted (available readings)
// and always true for an unavailable reading, matching the historical contract.
// The served snapshot is rebuilt only when provider state or history changes.
// When status=="available" with windows, it appends to usage_history (deduped by
// provider+observed_at) and updates provider_state.
// When status=="unavailable", it updates provider_state's status/reason/attempted_at
// while retaining the last good reading_json and success_at so clients can render
// hatched last-known bars with the failure reason.
func (s *Store) RecordReading(r StoredReading) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recordReading(r)
}

func (s *Store) recordReading(r StoredReading) (bool, error) {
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
		// The meter is the single source of bands: every stored window is
		// classified here, at the reading's own observation time, against the
		// window's learned burn profile. A band supplied by the caller is replaced.
		r = cloneReading(r)
		th := DefaultPlanThresholds()
		for i, w := range r.Windows {
			pace := ClassifyWindow(w, observed, th, s.profileFor(r.Provider, w))
			r.Windows[i].Band = pace.Band
			r.Windows[i].Pressure = pace.Pressure
		}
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
		older := false
		if prevSuccess != "" {
			if prevT, err := parseRFC3339(prevSuccess); err == nil && observed.Before(prevT) {
				older = true
			}
		}
		if older {
			if err := tx.Commit(); err != nil {
				return false, err
			}
			return s.afterWrite(r, attemptedISO, observedISO, inserted > 0, false, false)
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
		return s.afterWrite(r, attemptedISO, observedISO, inserted > 0, true, false)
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
	return s.afterWrite(r, attemptedISO, observedISO, false, false, true)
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reloadMemory(context.Background()); err != nil {
		return 0, 0, err
	}
	if err := s.publishLocked(s.now().UTC()); err != nil {
		return 0, 0, err
	}
	return canonicalCount, legacyCount, nil
}

// SetInstance records how T3 presents provider's instance and republishes the
// snapshot when that changes.
func (s *Store) SetInstance(provider string, meta InstanceMeta) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.instances == nil {
		s.instances = map[string]InstanceMeta{}
	}
	if prev, ok := s.instances[provider]; ok && prev == meta {
		return
	}
	s.instances[provider] = meta
	if err := s.publishLocked(s.now().UTC()); err != nil {
		slog.Warn("publish snapshot failed", "err", err)
	}
}

// providerOrder ranks driver families; a family's default instance sorts
// before its other instances.
var providerOrder = map[string]int{
	"claude":      0,
	"codex":       1,
	"grok":        2,
	"cursor":      3,
	"antigravity": 4,
}

// Snapshot builds the served payload from memory, with bands, pressure and
// pace computed at now.
func (s *Store) Snapshot(now time.Time) (PlanSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked(now.UTC()), nil
}

// Tick is the pace clock: it records a band-change sample for every window
// whose band at now differs from its latest stored sample, then re-encodes the
// served snapshot so band, pressure and pace follow the clock between readings.
func (s *Store) Tick(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now = now.UTC()
	if _, err := s.recordBandChangesLocked(now); err != nil {
		return err
	}
	return s.publishLocked(now)
}

// RunClock calls Tick every interval until ctx is cancelled.
func (s *Store) RunClock(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.Tick(s.now()); err != nil {
				slog.Warn("pace clock tick failed", "err", err)
			}
		}
	}
}

// ServedSnapshot is the pre-encoded JSON a request writes, including the
// trailing newline from encoding/json.Encoder. It does not touch the database.
func (s *Store) ServedSnapshot() []byte {
	p := s.served.Load()
	if p == nil {
		return nil
	}
	return *p
}

func (s *Store) publishLocked(now time.Time) error {
	if s.starting {
		return nil
	}
	if err := s.serve(s.snapshotLocked(now)); err != nil {
		return err
	}
	if s.persistedAt.IsZero() || now.Sub(s.persistedAt) >= persistServedEvery {
		s.persistServedLocked()
		s.persistedAt = now
	}
	return nil
}

func (s *Store) serve(snap PlanSnapshot) error {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(snap); err != nil {
		return err
	}
	body := bytes.Clone(buf.Bytes())
	s.served.Store(&body)
	return nil
}

func (s *Store) snapshotLocked(now time.Time) PlanSnapshot {
	computedAt := now.UTC().Format(time.RFC3339Nano)
	if len(s.states) == 0 {
		return PlanSnapshot{
			At:         "0001-01-01T00:00:00Z",
			ComputedAt: computedAt,
			Pending:    true,
			Backends:   []PlanBackend{},
		}
	}
	th := DefaultPlanThresholds()
	states := make([]*providerMem, 0, len(s.states))
	for _, st := range s.states {
		states = append(states, st)
	}
	rank := func(provider string) (int, bool) {
		isDefault := true
		family := provider
		if meta, ok := s.instances[provider]; ok {
			family = familyOf(provider, meta.Driver)
			isDefault = family == provider
		}
		r, ok := providerOrder[family]
		if !ok {
			r = 50
		}
		return r, isDefault
	}
	sort.Slice(states, func(i, j int) bool {
		ri, di := rank(states[i].provider)
		rj, dj := rank(states[j].provider)
		if ri != rj {
			return ri < rj
		}
		if di != dj {
			return di
		}
		return states[i].provider < states[j].provider
	})

	var latestAttempt time.Time
	backends := make([]PlanBackend, 0, len(states))
	for _, st := range states {
		reading := st.reading
		attemptedTime, _ := parseRFC3339(st.attemptedAt)
		if attemptedTime.After(latestAttempt) {
			latestAttempt = attemptedTime
		}
		successTime, hasSuccess := parseRFC3339(st.successAt)
		fetchedAt := "0001-01-01T00:00:00Z"
		var staleAt time.Time
		if hasSuccess == nil && !successTime.IsZero() {
			fetchedAt = st.successAt
			staleAt = successTime.Add(staleAfter(reading.Windows))
		}

		firstObs := earliestObservationBound(reading.Windows)
		histByKey := windowHistory(st.provider, s.history[st.provider], reading.Windows, firstObs)

		planWindows := make([]PlanWindow, 0, len(reading.Windows))
		for _, sw := range reading.Windows {
			wName := canonicalWindowName(st.provider, sw.Name, sw.Model, float64(sw.LimitWindow))
			var resetsPtr *string
			var period int64
			if sw.ResetsAt != nil {
				iso := sw.ResetsAt.UTC().Format(time.RFC3339Nano)
				resetsPtr = &iso
				period = resetBucket(sw.ResetsAt.UTC())
				if staleAt.IsZero() || sw.ResetsAt.Before(staleAt) {
					staleAt = sw.ResetsAt.UTC()
				}
			}

			// Band, pressure and pace are computed at now, so they follow the
			// clock between readings. After the reset passes, the window's own
			// figures are over; it keeps the band of its last reading until the
			// next reading opens the new period.
			profile := s.profileFor(st.provider, sw)
			pace := ClassifyWindow(sw, now, th, profile)
			b, p := pace.Band, pace.Pressure
			if st.status != "available" {
				// An unavailable backend keeps the band of its last reading,
				// judged when that reading was taken, so a stale bar is drawn
				// in the colour it last had (usage-states.md) and does not
				// drift as the clock moves on without a new reading.
				if hasSuccess != nil || successTime.IsZero() {
					b, p = "", nil
				} else {
					last := ClassifyWindow(sw, successTime, th, profile)
					b, p = last.Band, last.Pressure
				}
			} else if sw.ResetsAt != nil && !now.Before(*sw.ResetsAt) {
				b, p = sw.Band, sw.Pressure
			}
			if wName == "session" && (b == PlanBandUnder || b == PlanBandLocked) {
				b = PlanBandOK
			}
			band := string(b)
			pressure := p

			key := histKey{name: wName, model: sw.Model, period: period}
			series := downsampleHistory(histByKey[key], maxHistoryPoints)
			if series == nil {
				series = []PlanHistoryPoint{}
			}

			bpCopy := BurnProfile{Fallback: true}
			if profile != nil {
				bpCopy = *profile
			}

			limitSec := float64(sw.LimitWindow) / 1e9
			servedWindow := PlanWindow{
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
				PacePercent:        pace.Expected,
				GapPercent:         pace.Gap(sw),
				PaceBasis:          pace.Basis,
				PaceLine:           PaceLinePoints(sw, profile),
			}
			if !successTime.IsZero() {
				servedWindow.observedPace = ClassifyWindow(sw, successTime, th, profile).Expected
			}
			// Both percentages are always served when either is known, so no
			// surface derives one from the other.
			if servedWindow.UsedPercent == nil && servedWindow.RemainingPercent != nil {
				used := math.Min(100, math.Max(0, 100-*servedWindow.RemainingPercent))
				servedWindow.UsedPercent = &used
			}
			if servedWindow.RemainingPercent == nil && servedWindow.UsedPercent != nil {
				rem := math.Min(100, math.Max(0, 100-*servedWindow.UsedPercent))
				servedWindow.RemainingPercent = &rem
			}
			servedWindow.present()
			planWindows = append(planWindows, servedWindow)
		}

		staleAtStr := ""
		if !staleAt.IsZero() {
			staleAtStr = staleAt.UTC().Format(time.RFC3339)
		}
		meta := s.instances[st.provider]
		servedBackend := PlanBackend{
			Provider:    st.provider,
			DisplayName: meta.DisplayName,
			Driver:      meta.Driver,
			InstanceID:  meta.InstanceID,
			AccentColor: meta.AccentColor,
			Badge:       meta.Badge,
			Status:      st.status,
			Reason:      st.reason,
			PlanType:    st.planType,
			FetchedAt:   fetchedAt,
			SuccessAt:   st.successAt,
			AttemptedAt: st.attemptedAt,
			Stale:       st.status != "available",
			StaleAt:     staleAtStr,
			Windows:     planWindows,
			pastDue:     st.status != "available" || (!staleAt.IsZero() && !now.Before(staleAt)),
		}
		servedBackend.present()
		backends = append(backends, servedBackend)
	}

	atStr := "0001-01-01T00:00:00Z"
	if !latestAttempt.IsZero() {
		atStr = latestAttempt.UTC().Format(time.RFC3339Nano)
	}
	return PlanSnapshot{
		At:         atStr,
		ComputedAt: computedAt,
		Pending:    false,
		Backends:   backends,
		Pools:      buildPools(backends, th),
	}
}

// profileFor is the learned burn profile for w, or nil. The returned value is
// a copy. A per-model sub-window ("weekly_model") shares its account's period
// and usually its working days, so until it has subWindowMinPeriods finished
// uncensored periods of its own it follows the account's weekly profile, which
// puts both chevrons in the same place. Without a usable account profile its
// own thin one is still used.
func (s *Store) profileFor(provider string, w StoredWindow) *BurnProfile {
	name := canonicalWindowName(provider, w.Name, w.Model, float64(w.LimitWindow))
	p, ok := s.profiles[burnKey(provider, name)]
	if name == "weekly_model" && (!ok || p.Windows < subWindowMinPeriods) {
		if parent, pok := s.profiles[burnKey(provider, "weekly")]; pok && usableProfile(&parent) {
			return &parent
		}
	}
	if !ok {
		return nil
	}
	return &p
}

// sameWindow reports whether a and b are the same allowance window in the same
// period: canonical name, model and reset bucket, as the chart groups them.
func sameWindow(provider string, a, b StoredWindow) bool {
	if canonicalWindowName(provider, a.Name, a.Model, float64(a.LimitWindow)) !=
		canonicalWindowName(provider, b.Name, b.Model, float64(b.LimitWindow)) ||
		!strings.EqualFold(a.Model, b.Model) || (a.ResetsAt == nil) != (b.ResetsAt == nil) {
		return false
	}
	return a.ResetsAt == nil || resetBucket(a.ResetsAt.UTC()) == resetBucket(b.ResetsAt.UTC())
}

func clampSessionBand(name string, b PlanBand) PlanBand {
	if strings.EqualFold(name, "session") && (b == PlanBandUnder || b == PlanBandLocked) {
		return PlanBandOK
	}
	return b
}

// recordBandChangesLocked writes one history sample per available provider
// whose windows' band at now differs from the band of that window in the
// provider's latest stored sample, so the chart shows every excursion between
// readings. The sample repeats the provider's current reading with bands and
// pressure computed at now and BandChange set; afterwards the latest sample
// matches, so a band change yields exactly one extra sample. Windows whose
// reset has passed, and windows absent from the latest sample, are not
// compared. It reports whether any sample was written.
func (s *Store) recordBandChangesLocked(now time.Time) (bool, error) {
	providers := make([]string, 0, len(s.states))
	for p := range s.states {
		providers = append(providers, p)
	}
	sort.Strings(providers)
	th := DefaultPlanThresholds()
	nowISO := now.UTC().Format(time.RFC3339Nano)
	wrote := false
	for _, provider := range providers {
		st := s.states[provider]
		rows := s.history[provider]
		if st.status != "available" || len(st.reading.Windows) == 0 || len(rows) == 0 {
			continue
		}
		latest := rows[len(rows)-1]
		latestAt, err := parseRFC3339(latest.observedAt)
		if err != nil || !now.After(latestAt) {
			continue
		}
		sample := cloneReading(st.reading)
		sample.ObservedAt = now
		sample.AttemptedAt = now
		sample.BandChange = true
		changed := false
		for i, w := range sample.Windows {
			if w.ResetsAt == nil || !now.Before(*w.ResetsAt) {
				continue
			}
			pace := ClassifyWindow(w, now, th, s.profileFor(provider, w))
			sample.Windows[i].Band = pace.Band
			sample.Windows[i].Pressure = pace.Pressure
			for _, prev := range latest.reading.Windows {
				if sameWindow(provider, w, prev) {
					if clampSessionBand(prev.Name, prev.Band) != pace.Band {
						changed = true
					}
					break
				}
			}
		}
		if !changed {
			continue
		}
		payload, err := json.Marshal(sample)
		if err != nil {
			return wrote, err
		}
		res, err := s.db.Exec(
			`INSERT OR IGNORE INTO usage_history (provider, observed_at, reading_json) VALUES (?, ?, ?)`,
			provider, nowISO, string(payload),
		)
		if err != nil {
			return wrote, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		s.addHistoryLocked(provider, nowISO, sample)
		wrote = true
	}
	return wrote, nil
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

func windowHistory(provider string, rows []histRow, currentWindows []StoredWindow, firstObs string) map[histKey][]PlanHistoryPoint {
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

	start := 0
	if firstObs != "" {
		start = sort.Search(len(rows), func(i int) bool { return rows[i].observedAt >= firstObs })
	}
	for _, row := range rows[start:] {
		for _, w := range row.reading.Windows {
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
				At:               row.observedAt,
				RemainingPercent: *w.RemainingPercent,
				Band:             band,
			})
		}
	}
	return out
}

// afterWrite mirrors a committed reading into memory and republishes the
// snapshot when that changes the bytes. updateState is false for an available
// reading older than the stored success. unavailable is the status-only update.
func (s *Store) afterWrite(r StoredReading, attemptedISO, observedISO string, inserted, updateState, unavailable bool) (bool, error) {
	samplesAdded := 0
	if inserted {
		samplesAdded = s.addHistoryLocked(r.Provider, observedISO, cloneReading(r))
	}
	stateChanged := false
	if unavailable {
		stateChanged = s.putUnavailableLocked(r, attemptedISO, observedISO)
	} else if updateState {
		stateChanged = s.putAvailableLocked(r, attemptedISO, observedISO)
	}
	if samplesAdded > 0 {
		s.recomputeProfilesLocked()
	}
	now := s.now().UTC()
	banded, err := s.recordBandChangesLocked(now)
	if err != nil {
		return false, err
	}
	if inserted || stateChanged || banded {
		if err := s.publishLocked(now); err != nil {
			return false, err
		}
	}
	if unavailable {
		return true, nil
	}
	return inserted, nil
}

func (s *Store) putAvailableLocked(r StoredReading, attemptedISO, observedISO string) bool {
	if s.states == nil {
		s.states = map[string]*providerMem{}
	}
	prev := s.states[r.Provider]
	planType := r.PlanType
	if planType == "" && prev != nil {
		planType = prev.planType
	}
	reading := cloneReading(r)
	if prev != nil && prev.status == "available" && prev.reason == "" && prev.planType == planType &&
		prev.attemptedAt == attemptedISO && prev.successAt == observedISO && readingSame(prev.reading, reading) {
		return false
	}
	s.states[r.Provider] = &providerMem{
		provider:    r.Provider,
		status:      "available",
		planType:    planType,
		attemptedAt: attemptedISO,
		successAt:   observedISO,
		reading:     reading,
	}
	return true
}

func (s *Store) putUnavailableLocked(r StoredReading, attemptedISO, observedISO string) bool {
	if s.states == nil {
		s.states = map[string]*providerMem{}
	}
	prev := s.states[r.Provider]
	if prev == nil {
		observed := r.ObservedAt
		if observed.IsZero() {
			if t, err := parseRFC3339(observedISO); err == nil {
				observed = t
			}
		}
		s.states[r.Provider] = &providerMem{
			provider:    r.Provider,
			status:      "unavailable",
			reason:      r.Reason,
			planType:    r.PlanType,
			attemptedAt: attemptedISO,
			reading: StoredReading{
				Provider:   r.Provider,
				Status:     "unavailable",
				Reason:     r.Reason,
				ObservedAt: observed,
			},
		}
		return true
	}
	if prev.status == "unavailable" && prev.reason == r.Reason && prev.attemptedAt == attemptedISO {
		return false
	}
	prev.status = "unavailable"
	prev.reason = r.Reason
	prev.attemptedAt = attemptedISO
	return true
}

func (s *Store) addHistoryLocked(provider, observedAt string, reading StoredReading) int {
	if s.history == nil {
		s.history = map[string][]histRow{}
	}
	rows := s.history[provider]
	i := sort.Search(len(rows), func(i int) bool { return rows[i].observedAt >= observedAt })
	if i < len(rows) && rows[i].observedAt == observedAt {
		return 0
	}
	rows = append(rows, histRow{})
	copy(rows[i+1:], rows[i:])
	rows[i] = histRow{observedAt: observedAt, reading: reading}
	s.history[provider] = rows
	samples := burnSamplesOf(provider, observedAt, reading)
	s.canon = append(s.canon, samples...)
	return len(samples)
}

func (s *Store) recomputeProfilesLocked() {
	samples := make([]burnSample, 0, len(s.canon)+len(s.legacy))
	samples = append(samples, s.canon...)
	samples = append(samples, s.legacy...)
	s.profiles = calculateBurnProfiles(samples)
}

func (s *Store) reloadMemory(ctx context.Context) error {
	states := map[string]*providerMem{}
	rows, err := s.db.QueryContext(ctx, `
		SELECT provider, status, reason, plan_type, attempted_at, success_at, reading_json
		FROM provider_state
		WHERE provider <> 'bedrock'
	`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var st providerMem
		var readingJSON string
		if err := rows.Scan(&st.provider, &st.status, &st.reason, &st.planType, &st.attemptedAt, &st.successAt, &readingJSON); err != nil {
			continue
		}
		_ = json.Unmarshal([]byte(readingJSON), &st.reading)
		states[st.provider] = &st
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	history := map[string][]histRow{}
	var canon []burnSample
	hrows, err := s.db.QueryContext(ctx, `SELECT provider, observed_at, reading_json FROM usage_history ORDER BY id ASC`)
	if err != nil {
		return err
	}
	for hrows.Next() {
		var provider, observedAt, readingJSON string
		if err := hrows.Scan(&provider, &observedAt, &readingJSON); err != nil {
			continue
		}
		var reading StoredReading
		if err := json.Unmarshal([]byte(readingJSON), &reading); err != nil {
			continue
		}
		history[provider] = append(history[provider], histRow{observedAt: observedAt, reading: reading})
		canon = append(canon, burnSamplesOf(provider, observedAt, reading)...)
	}
	if err := hrows.Err(); err != nil {
		_ = hrows.Close()
		return err
	}
	_ = hrows.Close()
	for provider, rows := range history {
		sort.Slice(rows, func(i, j int) bool { return rows[i].observedAt < rows[j].observedAt })
		history[provider] = rows
	}

	var legacy []burnSample
	lrows, err := s.db.QueryContext(ctx, `
		SELECT provider, window, fetched_at, resets_key, remaining
		FROM legacy_history
		WHERE resets_key <> ''
		ORDER BY id ASC
	`)
	if err != nil {
		return err
	}
	for lrows.Next() {
		var provider, window, fetchedAt, resetsKey string
		var remaining float64
		if err := lrows.Scan(&provider, &window, &fetchedAt, &resetsKey, &remaining); err != nil {
			continue
		}
		sample, ok := legacySample(provider, window, fetchedAt, resetsKey, remaining)
		if !ok {
			continue
		}
		legacy = append(legacy, sample)
	}
	if err := lrows.Err(); err != nil {
		_ = lrows.Close()
		return err
	}
	_ = lrows.Close()

	s.states = states
	s.history = history
	s.canon = canon
	s.legacy = legacy
	s.recomputeProfilesLocked()
	return nil
}

func burnSamplesOf(provider, observedAt string, reading StoredReading) []burnSample {
	if reading.BandChange {
		return nil
	}
	at, err := parseRFC3339(observedAt)
	if err != nil {
		return nil
	}
	var out []burnSample
	for _, w := range reading.Windows {
		if w.RemainingPercent == nil || w.ResetsAt == nil || math.IsNaN(*w.RemainingPercent) {
			continue
		}
		out = append(out, burnSample{
			at:        at,
			reset:     w.ResetsAt.UTC(),
			remaining: *w.RemainingPercent,
			provider:  provider,
			window:    canonicalWindowName(provider, w.Name, w.Model, float64(w.LimitWindow)),
			model:     w.Model,
			canonical: true,
		})
	}
	return out
}

func legacySample(provider, window, fetchedAt, resetsKey string, remaining float64) (burnSample, bool) {
	if math.IsNaN(remaining) {
		return burnSample{}, false
	}
	at, err1 := parseRFC3339(fetchedAt)
	reset, err2 := parseRFC3339(resetsKey)
	if err1 != nil || err2 != nil {
		return burnSample{}, false
	}
	return burnSample{
		at:        at,
		reset:     reset,
		remaining: remaining,
		provider:  provider,
		window:    window,
	}, true
}

func cloneReading(r StoredReading) StoredReading {
	if len(r.Windows) == 0 {
		r.Windows = nil
		return r
	}
	wins := make([]StoredWindow, len(r.Windows))
	for i, w := range r.Windows {
		wins[i] = w
		if w.UsedPercent != nil {
			v := *w.UsedPercent
			wins[i].UsedPercent = &v
		}
		if w.RemainingPercent != nil {
			v := *w.RemainingPercent
			wins[i].RemainingPercent = &v
		}
		if w.Pressure != nil {
			v := *w.Pressure
			wins[i].Pressure = &v
		}
		if w.ResetsAt != nil {
			t := w.ResetsAt.UTC()
			wins[i].ResetsAt = &t
		}
	}
	r.Windows = wins
	return r
}

func readingSame(a, b StoredReading) bool {
	ab, err1 := json.Marshal(a)
	bb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(ab, bb)
}

// downsampleHistory keeps about limit points: the first and last, one per
// bucket, and every point whose band differs from the point before it, so a
// short band excursion survives downsampling (the series can exceed limit by
// the number of band changes).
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
		if bucket != prevBucket || points[i].Band != points[i-1].Band {
			out = append(out, points[i])
			prevBucket = bucket
		}
	}
	return out
}
