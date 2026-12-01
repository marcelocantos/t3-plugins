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
}

// PlanBackend is one provider entry in the served /api/plan-usage snapshot.
type PlanBackend struct {
	Provider      string `json:"provider"`
	Status        string `json:"status"`
	Reason        string `json:"reason"`
	PlanType      string `json:"plan_type"`
	FetchedAt     string `json:"fetched_at"`
	SuccessAt     string `json:"success_at"`
	AttemptedAt   string `json:"attempted_at"`
	NextAttemptAt string `json:"next_attempt_at"`
	// Stale is true only when Status is not "available". Time passing and a
	// window reset do not change it; clients compare StaleAt with their clock.
	Stale   bool         `json:"stale"`
	StaleAt string       `json:"stale_at"`
	Windows []PlanWindow `json:"windows"`
}

// PlanSnapshot is the wire payload returned by GET /api/plan-usage and
// GET /plugins/t3/app/api/snapshot.
type PlanSnapshot struct {
	At       string        `json:"at"`
	Pending  bool          `json:"pending"`
	Backends []PlanBackend `json:"backends"`
}
