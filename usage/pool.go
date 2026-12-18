// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

// Account pools. When T3 runs more than one instance of a driver (the owner's
// two Claude subscriptions), the meter also serves them as one pool: a
// backend-shaped entry whose windows pool the members' windows (PoolPace in
// pace.go), each carrying the members' own readings. The per-account backends
// are still served unchanged; the panel draws the pool in their place on the
// strip and lists the pool and then each account in its details.

import (
	"strings"
	"time"
)

// PoolMemberWindow is one member account's reading of a pooled window.
type PoolMemberWindow struct {
	Provider    string   `json:"provider"`
	Label       string   `json:"label"`
	Badge       string   `json:"badge"`
	AccentColor string   `json:"accent_color"`
	UsedPercent *float64 `json:"used_percent"`
	Band        string   `json:"band"`
	ResetsAt    *string  `json:"resets_at"`
	State       string   `json:"state"`
}

// PlanPool is a backend-shaped pool of accounts. Members are the provider ids
// of the backends it pools, in served order.
type PlanPool struct {
	PlanBackend
	Members []string `json:"members"`
}

// pooledDrivers are the drivers whose instances are pooled. Only Claude has two
// subscriptions today; a driver joins when it has a second account to pool.
var pooledDrivers = map[string]bool{"claudeAgent": true}

func buildPools(backends []PlanBackend, th PlanThresholds) []PlanPool {
	var pools []PlanPool
	seen := map[string]bool{}
	for _, b := range backends {
		if !pooledDrivers[b.Driver] || seen[b.Driver] {
			continue
		}
		seen[b.Driver] = true
		var members []PlanBackend
		for _, m := range backends {
			if m.Driver == b.Driver {
				members = append(members, m)
			}
		}
		if len(members) < 2 {
			continue
		}
		pools = append(pools, poolOf(b.Driver, members, th))
	}
	return pools
}

func poolOf(driver string, members []PlanBackend, th PlanThresholds) PlanPool {
	p := PlanPool{PlanBackend: PlanBackend{
		Provider: "pool:" + driver,
		Driver:   driver,
		Status:   "available",
		Windows:  []PlanWindow{},
	}}
	family := familyOf(members[0].Provider, driver)
	p.DisplayName = strings.TrimSpace(knownProviderLabels[family] + " pool")
	var oldestSuccess, earliestStale string
	stale := false
	for _, m := range members {
		p.Members = append(p.Members, m.Provider)
		if m.Status != "available" {
			p.Status, p.Reason = m.Status, strings.TrimSpace(m.Label+": "+m.Reason)
		}
		p.Stale = p.Stale || m.Stale
		stale = stale || m.pastDue
		if oldestSuccess == "" || laterRFC3339(oldestSuccess, m.SuccessAt) {
			oldestSuccess = m.SuccessAt
			p.FetchedAt, p.AttemptedAt = m.FetchedAt, m.AttemptedAt
		}
		if m.StaleAt != "" && (earliestStale == "" || laterRFC3339(earliestStale, m.StaleAt)) {
			earliestStale = m.StaleAt
		}
	}
	p.SuccessAt, p.StaleAt = oldestSuccess, earliestStale

	type key struct{ name, model string }
	var order []key
	byKey := map[key][]struct {
		b PlanBackend
		w PlanWindow
	}{}
	for _, m := range members {
		for _, w := range m.Windows {
			k := key{w.Name, w.Model}
			if _, ok := byKey[k]; !ok {
				order = append(order, k)
			}
			byKey[k] = append(byKey[k], struct {
				b PlanBackend
				w PlanWindow
			}{m, w})
		}
	}
	for _, k := range order {
		var used, expected, observed []*float64
		var exhausted []bool
		w := PlanWindow{Name: k.name, Model: k.model, History: []PlanHistoryPoint{}}
		for _, e := range byKey[k] {
			used = append(used, e.w.UsedPercent)
			expected = append(expected, e.w.PacePercent)
			observed = append(observed, e.w.observedPace)
			exhausted = append(exhausted, e.w.State == StateExhausted)
			if e.w.ResetsAt != nil && (w.ResetsAt == nil || laterRFC3339(*w.ResetsAt, *e.w.ResetsAt)) {
				r := *e.w.ResetsAt
				w.ResetsAt = &r
			}
			if w.LimitWindowSeconds == 0 {
				w.LimitWindowSeconds = e.w.LimitWindowSeconds
			}
			w.PoolMembers = append(w.PoolMembers, PoolMemberWindow{
				Provider: e.b.Provider, Label: e.b.Label, Badge: e.b.Badge, AccentColor: e.b.AccentColor,
				UsedPercent: e.w.UsedPercent, Band: e.w.Band, ResetsAt: e.w.ResetsAt, State: e.w.State,
			})
		}
		pace := PoolPace(used, expected, exhausted, k.name == "session", th)
		w.UsedPercent, w.PacePercent, w.GapPercent = pace.Used, pace.Expected, pace.Gap
		// A stale pool keeps the verdict of its last valid observation, so its
		// colour moves only when a reading does (usage-states.md). The served
		// pace and gap still follow the clock, as a single account's do.
		verdict := pace
		if stale {
			verdict = PoolPace(used, observed, exhausted, k.name == "session", th)
		}
		w.Band, w.Pressure = string(verdict.Band), verdict.Pressure
		if pace.Used != nil {
			rem := 100 - *pace.Used
			w.RemainingPercent = &rem
		}
		w.present()
		p.Windows = append(p.Windows, w)
	}
	p.present()
	return p
}

// laterRFC3339 is true when a is after b. Unparseable values never win.
func laterRFC3339(a, b string) bool {
	ta, errA := time.Parse(time.RFC3339Nano, a)
	tb, errB := time.Parse(time.RFC3339Nano, b)
	return errA == nil && errB == nil && ta.After(tb)
}
