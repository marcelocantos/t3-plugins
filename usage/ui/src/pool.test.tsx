// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import { expect, test } from 'bun:test';
import { detailBackends, stripBackends, type PlanSnapshot } from './types';

const snapshot: PlanSnapshot = {
  backends: [{ provider: 'claude' }, { provider: 'claudeAgent2' }, { provider: 'codex' }],
  pools: [{ provider: 'pool:claudeAgent', members: ['claude', 'claudeAgent2'] }],
};

test('the strip draws every account even when the meter also serves a pool', () => {
  expect(stripBackends(snapshot).map((b) => b.provider)).toEqual(['claude', 'claudeAgent2', 'codex']);
});

test('the details list every account even when the meter also serves a pool', () => {
  expect(detailBackends(snapshot).map((b) => b.provider)).toEqual(['claude', 'claudeAgent2', 'codex']);
});

test('an older meter without pools draws every account', () => {
  expect(stripBackends({ backends: snapshot.backends }).map((b) => b.provider)).toEqual(['claude', 'claudeAgent2', 'codex']);
});
