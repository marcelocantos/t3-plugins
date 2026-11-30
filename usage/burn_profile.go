// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"database/sql"
	"math"
	"sort"
	"strings"
	"time"
)

const resetsKeyBucket = 10 * time.Minute

type burnSample struct {
	at, reset               time.Time
	remaining               float64
	provider, window, model string
	canonical               bool
}

// MineBurnProfiles reads completed day-scale windows from usage_history and
// legacy_history to learn a UTC weekday spend curve per (provider, window).
func MineBurnProfiles(db *sql.DB, now time.Time) map[string]BurnProfile {
	result := map[string]BurnProfile{}
	if db == nil {
		return result
	}
	var samples []burnSample

	rows, err := db.Query(`
		SELECT h.provider, h.observed_at,
		       json_extract(w.value, '$.name'),
		       COALESCE(json_extract(w.value, '$.model'), ''),
		       json_extract(w.value, '$.resets_at'),
		       json_extract(w.value, '$.remaining_percent'),
		       COALESCE(json_extract(w.value, '$.limit_window'), 0)
		FROM usage_history h
		JOIN json_each(h.reading_json, '$.windows') w
		WHERE json_extract(w.value, '$.remaining_percent') IS NOT NULL
		  AND json_extract(w.value, '$.resets_at') IS NOT NULL
	`)
	if err != nil {
		return result
	}
	for rows.Next() {
		var provider, atStr, name, model, resetStr string
		var rem, limitNanos float64
		if err := rows.Scan(&provider, &atStr, &name, &model, &resetStr, &rem, &limitNanos); err != nil {
			continue
		}
		if math.IsNaN(rem) {
			continue
		}
		t, err1 := parseRFC3339(atStr)
		r, err2 := parseRFC3339(resetStr)
		if err1 != nil || err2 != nil {
			continue
		}
		samples = append(samples, burnSample{
			at:        t,
			reset:     r,
			remaining: rem,
			provider:  provider,
			window:    canonicalWindowName(provider, name, model, limitNanos),
			model:     model,
			canonical: true,
		})
	}
	_ = rows.Close()

	legacyRows, err := db.Query(`
		SELECT provider, window, fetched_at, resets_key, remaining
		FROM legacy_history
		WHERE resets_key <> ''
	`)
	if err == nil {
		for legacyRows.Next() {
			var provider, win, atStr, resetStr string
			var rem float64
			if err := legacyRows.Scan(&provider, &win, &atStr, &resetStr, &rem); err != nil {
				continue
			}
			if math.IsNaN(rem) {
				continue
			}
			t, err1 := parseRFC3339(atStr)
			r, err2 := parseRFC3339(resetStr)
			if err1 != nil || err2 != nil {
				continue
			}
			samples = append(samples, burnSample{
				at:        t,
				reset:     r,
				remaining: rem,
				provider:  provider,
				window:    win,
			})
		}
		_ = legacyRows.Close()
	}

	return calculateBurnProfiles(samples, now)
}

func canonicalWindowName(provider, name, model string, limitNanos float64) string {
	isCursor := strings.EqualFold(provider, "cursor")
	if isCursor && strings.EqualFold(model, "api") {
		return "api"
	}
	limitSec := limitNanos / 1e9
	if name == "weekly" && (isCursor || (limitSec >= 25*86400 && limitSec <= 35*86400)) && !(limitSec >= 6*86400 && limitSec <= 8*86400) {
		return "monthly"
	}
	return name
}

func burnKey(provider, window string) string {
	return provider + "/" + window
}

func burnWindowDuration(name string) time.Duration {
	switch name {
	case "weekly", "weekly_model":
		return 7 * 24 * time.Hour
	case "monthly", "api":
		return 30 * 24 * time.Hour
	default:
		return 0
	}
}

func calculateBurnProfiles(samples []burnSample, now time.Time) map[string]BurnProfile {
	type period struct {
		key       string
		canonical bool
		points    []burnSample
	}
	groups := map[string]*period{}
	for _, s := range samples {
		duration := burnWindowDuration(s.window)
		if duration == 0 || s.reset.After(now) || s.reset.Before(s.at) || s.at.Before(s.reset.Add(-duration-resetsKeyBucket)) {
			continue
		}
		id := burnKey(s.provider, s.window) + "/" + s.model + "/" + s.reset.Round(resetsKeyBucket).UTC().Format(time.RFC3339)
		g := groups[id]
		if g == nil {
			g = &period{key: burnKey(s.provider, s.window)}
			groups[id] = g
		}
		if s.canonical && !g.canonical {
			g.canonical = true
			g.points = nil
		}
		if g.canonical && !s.canonical {
			continue
		}
		g.points = append(g.points, s)
	}

	totals := map[string][7]float64{}
	counts := map[string]int{}
	for _, g := range groups {
		pts := g.points
		if len(pts) < 2 {
			continue
		}
		sort.Slice(pts, func(i, j int) bool { return pts[i].at.Before(pts[j].at) })
		duration := burnWindowDuration(pts[0].window)
		start := pts[0].reset.Add(-duration)
		if pts[0].at.Sub(start) > 24*time.Hour || pts[0].reset.Sub(pts[len(pts)-1].at) > 24*time.Hour {
			continue
		}
		var daily [7]float64
		for i := 1; i < len(pts); i++ {
			prev, cur := pts[i-1], pts[i]
			if !cur.at.After(prev.at) {
				continue
			}
			delta := prev.remaining - cur.remaining
			if delta <= 0 || delta > 100 {
				continue
			}
			from := prev.at
			for from.Before(cur.at) {
				midnight := from.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
				to := cur.at
				if midnight.Before(to) {
					to = midnight
				}
				daily[int(from.UTC().Weekday())] += delta * to.Sub(from).Seconds() / cur.at.Sub(prev.at).Seconds()
				from = to
			}
		}
		sum := 0.0
		for _, v := range daily {
			sum += v
		}
		if sum < 5 {
			continue
		}
		normalized := totals[g.key]
		for i, v := range daily {
			normalized[i] += v / sum
		}
		totals[g.key] = normalized
		counts[g.key]++
	}

	out := map[string]BurnProfile{}
	for key, count := range counts {
		p := BurnProfile{Windows: count, Fallback: count < 3}
		if !p.Fallback {
			for i, v := range totals[key] {
				p.Shares[i] = v / float64(count)
			}
		}
		out[key] = p
	}
	return out
}
