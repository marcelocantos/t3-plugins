// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// T3 Code 0.9 stopped reading Antigravity limits (upstream #43026: its probe
// called Google's internal quota APIs directly). Until Antigravity reports
// limits over ACP, the readings come from Google's own CLI instead:
// `agy -p /usage` prints one tab-separated row per pool and window, e.g.
//
//	Gemini Models	Weekly Limit Remaining	18%	2026-12-08T10:51:22Z
//
// The rows map onto the window ids T3 used to publish, so stored history and
// burn profiles carry on unbroken.

const (
	agyUsageProvider  = "antigravity"
	agyUsageTimeout   = 90 * time.Second
	agyUsageAttempts  = 2
	agyFiveHourMins   = 5 * 60
	agyWeekMins       = 7 * 24 * 60
	agyGeminiPool     = "Gemini Models"
	agyThirdPartyPool = "Claude and GPT models"
)

// ParseAgyUsage turns `agy -p /usage` output into T3-shaped windows.
func ParseAgyUsage(out string) ([]t3UsageWindow, error) {
	var windows []t3UsageWindow
	scanner := bufio.NewScanner(strings.NewReader(out))
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), "\t")
		if len(fields) != 4 {
			continue
		}
		pool, label := strings.TrimSpace(fields[0]), strings.TrimSpace(fields[1])
		remaining, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(fields[2]), "%"), 64)
		if err != nil {
			continue
		}

		var prefix string
		switch pool {
		case agyGeminiPool:
			prefix = "gemini"
		case agyThirdPartyPool:
			prefix = "3p"
		default:
			continue
		}
		var suffix string
		var mins float64
		switch {
		case strings.HasPrefix(label, "Five Hour"):
			suffix, mins = "5h", agyFiveHourMins
		case strings.HasPrefix(label, "Weekly"):
			suffix, mins = "weekly", agyWeekMins
		default:
			continue
		}

		used := 100 - remaining
		w := t3UsageWindow{
			ID:                 prefix + "-" + suffix,
			Label:              pool + " · " + label,
			UsedPercent:        &used,
			WindowDurationMins: &mins,
		}
		// An untouched window reports a rolling (or zero-epoch) reset that means
		// nothing; T3 hid those too.
		if reset, err := parseRFC3339(fields[3]); err == nil && reset.Year() > 1970 && remaining < 100 {
			s := reset.Format(time.RFC3339)
			w.ResetsAt = &s
		}
		windows = append(windows, w)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(windows) == 0 {
		return nil, fmt.Errorf("agy /usage printed no usage rows")
	}
	return windows, nil
}

// cacheHasUsageLimits reports whether a T3 provider cache carries a
// usageLimits object (null or absent means T3 does not read that provider's limits).
func cacheHasUsageLimits(raw []byte) bool {
	var doc struct {
		UsageLimits json.RawMessage `json:"usageLimits"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	return len(doc.UsageLimits) > 0 && string(doc.UsageLimits) != "null"
}

// AgyUsagePoller records Antigravity readings from the agy CLI while T3's own
// Antigravity cache carries no limits.
type AgyUsagePoller struct {
	Binary    string
	CachesDir string
	Store     *Store
	Interval  time.Duration
}

// t3HasAntigravityLimits reports whether T3 supplies Antigravity limits itself,
// in which case the cache poller records them and agy stays idle.
func (p *AgyUsagePoller) t3HasAntigravityLimits() bool {
	raw, err := os.ReadFile(filepath.Join(p.CachesDir, "antigravity.json"))
	return err == nil && cacheHasUsageLimits(raw)
}

// agyEnv returns the environment for agy with a do-nothing `open` first on
// PATH. When agy's token refresh overruns its own 10 s limit, print mode falls
// back to interactive sign-in and opens a browser page, although nobody can
// answer it from a background service. The stub swallows that page. The
// refreshed token is saved all the same, so the next attempt succeeds.
func agyEnv() ([]string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(cache, "t3-usage", "no-browser")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// The stub records the time only: the URL it is passed carries OAuth state.
	stub := "#!/bin/sh\necho \"$(date '+%Y-%m-%d %H:%M:%S') browser sign-in suppressed\" >> \"$(dirname \"$0\")/suppressed.log\"\n"
	if err := os.WriteFile(filepath.Join(dir, "open"), []byte(stub), 0o700); err != nil {
		return nil, err
	}
	return append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH")), nil
}

// PollOnce runs `agy -p /usage` and records the reading. A failed run is tried
// once more: the usual failure is a slow token refresh, which the first run
// has completed by the time it gives up.
func (p *AgyUsagePoller) PollOnce(ctx context.Context) {
	if p.t3HasAntigravityLimits() {
		return
	}
	env, err := agyEnv()
	if err != nil {
		slog.Warn("agy /usage skipped: cannot set up the browser stub", "err", err)
		return
	}
	var out []byte
	for attempt := 1; attempt <= agyUsageAttempts; attempt++ {
		runCtx, cancel := context.WithTimeout(ctx, agyUsageTimeout)
		cmd := exec.CommandContext(runCtx, p.Binary, "-p", "/usage", "--print-timeout", "60s")
		// A neutral working directory: agy treats its cwd as the workspace.
		cmd.Dir = os.TempDir()
		cmd.Env = env
		out, err = cmd.Output()
		cancel()
		if err == nil {
			break
		}
		slog.Warn("agy /usage failed", "binary", p.Binary, "attempt", attempt, "err", err)
	}
	attemptedAt := time.Now().UTC()
	if err != nil {
		return
	}
	windows, err := ParseAgyUsage(string(out))
	if err != nil {
		slog.Warn("agy /usage unreadable", "err", err, "output", strings.TrimSpace(string(out)))
		return
	}
	reading := StoredReading{
		Provider:    agyUsageProvider,
		Status:      "available",
		Windows:     mapT3Windows(agyUsageProvider, windows),
		ObservedAt:  attemptedAt,
		AttemptedAt: attemptedAt,
	}
	changed, err := p.Store.RecordReading(reading)
	if err != nil {
		slog.Warn("record agy reading failed", "err", err)
		return
	}
	if changed {
		slog.Info("ingested usage reading", "provider", agyUsageProvider, "source", "agy", "windows", len(reading.Windows))
	}
}

// Run polls immediately and then on every Interval tick until ctx is cancelled.
func (p *AgyUsagePoller) Run(ctx context.Context) {
	p.PollOnce(ctx)
	ticker := time.NewTicker(p.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.PollOnce(ctx)
		}
	}
}

// findAgy returns the agy binary: the --agy flag, then PATH, then ~/.local/bin
// (launchd gives the service a minimal PATH).
func findAgy(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if path, err := exec.LookPath("agy"); err == nil {
		return path
	}
	home, _ := os.UserHomeDir()
	path := filepath.Join(home, ".local", "bin", "agy")
	if _, err := os.Stat(path); err == nil {
		return path
	}
	return ""
}
