// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

// This file is the meter's only pace arithmetic. "On pace" is the expected-used
// curve: the window's learned weekday burn profile integrated over the period,
// or straight-line elapsed time when the profile is not usable. Pressure, the
// band, pace_percent, gap_percent and pace_line all come from here, and every
// consumer (the panel UI, pressgang, the Android widget) reads the served
// values. pace_source_test.go fails if pace maths appears in any other file.

import (
	"math"
	"strings"
	"time"
)

// PlanThresholds are the Spend Pressure Map vertices (matching Claudia).
type PlanThresholds struct {
	ShrinkPriorK  float64
	PanicAmberLn  float64
	PanicRedLn    float64
	WasteUnderLn  float64
	WasteLockedLn float64
}

// DefaultPlanThresholds returns the owner-tuned Spend Pressure Map vertices.
func DefaultPlanThresholds() PlanThresholds {
	return PlanThresholds{
		ShrinkPriorK:  100,
		PanicAmberLn:  0.49,
		PanicRedLn:    1.00,
		WasteUnderLn:  -0.60,
		WasteLockedLn: -1.50,
	}
}

func (th PlanThresholds) withDefaults() PlanThresholds {
	d := DefaultPlanThresholds()
	if th.ShrinkPriorK == 0 {
		th.ShrinkPriorK = d.ShrinkPriorK
	}
	if th.PanicAmberLn == 0 {
		th.PanicAmberLn = d.PanicAmberLn
	}
	if th.PanicRedLn == 0 {
		th.PanicRedLn = d.PanicRedLn
	}
	if th.WasteUnderLn == 0 {
		th.WasteUnderLn = d.WasteUnderLn
	}
	if th.WasteLockedLn == 0 {
		th.WasteLockedLn = d.WasteLockedLn
	}
	return th
}

// Pressure computes ln(current/required) for one window. expected is the
// percent of the allowance the window should have used by now (pace_percent):
// the burn-profile curve, or elapsed time when there is no usable profile.
func Pressure(used, expected float64, th PlanThresholds) float64 {
	th = th.withDefaults()
	remaining := 100 - used
	timeLeft := 100 - expected
	if timeLeft <= 0 {
		timeLeft = 0.0001
	}
	if remaining <= 0 {
		return math.Inf(1)
	}
	k := th.ShrinkPriorK
	lambda := k * (timeLeft / 100)
	current := (used + lambda) / (expected + lambda)
	required := remaining / timeLeft
	return math.Log(current / required)
}

// BandOfPressure maps pressure onto owner-visible bands.
func BandOfPressure(p float64, th PlanThresholds) PlanBand {
	th = th.withDefaults()
	switch {
	case p >= th.PanicRedLn:
		return PlanBandHot
	case p >= th.PanicAmberLn:
		return PlanBandAhead
	case p <= th.WasteLockedLn:
		return PlanBandLocked
	case p <= th.WasteUnderLn:
		return PlanBandUnder
	default:
		return PlanBandOK
	}
}

const (
	defaultSessionWindow = 5 * time.Hour
	defaultWeeklyWindow  = 7 * 24 * time.Hour
	defaultMonthlyWindow = 30 * 24 * time.Hour

	paceDay = 24 * time.Hour
	// maxPaceLineDays bounds the day-boundary points in a served pace line. A
	// window longer than this (a malformed windowDurationMins) is served with
	// its two end points only.
	maxPaceLineDays = 400

	// PaceBasisProfile and PaceBasisElapsed say which curve pace_percent follows.
	PaceBasisProfile = "profile"
	PaceBasisElapsed = "elapsed"
)

// windowLimit is the window's period length: the published limit, else the
// default for its kind. Unknown kinds without a published limit have no pace.
func windowLimit(w StoredWindow) (time.Duration, bool) {
	lim := time.Duration(w.LimitWindow)
	if lim > 0 {
		return lim, true
	}
	switch strings.ToLower(w.Name) {
	case "session":
		return defaultSessionWindow, true
	case "weekly", "weekly_model":
		return defaultWeeklyWindow, true
	case "monthly", "api":
		return defaultMonthlyWindow, true
	}
	return 0, false
}

func remainingTimePercent(w StoredWindow, now time.Time) (float64, bool) {
	if w.ResetsAt == nil {
		return 0, false
	}
	lim, ok := windowLimit(w)
	if !ok {
		return 0, false
	}
	pct := 100 * w.ResetsAt.Sub(now).Seconds() / lim.Seconds()
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct, true
}

// usableProfile is the rule the panel UI applied before the meter served pace:
// a learned (non-fallback) profile from at least three finished periods with
// seven finite, non-negative weekday shares. A positive denominator over the
// period is checked where the profile is integrated.
func usableProfile(p *BurnProfile) bool {
	if p == nil || p.Fallback || p.Windows < 3 {
		return false
	}
	for _, v := range p.Shares {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return false
		}
	}
	return true
}

// profileWeight integrates the weekday shares over [from, to): each UTC day
// piece contributes its weekday's share times the fraction of the day it
// covers. Day boundaries are UTC midnights, matching how burn_profile.go
// attributes spend to weekdays.
func profileWeight(shares *[7]float64, from, to time.Time) float64 {
	total := 0.0
	for cursor := from.UTC(); cursor.Before(to); {
		next := cursor.Truncate(paceDay).Add(paceDay)
		if to.Before(next) {
			next = to
		}
		total += shares[int(cursor.Weekday())] * next.Sub(cursor).Seconds() / paceDay.Seconds()
		cursor = next
	}
	return total
}

// expectedUsedPercent is the percent of the allowance w should have used at
// t: the profile integral over [period start, t] divided by the integral over
// the whole period, times 100, when the profile is usable; otherwise elapsed
// time (100 minus the remaining-time percent, exactly as the band used before
// profiles). ok is false when the window has no reset or no known length.
func expectedUsedPercent(w StoredWindow, t time.Time, profile *BurnProfile) (expected float64, basis string, ok bool) {
	rtp, ok := remainingTimePercent(w, t)
	if !ok {
		return 0, "", false
	}
	elapsed := 100 - rtp
	if !usableProfile(profile) {
		return elapsed, PaceBasisElapsed, true
	}
	lim, _ := windowLimit(w)
	end := w.ResetsAt.UTC()
	start := end.Add(-lim)
	denom := profileWeight(&profile.Shares, start, end)
	if !(denom > 0) || math.IsInf(denom, 0) {
		return elapsed, PaceBasisElapsed, true
	}
	if t.Before(start) {
		t = start
	}
	if t.After(end) {
		t = end
	}
	return 100 * profileWeight(&profile.Shares, start, t) / denom, PaceBasisProfile, true
}

// WindowPace is the meter's pace verdict for one window at one instant.
type WindowPace struct {
	Band     PlanBand
	Pressure *float64 // finite pressure, nil when not applicable
	Expected *float64 // pace_percent: expected used percent at the instant
	Basis    string   // PaceBasisProfile or PaceBasisElapsed; empty without pace
}

// Gap is expected minus used (positive = behind pace), or nil when either is unknown.
func (p WindowPace) Gap(w StoredWindow) *float64 {
	used, ok := windowUsed(w)
	if !ok || p.Expected == nil {
		return nil
	}
	g := *p.Expected - used
	return &g
}

func windowUsed(w StoredWindow) (float64, bool) {
	switch {
	case w.UsedPercent != nil:
		return *w.UsedPercent, true
	case w.RemainingPercent != nil:
		return 100 - *w.RemainingPercent, true
	}
	return 0, false
}

// ClassifyWindow computes the band, finite pressure (when applicable) and
// expected used percent for w at now. profile is the window's learned burn
// profile; nil or unusable means straight-line elapsed time. Session windows
// never show under or locked.
func ClassifyWindow(w StoredWindow, now time.Time, th PlanThresholds, profile *BurnProfile) WindowPace {
	th = th.withDefaults()
	var out WindowPace
	expected, basis, hasPace := expectedUsedPercent(w, now, profile)
	if hasPace {
		out.Expected = &expected
		out.Basis = basis
	}
	if w.RemainingPercent != nil && *w.RemainingPercent <= 0 {
		out.Band = PlanBandExhausted
		return out
	}
	used, ok := windowUsed(w)
	if !ok || !hasPace {
		out.Band = PlanBandOK
		return out
	}
	p := Pressure(used, expected, th)
	out.Band = BandOfPressure(p, th)
	if strings.EqualFold(w.Name, "session") && (out.Band == PlanBandUnder || out.Band == PlanBandLocked) {
		out.Band = PlanBandOK
	}
	if !math.IsNaN(p) && !math.IsInf(p, 0) {
		pVal := p
		out.Pressure = &pVal
	}
	return out
}

// PaceLinePoints is the expected-used curve for w's whole period: the period
// start (0%), every UTC day boundary inside the period, and the period end
// (100%). It is nil when the window has no reset or no known length.
func PaceLinePoints(w StoredWindow, profile *BurnProfile) []PacePoint {
	if w.ResetsAt == nil {
		return nil
	}
	lim, ok := windowLimit(w)
	if !ok {
		return nil
	}
	end := w.ResetsAt.UTC()
	start := end.Add(-lim)
	point := func(t time.Time) PacePoint {
		v, _, _ := expectedUsedPercent(w, t, profile)
		return PacePoint{At: t.Format(time.RFC3339Nano), UsedPercent: v}
	}
	out := []PacePoint{point(start)}
	if lim <= maxPaceLineDays*paceDay {
		for b := start.Truncate(paceDay).Add(paceDay); b.Before(end); b = b.Add(paceDay) {
			out = append(out, point(b))
		}
	}
	return append(out, point(end))
}

// PooledPace is one window pooled across accounts of the same driver: the
// owner's two Claude subscriptions read as one allowance. The accounts are
// taken to be the same size (both are the same plan), so the pool's used and
// expected percents are the means of the members' served values, and the band
// and pressure follow from those exactly as for one window. The pool is
// exhausted only when every member is.
type PooledPace struct {
	Used     *float64
	Expected *float64
	Gap      *float64 // Expected - Used; positive is behind pace
	Band     PlanBand
	Pressure *float64
}

// PoolPace pools served member windows. used and expected hold each member's
// served used_percent and pace_percent (nil when unknown); exhausted says
// whether each member's state is exhausted. session clamps under/locked to ok
// as for a single session window.
func PoolPace(used, expected []*float64, exhausted []bool, session bool, th PlanThresholds) PooledPace {
	var out PooledPace
	mean := func(xs []*float64) *float64 {
		if len(xs) == 0 {
			return nil
		}
		sum := 0.0
		for _, x := range xs {
			if x == nil {
				return nil
			}
			sum += *x
		}
		m := sum / float64(len(xs))
		return &m
	}
	out.Used, out.Expected = mean(used), mean(expected)
	if out.Used != nil && out.Expected != nil {
		g := *out.Expected - *out.Used
		out.Gap = &g
	}
	all := len(exhausted) > 0
	for _, e := range exhausted {
		all = all && e
	}
	if all {
		out.Band = PlanBandExhausted
		return out
	}
	if out.Used == nil || out.Expected == nil {
		out.Band = PlanBandOK
		return out
	}
	p := Pressure(*out.Used, *out.Expected, th)
	out.Band = BandOfPressure(p, th)
	if session && (out.Band == PlanBandUnder || out.Band == PlanBandLocked) {
		out.Band = PlanBandOK
	}
	if !math.IsNaN(p) && !math.IsInf(p, 0) {
		out.Pressure = &p
	}
	return out
}
