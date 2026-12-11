// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func claudeCache(instanceID, displayName, extra string, used int, checkedAt string) string {
	return `{
		"instanceId": "` + instanceID + `", "driver": "claudeAgent", "displayName": "` + displayName + `",` + extra + `
		"enabled": true, "status": "ready", "installed": true, "checkedAt": "` + checkedAt + `",
		"auth": {"status": "authenticated"},
		"usageLimits": {
			"checkedAt": "` + checkedAt + `",
			"windows": [
				{"id": "seven_day", "kind": "weekly", "label": "Weekly", "usedPercent": ` + itoa(used) + `, "resetsAt": "2026-12-15T00:00:00Z", "windowDurationMins": 10080},
				{"id": "seven_day_fable", "kind": "weekly", "label": "Weekly · Fable", "usedPercent": 5, "resetsAt": "2026-12-15T00:00:00Z", "windowDurationMins": 10080}
			]
		}
	}`
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestPollerDiscoversProviderInstances(t *testing.T) {
	dir := t.TempDir()
	caches := filepath.Join(dir, "caches")
	if err := os.MkdirAll(caches, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(caches, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("claudeAgent.json", claudeCache("claudeAgent", "Claude", ` "badge": "CL",`, 40, "2026-12-11T00:00:00Z"))
	write("claudeAgent2.json", claudeCache("claudeAgent2", "Claude (Canticode)", ` "accentColor": "#2563eb", "badge": "CC",`, 20, "2026-12-11T00:00:00Z"))
	// A driver the meter does not track is ignored.
	write("devReplay.json", `{"instanceId": "devReplay", "driver": "acpRegistry", "displayName": "Replay (dev)", "status": "ready"}`)

	store, err := OpenStore(filepath.Join(dir, "usage.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	poller := NewPoller(caches, store, time.Second)
	if n := poller.PollOnce(time.Date(2026, 12, 11, 0, 1, 0, 0, time.UTC)); n != 2 {
		t.Fatalf("PollOnce ingested %d, want 2", n)
	}

	snapshot := func() PlanSnapshot {
		t.Helper()
		var snap PlanSnapshot
		if err := json.Unmarshal(store.ServedSnapshot(), &snap); err != nil {
			t.Fatal(err)
		}
		return snap
	}
	snap := snapshot()
	if len(snap.Backends) != 2 {
		t.Fatalf("backends = %+v, want 2", snap.Backends)
	}
	def, second := snap.Backends[0], snap.Backends[1]
	// The default instance keeps the provider id its history is stored under.
	if def.Provider != "claude" || def.InstanceID != "claudeAgent" || def.Driver != "claudeAgent" ||
		def.DisplayName != "Claude" || def.AccentColor != "" || def.Badge != "CL" {
		t.Errorf("default instance = %+v", def)
	}
	if second.Provider != "claudeAgent2" || second.InstanceID != "claudeAgent2" || second.Driver != "claudeAgent" ||
		second.DisplayName != "Claude (Canticode)" || second.AccentColor != "#2563eb" || second.Badge != "CC" {
		t.Errorf("second instance = %+v", second)
	}
	// Windows are mapped by driver, not by provider id.
	if len(second.Windows) != 2 || second.Windows[0].Name != "weekly" ||
		second.Windows[1].Name != "weekly_model" || second.Windows[1].Model != "Fable" {
		t.Errorf("second instance windows = %+v", second.Windows)
	}

	// A rename and a dropped badge update the presentation, not the history key.
	write("claudeAgent2.json", claudeCache("claudeAgent2", "Claude (Work)", ` "accentColor": "#2563eb",`, 25, "2026-12-11T01:00:00Z"))
	poller.PollOnce(time.Date(2026, 12, 11, 1, 1, 0, 0, time.UTC))
	snap = snapshot()
	if len(snap.Backends) != 2 {
		t.Fatalf("after rename backends = %+v, want 2", snap.Backends)
	}
	second = snap.Backends[1]
	if second.Provider != "claudeAgent2" || second.DisplayName != "Claude (Work)" || second.Badge != "" {
		t.Errorf("renamed instance = %+v", second)
	}
	if got := len(second.Windows[0].History); got < 2 {
		t.Errorf("renamed instance weekly history has %d points, want both readings", got)
	}
}
