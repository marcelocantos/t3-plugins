// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
)

// trackedCacheSource maps a T3 Code cache filename (under ~/.t3/caches) to our
// canonical provider name.
type trackedCacheSource struct {
	File     string
	Provider string
}

var defaultCacheSources = []trackedCacheSource{
	{File: "claudeAgent.json", Provider: "claude"},
	{File: "codex.json", Provider: "codex"},
	{File: "grok.json", Provider: "grok"},
	{File: "cursor.json", Provider: "cursor"},
	{File: "antigravity.json", Provider: "antigravity"},
}

type t3CacheFile struct {
	Status    string `json:"status"`
	Installed *bool  `json:"installed"`
	CheckedAt string `json:"checkedAt"`
	Message   string `json:"message"`
	Auth      *struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	} `json:"auth"`
	UsageLimits *t3UsageLimits `json:"usageLimits"`
}

type t3UsageLimits struct {
	CheckedAt   string            `json:"checkedAt"`
	Unavailable *t3Unavailable    `json:"unavailable"`
	Windows     []t3UsageWindow   `json:"windows"`
}

type t3Unavailable struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type t3UsageWindow struct {
	ID                 string   `json:"id"`
	Kind               string   `json:"kind"`
	Label              string   `json:"label"`
	UsedPercent        *float64 `json:"usedPercent"`
	ResetsAt           *string  `json:"resetsAt"`
	WindowDurationMins *float64 `json:"windowDurationMins"`
}

// ParseT3Cache decodes one ~/.t3/caches/<provider>.json payload into a
// normalized StoredReading with Spend Pressure Map bands classified at the
// reading's own checkedAt timestamp.
func ParseT3Cache(provider string, raw []byte, fallbackNow time.Time) (StoredReading, error) {
	var doc t3CacheFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return StoredReading{}, fmt.Errorf("parse %s cache: %w", provider, err)
	}
	if fallbackNow.IsZero() {
		fallbackNow = time.Now().UTC()
	}

	attemptedAt := parseTimeOr(doc.CheckedAt, fallbackNow)
	reading := StoredReading{
		Provider:    provider,
		Status:      "unavailable",
		AttemptedAt: attemptedAt,
		ObservedAt:  attemptedAt,
	}

	if doc.Status == "disabled" {
		reading.Reason = "provider disabled in T3 Code"
		return reading, nil
	}
	if doc.Installed != nil && !*doc.Installed {
		reading.Reason = firstNonEmpty(doc.Message, "provider not installed")
		return reading, nil
	}
	if doc.Auth != nil && doc.Auth.Status != "" && doc.Auth.Status != "authenticated" {
		reading.Reason = firstNonEmpty(doc.Auth.Message, doc.Message, "not authenticated ("+doc.Auth.Status+")")
		return reading, nil
	}
	if doc.UsageLimits == nil {
		reading.Reason = firstNonEmpty(doc.Message, "no usage limits reported")
		return reading, nil
	}

	observedAt := parseTimeOr(doc.UsageLimits.CheckedAt, attemptedAt)
	reading.ObservedAt = observedAt
	if doc.UsageLimits.Unavailable != nil {
		reading.Reason = firstNonEmpty(
			doc.UsageLimits.Unavailable.Message,
			doc.UsageLimits.Unavailable.Reason,
			"usage limits unavailable",
		)
		return reading, nil
	}

	windows := mapT3Windows(provider, doc.UsageLimits.Windows, observedAt)
	if len(windows) == 0 {
		reading.Reason = "no usage windows published"
		return reading, nil
	}
	reading.Status = "available"
	reading.Reason = ""
	reading.Windows = windows
	return reading, nil
}

func mapT3Windows(provider string, in []t3UsageWindow, at time.Time) []StoredWindow {
	th := DefaultPlanThresholds()
	var out []StoredWindow
	switch provider {
	case "claude":
		for _, w := range in {
			if w.ID == "monthly_spend" {
				continue
			}
			name, model := mapClaudeWindow(w)
			if sw, ok := buildStoredWindow(name, model, w, at, th); ok {
				out = append(out, sw)
			}
		}
	case "cursor":
		// Match Claudia's two Cursor bars (blended monthly total + named-model API),
		// preserving continuity with existing monthly/api history and burn profiles.
		var totalWin, apiWin *t3UsageWindow
		for i := range in {
			switch in[i].ID {
			case "totalPercentUsed":
				totalWin = &in[i]
			case "apiPercentUsed":
				apiWin = &in[i]
			}
		}
		if totalWin != nil {
			if sw, ok := buildStoredWindow("monthly", "", *totalWin, at, th); ok {
				out = append(out, sw)
			}
		}
		if apiWin != nil {
			if sw, ok := buildStoredWindow("api", "API", *apiWin, at, th); ok {
				out = append(out, sw)
			}
		}
	case "antigravity":
		// Preserve a stable, readable order across Antigravity's pools:
		// Gemini (5h, weekly, Argon/Carbon), then Claude & GPT shared (5h, weekly), then any others.
		type ranked struct {
			rank int
			win  StoredWindow
		}
		var items []ranked
		for i, w := range in {
			name, model, rank := mapAntigravityWindow(w, i)
			if sw, ok := buildStoredWindow(name, model, w, at, th); ok {
				items = append(items, ranked{rank: rank, win: sw})
			}
		}
		// Simple insertion sort preserves original order on ties.
		for i := 1; i < len(items); i++ {
			cur := items[i]
			j := i - 1
			for j >= 0 && items[j].rank > cur.rank {
				items[j+1] = items[j]
				j--
			}
			items[j+1] = cur
		}
		for _, item := range items {
			out = append(out, item.win)
		}
	default:
		// codex, grok, and any future provider
		for _, w := range in {
			if w.ID == "individual" {
				continue
			}
			name := normalizeKind(w.Kind, w.WindowDurationMins)
			if sw, ok := buildStoredWindow(name, "", w, at, th); ok {
				out = append(out, sw)
			}
		}
	}
	return out
}

func mapClaudeWindow(w t3UsageWindow) (name, model string) {
	switch {
	case w.ID == "five_hour":
		return "session", ""
	case w.ID == "seven_day":
		return "weekly", ""
	case strings.HasPrefix(w.ID, "seven_day_"):
		m := strings.TrimSpace(strings.TrimPrefix(w.Label, "Weekly ·"))
		if m == "" || m == w.Label {
			m = strings.TrimPrefix(w.ID, "seven_day_")
			if len(m) > 0 {
				m = strings.ToUpper(m[:1]) + m[1:]
			}
		}
		return "weekly_model", m
	default:
		return normalizeKind(w.Kind, w.WindowDurationMins), ""
	}
}

func mapAntigravityWindow(w t3UsageWindow, idx int) (name, model string, rank int) {
	kind := normalizeKind(w.Kind, w.WindowDurationMins)
	switch w.ID {
	case "gemini-5h":
		return "session", "Gem 5h", 10
	case "gemini-weekly":
		return "weekly", "Gem Wk", 20
	case "gemini-argon-wtu-weekly":
		return "weekly_model", "Argon", 30
	case "3p-5h":
		return "session", "3P 5h", 40
	case "3p-weekly":
		return "weekly_model", "3P Wk", 50
	}
	if strings.HasPrefix(w.ID, "gemini-argon-") {
		if kind == "session" {
			return "session", "Argon 5h", 25
		}
		return "weekly_model", "Argon", 30
	}
	if strings.HasPrefix(w.ID, "gemini-carbon-") {
		if kind == "session" {
			return "session", "Carbon 5h", 32
		}
		return "weekly_model", "Carbon", 35
	}
	label := strings.TrimSpace(w.Label)
	if label == "" {
		label = w.ID
	}
	if kind == "weekly" {
		return "weekly_model", shortAntigravityLabel(label), 60 + idx
	}
	return kind, shortAntigravityLabel(label), 60 + idx
}

func shortAntigravityLabel(label string) string {
	s := strings.ReplaceAll(label, "Claude & GPT (shared)", "3P")
	s = strings.ReplaceAll(s, " · 5-hour", " 5h")
	s = strings.ReplaceAll(s, " · Weekly", " Wk")
	s = strings.ReplaceAll(s, "Gemini 4 ", "")
	return strings.TrimSpace(s)
}

func normalizeKind(kind string, durationMins *float64) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "session":
		return "session"
	case "weekly":
		return "weekly"
	case "monthly":
		return "monthly"
	}
	if durationMins != nil && *durationMins > 0 {
		switch {
		case *durationMins >= 25*24*60:
			return "monthly"
		case *durationMins >= 6*24*60:
			return "weekly"
		default:
			return "session"
		}
	}
	return "other"
}

func buildStoredWindow(name, model string, w t3UsageWindow, at time.Time, th PlanThresholds) (StoredWindow, bool) {
	if w.UsedPercent == nil || math.IsNaN(*w.UsedPercent) || math.IsInf(*w.UsedPercent, 0) {
		return StoredWindow{}, false
	}
	used := clampPercent(*w.UsedPercent)
	rem := clampPercent(100 - used)
	sw := StoredWindow{
		Name:             name,
		Model:            model,
		UsedPercent:      &used,
		RemainingPercent: &rem,
	}
	if w.ResetsAt != nil && strings.TrimSpace(*w.ResetsAt) != "" {
		if t, err := parseRFC3339(*w.ResetsAt); err == nil {
			sw.ResetsAt = &t
		}
	}
	if w.WindowDurationMins != nil && *w.WindowDurationMins > 0 && !math.IsNaN(*w.WindowDurationMins) {
		sw.LimitWindow = int64(time.Duration(*w.WindowDurationMins*60) * time.Second)
	}
	band, pressure := ClassifyWindow(sw, at, th)
	sw.Band = band
	sw.Pressure = pressure
	return sw, true
}

func clampPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

func parseRFC3339(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(s)); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func parseTimeOr(s string, fallback time.Time) time.Time {
	if strings.TrimSpace(s) == "" {
		return fallback.UTC()
	}
	if t, err := parseRFC3339(s); err == nil {
		return t
	}
	return fallback.UTC()
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
