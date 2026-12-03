// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import type { PlanWindow } from './types';

export const SESSION_LIMIT_SECONDS = 5 * 60 * 60;
export const WEEKLY_LIMIT_SECONDS = 7 * 24 * 60 * 60;
export const MONTHLY_LIMIT_SECONDS = 30 * 24 * 60 * 60;

export function limitSecondsFor(w: PlanWindow): number | null {
  const published = w.limit_window_seconds;
  if (typeof published === 'number' && Number.isFinite(published) && published > 0) {
    return published;
  }
  const n = String(w.name || '').toLowerCase();
  if (n === 'session') return SESSION_LIMIT_SECONDS;
  if (n === 'weekly' || n === 'weekly_model') return WEEKLY_LIMIT_SECONDS;
  if (n === 'monthly' || n === 'api') return MONTHLY_LIMIT_SECONDS;
  return null;
}
