// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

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

// Pressure computes ln(current/required) for one window.
func Pressure(used, elapsed float64, th PlanThresholds) float64 {
	th = th.withDefaults()
	remaining := 100 - used
	timeLeft := 100 - elapsed
	if timeLeft <= 0 {
		timeLeft = 0.0001
	}
	if remaining <= 0 {
		return math.Inf(1)
	}
	k := th.ShrinkPriorK
	lambda := k * (timeLeft / 100)
	current := (used + lambda) / (elapsed + lambda)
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
)

func remainingTimePercent(w StoredWindow, now time.Time) (float64, bool) {
	if w.ResetsAt == nil {
		return 0, false
	}
	lim := time.Duration(w.LimitWindow)
	if lim <= 0 {
		switch strings.ToLower(w.Name) {
		case "session":
			lim = defaultSessionWindow
		case "weekly", "weekly_model":
			lim = defaultWeeklyWindow
		case "monthly", "api":
			lim = defaultMonthlyWindow
		default:
			return 0, false
		}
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

// ClassifyWindow computes the band and finite pressure (when applicable) for w at now.
func ClassifyWindow(w StoredWindow, now time.Time, th PlanThresholds) (PlanBand, *float64) {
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
	p := Pressure(used, elapsed, th)
	band := BandOfPressure(p, th)
	if strings.EqualFold(w.Name, "session") && (band == PlanBandUnder || band == PlanBandLocked) {
		band = PlanBandOK
	}
	var pPtr *float64
	if !math.IsNaN(p) && !math.IsInf(p, 0) {
		pVal := p
		pPtr = &pVal
	}
	return band, pPtr
}
