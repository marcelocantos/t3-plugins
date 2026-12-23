// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import { humanDuration } from './format';
import type { PlanSnapshot } from './types';

const REFRESH_MS = 30_000;
// A meter replaying its history is done in seconds; do not keep its note for a
// whole refresh.
const STARTING_REFRESH_MS = 2_000;

export function refreshDelay(snapshot: PlanSnapshot | undefined): number {
  return snapshot?.starting ? STARTING_REFRESH_MS : REFRESH_MS;
}

// feedNote is the line the panel shows about the feed itself, or null when the
// bars speak for themselves. A lost meter has its own error line. While the meter
// starts, its bars are the previous run's and are drawn by the usual rules: they
// are stale only once their own stale_at passes, and the note says how old they are.
export function feedNote(snapshot: PlanSnapshot | undefined, disconnected: boolean, now: number): string | null {
  if (!snapshot) return disconnected ? null : 'Reading usage…';
  if (snapshot.starting && !disconnected) {
    if (snapshot.replay_error) return `Usage meter cannot start: ${snapshot.replay_error}`;
    if (!snapshot.backends?.length) return 'Usage meter is starting…';
    const age = (now - Date.parse(snapshot.computed_at || '')) / 1000;
    return age >= 60 ? `Usage meter is starting · figures from ${humanDuration(age)} ago` : 'Usage meter is starting…';
  }
  if (snapshot.pending) return 'Waiting for first usage readings…';
  return snapshot.backends?.length ? null : 'No providers reported yet.';
}
