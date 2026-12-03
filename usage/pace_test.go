// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// grokProfile spends 17% of a week on each weekday (Mon-Fri) and 7.5% on each
// weekend day. Shares are indexed Sunday=0.
var grokProfile = BurnProfile{
	Shares:  [7]float64{0.075, 0.17, 0.17, 0.17, 0.17, 0.17, 0.075},
	Windows: 3,
}

// grokWeek is a weekly window that runs from Thursday 2026-11-26 00:00 UTC to
// Thursday 2026-12-03 00:00 UTC.
var (
	grokStart = time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	grokReset = grokStart.Add(7 * 24 * time.Hour)
)

func weeklyWindow(used float64, reset time.Time) StoredWindow {
	u, rem := used, 100-used
	return StoredWindow{
		Name: "weekly", UsedPercent: &u, RemainingPercent: &rem,
		ResetsAt: &reset, LimitWindow: int64(7 * 24 * time.Hour),
	}
}

func TestExpectedUsedFromProfile(t *testing.T) {
	w := weeklyWindow(0, grokReset)
	cases := []struct {
		name string
		at   time.Time
		want float64
	}{
		// Thu 0.17 + Fri 0.17 + Sat 0.075 = 0.415 of a total 1.0 -> 41.5%.
		{"sunday midnight", time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC), 41.5},
		// 70.1% of 168 h is 117.768 h: four whole days (Thu, Fri, Sat, Sun =
		// 0.17+0.17+0.075+0.075 = 0.49) plus 21.768 h of Monday
		// (0.17 x 21.768/24 = 0.15419) -> 0.64419 -> 64.419%.
		{"grok instant", grokStart.Add(time.Duration(0.701 * float64(7*24*time.Hour))), 64.419},
		{"start", grokStart, 0},
		{"end", grokReset, 100},
		{"before start clamps", grokStart.Add(-time.Hour), 0},
		{"after end clamps", grokReset.Add(time.Hour), 100},
	}
	for _, tc := range cases {
		got, basis, ok := expectedUsedPercent(w, tc.at, &grokProfile)
		if !ok || basis != PaceBasisProfile || math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("%s: expected %v basis %q ok %t, want %v profile", tc.name, got, basis, ok, tc.want)
		}
	}
}

func TestBandUsesExpectedNotElapsed(t *testing.T) {
	th := DefaultPlanThresholds()
	// The 2026-12-02 Grok case: used 54% with 70.1% of the week elapsed.
	// Against straight-line time that is under (pressure about -0.606); against
	// the learned curve (64.4% expected by now) it is on pace.
	now := grokStart.Add(time.Duration(0.701 * float64(7*24*time.Hour)))
	w := weeklyWindow(54, grokReset)

	straight := ClassifyWindow(w, now, th, nil)
	if straight.Band != PlanBandUnder || straight.Pressure == nil || math.Abs(*straight.Pressure-(-0.606)) > 0.001 {
		t.Fatalf("straight line: band %q pressure %v, want under about -0.606", straight.Band, straight.Pressure)
	}
	if straight.Basis != PaceBasisElapsed || math.Abs(*straight.Expected-70.1) > 1e-9 {
		t.Fatalf("straight line expected %v basis %q, want 70.1 elapsed", *straight.Expected, straight.Basis)
	}

	paced := ClassifyWindow(w, now, th, &grokProfile)
	if paced.Band != PlanBandOK {
		t.Fatalf("profile band %q pressure %v, want ok", paced.Band, *paced.Pressure)
	}
	if paced.Basis != PaceBasisProfile || math.Abs(*paced.Expected-64.419) > 1e-9 {
		t.Fatalf("profile expected %v basis %q, want 64.419 profile", *paced.Expected, paced.Basis)
	}
	if want := Pressure(54, 64.419, th); math.Abs(*paced.Pressure-want) > 1e-9 {
		t.Fatalf("profile pressure %v, want Pressure(used, expected) = %v", *paced.Pressure, want)
	}
	if gap := paced.Gap(w); gap == nil || math.Abs(*gap-10.419) > 1e-9 {
		t.Fatalf("gap %v, want 10.419", gap)
	}
}

// classifyBeforeProfiles is ClassifyWindow as it was before the meter served
// pace (straight-line elapsed time), kept verbatim to prove the fallback is
// bit-for-bit identical.
func classifyBeforeProfiles(w StoredWindow, now time.Time, th PlanThresholds) (PlanBand, *float64) {
	th = th.withDefaults()
	if w.RemainingPercent != nil && *w.RemainingPercent <= 0 {
		return PlanBandExhausted, nil
	}
	var used float64
	switch {
	case w.UsedPercent != nil:
		used = *w.UsedPercent
	case w.RemainingPercent != nil:
		used = 100 - *w.RemainingPercent
	default:
		return PlanBandOK, nil
	}
	rtp, hasTime := remainingTimePercent(w, now)
	if !hasTime {
		return PlanBandOK, nil
	}
	elapsed := 100 - rtp
	remaining := 100 - used
	timeLeft := 100 - elapsed
	if timeLeft <= 0 {
		timeLeft = 0.0001
	}
	var p float64
	if remaining <= 0 {
		p = math.Inf(1)
	} else {
		lambda := th.ShrinkPriorK * (timeLeft / 100)
		p = math.Log(((used + lambda) / (elapsed + lambda)) / (remaining / timeLeft))
	}
	band := BandOfPressure(p, th)
	if strings.EqualFold(w.Name, "session") && (band == PlanBandUnder || band == PlanBandLocked) {
		band = PlanBandOK
	}
	if math.IsNaN(p) || math.IsInf(p, 0) {
		return band, nil
	}
	return band, &p
}

func TestFallbackEqualsStraightLine(t *testing.T) {
	th := DefaultPlanThresholds()
	zero := BurnProfile{Windows: 5}
	negative := grokProfile
	negative.Shares[2] = -0.1
	nan := grokProfile
	nan.Shares[4] = math.NaN()
	young := grokProfile
	young.Windows = 2
	fallback := grokProfile
	fallback.Fallback = true
	profiles := map[string]*BurnProfile{
		"nil": nil, "fallback": &fallback, "two windows": &young,
		"negative share": &negative, "nan share": &nan, "zero denominator": &zero,
	}
	names := []string{"weekly", "session", "monthly"}
	limits := map[string]time.Duration{"weekly": 7 * 24 * time.Hour, "session": 5 * time.Hour, "monthly": 30 * 24 * time.Hour}
	for label, profile := range profiles {
		for _, name := range names {
			for used := 0.0; used <= 100; used += 6.25 {
				for _, frac := range []float64{0, 0.013, 0.25, 0.5, 0.701, 0.9, 0.999, 1, 1.2} {
					lim := limits[name]
					now := grokReset.Add(-lim).Add(time.Duration(frac * float64(lim)))
					w := weeklyWindow(used, grokReset)
					w.Name, w.LimitWindow = name, int64(lim)
					wantBand, wantP := classifyBeforeProfiles(w, now, th)
					got := ClassifyWindow(w, now, th, profile)
					if got.Band != wantBand || (got.Pressure == nil) != (wantP == nil) ||
						(wantP != nil && math.Float64bits(*got.Pressure) != math.Float64bits(*wantP)) {
						t.Fatalf("%s %s used %v at %v: got %q %v, want %q %v", label, name, used, frac, got.Band, got.Pressure, wantBand, wantP)
					}
					if got.Basis != PaceBasisElapsed {
						t.Fatalf("%s: basis %q, want elapsed", label, got.Basis)
					}
				}
			}
		}
	}
}

func TestPaceLinePoints(t *testing.T) {
	// A reset that is not on a day boundary: the line starts and ends there and
	// has a point at each UTC midnight in between.
	reset := grokReset.Add(13*time.Hour + 30*time.Minute)
	w := weeklyWindow(10, reset)
	line := PaceLinePoints(w, &grokProfile)
	if len(line) != 9 {
		t.Fatalf("%d points, want start + 7 midnights + end: %+v", len(line), line)
	}
	if line[0].At != reset.Add(-7*24*time.Hour).Format(time.RFC3339Nano) || line[0].UsedPercent != 0 {
		t.Fatalf("first point %+v", line[0])
	}
	if last := line[len(line)-1]; last.At != reset.Format(time.RFC3339Nano) || last.UsedPercent != 100 {
		t.Fatalf("last point %+v", last)
	}
	for i, p := range line {
		at, err := time.Parse(time.RFC3339Nano, p.At)
		if err != nil {
			t.Fatal(err)
		}
		if i > 0 && i < len(line)-1 && !at.Equal(at.Truncate(24*time.Hour)) {
			t.Fatalf("point %d at %s is not a UTC midnight", i, p.At)
		}
		want, _, _ := expectedUsedPercent(w, at, &grokProfile)
		if p.UsedPercent != want || (i > 0 && p.UsedPercent < line[i-1].UsedPercent) {
			t.Fatalf("point %d %+v, want %v and non-decreasing", i, p, want)
		}
	}

	// Without a usable profile the line is straight: each point is elapsed time.
	for _, p := range PaceLinePoints(w, nil) {
		at, _ := time.Parse(time.RFC3339Nano, p.At)
		elapsed := 100 * at.Sub(reset.Add(-7*24*time.Hour)).Hours() / (7 * 24)
		if math.Abs(p.UsedPercent-elapsed) > 1e-9 {
			t.Fatalf("straight point %+v, want %v", p, elapsed)
		}
	}
	noReset := w
	noReset.ResetsAt = nil
	if PaceLinePoints(noReset, &grokProfile) != nil {
		t.Fatal("a window without a reset has no pace line")
	}
}

func historyRows(t *testing.T, s *Store, provider string) []histRow {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]histRow(nil), s.history[provider]...)
}

func setProfile(s *Store, key string, p BurnProfile) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.profiles == nil {
		s.profiles = map[string]BurnProfile{}
	}
	s.profiles[key] = p
}

func TestBandChangeSample(t *testing.T) {
	now := grokStart.Add(time.Duration(0.701 * float64(7*24*time.Hour)))
	clock := now
	store, err := OpenStoreWithClock(filepath.Join(t.TempDir(), "usage.sqlite"), func() time.Time { return clock })
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// No profile yet: the reading is classified against elapsed time (under).
	if _, err := store.RecordReading(availableReading("grok", now, grokReset, 54)); err != nil {
		t.Fatal(err)
	}
	rows := historyRows(t, store, "grok")
	if len(rows) != 1 || rows[0].reading.Windows[0].Band != PlanBandUnder {
		t.Fatalf("ingest rows %+v, want one under sample", rows)
	}

	// The clock moving without a band change writes nothing.
	clock = now.Add(time.Minute)
	if err := store.Tick(clock); err != nil {
		t.Fatal(err)
	}
	if n := len(historyRows(t, store, "grok")); n != 1 {
		t.Fatalf("%d samples after a tick with no band change, want 1", n)
	}

	// The learned profile puts the window on pace: one band-change sample.
	setProfile(store, burnKey("grok", "weekly"), grokProfile)
	clock = now.Add(2 * time.Minute)
	if err := store.Tick(clock); err != nil {
		t.Fatal(err)
	}
	rows = historyRows(t, store, "grok")
	if len(rows) != 2 {
		t.Fatalf("%d samples after the band change, want 2", len(rows))
	}
	added := rows[1]
	if !added.reading.BandChange || added.reading.Windows[0].Band != PlanBandOK ||
		*added.reading.Windows[0].RemainingPercent != 46 || added.observedAt != clock.Format(time.RFC3339Nano) {
		t.Fatalf("band-change sample %+v", added)
	}
	var stored int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM usage_history WHERE provider = 'grok'`).Scan(&stored); err != nil || stored != 2 {
		t.Fatalf("usage_history rows %d err %v, want 2", stored, err)
	}

	// Further ticks in the same band add nothing, and the sample is not burn data.
	for i := 3; i < 6; i++ {
		clock = now.Add(time.Duration(i) * time.Minute)
		if err := store.Tick(clock); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(historyRows(t, store, "grok")); n != 2 {
		t.Fatalf("%d samples after steady ticks, want 2", n)
	}
	if burnSamplesOf("grok", added.observedAt, added.reading) != nil {
		t.Fatal("band-change samples must not feed burn-profile learning")
	}

	// The served history shows the excursion and the served band is the new one.
	snap, err := store.Snapshot(clock)
	if err != nil {
		t.Fatal(err)
	}
	win := snap.Backends[0].Windows[0]
	if win.Band != string(PlanBandOK) || len(win.History) != 2 || win.History[0].Band != PlanBandUnder || win.History[1].Band != PlanBandOK {
		t.Fatalf("served window band %q history %+v", win.Band, win.History)
	}

	// A band change found at ingest is recorded too: a reading arriving with an
	// old checkedAt is classified at that time, then checked at the clock.
	other := availableReading("codex", grokStart, grokReset, 0)
	clock = grokStart.Add(6 * 24 * time.Hour)
	if _, err := store.RecordReading(other); err != nil {
		t.Fatal(err)
	}
	rows = historyRows(t, store, "codex")
	if len(rows) != 2 || rows[0].reading.Windows[0].Band != PlanBandOK || !rows[1].reading.BandChange || rows[1].reading.Windows[0].Band == PlanBandOK {
		t.Fatalf("codex rows after ingest %+v", rows)
	}
}

func TestServedPaceFields(t *testing.T) {
	now := grokStart.Add(time.Duration(0.701 * float64(7*24*time.Hour)))
	store, err := OpenStoreWithClock(filepath.Join(t.TempDir(), "usage.sqlite"), fixedClock(now))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.RecordReading(availableReading("grok", now, grokReset, 54)); err != nil {
		t.Fatal(err)
	}

	type served struct {
		ComputedAt string `json:"computed_at"`
		Backends   []struct {
			Windows []struct {
				Band        string   `json:"band"`
				Pressure    *float64 `json:"pressure"`
				UsedPercent float64  `json:"used_percent"`
				PacePercent *float64 `json:"pace_percent"`
				GapPercent  *float64 `json:"gap_percent"`
				PaceBasis   string   `json:"pace_basis"`
				PaceLine    []struct {
					At          string   `json:"at"`
					UsedPercent *float64 `json:"used_percent"`
				} `json:"pace_line"`
			} `json:"windows"`
		} `json:"backends"`
	}
	read := func() served {
		var snap served
		if err := json.Unmarshal(store.ServedSnapshot(), &snap); err != nil {
			t.Fatal(err)
		}
		if len(snap.Backends) != 1 || len(snap.Backends[0].Windows) != 1 {
			t.Fatalf("served %s", store.ServedSnapshot())
		}
		return snap
	}

	snap := read()
	w := snap.Backends[0].Windows[0]
	if snap.ComputedAt != now.Format(time.RFC3339Nano) {
		t.Fatalf("computed_at %q", snap.ComputedAt)
	}
	if w.PacePercent == nil || math.Abs(*w.PacePercent-70.1) > 1e-9 || w.PaceBasis != PaceBasisElapsed {
		t.Fatalf("pace_percent %v basis %q, want 70.1 elapsed", w.PacePercent, w.PaceBasis)
	}
	if w.GapPercent == nil || math.Abs(*w.GapPercent-(*w.PacePercent-w.UsedPercent)) > 1e-9 {
		t.Fatalf("gap_percent %v, want pace minus used", w.GapPercent)
	}
	if w.Band != "under" || w.Pressure == nil {
		t.Fatalf("band %q pressure %v, want under", w.Band, w.Pressure)
	}
	if len(w.PaceLine) != 8 || w.PaceLine[0].At != grokStart.Format(time.RFC3339Nano) || w.PaceLine[0].UsedPercent == nil {
		t.Fatalf("pace_line %+v, want 8 points from the period start", w.PaceLine)
	}

	// With a learned profile the served pace follows the curve after a tick.
	setProfile(store, burnKey("grok", "weekly"), grokProfile)
	if err := store.Tick(now); err != nil {
		t.Fatal(err)
	}
	w = read().Backends[0].Windows[0]
	if w.PacePercent == nil || math.Abs(*w.PacePercent-64.419) > 1e-9 || w.PaceBasis != PaceBasisProfile || w.Band != "ok" {
		t.Fatalf("profile pace %v basis %q band %q, want 64.419 profile ok", w.PacePercent, w.PaceBasis, w.Band)
	}
	if math.Abs(*w.GapPercent-10.419) > 1e-9 {
		t.Fatalf("profile gap %v, want 10.419", *w.GapPercent)
	}
	// Sunday 00:00 is the fourth point: 41.5% by hand (see TestExpectedUsedFromProfile).
	if p := w.PaceLine[3]; p.At != "2026-11-29T00:00:00Z" || math.Abs(*p.UsedPercent-41.5) > 1e-9 {
		t.Fatalf("pace_line[3] %+v, want Sunday at 41.5", p)
	}
}
