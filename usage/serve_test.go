// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func availableReading(provider string, at, reset time.Time, used float64) StoredReading {
	u := used
	rem := 100 - used
	return StoredReading{
		Provider:    provider,
		Status:      "available",
		ObservedAt:  at,
		AttemptedAt: at,
		Windows: []StoredWindow{{
			Name:             "weekly",
			UsedPercent:      &u,
			RemainingPercent: &rem,
			ResetsAt:         &reset,
			LimitWindow:      int64(7 * 24 * time.Hour),
			Band:             PlanBandOK,
		}},
	}
}

func TestServedSnapshotRestartEquivalence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	live, err := OpenStore(path)
	if err != nil {
		t.Fatalf("open live: %v", err)
	}

	t0 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	resetEarly := t0.Add(2 * time.Hour)
	resetNext := t0.Add(9 * 24 * time.Hour)
	readings := []StoredReading{
		{
			Provider:    "grok",
			Status:      "unavailable",
			Reason:      "signed out",
			ObservedAt:  t0,
			AttemptedAt: t0,
		},
		availableReading("claude", t0.Add(time.Minute), resetEarly, 10),
		availableReading("claude", t0.Add(3*time.Hour), resetNext, 22),
		availableReading("codex", t0.Add(4*time.Hour), resetNext, 5),
		{
			Provider:    "codex",
			Status:      "unavailable",
			Reason:      "token expired",
			ObservedAt:  t0.Add(5 * time.Hour),
			AttemptedAt: t0.Add(5 * time.Hour),
		},
	}
	for i, r := range readings {
		if _, err := live.RecordReading(r); err != nil {
			t.Fatalf("record %d: %v", i, err)
		}
	}
	got := append([]byte(nil), live.ServedSnapshot()...)
	if err := live.Close(); err != nil {
		t.Fatalf("close live: %v", err)
	}

	fresh, err := OpenStore(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer fresh.Close()
	want := fresh.ServedSnapshot()
	if !bytes.Equal(got, want) {
		t.Fatalf("restart served bytes differ\nlive:  %s\nfresh: %s", got, want)
	}
	if len(got) == 0 || got[len(got)-1] != '\n' {
		t.Fatalf("served bytes = %q, want a JSON line", got)
	}
}

func TestServeSnapshotDoesNotUseDatabase(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 6, 2, 8, 0, 0, 0, time.UTC)
	reset := at.Add(48 * time.Hour)
	if _, err := store.RecordReading(availableReading("claude", at, reset, 15)); err != nil {
		t.Fatal(err)
	}
	want := append([]byte(nil), store.ServedSnapshot()...)
	handler, err := NewHandler(ServerOptions{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Ping(); err == nil {
		t.Fatal("database still open")
	}

	for _, path := range []string{"/api/plan-usage", appPath + "api/snapshot"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "127.0.0.1"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
		if !bytes.Equal(rec.Body.Bytes(), want) {
			t.Fatalf("%s body differs\n got %s\nwant %s", path, rec.Body.Bytes(), want)
		}
	}
}

func TestServedSnapshotIgnoresClock(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	success := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	// Earlier than success+defaultStaleAfter, so stale_at is the reset deadline.
	reset := success.Add(5 * time.Minute)
	if _, err := store.RecordReading(availableReading("claude", success, reset, 40)); err != nil {
		t.Fatal(err)
	}
	farReset := success.Add(7 * 24 * time.Hour)
	if _, err := store.RecordReading(availableReading("codex", success, farReset, 3)); err != nil {
		t.Fatal(err)
	}

	encode := func(now time.Time) []byte {
		snap, err := store.Snapshot(now)
		if err != nil {
			t.Fatalf("snapshot %s: %v", now, err)
		}
		var buf bytes.Buffer
		if err := json.NewEncoder(&buf).Encode(snap); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	early := encode(success)
	late := encode(success.Add(defaultStaleAfter + 365*24*time.Hour))
	if !bytes.Equal(early, late) {
		t.Fatalf("clock changed the snapshot\nearly %s\nlate  %s", early, late)
	}
	served := store.ServedSnapshot()
	if !bytes.Equal(served, early) {
		t.Fatalf("served bytes differ from Snapshot\nserved %s\nsnap   %s", served, early)
	}

	var raw map[string]any
	if err := json.Unmarshal(served, &raw); err != nil {
		t.Fatal(err)
	}
	backends, _ := raw["backends"].([]any)
	if len(backends) != 2 {
		t.Fatalf("backends=%d, want 2", len(backends))
	}
	for _, item := range backends {
		be := item.(map[string]any)
		if _, ok := be["age_seconds"]; ok {
			t.Fatalf("%v still has age_seconds", be["provider"])
		}
		if be["stale"] != false {
			t.Fatalf("%v stale=%v, want false while status is available", be["provider"], be["stale"])
		}
	}
	claude := backends[0].(map[string]any)
	codex := backends[1].(map[string]any)
	if claude["provider"] != "claude" || codex["provider"] != "codex" {
		t.Fatalf("order = %v, %v", claude["provider"], codex["provider"])
	}
	if claude["stale_at"] != "2026-08-01T00:05:00Z" {
		t.Fatalf("claude stale_at=%v, want the reset deadline", claude["stale_at"])
	}
	if codex["stale_at"] != "2026-08-01T00:15:00Z" {
		t.Fatalf("codex stale_at=%v, want success plus %s", codex["stale_at"], defaultStaleAfter)
	}
}
