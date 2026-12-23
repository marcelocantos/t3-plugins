// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"
)

// startedMeter serves store while its replay is held, as the daemon does.
type startedMeter struct {
	url     string
	release chan error // what the held start returns, after Load and Ready if nil
	stop    context.CancelFunc
	done    chan error
}

func startMeter(t *testing.T, store *Store) *startedMeter {
	t.Helper()
	handler, err := NewHandler(ServerOptions{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &startedMeter{url: "http://" + listener.Addr().String() + "/api/plan-usage", release: make(chan error, 1), stop: cancel, done: make(chan error, 1)}
	go func() {
		m.done <- serve(ctx, listener, handler, func(ctx context.Context) error {
			select {
			case err := <-m.release:
				if err != nil {
					return err
				}
			case <-ctx.Done():
				return ctx.Err()
			}
			if err := store.Load(ctx); err != nil {
				return err
			}
			return store.Ready()
		})
	}()
	t.Cleanup(cancel)
	return m
}

func (m *startedMeter) get(t *testing.T) PlanSnapshot {
	t.Helper()
	client := http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(m.url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, err %v, body %s", resp.StatusCode, err, body)
	}
	var snap PlanSnapshot
	if err := json.Unmarshal(body, &snap); err != nil {
		t.Fatal(err)
	}
	return snap
}

func (m *startedMeter) wait(t *testing.T) error {
	t.Helper()
	select {
	case err := <-m.done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not return")
		return nil
	}
}

func (m *startedMeter) waitReady(t *testing.T) PlanSnapshot {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if snap := m.get(t); !snap.Starting {
			return snap
		}
	}
	t.Fatal("the meter never left the starting state")
	return PlanSnapshot{}
}

// The meter answers before its history is replayed: with the previous run's
// last snapshot, marked starting and dated when it was computed.
func TestMeterAnswersBeforeTheReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	read := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	stopped := read.Add(time.Minute)
	previous, err := OpenStoreWithClock(path, fixedClock(read))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := previous.RecordReading(availableReading("codex", read, read.Add(72*time.Hour), 40)); err != nil {
		t.Fatal(err)
	}
	// Less than persistServedEvery after the last write: only Close saves it.
	if err := previous.Tick(stopped); err != nil {
		t.Fatal(err)
	}
	if err := previous.Close(); err != nil {
		t.Fatal(err)
	}

	restarted := stopped.Add(time.Hour)
	store, err := OpenStarting(path, fixedClock(restarted))
	if err != nil {
		t.Fatal(err)
	}
	m := startMeter(t, store)
	got := m.get(t)
	if !got.Starting || got.Pending || got.ComputedAt != stopped.Format(time.RFC3339Nano) {
		t.Fatalf("during the replay: starting %v pending %v computed_at %s", got.Starting, got.Pending, got.ComputedAt)
	}
	if len(got.Backends) != 1 || got.Backends[0].Stale || *got.Backends[0].Windows[0].UsedPercent != 40 || got.Backends[0].StaleAt != "2026-12-20T06:00:00Z" {
		t.Fatalf("backends during the replay = %+v", got.Backends)
	}
	m.release <- nil
	if got := m.waitReady(t); got.ComputedAt != restarted.Format(time.RFC3339Nano) || len(got.Backends) != 1 {
		t.Fatalf("after the replay: %+v", got)
	}
	m.stop()
	if err := m.wait(t); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

// With nothing persisted (a first start, or the first after an upgrade) the
// meter says it is starting; it does not claim there are no providers.
func TestMeterStartsWithNothingPersisted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	read := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	previous, err := OpenStoreWithClock(path, fixedClock(read))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := previous.RecordReading(availableReading("codex", read, read.Add(72*time.Hour), 40)); err != nil {
		t.Fatal(err)
	}
	if err := previous.Close(); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"absent": "", "unreadable": "{"} {
		t.Run(name, func(t *testing.T) {
			store, err := OpenStarting(path, fixedClock(read))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.db.Exec(`DELETE FROM served_snapshot`); err != nil {
				t.Fatal(err)
			}
			if body != "" {
				if _, err := store.db.Exec(`INSERT INTO served_snapshot (id, body) VALUES (1, ?)`, []byte(body)); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			if store, err = OpenStarting(path, fixedClock(read)); err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			m := startMeter(t, store)
			if got := m.get(t); !got.Starting || !got.Pending || got.Backends == nil || len(got.Backends) != 0 {
				t.Fatalf("snapshot = %+v", got)
			}
			m.release <- nil
			if got := m.waitReady(t); got.Pending || len(got.Backends) != 1 {
				t.Fatalf("after the replay: %+v", got)
			}
			m.stop()
			if err := m.wait(t); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A replay that fails stops the meter with the error, so launchd, the log and
// install.sh see it. A stop during the replay is not a failure, and does not
// overwrite the persisted snapshot.
func TestReplayFailureStopsTheMeterAndAStopDoesNot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	open := func() *Store {
		t.Helper()
		store, err := OpenStarting(path, time.Now)
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	store := open()
	broken := errors.New("disk I/O error")
	m := startMeter(t, store)
	m.release <- broken
	if err := m.wait(t); !errors.Is(err, broken) {
		t.Fatalf("serve = %v, want the replay error", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	store = open()
	m = startMeter(t, store)
	m.get(t)
	m.stop()
	if err := m.wait(t); err != nil {
		t.Fatalf("a stop during the replay = %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = open()
	defer store.Close()
	var rows int
	if err := store.db.QueryRow(`SELECT count(*) FROM served_snapshot`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatal("a meter that never finished starting persisted its snapshot")
	}
}

// A replay that fails is shown, not only logged: the next start serves the
// persisted snapshot with the error on it, until a replay succeeds.
func TestReplayFailureIsShownByTheNextStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.sqlite")
	read := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	previous, err := OpenStoreWithClock(path, fixedClock(read))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := previous.RecordReading(availableReading("codex", read, read.Add(72*time.Hour), 40)); err != nil {
		t.Fatal(err)
	}
	if err := previous.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := OpenStarting(path, fixedClock(read))
	if err != nil {
		t.Fatal(err)
	}
	store.FailReplay(errors.New("replay usage history: disk I/O error"))
	var served PlanSnapshot
	if err := json.Unmarshal(store.ServedSnapshot(), &served); err != nil {
		t.Fatal(err)
	}
	if !served.Starting || served.ReplayError != "replay usage history: disk I/O error" || len(served.Backends) != 1 {
		t.Fatalf("after the failure: %+v", served)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// The next life shows the error while it replays, and drops it once it has.
	store, err = OpenStarting(path, fixedClock(read))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	m := startMeter(t, store)
	if got := m.get(t); !got.Starting || got.ReplayError == "" || len(got.Backends) != 1 {
		t.Fatalf("the next start: %+v", got)
	}
	m.release <- nil
	if got := m.waitReady(t); got.ReplayError != "" || len(got.Backends) != 1 {
		t.Fatalf("after a replay that works: %+v", got)
	}
	m.stop()
	if err := m.wait(t); err != nil {
		t.Fatal(err)
	}
}

// A replay that fails as the stop arrives is still a failure: the process must
// not exit 0 over it. A replay that only reports the stop is not.
func TestReplayErrorUnderACancelledContextIsStillAnError(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	broken := errors.New("disk I/O error")
	ctx, cancel := context.WithCancel(context.Background())
	err = serve(ctx, listener, http.NotFoundHandler(), func(ctx context.Context) error {
		cancel()
		<-ctx.Done()
		return broken
	})
	if !errors.Is(err, broken) {
		t.Fatalf("serve = %v, want the replay error", err)
	}
}
