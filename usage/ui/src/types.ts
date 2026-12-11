// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

export type PlanHistoryPoint = {
  at: string;
  remaining_percent: number;
  band?: string;
};

// One point on the meter's served expected-used curve for a window's period.
export type PacePoint = {
  at: string;
  used_percent: number;
};

export type PlanWindow = {
  band?: string | null;
  pressure?: number | null;
  provider?: string;
  name?: string;
  model?: string | null;
  remaining_percent?: number | null;
  used_percent?: number | null;
  resets_at?: string | null;
  limit_window_seconds?: number | null;
  status?: string;
  history?: PlanHistoryPoint[] | null;
  // Pace is computed by the meter, never here: pace_percent is the expected used
  // percent at the snapshot's computed_at, gap_percent is pace minus used
  // (positive = behind), and pace_line is the expected-used curve (the dashed line).
  pace_percent?: number | null;
  gap_percent?: number | null;
  pace_basis?: string | null;
  pace_line?: PacePoint[] | null;
};

export type PlanBackend = {
  provider?: string;
  // T3 Code's provider instance, from its latest cache. badge is the text T3
  // draws on the instance's icon; empty means no badge.
  display_name?: string;
  driver?: string;
  instance_id?: string;
  accent_color?: string;
  badge?: string;
  status?: string;
  reason?: string;
  stale?: boolean;
  plan_type?: string;
  fetched_at?: string;
  success_at?: string;
  stale_at?: string;
  attempted_at?: string;
  next_attempt_at?: string;
  windows?: PlanWindow[];
};

export type PlanSnapshot = {
  at?: string;
  computed_at?: string;
  pending?: boolean;
  error?: string;
  backends?: PlanBackend[];
};

export function usedPercentOf(w: {
  used_percent?: number | null;
  remaining_percent?: number | null;
}): number | null {
  const used = w.used_percent;
  if (typeof used === 'number' && Number.isFinite(used)) return Math.min(100, Math.max(0, used));
  const rem = w.remaining_percent;
  if (typeof rem === 'number' && Number.isFinite(rem)) return Math.min(100, Math.max(0, 100 - rem));
  return null;
}

export function gaugeFillPercent(w: {
  used_percent?: number | null;
  remaining_percent?: number | null;
}): number {
  const rem = w.remaining_percent;
  if (typeof rem === 'number' && Number.isFinite(rem) && rem <= 0) return 0;
  return usedPercentOf(w) ?? 0;
}
