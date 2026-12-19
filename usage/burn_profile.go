// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"sort"
	"strings"
	"time"
)

const resetsKeyBucket = 10 * time.Minute

// subWindowMinPeriods is how many uncensored finished periods a per-model
// sub-window needs before it learns its own weekday shape. Seven shares from
// fewer weeks are dominated by a single heavy day (measured 2026-12-18 on
// Fable: dropping one of seven weeks moved today's expected-used by 13
// points), so until then it follows its account's shape.
const subWindowMinPeriods = 8

// midPeriodResetJump is the rise in remaining percent between two samples that
// marks a limit reset inside a period. Ordinary readings never rise this far.
const midPeriodResetJump = 50

// spentFloorRemaining is the remaining percent at or below which a period is
// treated as spent. Provider readings are whole percents, so a capped week can
// freeze at 1–2% rather than at exactly 0. Measured 2026-12-19 on the live
// store: Fable's week ending 2026-12-07 stayed at 2% remaining for 115 h while
// claude/weekly kept falling from 40% to 4%; a floor of 1% would miss that
// week, and a floor of 5% would also drop a grok week that still had 3% left.
const spentFloorRemaining = 2.0

type burnSample struct {
	at, reset               time.Time
	remaining               float64
	provider, window, model string
	canonical               bool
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

// censoredPeriod reports whether a period's spend cannot show the owner's
// natural weekday shape. It is true when the allowance ran out more than a day
// before the reset (the days after it are flat because nothing was left, not
// because nothing was wanted), or when remaining jumped back up mid-period
// (a limit reset, so the period holds two bursts, not one curve). Running out
// is remaining staying at or below spentFloorRemaining, not only hitting
// exactly zero: a one-sample dip that recovers is kept. pts is sorted by time.
func censoredPeriod(pts []burnSample) bool {
	reset := pts[0].reset
	var lastAboveFloor time.Time
	sawFloor := false
	for i, p := range pts {
		if i > 0 && p.remaining-pts[i-1].remaining >= midPeriodResetJump {
			return true
		}
		if p.remaining <= 0 && reset.Sub(p.at) > 24*time.Hour {
			return true
		}
		if p.remaining <= spentFloorRemaining {
			sawFloor = true
		} else {
			lastAboveFloor = p.at
		}
	}
	if !sawFloor {
		return false
	}
	if lastAboveFloor.IsZero() {
		return reset.Sub(pts[0].at) > 24*time.Hour
	}
	return reset.Sub(lastAboveFloor) > 24*time.Hour
}

func calculateBurnProfiles(samples []burnSample) map[string]BurnProfile {
	// reset.After(asOf) is the old wall-clock cutoff (reset.After(now)): a period
	// still inside its allowance is not a finished weekday curve. asOf is the
	// newest ingested sample, so the curve changes only when a sample arrives.
	var asOf time.Time
	for _, s := range samples {
		if s.at.After(asOf) {
			asOf = s.at
		}
	}
	type period struct {
		key       string
		canonical bool
		points    []burnSample
	}
	groups := map[string]*period{}
	for _, s := range samples {
		duration := burnWindowDuration(s.window)
		if duration == 0 || s.reset.After(asOf) || s.reset.Before(s.at) || s.at.Before(s.reset.Add(-duration-resetsKeyBucket)) {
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
	// Sorted period ids keep the float sums stable across restarts. Map
	// iteration order would change the last bits of a share.
	ids := make([]string, 0, len(groups))
	for id := range groups {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		g := groups[id]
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
		if censoredPeriod(pts) {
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
