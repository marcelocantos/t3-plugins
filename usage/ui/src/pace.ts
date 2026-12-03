// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import { usedPercentOf, type PlanHistoryPoint, type PlanWindow } from './types';

export const PACE_OK = 'ok';
export const PACE_AHEAD = 'ahead';
export const PACE_HOT = 'hot';
export const PACE_UNDER = 'under';
export const PACE_LOCKED = 'locked';

export const CLASS_STALE = 'plan-stale';
export const CLASS_AHEAD = 'plan-ahead';
export const CLASS_HOT = 'plan-hot';
export const CLASS_UNDER = 'plan-under';
export const CLASS_LOCKED = 'plan-locked';
export const CLASS_EXHAUSTED = 'plan-exhausted';
export const CLASS_OPEN = 'plan-open';
export const OPEN_USED_PERCENT = 1;

const SERVED_BAND: Record<string, string> = {
  hot: PACE_HOT,
  ahead: PACE_AHEAD,
  ok: PACE_OK,
  under: PACE_UNDER,
  locked: PACE_LOCKED,
  exhausted: PACE_HOT,
};

export function paceClassName(pace: string): string {
  if (pace === PACE_HOT) return CLASS_HOT;
  if (pace === PACE_AHEAD) return CLASS_AHEAD;
  if (pace === PACE_LOCKED) return CLASS_LOCKED;
  if (pace === PACE_UNDER) return CLASS_UNDER;
  return '';
}

export function paceClassForBand(band: string | null | undefined): string | null {
  const served = typeof band === 'string' ? band.trim() : '';
  if (!served) return null;
  const pace = SERVED_BAND[served];
  return pace === undefined ? null : paceClassName(pace);
}

export function isRockBottomRemaining(remaining: number | null | undefined): boolean {
  return typeof remaining === 'number' && Number.isFinite(remaining) && remaining <= 0;
}

export function isUntouchedUsage(used: number | null | undefined): boolean {
  return typeof used === 'number' && Number.isFinite(used) && used < OPEN_USED_PERCENT;
}

// providerIsStale is the panel's last-known paint. stale_at is a deadline the
// panel compares with its own clock; the served blob does not move as time passes.
export function providerIsStale(
  backend: { status?: string; stale?: boolean; stale_at?: string },
  disconnected: boolean,
  now: number,
): boolean {
  if (disconnected || backend.status !== 'available' || backend.stale) return true;
  if (!backend.stale_at) return false;
  const deadline = Date.parse(backend.stale_at);
  return Number.isFinite(deadline) && now >= deadline;
}

export function readingWindow(w: PlanWindow, stale: boolean): PlanWindow {
  if (!stale || w.band) return w;
  let latest: PlanHistoryPoint | undefined;
  for (const point of Array.isArray(w.history) ? w.history : []) {
    if (!point || !Number.isFinite(Date.parse(point.at))) continue;
    if (!latest || Date.parse(point.at) > Date.parse(latest.at)) latest = point;
  }
  return latest && latest.remaining_percent === w.remaining_percent && paceClassForBand(latest.band) !== null
    ? { ...w, band: latest.band }
    : w;
}

export function paceOfWindow(w: PlanWindow): string {
  const served = typeof w.band === 'string' ? w.band.trim() : '';
  if (!served) return '';
  return SERVED_BAND[served] ?? '';
}

// servedPacePercent is the meter's expected used percent for the window (where the
// bar's chevron sits), or null when the meter served none.
export function servedPacePercent(w: PlanWindow): number | null {
  const p = w.pace_percent;
  return typeof p === 'number' && Number.isFinite(p) ? Math.min(100, Math.max(0, p)) : null;
}

export function formatWindow(w: PlanWindow) {
  const remaining = typeof w.remaining_percent === 'number' ? w.remaining_percent : null;
  const used = usedPercentOf(w);
  const pace = paceOfWindow(w);
  const paceClass = paceClassName(pace);
  const parts: string[] = [];
  if (paceClass) parts.push(paceClass);
  if (isRockBottomRemaining(remaining)) {
    parts.push(CLASS_EXHAUSTED);
  } else if (isUntouchedUsage(used) && paceClass !== CLASS_UNDER && paceClass !== CLASS_LOCKED) {
    parts.push(CLASS_OPEN);
  }
  return {
    pace,
    paceClass,
    remainingPercent: remaining,
    usedPercent: used,
    pacePercent: servedPacePercent(w),
    className: parts.join(' '),
  };
}
