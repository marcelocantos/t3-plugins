// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func f64(v float64) *float64 { return &v }
func str(v string) *string   { return &v }

func memberBackend(id, label, badge string, week, fable, weekPace float64, weekReset string) PlanBackend {
	b := PlanBackend{Provider: id, Driver: "claudeAgent", InstanceID: id, DisplayName: label, Badge: badge, Status: "available",
		SuccessAt: "2026-12-19T08:00:00Z", FetchedAt: "2026-12-19T08:00:00Z", StaleAt: "2026-12-19T08:15:00Z",
		Windows: []PlanWindow{
			{Name: "weekly", UsedPercent: f64(week), RemainingPercent: f64(100 - week), PacePercent: f64(weekPace), ResetsAt: str(weekReset), LimitWindowSeconds: 604800},
			{Name: "weekly", Model: "Fable", UsedPercent: f64(fable), RemainingPercent: f64(100 - fable), PacePercent: f64(weekPace), ResetsAt: str(weekReset)},
		}}
	for i := range b.Windows {
		w := &b.Windows[i]
		if *w.UsedPercent >= 100 {
			w.Band = string(PlanBandExhausted)
		}
		w.present()
	}
	b.present()
	return b
}

func TestBuildPools(t *testing.T) {
	th := DefaultPlanThresholds()
	a := memberBackend("claude", "Claude", "CL", 99, 92, 69, "2026-12-21T02:00:00Z")
	b := memberBackend("claudeAgent2", "Claude (Canticode)", "CC", 20, 4, 13, "2026-12-24T23:00:00Z")
	codex := PlanBackend{Provider: "codex", Driver: "codex", Status: "available"}

	pools := buildPools([]PlanBackend{a, b, codex}, th)
	if len(pools) != 1 {
		t.Fatalf("pools = %d, want 1", len(pools))
	}
	p := pools[0]
	if p.Provider != "pool:claudeAgent" || p.Label != "Claude pool" || p.Company != "anthropic" || p.Badge != "" || len(p.Members) != 2 || p.Members[0] != "claude" {
		t.Fatalf("pool = %+v", p.PlanBackend)
	}
	if len(p.Windows) != 2 || p.Windows[0].Label != "Week" || p.Windows[1].Label != "Fable" {
		t.Fatalf("windows = %+v", p.Windows)
	}
	week := p.Windows[0]
	if *week.UsedPercent != 59.5 || *week.RemainingPercent != 40.5 || *week.PacePercent != 41 || *week.GapPercent != -18.5 {
		t.Fatalf("week = used %v rem %v pace %v gap %v", *week.UsedPercent, *week.RemainingPercent, *week.PacePercent, *week.GapPercent)
	}
	wantP := Pressure(59.5, 41, th)
	if week.Pressure == nil || math.Abs(*week.Pressure-wantP) > 1e-9 || week.Band != string(BandOfPressure(wantP, th)) {
		t.Fatalf("week band %s pressure %v, want %s %v", week.Band, week.Pressure, BandOfPressure(wantP, th), wantP)
	}
	if *week.ResetsAt != "2026-12-21T02:00:00Z" {
		t.Fatalf("pool reset = %s, want the earliest member reset", *week.ResetsAt)
	}
	if len(week.PoolMembers) != 2 || week.PoolMembers[0].Badge != "CL" || *week.PoolMembers[1].UsedPercent != 20 {
		t.Fatalf("members = %+v", week.PoolMembers)
	}
	if p.StaleAt != "2026-12-19T08:15:00Z" || p.Stale {
		t.Fatalf("stale = %v %s", p.Stale, p.StaleAt)
	}
	// The members are still served on their own; pooling only adds.
	data, _ := json.Marshal(PlanSnapshot{Backends: []PlanBackend{a, b}, Pools: pools})
	var back struct {
		Backends []map[string]any `json:"backends"`
		Pools    []map[string]any `json:"pools"`
	}
	if json.Unmarshal(data, &back) != nil || len(back.Backends) != 2 || back.Pools[0]["provider"] != "pool:claudeAgent" || back.Pools[0]["windows"] == nil {
		t.Fatalf("wire = %s", data)
	}
}

func TestPoolExhaustedOnlyWhenAllAre(t *testing.T) {
	th := DefaultPlanThresholds()
	one := buildPools([]PlanBackend{
		memberBackend("claude", "Claude", "CL", 100, 50, 69, "2026-12-21T02:00:00Z"),
		memberBackend("claudeAgent2", "Claude (Canticode)", "CC", 10, 4, 13, "2026-12-24T23:00:00Z"),
	}, th)[0]
	if one.Windows[0].State == StateExhausted || one.Windows[0].Band == string(PlanBandExhausted) {
		t.Fatalf("one exhausted member exhausted the pool: %+v", one.Windows[0])
	}
	if one.Windows[0].PoolMembers[0].State != StateExhausted {
		t.Fatalf("member state = %s", one.Windows[0].PoolMembers[0].State)
	}
	both := buildPools([]PlanBackend{
		memberBackend("claude", "Claude", "CL", 100, 50, 69, "2026-12-21T02:00:00Z"),
		memberBackend("claudeAgent2", "Claude (Canticode)", "CC", 100, 4, 13, "2026-12-24T23:00:00Z"),
	}, th)[0]
	if both.Windows[0].State != StateExhausted {
		t.Fatalf("both exhausted: state = %s", both.Windows[0].State)
	}
}

func TestNoPoolForOneAccount(t *testing.T) {
	if pools := buildPools([]PlanBackend{memberBackend("claude", "Claude", "CL", 10, 5, 50, "2026-12-21T02:00:00Z")}, DefaultPlanThresholds()); len(pools) != 0 {
		t.Fatalf("pools = %+v", pools)
	}
}

func TestPoolStaleWhenAnyMemberIs(t *testing.T) {
	a := memberBackend("claude", "Claude", "CL", 10, 5, 50, "2026-12-21T02:00:00Z")
	b := memberBackend("claudeAgent2", "Claude (Canticode)", "CC", 20, 4, 13, "2026-12-24T23:00:00Z")
	b.Status, b.Stale, b.Reason = "unavailable", true, "auth expired"
	p := buildPools([]PlanBackend{a, b}, DefaultPlanThresholds())[0]
	if !p.Stale || p.Status != "unavailable" || p.Reason == "" {
		t.Fatalf("pool = %+v", p.PlanBackend)
	}
}

// A stale pool keeps the colour of its last valid observation: pace moves with
// the clock, but no reading has (usage-states.md).
func TestStalePoolKeepsItsVerdict(t *testing.T) {
	read := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	for name, fail := range map[string]bool{"past-stale-at": false, "member-unavailable": true} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for id, used := range map[string]int{"claudeAgent": 40, "claudeAgent2": 20} {
				if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(claudeCache(id, id, "", used, read.Format(time.RFC3339))), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			store, err := OpenStoreWithClock(filepath.Join(dir, "usage.sqlite"), fixedClock(read))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if n := NewPoller(dir, store, time.Second).PollOnce(read); n != 2 {
				t.Fatalf("ingested %d", n)
			}
			if fail {
				if _, err := store.RecordReading(StoredReading{Provider: "claudeAgent2", Status: "unavailable", Reason: "auth", AttemptedAt: read.Add(time.Minute)}); err != nil {
					t.Fatal(err)
				}
			}
			week := func(now time.Time) PlanWindow {
				t.Helper()
				snap, err := store.Snapshot(now)
				if err != nil || len(snap.Pools) != 1 {
					t.Fatalf("pools %+v err %v", snap.Pools, err)
				}
				return snap.Pools[0].Windows[0]
			}
			// 30% used, 3 of 7 days gone at the reading: on pace. Three days
			// later the same reading would be far behind pace ("locked").
			want := week(read)
			if want.Band != string(PlanBandOK) || want.Pressure == nil {
				t.Fatalf("at the reading: %+v", want)
			}
			// The deadline is 6 h after the reading. A second before it the pool
			// is current and its pressure follows the clock, unless a member is
			// unavailable; from the deadline on it holds the reading's verdict.
			const deadline = 6 * time.Hour
			before := week(read.Add(deadline - time.Second))
			if before.Pressure == nil || (math.Abs(*before.Pressure-*want.Pressure) < 1e-9) != fail {
				t.Errorf("a second before the deadline: pressure %v, at the reading %v", before.Pressure, *want.Pressure)
			}
			for _, later := range []time.Duration{deadline, 7 * time.Hour, 72 * time.Hour, 200 * time.Hour} {
				got := week(read.Add(later))
				if got.Band != want.Band || got.Pressure == nil || math.Abs(*got.Pressure-*want.Pressure) > 1e-9 {
					t.Errorf("after %s: band %q pressure %v, want %q %v", later, got.Band, got.Pressure, want.Band, *want.Pressure)
				}
			}
		})
	}
}
