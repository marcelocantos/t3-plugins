// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

const SECONDS_PER_MINUTE = 60;
const MINUTES_PER_HOUR = 60;
const HOURS_PER_DAY = 24;
const DAYS_PER_WEEK = 7;
const MINUTES_SPAN_CUTOFF = 90;
const DAYS_SPAN_CUTOFF_HOURS = 3 * HOURS_PER_DAY;
const NARROW_NBSP = '\u202f';

export function windowLabel(name: string, model?: string | null): string {
  const m = String(model || '').trim();
  if (m) return m;
  const n = String(name || '').toLowerCase();
  if (n === 'weekly') return 'week';
  if (n === 'monthly') return 'month';
  return n || 'window';
}

export function pct(v: number | null | undefined): string {
  return typeof v === 'number' ? `${Math.round(v)}%` : '—';
}

export function humanDuration(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  if (s < SECONDS_PER_MINUTE) return 'now';
  const totalMinutes = Math.floor(s / SECONDS_PER_MINUTE);
  const minutes = totalMinutes % MINUTES_PER_HOUR;
  const totalHours = Math.floor(totalMinutes / MINUTES_PER_HOUR);
  const hours = totalHours % HOURS_PER_DAY;
  const days = Math.floor(totalHours / HOURS_PER_DAY);
  if (days > 0) return days + 'd' + (hours > 0 ? ` ${hours}h` : '');
  if (totalHours > 0) return totalHours + 'h' + (minutes > 0 ? String(minutes).padStart(2, '0') + 'm' : '');
  return totalMinutes + 'm';
}

function remainingSpan(ms: number): string {
  const minutes = ms / (SECONDS_PER_MINUTE * 1000);
  if (!Number.isFinite(minutes) || minutes <= 0) return '0m';
  if (minutes < MINUTES_SPAN_CUTOFF) return Math.max(1, Math.round(minutes)) + 'm';
  const hours = minutes / MINUTES_PER_HOUR;
  if (hours >= DAYS_SPAN_CUTOFF_HOURS) return Math.round(hours / HOURS_PER_DAY) + 'd';
  return Math.round(hours) + 'h';
}

function formatInstantParts(at: Date, opts: Intl.DateTimeFormatOptions): string {
  return new Intl.DateTimeFormat('en-GB', opts)
    .formatToParts(at)
    .map((part) => {
      if (part.type === 'literal' && part.value.replace(/[,\s]/g, '') === '') return NARROW_NBSP;
      if (part.type === 'month') return part.value.slice(0, 3);
      if (part.type === 'weekday') return part.value.slice(0, 2);
      return part.value;
    })
    .join('')
    .replace(',', '');
}

// Hover label for a burn chart: the time of day, plus the weekday for windows longer than a
// day, and the weekday and date for windows longer than a week. The date follows the viewer's
// locale (d/m or m/d); the rest keeps the panel's fixed en-GB style.
export function burnInstant(ms: number, windowSeconds: number | null, timeZone?: string, locale?: string): string {
  const day = HOURS_PER_DAY * MINUTES_PER_HOUR * SECONDS_PER_MINUTE;
  const seconds = windowSeconds ?? 0;
  const at = new Date(ms);
  const time = formatInstantParts(at, { timeZone, hour: '2-digit', minute: '2-digit', hour12: false });
  if (seconds <= day) return time;
  const weekday = formatInstantParts(at, { timeZone, weekday: 'short' });
  if (seconds <= DAYS_PER_WEEK * day) return `${weekday}${NARROW_NBSP}${time}`;
  const date = new Intl.DateTimeFormat(locale, { timeZone, day: 'numeric', month: 'numeric' }).format(at);
  return `${weekday}${NARROW_NBSP}${date}${NARROW_NBSP}${time}`;
}

export function rolloverCell(iso: string | null | undefined, nowMs: number, timeZone?: string): string {
  if (!iso) return '—';
  const at = new Date(iso);
  if (Number.isNaN(at.getTime())) return '—';
  const beyondAWeek =
    at.getTime() - nowMs >= DAYS_PER_WEEK * HOURS_PER_DAY * MINUTES_PER_HOUR * SECONDS_PER_MINUTE * 1000;
  const opts: Intl.DateTimeFormatOptions = beyondAWeek
    ? { timeZone, day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hour12: false }
    : { timeZone, weekday: 'short', hour: '2-digit', minute: '2-digit', hour12: false };
  try {
    return formatInstantParts(at, opts) + ' ' + remainingSpan(at.getTime() - nowMs);
  } catch {
    return '—';
  }
}
