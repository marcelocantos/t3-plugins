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

func fixedClock(at time.Time) func() time.Time {
	return func() time.Time { return at }
}

func TestServedSnapshotRestartEquivalence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	t0 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	clock := fixedClock(t0.Add(6 * time.Hour))
	live, err := OpenStoreWithClock(path, clock)
	if err != nil {
		t.Fatalf("open live: %v", err)
	}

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

	fresh, err := OpenStoreWithClock(path, clock)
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

// The served stale fields are deadlines clients compare with their own clock;
// pace, bands and pressure are computed at the snapshot's computed_at.
func TestServedSnapshotStaleFieldsAreDeadlines(t *testing.T) {
	success := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	store, err := OpenStoreWithClock(filepath.Join(t.TempDir(), "usage.sqlite"), fixedClock(success))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Earlier than success plus the stale allowance, so stale_at is the reset deadline.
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
	served := store.ServedSnapshot()
	if early := encode(success); !bytes.Equal(served, early) {
		t.Fatalf("served bytes differ from Snapshot at the store clock\nserved %s\nsnap   %s", served, early)
	}

	type backend struct {
		Provider string `json:"provider"`
		Stale    bool   `json:"stale"`
		StaleAt  string `json:"stale_at"`
		Windows  []struct {
			PacePercent *float64 `json:"pace_percent"`
		} `json:"windows"`
	}
	decode := func(b []byte) []backend {
		var snap struct {
			ComputedAt string    `json:"computed_at"`
			Backends   []backend `json:"backends"`
		}
		if err := json.Unmarshal(b, &snap); err != nil {
			t.Fatal(err)
		}
		if len(snap.Backends) != 2 || snap.ComputedAt == "" {
			t.Fatalf("snapshot %s", b)
		}
		return snap.Backends
	}
	var raw map[string]any
	if err := json.Unmarshal(served, &raw); err != nil {
		t.Fatal(err)
	}
	for _, item := range raw["backends"].([]any) {
		if _, ok := item.(map[string]any)["age_seconds"]; ok {
			t.Fatal("age_seconds is served")
		}
	}
	early := decode(encode(success))
	late := decode(encode(success.Add(3 * 24 * time.Hour)))
	for i := range early {
		if early[i].Stale || late[i].Stale || early[i].StaleAt != late[i].StaleAt {
			t.Fatalf("stale fields moved with the clock: %+v vs %+v", early[i], late[i])
		}
	}
	if early[0].Provider != "claude" || early[1].Provider != "codex" {
		t.Fatalf("order = %v, %v", early[0].Provider, early[1].Provider)
	}
	if early[0].StaleAt != "2026-08-01T00:05:00Z" {
		t.Fatalf("claude stale_at=%v, want the reset deadline", early[0].StaleAt)
	}
	if early[1].StaleAt != "2026-08-01T06:00:00Z" {
		t.Fatalf("codex stale_at=%v, want success plus 6h for a weekly window", early[1].StaleAt)
	}
	// Codex's week starts at success; three days later its pace has moved.
	e, l := early[1].Windows[0].PacePercent, late[1].Windows[0].PacePercent
	if e == nil || l == nil || *l <= *e {
		t.Fatalf("codex pace did not follow the clock: early %v late %v", e, l)
	}
}

func TestStaleAfterScalesWithTheShortestWindow(t *testing.T) {
	win := func(d time.Duration) StoredWindow { return StoredWindow{LimitWindow: int64(d)} }
	cases := []struct {
		name    string
		windows []StoredWindow
		want    time.Duration
	}{
		{"no windows", nil, 15 * time.Minute},
		{"unknown length", []StoredWindow{win(0)}, 15 * time.Minute},
		{"5h session", []StoredWindow{win(5 * time.Hour)}, 15 * time.Minute},
		{"1h", []StoredWindow{win(time.Hour)}, 15 * time.Minute},
		{"week", []StoredWindow{win(7 * 24 * time.Hour)}, 6 * time.Hour},
		{"month", []StoredWindow{win(31 * 24 * time.Hour)}, 31 * 24 * time.Hour / 28},
		{"shortest window decides", []StoredWindow{win(7 * 24 * time.Hour), win(5 * time.Hour)}, 15 * time.Minute},
		{"unknown length is ignored beside a known one", []StoredWindow{win(0), win(7 * 24 * time.Hour)}, 6 * time.Hour},
	}
	for _, c := range cases {
		if got := staleAfter(c.windows); got != c.want {
			t.Errorf("%s: staleAfter = %s, want %s", c.name, got, c.want)
		}
	}
}

// A provider with a 5-hour window stays on the 15-minute deadline in the served
// snapshot, a weekly-only one gets six hours, and the reset still caps both.
func TestServedStaleAtFollowsWindowLength(t *testing.T) {
	success := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	store, err := OpenStoreWithClock(filepath.Join(t.TempDir(), "usage.sqlite"), fixedClock(success))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	reset := success.Add(48 * time.Hour)
	week := availableReading("codex", success, reset, 5)
	both := availableReading("claude", success, reset, 5)
	sess := both.Windows[0]
	sess.Name, sess.LimitWindow = "session", int64(5*time.Hour)
	both.Windows = append(both.Windows, sess)
	for _, r := range []StoredReading{week, both} {
		if _, err := store.RecordReading(r); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := store.Snapshot(success)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, b := range snap.Backends {
		got[b.Provider] = b.StaleAt
	}
	if got["codex"] != "2026-08-01T06:00:00Z" || got["claude"] != "2026-08-01T00:15:00Z" {
		t.Fatalf("stale_at = %v", got)
	}
	// An hour past the success a weekly-only reading is still current.
	later, err := store.Snapshot(success.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range later.Backends {
		if b.Provider == "codex" && b.Stale {
			t.Fatal("codex stale after an hour")
		}
	}
}
