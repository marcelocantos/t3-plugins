// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

// Captured from agy 1.5.9 on 2026-12-05.
const agyUsageSample = "Gemini Models\tWeekly Limit Remaining\t18%\t2026-12-08T10:51:22Z\n" +
	"Gemini Models\tFive Hour Limit Remaining\t100%\t2026-12-05T17:54:32Z\n" +
	"Claude and GPT models\tWeekly Limit Remaining\t35%\t2026-12-08T11:49:12Z\n" +
	"Claude and GPT models\tFive Hour Limit Remaining\t100%\t1970-01-01T00:00:00Z\n"

func TestParseAgyUsageMapsOntoT3Windows(t *testing.T) {
	windows, err := ParseAgyUsage(agyUsageSample)
	if err != nil {
		t.Fatal(err)
	}
	got := mapT3Windows("antigravity", windows)
	want := []struct {
		name, model string
		remaining   float64
		hasReset    bool
	}{
		{"session", "Gem 5h", 100, false},
		{"weekly", "Gem Wk", 18, true},
		{"session", "3P 5h", 100, false},
		{"weekly_model", "3P Wk", 35, true},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d windows, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Name != w.name || g.Model != w.model || *g.RemainingPercent != w.remaining || (g.ResetsAt != nil) != w.hasReset {
			t.Errorf("window %d = %s/%s remaining=%v reset=%v; want %+v", i, g.Name, g.Model, *g.RemainingPercent, g.ResetsAt, w)
		}
	}
	if got[1].LimitWindow != int64(7*24*60*60*1e9) {
		t.Errorf("weekly limit_window = %d", got[1].LimitWindow)
	}
}

func TestParseAgyUsageRejectsNoRows(t *testing.T) {
	if _, err := ParseAgyUsage("Error: not signed in\n"); err == nil {
		t.Fatal("expected an error for output without usage rows")
	}
}

func TestCacheHasUsageLimits(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"status":"ready"}`:             false,
		`{"usageLimits":null}`:           false,
		`{"usageLimits":{"windows":[]}}`: true,
		`not json`:                       false,
	} {
		if got := cacheHasUsageLimits([]byte(raw)); got != want {
			t.Errorf("cacheHasUsageLimits(%s) = %v, want %v", raw, got, want)
		}
	}
}
