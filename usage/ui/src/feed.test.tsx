// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import { expect, test } from 'bun:test';
import { feedNote, refreshDelay } from './feed';

const computed = '2026-12-23T10:00:00Z';
const at = Date.parse(computed);
const backends = [{ provider: 'codex' }];

test('a starting meter says so, with the age of the figures it is showing', () => {
  const starting = { starting: true, computed_at: computed, backends };
  expect(feedNote(starting, false, at + 5_000)).toBe('Usage meter is starting…');
  expect(feedNote(starting, false, at + 3 * 3600_000)).toBe('Usage meter is starting · figures from 3h ago');
});

test('a starting meter with nothing persisted is not described as having no readings', () => {
  expect(feedNote({ starting: true, pending: true, computed_at: computed, backends: [] }, false, at)).toBe('Usage meter is starting…');
});

test('a meter that failed to replay says why, not just that it is starting', () => {
  const failed = { starting: true, replay_error: 'replay usage history: disk I/O error', computed_at: computed, backends };
  expect(feedNote(failed, false, at + 5_000)).toBe('Usage meter cannot start: replay usage history: disk I/O error');
  expect(feedNote({ ...failed, backends: [], pending: true }, false, at)).toBe('Usage meter cannot start: replay usage history: disk I/O error');
  expect(feedNote(failed, true, at)).toBeNull();
});

test('the note goes when the meter is ready, and yields to the error line when it is lost', () => {
  expect(feedNote({ computed_at: computed, backends }, false, at)).toBeNull();
  expect(feedNote({ pending: true, backends: [] }, false, at)).toBe('Waiting for first usage readings…');
  expect(feedNote({ backends: [] }, false, at)).toBe('No providers reported yet.');
  expect(feedNote({ starting: true, computed_at: computed, backends }, true, at)).toBeNull();
  expect(feedNote(undefined, true, at)).toBeNull();
});

test('the panel asks a starting meter again soon', () => {
  expect(refreshDelay({ starting: true })).toBeLessThan(refreshDelay({}));
});
