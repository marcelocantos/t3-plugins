// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"math"
	"path/filepath"
	"testing"
	"time"
)

// profileWeek builds hourly samples for one weekly period ending at reset.
// usedAt maps hours since the period start to the used percent then; the
// period is sampled every hour so interpolation is exact.
func profileWeek(provider, window, model string, reset time.Time, usedAt func(h int) float64) []burnSample {
	start := reset.Add(-7 * 24 * time.Hour)
	var out []burnSample
	for h := 0; h <= 7*24-1; h++ {
		out = append(out, burnSample{
			at: start.Add(time.Duration(h) * time.Hour), reset: reset,
			remaining: 100 - usedAt(h), provider: provider, window: window, model: model, canonical: true,
		})
	}
	return out
}

func evenBurn(h int) float64 { return float64(h) * 100 / (7 * 24) }

// A week that hit its cap days before the reset shows zero spend for the
// capped days because the allowance was gone, not because the owner rested.
// It must not teach the weekday shape.
func TestBurnProfileSkipsPeriodsCappedBeforeReset(t *testing.T) {
	// Mon 2026-12-07 02:00Z is a period end; weeks end on Mondays 02:00Z.
	end := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	var samples []burnSample
	for w := 0; w < 3; w++ {
		samples = append(samples, profileWeek("claude", "weekly", "", end.Add(time.Duration(w)*-7*24*time.Hour), evenBurn)...)
	}
	// Two capped weeks: all 100% spent inside the first two days, then flat.
	for w := 3; w < 5; w++ {
		samples = append(samples, profileWeek("claude", "weekly", "", end.Add(time.Duration(w)*-7*24*time.Hour), func(h int) float64 {
			if h >= 48 {
				return 100
			}
			return float64(h) * 100 / 48
		})...)
	}
	// Plant a final sample so all five periods are finished as of asOf.
	samples = append(samples, burnSample{at: end.Add(time.Hour), reset: end.Add(7 * 24 * time.Hour), remaining: 100, provider: "claude", window: "weekly", canonical: true})

	p := calculateBurnProfiles(samples)["claude/weekly"]
	if p.Windows != 3 {
		t.Fatalf("Windows=%d, want 3: the two capped weeks must not count", p.Windows)
	}
	for i, v := range p.Shares {
		if math.Abs(v-1.0/7) > 0.03 {
			t.Fatalf("share[%d]=%.3f, want near 1/7 from the three even weeks only: %v", i, v, p.Shares)
		}
	}
}

// A limit reset in the middle of a period makes remaining jump back up; the
// period then holds two bursts of spend and is not one allowance curve.
func TestBurnProfileSkipsPeriodsWithMidPeriodReset(t *testing.T) {
	end := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	var samples []burnSample
	for w := 0; w < 3; w++ {
		samples = append(samples, profileWeek("claude", "weekly", "", end.Add(time.Duration(w)*-7*24*time.Hour), evenBurn)...)
	}
	samples = append(samples, profileWeek("claude", "weekly", "", end.Add(-3*7*24*time.Hour), func(h int) float64 {
		// 0..60% over the first 3 days, back to 0 at day 3, then 0..90% to the end.
		if h < 72 {
			return float64(h) * 60 / 72
		}
		return float64(h-72) * 90 / 96
	})...)
	samples = append(samples, burnSample{at: end.Add(time.Hour), reset: end.Add(7 * 24 * time.Hour), remaining: 100, provider: "claude", window: "weekly", canonical: true})
	if got := calculateBurnProfiles(samples)["claude/weekly"].Windows; got != 3 {
		t.Fatalf("Windows=%d, want 3: the period with a mid-period reset must not count", got)
	}
}

// A week that freezes just above empty is as capped as one that hits zero:
// remaining stays at the floor because nothing is left to spend, not because
// the owner rested. Live history 2026-12-19: Fable's week ending 2026-12-07
// sat at 2% remaining for ~115 h while the account weekly kept falling.
func TestBurnProfileSkipsPeriodsFrozenNearEmptyBeforeReset(t *testing.T) {
	end := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	var samples []burnSample
	for w := 0; w < 3; w++ {
		samples = append(samples, profileWeek("claude", "weekly", "", end.Add(time.Duration(w)*-7*24*time.Hour), evenBurn)...)
	}
	samples = append(samples, profileWeek("claude", "weekly", "", end.Add(-3*7*24*time.Hour), func(h int) float64 {
		if h >= 48 {
			return 98
		}
		return float64(h) * 98 / 48
	})...)
	samples = append(samples, burnSample{at: end.Add(time.Hour), reset: end.Add(7 * 24 * time.Hour), remaining: 100, provider: "claude", window: "weekly", canonical: true})
	p := calculateBurnProfiles(samples)["claude/weekly"]
	if p.Windows != 3 {
		t.Fatalf("Windows=%d, want 3: the week frozen at 2%% remaining must not count", p.Windows)
	}
	for i, v := range p.Shares {
		if math.Abs(v-1.0/7) > 0.03 {
			t.Fatalf("share[%d]=%.3f, want near 1/7 from the three even weeks only: %v", i, v, p.Shares)
		}
	}
}

// A brief dip to the floor that then recovers is ordinary noise, not a cap.
func TestBurnProfileKeepsPeriodThatDipsNearEmptyThenRecovers(t *testing.T) {
	end := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	var samples []burnSample
	for w := 0; w < 3; w++ {
		samples = append(samples, profileWeek("claude", "weekly", "", end.Add(time.Duration(w)*-7*24*time.Hour), evenBurn)...)
	}
	samples = append(samples, profileWeek("claude", "weekly", "", end.Add(-3*7*24*time.Hour), func(h int) float64 {
		// Spend 60% in the first two days so remaining is already near 40,
		// dip to 2% for one hour, recover, then finish at 90%. The recovery
		// rise stays under the mid-period reset jump.
		if h == 48 {
			return 98
		}
		if h < 48 {
			return float64(h) * 60 / 48
		}
		if h < 120 {
			return 60 + float64(h-48)*20/72
		}
		return 80 + float64(h-120)*10/48
	})...)
	samples = append(samples, burnSample{at: end.Add(time.Hour), reset: end.Add(7 * 24 * time.Hour), remaining: 100, provider: "claude", window: "weekly", canonical: true})
	if got := calculateBurnProfiles(samples)["claude/weekly"].Windows; got != 4 {
		t.Fatalf("Windows=%d, want 4: a one-hour dip to 2%% remaining is not a capped week", got)
	}
}

// A period that reaches its cap in the last day is a normal full period.
func TestBurnProfileKeepsPeriodExhaustedInLastDay(t *testing.T) {
	end := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	var samples []burnSample
	for w := 0; w < 3; w++ {
		samples = append(samples, profileWeek("claude", "weekly", "", end.Add(time.Duration(w)*-7*24*time.Hour), func(h int) float64 {
			if h >= 7*24-6 {
				return 100
			}
			return float64(h) * 100 / (7*24 - 6)
		})...)
	}
	samples = append(samples, burnSample{at: end.Add(time.Hour), reset: end.Add(7 * 24 * time.Hour), remaining: 100, provider: "claude", window: "weekly", canonical: true})
	if got := calculateBurnProfiles(samples)["claude/weekly"].Windows; got != 3 {
		t.Fatalf("Windows=%d, want 3", got)
	}
}

func usableShares() [7]float64 {
	return [7]float64{0.10, 0.20, 0.20, 0.15, 0.10, 0.15, 0.10}
}

// A sub-window (a per-model allowance sharing its account's period) learns its
// own weekday shape only from enough history; before that it follows the
// account's shape, so the two chevrons sit together.
func TestSubWindowFollowsParentProfileUntilItHasEnoughHistory(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	parent := BurnProfile{Shares: usableShares(), Windows: 8}
	own := BurnProfile{Shares: [7]float64{0.04, 0.17, 0.22, 0.22, 0.10, 0.17, 0.08}, Windows: subWindowMinPeriods - 1}
	setProfile(s, "claude/weekly", parent)
	setProfile(s, "claude/weekly_model", own)

	reset := time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC)
	sub := StoredWindow{Name: "weekly_model", Model: "Fable", ResetsAt: &reset, LimitWindow: int64(7 * 24 * time.Hour)}
	got := s.profileFor("claude", sub)
	if got == nil || got.Shares != parent.Shares {
		t.Fatalf("thin sub-window profile: got %+v, want the parent's shares", got)
	}

	own.Windows = subWindowMinPeriods
	setProfile(s, "claude/weekly_model", own)
	got = s.profileFor("claude", sub)
	if got == nil || got.Shares != own.Shares {
		t.Fatalf("sub-window with %d periods: got %+v, want its own shares", subWindowMinPeriods, got)
	}

	// The parent window itself always uses its own profile.
	main := StoredWindow{Name: "weekly", ResetsAt: &reset, LimitWindow: int64(7 * 24 * time.Hour)}
	if got := s.profileFor("claude", main); got == nil || got.Shares != parent.Shares {
		t.Fatalf("parent window: got %+v", got)
	}

	// With no usable parent profile, a thin own profile is still better than none.
	setProfile(s, "claude/weekly", BurnProfile{Fallback: true, Windows: 1})
	own.Windows = 4
	setProfile(s, "claude/weekly_model", own)
	if got := s.profileFor("claude", sub); got == nil || got.Shares != own.Shares {
		t.Fatalf("no usable parent: got %+v, want own", got)
	}
}
