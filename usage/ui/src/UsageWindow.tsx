// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import { formatWindow } from './pace';
import type { PlanWindow } from './types';

// One bar. Every look comes from the meter's served state, label and pace_percent;
// docs/usage-states.md specifies each state's drawing. A stale reading is the last
// known one: its band colour at half strength, no outline. The marker stays: pace
// follows the clock, not the reading.
export function UsageWindow({ window: win }: { window: PlanWindow }) {
  const paint = formatWindow(win);
  const used = paint.usedPercent;
  const readable = paint.state !== 'missing' && used !== null && win.status !== 'unavailable';
  const label = win.label || 'Usage';
  const pace = paint.pacePercent;
  return (
    <div className={`plan-win ${readable ? paint.className : 'plan-nodata'} ${readable && !paint.pace ? 'plan-no-band' : ''}`}>
      <div className="plan-track" title={readable && !paint.pace ? 'No usage band supplied' : undefined}>
        <div
          className="plan-bar"
          role={readable ? 'meter' : undefined}
          aria-label={`${label} usage`}
          aria-valuemin={readable ? 0 : undefined}
          aria-valuemax={readable ? 100 : undefined}
          aria-valuenow={readable ? used! : undefined}
        >
          {readable && paint.state !== 'exhausted' && <span className="plan-bar-fill" style={{ width: `${used}%` }} />}
        </div>
        {readable && pace !== null && (
          <span className="plan-tri" style={{ left: `${pace}%` }} title="On pace: the meter's expected usage by now" />
        )}
      </div>
      <span className="usage-window-label" title={label}>{label}</span>
    </div>
  );
}
