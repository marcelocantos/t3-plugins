// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"math"
	"os"
	"testing"
	"time"
)

func fptr(v float64) *float64 { return &v }

func TestWindowStateIsServedOnce(t *testing.T) {
	cases := []struct {
		name            string
		used, remaining *float64
		band            PlanBand
		want            string
	}{
		{"spent", fptr(100), fptr(0), PlanBandExhausted, StateExhausted},
		{"spent without band", nil, fptr(0), "", StateExhausted},
		// A window with a reading is normal at any level, 0% included: the
		// surfaces draw it at a minimum fill, so it never reads as no data.
		{"nothing used", fptr(0), fptr(100), PlanBandOK, StateNormal},
		{"under one percent", fptr(0.3), fptr(99.7), PlanBandOK, StateNormal},
		{"nothing used, far under pace", fptr(0), fptr(100), PlanBandLocked, StateNormal},
		{"in use", fptr(42), fptr(58), PlanBandAhead, StateNormal},
		{"no reading", nil, nil, "", StateMissing},
	}
	for _, tc := range cases {
		if got := windowState(tc.used, tc.remaining, tc.band); got != tc.want {
			t.Errorf("%s: state %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestWindowLabelsAreServed(t *testing.T) {
	cases := []struct {
		name, model          string
		label, short, family string
	}{
		{"weekly", "", "Week", "W", ""},
		{"session", "", "Session", "S", ""},
		{"monthly", "", "Month", "M", ""},
		{"api", "API", "API", "A", ""},
		{"weekly_model", "Fable", "Fable", "F", ""},
		{"weekly", "Gem Wk", "Gem Wk", "W", "Gem"},
		{"session", "3P 5h", "3P 5h", "5", "3P"},
		{"", "", "Usage", "?", ""},
	}
	for _, tc := range cases {
		label, short, family := windowLabels(tc.name, tc.model)
		if label != tc.label || short != tc.short || family != tc.family {
			t.Errorf("%q/%q: got %q %q %q, want %q %q %q", tc.name, tc.model, label, short, family, tc.label, tc.short, tc.family)
		}
	}
}

func TestBackendLabelAndCompanyAreServed(t *testing.T) {
	cases := []struct {
		b              PlanBackend
		label, company string
	}{
		{PlanBackend{Provider: "claude"}, "Claude", "anthropic"},
		{PlanBackend{Provider: "claudeAgent2", Driver: "claudeAgent", DisplayName: "Claude 2"}, "Claude 2", "anthropic"},
		{PlanBackend{Provider: "grok"}, "Grok", "xai"},
		{PlanBackend{Provider: "codex", Driver: "codex"}, "Codex", "openai"},
		{PlanBackend{Provider: "mystery"}, "mystery", ""},
	}
	for _, tc := range cases {
		tc.b.present()
		if tc.b.Label != tc.label || tc.b.Company != tc.company {
			t.Errorf("%s: got %q %q, want %q %q", tc.b.Provider, tc.b.Label, tc.b.Company, tc.label, tc.company)
		}
	}
}

// contractSnapshot is the weekday-heavy Saturday every surface is checked
// against: the profile spends almost all of a week Monday to Friday, so on
// Saturday noon the expected used percent is far above the straight-line
// elapsed share. It also carries one window in each of the other states.
func contractSnapshot() PlanSnapshot {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	reset := time.Date(2026, 12, 21, 2, 0, 0, 0, time.UTC)
	profile := &BurnProfile{Shares: [7]float64{0.02, 0.22, 0.22, 0.22, 0.22, 0.08, 0.02}, Windows: 12}
	th := DefaultPlanThresholds()
	build := func(name, model string, used float64, p *BurnProfile) PlanWindow {
		u, rem := used, 100-used
		sw := StoredWindow{Name: name, Model: model, UsedPercent: &u, RemainingPercent: &rem, ResetsAt: &reset, LimitWindow: int64(7 * 24 * time.Hour)}
		pace := ClassifyWindow(sw, now, th, p)
		resets := reset.Format(time.RFC3339Nano)
		w := PlanWindow{
			Name: name, Model: model, RemainingPercent: &rem, UsedPercent: &u, ResetsAt: &resets,
			LimitWindowSeconds: 7 * 24 * 3600, Band: string(pace.Band), Pressure: pace.Pressure,
			PacePercent: pace.Expected, GapPercent: pace.Gap(sw), PaceBasis: pace.Basis,
		}
		w.present()
		return w
	}
	missing := PlanWindow{Name: "weekly", Model: "Gone"}
	missing.present()
	asOf := now.Add(-time.Minute).Format(time.RFC3339)
	fresh := PlanBackend{Provider: "claude", Status: "available", FetchedAt: asOf, SuccessAt: asOf, StaleAt: now.Add(14 * time.Minute).Format(time.RFC3339), Windows: []PlanWindow{
		build("weekly", "", 60, profile),
		build("weekly_model", "Fable", 100, profile),
		build("weekly", "Opus", 0, profile),
		build("weekly", "Haiku", 0.3, profile),
		build("weekly", "NoHistory", 30, nil),
		missing,
	}}
	fresh.present()
	stale := PlanBackend{Provider: "codex", Status: "unavailable", Reason: "token expired", Stale: true, FetchedAt: now.Add(-3 * time.Hour).Format(time.RFC3339), SuccessAt: now.Add(-3 * time.Hour).Format(time.RFC3339), StaleAt: now.Add(-165 * time.Minute).Format(time.RFC3339), Windows: []PlanWindow{build("weekly", "", 40, profile)}}
	stale.present()
	return PlanSnapshot{ComputedAt: now.Format(time.RFC3339Nano), Backends: []PlanBackend{fresh, stale}}
}

// TestPaceContractFixture pins the served contract the surfaces read. The
// Android widget, the Jevons pad and the T3 Code build keep a copy of
// testdata/pace-contract.json and assert they draw each window's marker at its
// pace_percent and its bar in its state. UPDATE_CONTRACT=1 rewrites it.
func TestPaceContractFixture(t *testing.T) {
	snap := contractSnapshot()
	got, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	const path = "testdata/pace-contract.json"
	if os.Getenv("UPDATE_CONTRACT") != "" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (UPDATE_CONTRACT=1 go test -run TestPaceContractFixture)", err)
	}
	if string(want) != string(got) {
		t.Fatalf("%s is out of date; rerun with UPDATE_CONTRACT=1", path)
	}
	// The case is only a test if profile and straight-line time disagree.
	w := snap.Backends[0].Windows[0]
	linear := 100 * 130.0 / 168.0 // 14 Dec 02:00 to 19 Dec 12:00 is 130 h of 168
	if w.PaceBasis != PaceBasisProfile || math.Abs(*w.PacePercent-linear) < 10 {
		t.Fatalf("contract window pace %.1f (%s) is not clearly away from linear %.1f", *w.PacePercent, w.PaceBasis, linear)
	}
	states := map[string]bool{}
	for _, b := range snap.Backends {
		for _, w := range b.Windows {
			states[w.State] = true
		}
	}
	for _, s := range []string{StateExhausted, StateNormal, StateMissing} {
		if !states[s] {
			t.Errorf("contract has no %s window", s)
		}
	}
	if !snap.Backends[1].Stale {
		t.Error("contract has no stale backend")
	}
}

func TestServedSnapshotCarriesPresentation(t *testing.T) {
	path := t.TempDir() + "/usage.sqlite"
	t0 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	s, err := OpenStoreWithClock(path, fixedClock(t0.Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.RecordReading(availableReading("claude", t0, t0.Add(9*24*time.Hour), 0)); err != nil {
		t.Fatal(err)
	}
	var snap PlanSnapshot
	if err := json.Unmarshal(s.ServedSnapshot(), &snap); err != nil {
		t.Fatal(err)
	}
	b := snap.Backends[0]
	w := b.Windows[0]
	if b.Label != "Claude" || b.Company != "anthropic" || w.Label != "Week" || w.State != StateNormal {
		t.Errorf("served %q %q %q %q, want Claude anthropic Week normal", b.Label, b.Company, w.Label, w.State)
	}
}

// A backend that stops answering keeps its last reading, and that reading is
// drawn in the band it had when it was taken: the same colour, dimmed, on
// every surface (usage-states.md). Time passing without a reading does not
// move the band, and no surface needs a fallback of its own to colour it.
func TestStaleBackendServesTheBandOfItsLastReading(t *testing.T) {
	path := t.TempDir() + "/usage.sqlite"
	t0 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	clockAt := t0.Add(time.Hour)
	s, err := OpenStoreWithClock(path, func() time.Time { return clockAt })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.RecordReading(availableReading("claude", t0, t0.Add(9*24*time.Hour), 22)); err != nil {
		t.Fatal(err)
	}
	served := func() PlanBackend {
		var snap PlanSnapshot
		if err := json.Unmarshal(s.ServedSnapshot(), &snap); err != nil {
			t.Fatal(err)
		}
		return snap.Backends[0]
	}
	fresh := served().Windows[0].Band
	if fresh == "" {
		t.Fatal("an available window has no band")
	}
	if _, err := s.RecordReading(StoredReading{Provider: "claude", Status: "unavailable", Reason: "signed out", ObservedAt: t0.Add(time.Hour), AttemptedAt: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Duration{time.Hour, 30 * time.Hour} {
		clockAt = t0.Add(at)
		b := served()
		if !b.Stale {
			t.Fatalf("at +%v the backend is not stale", at)
		}
		w := b.Windows[0]
		if w.Band != fresh {
			t.Errorf("at +%v a stale window serves band %q, want its last reading's %q", at, w.Band, fresh)
		}
		if w.State != StateNormal {
			t.Errorf("at +%v a stale reading serves state %q, want normal", at, w.State)
		}
	}
}
