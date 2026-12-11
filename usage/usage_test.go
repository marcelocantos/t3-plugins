// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func TestBandClassification(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	th := DefaultPlanThresholds()

	t.Run("exhausted", func(t *testing.T) {
		used, rem := 100.0, 0.0
		reset := now.Add(24 * time.Hour)
		pace := ClassifyWindow(StoredWindow{
			Name: "weekly", UsedPercent: &used, RemainingPercent: &rem,
			ResetsAt: &reset, LimitWindow: int64(7 * 24 * time.Hour),
		}, now, th, nil)
		band, p := pace.Band, pace.Pressure
		if band != PlanBandExhausted || p != nil {
			t.Fatalf("got band=%q pressure=%v, want exhausted/nil", band, p)
		}
	})

	t.Run("under_weekly_vs_session_clamped_ok", func(t *testing.T) {
		used, rem := 77.0, 23.0
		// ~14h left out of 7d -> elapsed ~91.6%, used 77% -> pressure ~ -0.79 (under)
		reset := now.Add(14 * time.Hour)
		pace := ClassifyWindow(StoredWindow{
			Name: "weekly", UsedPercent: &used, RemainingPercent: &rem,
			ResetsAt: &reset, LimitWindow: int64(7 * 24 * time.Hour),
		}, now, th, nil)
		band, p := pace.Band, pace.Pressure
		if band != PlanBandUnder || p == nil || *p > th.WasteUnderLn {
			t.Fatalf("weekly got band=%q pressure=%v, want under", band, p)
		}

		// Same ratio on a session window clamps under -> ok.
		sReset := now.Add(25 * time.Minute)
		sBand := ClassifyWindow(StoredWindow{
			Name: "session", UsedPercent: &used, RemainingPercent: &rem,
			ResetsAt: &sReset, LimitWindow: int64(5 * time.Hour),
		}, now, th, nil).Band
		if sBand != PlanBandOK {
			t.Fatalf("session got band=%q, want ok", sBand)
		}
	})

	t.Run("hot_burn", func(t *testing.T) {
		used, rem := 90.0, 10.0
		// 6 days left out of 7 -> burning way too fast
		reset := now.Add(6 * 24 * time.Hour)
		pace := ClassifyWindow(StoredWindow{
			Name: "weekly", UsedPercent: &used, RemainingPercent: &rem,
			ResetsAt: &reset, LimitWindow: int64(7 * 24 * time.Hour),
		}, now, th, nil)
		band, p := pace.Band, pace.Pressure
		if band != PlanBandHot || p == nil || *p < th.PanicRedLn {
			t.Fatalf("got band=%q pressure=%v, want hot", band, p)
		}
	})

	t.Run("untouched_without_reset", func(t *testing.T) {
		used, rem := 0.0, 100.0
		pace := ClassifyWindow(StoredWindow{
			Name: "weekly", UsedPercent: &used, RemainingPercent: &rem,
			LimitWindow: int64(7 * 24 * time.Hour),
		}, now, th, nil)
		band, p := pace.Band, pace.Pressure
		if band != PlanBandOK || p != nil {
			t.Fatalf("got band=%q pressure=%v, want ok/nil", band, p)
		}
	})
}

func TestParseT3CacheVerbatimPayloads(t *testing.T) {
	now := time.Date(2026, 11, 22, 11, 10, 0, 0, time.UTC)

	antigravityPayload := `{
	  "status": "ready",
	  "installed": true,
	  "checkedAt": "2026-11-22T11:05:20.000Z",
	  "auth": {"status": "authenticated"},
	  "usageLimits": {
	    "checkedAt": "2026-11-22T11:04:20.020Z",
	    "windows": [
	      {"id": "3p-5h", "label": "Claude & GPT (shared) · 5-hour", "kind": "session", "usedPercent": 0, "windowDurationMins": 300},
	      {"id": "gemini-5h", "label": "Gemini · 5-hour", "kind": "session", "usedPercent": 28.36, "resetsAt": "2026-11-22T11:13:55.000Z", "windowDurationMins": 300},
	      {"id": "3p-weekly", "label": "Claude & GPT (shared) · Weekly", "kind": "weekly", "usedPercent": 0, "windowDurationMins": 10080},
	      {"id": "gemini-argon-wtu-weekly", "label": "Gemini 4 Argon · Weekly", "kind": "weekly", "usedPercent": 0, "windowDurationMins": 10080},
	      {"id": "gemini-weekly", "label": "Gemini · Weekly", "kind": "weekly", "usedPercent": 9.12, "resetsAt": "2026-11-28T23:41:45.000Z", "windowDurationMins": 10080}
	    ]
	  }
	}`

	ag, err := ParseT3Cache("antigravity", []byte(antigravityPayload), now)
	if err != nil {
		t.Fatalf("parse antigravity: %v", err)
	}
	if ag.Status != "available" || len(ag.Windows) != 5 {
		t.Fatalf("antigravity status=%q windows=%d, want available/5", ag.Status, len(ag.Windows))
	}
	wantModels := []string{"Gem 5h", "Gem Wk", "Argon", "3P 5h", "3P Wk"}
	for i, want := range wantModels {
		if ag.Windows[i].Model != want {
			t.Errorf("antigravity window[%d].Model = %q, want %q", i, ag.Windows[i].Model, want)
		}
	}
	if ag.Windows[1].ResetsAt == nil || ag.Windows[2].ResetsAt != nil {
		t.Errorf("expected Gem Wk reset present and Argon reset nil")
	}

	claudePayload := `{
	  "status": "ready",
	  "installed": true,
	  "checkedAt": "2026-11-22T11:03:34.381Z",
	  "auth": {"status": "authenticated"},
	  "usageLimits": {
	    "checkedAt": "2026-11-22T11:03:34.381Z",
	    "windows": [
	      {"id": "seven_day", "kind": "weekly", "label": "Weekly", "windowDurationMins": 10080, "usedPercent": 78, "resetsAt": "2026-11-23T01:59:59.638Z"},
	      {"id": "seven_day_fable", "kind": "weekly", "label": "Weekly · Fable", "windowDurationMins": 10080, "usedPercent": 84, "resetsAt": "2026-11-23T01:59:59.638Z"}
	    ]
	  }
	}`
	cl, err := ParseT3Cache("claude", []byte(claudePayload), now)
	if err != nil || cl.Status != "available" || len(cl.Windows) != 2 {
		t.Fatalf("claude parse failed: err=%v status=%q windows=%d", err, cl.Status, len(cl.Windows))
	}
	if cl.Windows[0].Name != "weekly" || cl.Windows[0].Model != "" || cl.Windows[1].Name != "weekly_model" || cl.Windows[1].Model != "Fable" {
		t.Fatalf("unexpected claude windows: %+v", cl.Windows)
	}

	cursorPayload := `{
	  "status": "ready",
	  "installed": true,
	  "checkedAt": "2026-11-22T11:04:14.076Z",
	  "auth": {"status": "authenticated"},
	  "usageLimits": {
	    "checkedAt": "2026-11-22T11:04:14.076Z",
	    "windows": [
	      {"id": "apiPercentUsed", "kind": "monthly", "label": "Other Models", "usedPercent": 0, "resetsAt": "2026-12-14T22:13:34.000Z", "windowDurationMins": 43200},
	      {"id": "autoPercentUsed", "kind": "monthly", "label": "Cursor Models", "usedPercent": 1.13, "resetsAt": "2026-12-14T22:13:34.000Z", "windowDurationMins": 43200},
	      {"id": "totalPercentUsed", "kind": "monthly", "label": "Overall", "usedPercent": 1.10, "resetsAt": "2026-12-14T22:13:34.000Z", "windowDurationMins": 43200}
	    ]
	  }
	}`
	cu, err := ParseT3Cache("cursor", []byte(cursorPayload), now)
	if err != nil || cu.Status != "available" || len(cu.Windows) != 2 {
		t.Fatalf("cursor parse failed: err=%v status=%q windows=%d", err, cu.Status, len(cu.Windows))
	}
	if cu.Windows[0].Name != "monthly" || cu.Windows[1].Name != "api" || cu.Windows[1].Model != "API" {
		t.Fatalf("unexpected cursor windows: %+v", cu.Windows)
	}

	unauthPayload := `{
	  "status": "warning",
	  "installed": true,
	  "checkedAt": "2026-11-22T11:05:00.000Z",
	  "auth": {"status": "unauthenticated", "message": "Sign in with Google to see Antigravity limits."}
	}`
	unauth, err := ParseT3Cache("antigravity", []byte(unauthPayload), now)
	if err != nil {
		t.Fatalf("parse unauth: %v", err)
	}
	if unauth.Status != "unavailable" || len(unauth.Windows) != 0 || !strings.Contains(unauth.Reason, "Sign in with Google") {
		t.Fatalf("unexpected unauth reading: %+v", unauth)
	}
}

func TestStoreHistoryRetentionAndBurnProfiles(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	// Seed 3 completed weekly periods so burn profiles produce a non-fallback curve.
	base := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	for week := 3; week >= 1; week-- {
		reset := base.Add(-time.Duration(week-1) * 7 * 24 * time.Hour).Add(-2 * time.Hour)
		start := reset.Add(-7 * 24 * time.Hour)
		for day := 0; day <= 6; day++ {
			at := start.Add(time.Duration(day)*24*time.Hour + time.Hour)
			used := float64(day * 12)
			rem := 100 - used
			r := StoredReading{
				Provider:    "antigravity",
				Status:      "available",
				ObservedAt:  at,
				AttemptedAt: at,
				Windows: []StoredWindow{{
					Name: "weekly", Model: "Gem Wk",
					UsedPercent: &used, RemainingPercent: &rem,
					ResetsAt: &reset, LimitWindow: int64(7 * 24 * time.Hour),
					Band: PlanBandOK,
				}},
			}
			if _, err := store.RecordReading(r); err != nil {
				t.Fatalf("record historical week %d day %d: %v", week, day, err)
			}
		}
	}

	// Current active period with 100 samples to verify 80-point downsampling.
	curReset := base.Add(6 * 24 * time.Hour)
	for i := 0; i < 100; i++ {
		at := base.Add(-time.Duration(100-i) * time.Minute)
		used := float64(i) * 0.2
		rem := 100 - used
		r := StoredReading{
			Provider:    "antigravity",
			Status:      "available",
			ObservedAt:  at,
			AttemptedAt: at,
			Windows: []StoredWindow{{
				Name: "weekly", Model: "Gem Wk",
				UsedPercent: &used, RemainingPercent: &rem,
				ResetsAt: &curReset, LimitWindow: int64(7 * 24 * time.Hour),
				Band: PlanBandOK,
			}},
		}
		if _, err := store.RecordReading(r); err != nil {
			t.Fatalf("record active sample %d: %v", i, err)
		}
	}

	snap, err := store.Snapshot(base)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snap.Pending || len(snap.Backends) != 1 {
		t.Fatalf("unexpected snapshot: pending=%v backends=%d", snap.Pending, len(snap.Backends))
	}
	be := snap.Backends[0]
	if be.Stale || len(be.Windows) != 1 {
		t.Fatalf("expected fresh backend with 1 window, got stale=%v windows=%d", be.Stale, len(be.Windows))
	}
	win := be.Windows[0]
	if len(win.History) > maxHistoryPoints || len(win.History) < 2 {
		t.Fatalf("history len=%d, want <= %d and >= 2", len(win.History), maxHistoryPoints)
	}
	if win.BurnProfile == nil || win.BurnProfile.Fallback || win.BurnProfile.Windows != 3 {
		t.Fatalf("unexpected burn profile: %+v", win.BurnProfile)
	}

	// Recording an unavailable reading keeps last-known windows and marks stale with reason.
	if _, err := store.RecordReading(StoredReading{
		Provider:    "antigravity",
		Status:      "unavailable",
		Reason:      "token expired",
		AttemptedAt: base.Add(time.Minute),
		ObservedAt:  base.Add(time.Minute),
	}); err != nil {
		t.Fatalf("record unavailable: %v", err)
	}
	snap2, err := store.Snapshot(base.Add(time.Minute))
	if err != nil {
		t.Fatalf("snapshot2: %v", err)
	}
	be2 := snap2.Backends[0]
	if !be2.Stale || be2.Status != "unavailable" || be2.Reason != "token expired" || len(be2.Windows) != 1 {
		t.Fatalf("expected stale last-known retention, got %+v", be2)
	}
}

func TestStoreImportJevonsDB(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "control-replica.db")
	src, err := sql.Open("sqlite", srcPath)
	if err != nil {
		t.Fatalf("open src: %v", err)
	}
	_, err = src.Exec(`
		CREATE TABLE claudia_plan_usage (
			id INTEGER PRIMARY KEY, provider TEXT NOT NULL UNIQUE,
			status TEXT NOT NULL, reason TEXT NOT NULL, attempted_at TEXT NOT NULL,
			success_at TEXT NOT NULL, next_attempt_at TEXT NOT NULL,
			refusals INTEGER NOT NULL DEFAULT 0, reading_json TEXT NOT NULL
		);
		CREATE TABLE claudia_plan_usage_history (
			id INTEGER PRIMARY KEY, provider TEXT NOT NULL, observed_at TEXT NOT NULL,
			reading_json TEXT NOT NULL, UNIQUE(provider, observed_at)
		);
		CREATE TABLE jv_plan_history_legacy (
			id INTEGER PRIMARY KEY, provider TEXT NOT NULL, window TEXT NOT NULL,
			resets_key TEXT NOT NULL, fetched_at TEXT NOT NULL, remaining REAL NOT NULL
		);
		INSERT INTO claudia_plan_usage (provider, status, reason, attempted_at, success_at, next_attempt_at, reading_json)
		VALUES
			('claude', 'available', '', '2026-11-22T11:00:00Z', '2026-11-22T11:00:00Z', '', '{"provider":"claude","status":"available","windows":[{"name":"weekly","used_percent":50,"remaining_percent":50,"resets_at":"2026-11-23T02:00:00Z","limit_window":604800000000000,"band":"ok"}]}'),
			('bedrock', 'unavailable', 'work only', '2026-11-22T11:00:00Z', '', '', '{"provider":"bedrock","status":"unavailable"}');
		INSERT INTO claudia_plan_usage_history (provider, observed_at, reading_json)
		VALUES
			('claude', '2026-11-22T11:00:00Z', '{"provider":"claude","status":"available","windows":[{"name":"weekly","used_percent":50,"remaining_percent":50,"resets_at":"2026-11-23T02:00:00Z","limit_window":604800000000000,"band":"ok"}]}'),
			('bedrock', '2026-11-22T11:00:00Z', '{"provider":"bedrock","status":"unavailable"}');
		INSERT INTO jv_plan_history_legacy (provider, window, resets_key, fetched_at, remaining)
		VALUES ('claude', 'weekly', '2026-09-14T02:00:00Z', '2026-09-08T11:01:46Z', 73.0);
	`)
	if err != nil {
		t.Fatalf("seed src: %v", err)
	}
	_ = src.Close()

	store, err := OpenStore(filepath.Join(dir, "usage.sqlite"))
	if err != nil {
		t.Fatalf("open dst: %v", err)
	}
	defer store.Close()

	c1, l1, err := store.ImportJevonsDB(srcPath)
	if err != nil || c1 != 1 || l1 != 1 {
		t.Fatalf("first import got canon=%d legacy=%d err=%v, want 1/1/nil", c1, l1, err)
	}
	// Second import must be idempotent.
	c2, l2, err := store.ImportJevonsDB(srcPath)
	if err != nil || c2 != 0 || l2 != 0 {
		t.Fatalf("second import got canon=%d legacy=%d err=%v, want 0/0/nil", c2, l2, err)
	}

	snap, err := store.Snapshot(time.Date(2026, 11, 22, 11, 5, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(snap.Backends) != 1 || snap.Backends[0].Provider != "claude" {
		t.Fatalf("expected only claude backend (bedrock excluded), got %+v", snap.Backends)
	}
}

func TestServerProtocolAndSecurity(t *testing.T) {
	dir := t.TempDir()
	cachesDir := filepath.Join(dir, "caches")
	if err := os.MkdirAll(cachesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cachesDir, "antigravity.json"), []byte(`{
		"instanceId": "antigravity", "driver": "antigravity", "displayName": "Antigravity",
		"status": "ready", "installed": true, "checkedAt": "2026-11-22T11:05:00Z",
		"auth": {"status": "authenticated"},
		"usageLimits": {
			"checkedAt": "2026-11-22T11:05:00Z",
			"windows": [{"id": "gemini-weekly", "kind": "weekly", "label": "Gemini · Weekly", "usedPercent": 10, "resetsAt": "2026-11-28T23:41:45Z", "windowDurationMins": 10080}]
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := OpenStore(filepath.Join(dir, "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Date(2026, 11, 22, 11, 6, 0, 0, time.UTC)
	poller := NewPoller(cachesDir, store, time.Second)
	if n := poller.PollOnce(now); n != 1 {
		t.Fatalf("PollOnce ingested %d, want 1", n)
	}

	handler, err := NewHandler(ServerOptions{
		Store:       store,
		PublicHosts: []string{"jevons.canticode.com"},
	})
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(handler)
	defer srv.Close()

	// 1. Probe GET /plugins/t3
	resp, err := http.Get(srv.URL + pluginEndpoint)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("probe failed: err=%v status=%v", err, resp)
	}
	var probe struct {
		Protocol int    `json:"protocol"`
		ID       string `json:"id"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&probe); err != nil || probe.Protocol != 1 || probe.ID != pluginID {
		t.Fatalf("unexpected probe body: %+v err=%v", probe, err)
	}
	_ = resp.Body.Close()

	// 2. WebSocket subscribe returns panel superseding built-in usage
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + pluginEndpoint
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.CloseNow()
	if err := wsjson.Write(ctx, conn, map[string]any{"type": "subscribe", "protocol": 1, "subscriptionId": "sub-1"}); err != nil {
		t.Fatalf("ws write: %v", err)
	}
	var reply struct {
		Type           string `json:"type"`
		SubscriptionID string `json:"subscriptionId"`
		Panels         []struct {
			ID         string   `json:"id"`
			Path       string   `json:"path"`
			Supersedes []string `json:"supersedes"`
		} `json:"panels"`
	}
	if err := wsjson.Read(ctx, conn, &reply); err != nil {
		t.Fatalf("ws read: %v", err)
	}
	if reply.Type != "panels" || reply.SubscriptionID != "sub-1" || len(reply.Panels) != 1 || reply.Panels[0].Supersedes[0] != "usage" {
		t.Fatalf("unexpected panel reply: %+v", reply)
	}

	// 3. /api/plan-usage works with allowlisted public Host (ngrok)
	req := httptest.NewRequest(http.MethodGet, "/api/plan-usage", nil)
	req.Host = "jevons.canticode.com"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("public host /api/plan-usage status=%d, want 200", rec.Code)
	}
	var snap PlanSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil || len(snap.Backends) != 1 || snap.Backends[0].Provider != "antigravity" {
		t.Fatalf("unexpected /api/plan-usage snapshot: %s", rec.Body.String())
	}

	// 4. Reject unknown Host on /api/plan-usage and reject public Host on /plugins/t3
	for _, tc := range []struct {
		name   string
		path   string
		host   string
		origin string
	}{
		{"evil host on api", "/api/plan-usage", "evil.example", ""},
		{"public host on plugin", pluginEndpoint, "jevons.canticode.com", ""},
		{"foreign origin on plugin", appPath + "api/snapshot", "127.0.0.1:13707", "https://evil.example"},
		{"foreign origin on api", "/api/plan-usage", "jevons.canticode.com", "https://evil.example"},
	} {
		r := httptest.NewRequest(http.MethodGet, tc.path, nil)
		r.Host = tc.host
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: got status %d, want 403", tc.name, w.Code)
		}
	}
}
