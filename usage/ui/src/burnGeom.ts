// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import { paceClassForBand } from './pace';
import { limitSecondsFor } from './windowGeom';
import type { PlanHistoryPoint, PlanWindow } from './types';

export const BURN_WIDTH = 100;
export const BURN_HEIGHT = 32;
export const BURN_MARK_OK_CLASS = 'plan-burn-ok';

export type BurnPoint = { x: number; y: number };
export type BurnPaths = { line: string; points: BurnPoint[] };
export type BurnStop = { offset: number; className: string };

function clamp(v: number, lo: number, hi: number): number {
  if (v < lo) return lo;
  if (v > hi) return hi;
  return v;
}

function round(n: number): string {
  return (Math.round(n * 10) / 10).toString();
}

export function periodBounds(w: PlanWindow): { start: number; end: number } | null {
  const resets = w.resets_at;
  if (!resets) return null;
  const end = Date.parse(resets);
  if (Number.isNaN(end)) return null;
  const limitSec = limitSecondsFor(w);
  if (limitSec == null) return null;
  return { start: end - limitSec * 1000, end };
}

export function historyPoints(w: PlanWindow): PlanHistoryPoint[] {
  const raw = w.history;
  if (!Array.isArray(raw) || raw.length === 0) return [];
  const out: PlanHistoryPoint[] = [];
  for (const p of raw) {
    if (!p || typeof p.at !== 'string') continue;
    if (typeof p.remaining_percent !== 'number' || !Number.isFinite(p.remaining_percent)) continue;
    if (Number.isNaN(Date.parse(p.at))) continue;
    const point: PlanHistoryPoint = { at: p.at, remaining_percent: clamp(p.remaining_percent, 0, 100) };
    if (typeof p.band === 'string' && p.band) point.band = p.band;
    out.push(point);
  }
  return out;
}

export function burnPoints(w: PlanWindow): BurnPoint[] {
  const period = periodBounds(w);
  const samples = historyPoints(w);
  if (!period || !samples.length) return [];
  const span = period.end - period.start;
  if (!(span > 0)) return [];
  return samples.map((p) => {
    const at = Date.parse(p.at);
    const x = clamp((100 * (at - period.start)) / span, 0, BURN_WIDTH);
    const used = 100 - clamp(p.remaining_percent, 0, 100);
    const y = BURN_HEIGHT - (BURN_HEIGHT * used) / 100;
    return { x, y };
  });
}

function xColumn(x: number, columns: number): number {
  if (x >= BURN_WIDTH) return columns - 1;
  if (x <= 0) return 0;
  return Math.min(columns - 1, Math.floor((x / BURN_WIDTH) * columns));
}

export function pixelColumns<T extends BurnPoint>(points: T[], pixelWidth = BURN_WIDTH): T[] {
  if (points.length <= 1) return points.slice();
  const columns = Math.max(1, Math.round(pixelWidth) || BURN_WIDTH);
  const ordered = points.map((p, i) => ({ p, i })).sort((a, b) => a.p.x - b.p.x || a.i - b.i);
  const out: T[] = [];
  let col = -1;
  let bucket: T[] = [];
  const flush = (lastBucket: boolean) => {
    if (!bucket.length) return;
    let lo = bucket[0];
    let hi = bucket[0];
    let later = bucket[0];
    for (const p of bucket) {
      if (p.y < lo.y) lo = p;
      if (p.y > hi.y) hi = p;
      if (p.x >= later.x) later = p;
    }
    const first = lo.x <= hi.x ? lo : hi;
    const second = first === lo ? hi : lo;
    if (lo.y === hi.y) {
      out.push(lastBucket ? later : first);
    } else {
      out.push(first);
      out.push(second);
      if (lastBucket && later !== first && later !== second) out.push(later);
    }
    bucket = [];
  };
  for (const { p } of ordered) {
    const c = xColumn(p.x, columns);
    if (c !== col) {
      flush(false);
      col = c;
    }
    bucket.push(p);
  }
  flush(true);
  return out;
}

export function burnPaths(w: PlanWindow, pixelWidth = BURN_WIDTH): BurnPaths | null {
  const points = pixelColumns(burnPoints(w), pixelWidth);
  if (!points.length) return null;
  const y0 = points[0].y;
  if (points.every((p) => p.y === y0)) return null;
  const line = points.map((p, i) => `${i === 0 ? 'M' : 'L'}${round(p.x)},${round(p.y)}`).join(' ');
  return { line, points };
}

export function currentMark(w: PlanWindow): string | null {
  const points = burnPoints(w);
  if (!points.length) return null;
  const last = points[points.length - 1];
  return `M${round(last.x)},${round(last.y)} L${round(last.x)},${round(last.y)}`;
}

export function currentMarkClass(w: PlanWindow): string | null {
  const samples = historyPoints(w);
  const points = burnPoints(w);
  if (!points.length || points.length !== samples.length) return null;
  const c = paceClassForBand(samples[samples.length - 1].band);
  if (c === null) return null;
  return c || BURN_MARK_OK_CLASS;
}

export function paceLine(w: PlanWindow): string | null {
  const period = periodBounds(w);
  if (!period) return null;
  const p = w.burn_profile;
  if (
    !p ||
    p.fallback ||
    p.windows < 3 ||
    !Array.isArray(p.weekday_shares) ||
    p.weekday_shares.length !== 7 ||
    p.weekday_shares.some((n) => typeof n !== 'number' || !Number.isFinite(n) || n < 0)
  ) {
    return `M0,${BURN_HEIGHT} L${BURN_WIDTH},0`;
  }
  const span = period.end - period.start;
  let denom = 0;
  let cursor = period.start;
  while (cursor < period.end) {
    const next = Math.min(period.end, Math.floor(cursor / 86400000) * 86400000 + 86400000);
    denom += (p.weekday_shares[new Date(cursor).getUTCDay()] * (next - cursor)) / 86400000;
    cursor = next;
  }
  if (!(denom > 0)) return `M0,${BURN_HEIGHT} L${BURN_WIDTH},0`;
  let used = 0;
  const path = [`M0,${BURN_HEIGHT}`];
  cursor = period.start;
  while (cursor < period.end) {
    const next = Math.min(period.end, Math.floor(cursor / 86400000) * 86400000 + 86400000);
    used += (p.weekday_shares[new Date(cursor).getUTCDay()] * (next - cursor)) / 86400000;
    path.push(`L${round(((next - period.start) / span) * BURN_WIDTH)},${round(BURN_HEIGHT * (1 - used / denom))}`);
    cursor = next;
  }
  path[path.length - 1] = `L${BURN_WIDTH},0`;
  return path.join(' ');
}

export function burnStops(w: PlanWindow, pixelWidth = BURN_WIDTH): BurnStop[] {
  const samples = historyPoints(w);
  const points = burnPoints(w);
  if (!points.length || points.length !== samples.length) return [];
  const classes = samples.map((p) => paceClassForBand(p.band));
  if (!classes.some((c) => c !== null)) return [];
  const columns = Math.max(1, Math.round(pixelWidth) || BURN_WIDTH);
  const ordered = points.map((p, i) => ({ p, i })).sort((a, b) => a.p.x - b.p.x || a.i - b.i);
  const stops: BurnStop[] = [];
  let last: string | null = null;
  let col = -1;
  let pending: BurnStop | null = null;
  const emit = () => {
    if (!pending) return;
    stops.push(pending);
    pending = null;
  };
  for (const { p, i } of ordered) {
    const c: string | null = classes[i] ?? last;
    if (c === null) continue;
    last = c;
    const next = xColumn(p.x, columns);
    if (next !== col) emit();
    col = next;
    pending = { offset: clamp(p.x / BURN_WIDTH, 0, 1), className: c };
  }
  emit();
  return stops;
}

export type BurnHover = { at: number; usedPercent: number; x: number; paceClass: string | null };

// The reading in force at `fraction` of the period: the newest sample at or before that
// moment, clamped to the span the samples cover (no reading exists outside it).
export function burnHoverAt(w: PlanWindow, fraction: number): BurnHover | null {
  const period = periodBounds(w);
  const span = period ? period.end - period.start : 0;
  if (!period || !(span > 0)) return null;
  const samples = historyPoints(w)
    .map((p) => ({
      at: clamp(Date.parse(p.at), period.start, period.end),
      remaining: p.remaining_percent,
      band: p.band,
    }))
    .sort((a, b) => a.at - b.at);
  if (!samples.length) return null;
  const at = clamp(period.start + clamp(fraction, 0, 1) * span, samples[0].at, samples[samples.length - 1].at);
  let reading = samples[0];
  for (const s of samples) {
    if (s.at > at) break;
    reading = s;
  }
  const pace = paceClassForBand(reading.band);
  return {
    at,
    usedPercent: 100 - reading.remaining,
    x: (BURN_WIDTH * (at - period.start)) / span,
    paceClass: pace === null ? null : pace || BURN_MARK_OK_CLASS,
  };
}
