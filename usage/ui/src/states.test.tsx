// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

// The panel draws every window state from the meter's served contract
// (usage/testdata/pace-contract.json). See docs/usage-states.md.

import { expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import contract from '../../testdata/pace-contract.json';
import { UsageWindow } from './UsageWindow';
import type { PlanSnapshot, PlanWindow } from './types';

const snapshot = contract as unknown as PlanSnapshot;
const fresh = snapshot.backends![0].windows!;
const byLabel = (label: string): PlanWindow => fresh.find((w) => w.label === label)!;
const html = (w: PlanWindow, stale = false) => renderToStaticMarkup(<UsageWindow window={w} stale={stale} />);
const markerAt = (markup: string) => /class="plan-tri" style="left:([0-9.]+)%"/.exec(markup)?.[1];

test('the marker sits at the meter\'s pace_percent, not at elapsed time', () => {
  const w = byLabel('Week');
  const at = Number(markerAt(html(w)));
  expect(w.pace_basis).toBe('profile');
  expect(at).toBeCloseTo(w.pace_percent!, 6);
  expect(Math.abs(at - (100 * 130) / 168)).toBeGreaterThan(10);
});

test('normal: filled to used, band colour, marker shown', () => {
  const markup = html(byLabel('Week'));
  expect(markup).toContain('width:60%');
  expect(markup).not.toContain('plan-exhausted');
  expect(markup).not.toContain('plan-nodata');
  expect(markerAt(markup)).toBeDefined();
});

test('exhausted: empty fill, exhausted outline, marker shown', () => {
  const markup = html(byLabel('Fable'));
  expect(markup).toContain('plan-exhausted');
  expect(markup).not.toContain('plan-bar-fill');
  expect(markerAt(markup)).toBeDefined();
});

test('a reading of 0% and of 0.3% still draws the divot, true to the number', () => {
  for (const label of ['Opus', 'Haiku']) {
    const w = byLabel(label);
    const markup = html(w);
    expect(markup).toContain('plan-bar-fill');
    expect(markup).toContain(`aria-valuenow="${w.used_percent}"`);
    expect(markup).not.toContain('plan-nodata');
  }
});

test('missing: hatched, no fill, no marker', () => {
  const markup = html(byLabel('Gone'));
  expect(markup).toContain('plan-nodata');
  expect(markup).not.toContain('plan-bar-fill');
  expect(markup).not.toContain('plan-tri');
});

test('stale: last known reading without a marker', () => {
  const markup = html(byLabel('Week'), true);
  expect(markup).toContain('plan-bar-fill');
  expect(markup).not.toContain('plan-tri');
});
