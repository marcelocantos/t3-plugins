// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

// This file decides how a window and a provider are presented, once, for every
// surface: a window's state, its labels, and a provider's label and company.
// Surfaces draw these served values and keep no tables or thresholds of their
// own. How each state is drawn is specified in docs/usage-states.md.

import (
	"strings"
	"unicode"
)

// Window states. A window with any reading, 0% included, is normal: surfaces
// draw it at a minimum fill so it cannot be mistaken for no data.
const (
	StateExhausted = "exhausted" // nothing left in the window
	StateNormal    = "normal"    // a reading with something left
	StateMissing   = "missing"   // no usable reading
)

// windowState is the state of a window from its readings. Used and remaining
// are the meter's own percentages; either may be unknown.
func windowState(used, remaining *float64, band PlanBand) string {
	switch {
	case remaining != nil && *remaining <= 0, band == PlanBandExhausted:
		return StateExhausted
	case used == nil && remaining == nil:
		return StateMissing
	}
	return StateNormal
}

// windowLabels are a window's full label, its one-character label for narrow
// surfaces, and the family it shares with a neighbouring window ("Gem" for
// "Gem 5h" and "Gem Wk"; empty for a plain window).
func windowLabels(name, model string) (label, short, family string) {
	model = strings.TrimSpace(model)
	name = strings.ToLower(strings.TrimSpace(name))
	if fields := strings.Fields(model); len(fields) == 2 && (fields[1] == "5h" || fields[1] == "Wk") {
		short = "W"
		if fields[1] == "5h" {
			short = "5"
		}
		return model, short, fields[0]
	}
	if model != "" {
		return model, strings.ToUpper(string([]rune(model)[:1])), ""
	}
	switch name {
	case "session":
		return "Session", "S", ""
	case "weekly":
		return "Week", "W", ""
	case "monthly":
		return "Month", "M", ""
	case "":
		return "Usage", "?", ""
	}
	r := []rune(name)
	return string(unicode.ToUpper(r[0])) + string(r[1:]), strings.ToUpper(string(r[:1])), ""
}

// present fills the window's served presentation from its readings and band.
func (w *PlanWindow) present() {
	w.Label, w.ShortLabel, w.Group = windowLabels(w.Name, w.Model)
	w.State = windowState(w.UsedPercent, w.RemainingPercent, PlanBand(w.Band))
}

var knownProviderLabels = map[string]string{
	"claude": "Claude", "codex": "Codex", "grok": "Grok", "cursor": "Cursor", "antigravity": "Antigravity",
}

// companyOfKey maps a T3 driver or a provider id to the vendor whose mark is drawn.
var companyOfKey = map[string]string{
	"claudeagent": "anthropic", "claude": "anthropic", "anthropic": "anthropic", "bedrock": "anthropic",
	"grok": "xai", "xai": "xai",
	"codex": "openai", "openai": "openai",
	"cursor": "cursor", "antigravity": "antigravity",
}

// present fills the provider's label (as T3 names it, else the known name, else
// the id) and the company of its mark (from the driver, else the provider id).
func (b *PlanBackend) present() {
	b.Label = strings.TrimSpace(b.DisplayName)
	if b.Label == "" {
		b.Label = knownProviderLabels[strings.ToLower(b.Provider)]
	}
	if b.Label == "" {
		b.Label = b.Provider
	}
	b.Company = companyOfKey[strings.ToLower(b.Driver)]
	if b.Company == "" {
		b.Company = companyOfKey[strings.ToLower(b.Provider)]
	}
}
