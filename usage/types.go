// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import "time"

// PlanBand is the Spend Pressure Map verdict for one allowance window.
type PlanBand string

const (
	PlanBandOK          PlanBand = "ok"
	PlanBandAhead       PlanBand = "ahead"
	PlanBandHot         PlanBand = "hot"
	PlanBandUnder       PlanBand = "under"
	PlanBandLocked      PlanBand = "locked"
	PlanBandExhausted   PlanBand = "exhausted"
	PlanBandUnpublished PlanBand = "unpublished"
)

// StoredWindow matches the persisted reading_json window schema shared with
// historical Claudia/Jevons observations (limit_window in nanoseconds).
type StoredWindow struct {
	Band             PlanBand   `json:"band,omitempty"`
	Pressure         *float64   `json:"pressure,omitempty"`
	Name             string     `json:"name"`
	Model            string     `json:"model,omitempty"`
	UsedPercent      *float64   `json:"used_percent,omitempty"`
	RemainingPercent *float64   `json:"remaining_percent,omitempty"`
	ResetsAt         *time.Time `json:"resets_at,omitempty"`
	LimitWindow      int64      `json:"limit_window,omitempty"` // time.Duration nanoseconds
}

// StoredReading is one provider observation stored in provider_state and usage_history.
type StoredReading struct {
	Provider    string         `json:"provider"`
	Status      string         `json:"status"` // "available" or "unavailable"
	Reason      string         `json:"reason,omitempty"`
	PlanType    string         `json:"plan_type,omitempty"`
	Windows     []StoredWindow `json:"windows,omitempty"`
	ObservedAt  time.Time      `json:"fetched_at"`
	AttemptedAt time.Time      `json:"-"`
	// BandChange marks a history sample the meter wrote because a window's
	// band moved with the clock, not because a new reading arrived. Its usage
	// figures repeat the last reading, so burn-profile learning skips it.
	BandChange bool `json:"band_change,omitempty"`
}

// BurnProfile describes the fraction of a window's spend on each UTC weekday
// (Sunday=0). Windows is the count of sufficiently observed completed periods.
type BurnProfile struct {
	Shares   [7]float64 `json:"weekday_shares"`
	Windows  int        `json:"windows"`
	Fallback bool       `json:"fallback"`
}

// PlanHistoryPoint is one plotted point on a window's burn sparkline.
type PlanHistoryPoint struct {
	At               string   `json:"at"`
	RemainingPercent float64  `json:"remaining_percent"`
	Band             PlanBand `json:"band,omitempty"`
}

// PacePoint is one point on a window's served expected-used curve.
type PacePoint struct {
	At          string  `json:"at"`
	UsedPercent float64 `json:"used_percent"`
}

// PlanWindow is one allowance window in the served /api/plan-usage snapshot.
type PlanWindow struct {
	Name               string             `json:"name"`
	Model              string             `json:"model"`
	RemainingPercent   *float64           `json:"remaining_percent"`
	UsedPercent        *float64           `json:"used_percent"`
	ResetsAt           *string            `json:"resets_at"`
	LimitWindowSeconds float64            `json:"limit_window_seconds"`
	Band               string             `json:"band"`
	Pressure           *float64           `json:"pressure"`
	History            []PlanHistoryPoint `json:"history"`
	BurnProfile        *BurnProfile       `json:"burn_profile,omitempty"`
	// PacePercent is the expected used percent at the snapshot's computed_at:
	// the burn-profile curve, or elapsed time when the profile is not usable.
	PacePercent *float64 `json:"pace_percent"`
	// GapPercent is PacePercent minus the used percent; positive is behind pace.
	GapPercent *float64 `json:"gap_percent"`
	// PaceBasis is "profile" or "elapsed": which curve PacePercent follows.
	PaceBasis string `json:"pace_basis,omitempty"`
	// PaceLine is the expected-used curve for the whole period.
	PaceLine []PacePoint `json:"pace_line,omitempty"`
	// State is exhausted, normal or missing (present.go). Surfaces never derive it.
	State string `json:"state"`
	// Label is the window's full label, ShortLabel its one-character label and
	// Group the family it shares with a neighbouring window (present.go).
	Label      string `json:"label"`
	ShortLabel string `json:"short_label"`
	Group      string `json:"group,omitempty"`
	// PoolMembers is set only on a pool's window (pool.go): each member
	// account's own reading of it.
	PoolMembers []PoolMemberWindow `json:"pool_members,omitempty"`
	// observedPace is the expected used percent when the reading was taken,
	// which a stale pool is judged against (pool.go).
	observedPace *float64
}

// PlanBackend is one provider entry in the served /api/plan-usage snapshot.
type PlanBackend struct {
	Provider string `json:"provider"`
	// DisplayName, Driver, InstanceID and AccentColor are T3 Code's provider
	// instance fields from its latest cache; Badge is the text T3 draws on the
	// instance's icon, empty when it draws none. All are empty until the
	// instance's cache has been read since the meter started.
	DisplayName   string `json:"display_name"`
	Driver        string `json:"driver"`
	InstanceID    string `json:"instance_id"`
	AccentColor   string `json:"accent_color"`
	Badge         string `json:"badge"`
	Status        string `json:"status"`
	Reason        string `json:"reason"`
	PlanType      string `json:"plan_type"`
	FetchedAt     string `json:"fetched_at"`
	SuccessAt     string `json:"success_at"`
	AttemptedAt   string `json:"attempted_at"`
	NextAttemptAt string `json:"next_attempt_at"`
	// Stale is true only when Status is not "available". Time passing and a
	// window reset do not change it; clients compare StaleAt with their clock.
	Stale   bool   `json:"stale"`
	StaleAt string `json:"stale_at"`
	// Label is the provider's name and Company the vendor of its mark (present.go).
	Label   string       `json:"label"`
	Company string       `json:"company"`
	Windows []PlanWindow `json:"windows"`
	// pastDue is true when the reading is stale at computed_at: unavailable,
	// or past StaleAt.
	pastDue bool
}

// PlanSnapshot is the wire payload returned by GET /api/plan-usage and
// GET /plugins/t3/app/api/snapshot.
type PlanSnapshot struct {
	At string `json:"at"`
	// ComputedAt is the clock instant the served bands, pressure and pace were
	// computed at. The meter re-encodes the snapshot every minute.
	ComputedAt string `json:"computed_at"`
	Pending    bool   `json:"pending"`
	// Starting is true while the meter replays its history after a start. The
	// rest of the snapshot is then the previous run's last one, as of its
	// ComputedAt, or empty and Pending when there is none.
	Starting bool `json:"starting,omitempty"`
	// ReplayError is why the last replay failed, kept on the snapshot the next
	// start serves so a meter that fails again and again says so, not only
	// "starting". It goes when a replay succeeds.
	ReplayError string        `json:"replay_error,omitempty"`
	Backends    []PlanBackend `json:"backends"`
	// Pools are accounts of one driver served as one allowance (pool.go). The
	// member backends are still in Backends.
	Pools []PlanPool `json:"pools,omitempty"`
}
