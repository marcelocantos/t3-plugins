// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import { providerIsStale } from './pace';
import type { PlanBackend } from './types';
import { BackendMark, providerLabel } from './UsageDetails';
import { UsageWindow } from './UsageWindow';

// One provider on the strip. A stale provider's bars are dimmed by plan-stale here;
// the bars themselves do not know.
export function Provider({ backend, disconnected, now }: { backend: PlanBackend; disconnected: boolean; now: number }) {
  const label = providerLabel(backend);
  const windows = Array.isArray(backend.windows) ? backend.windows : [];
  const stale = providerIsStale(backend, disconnected, now);
  return (
    <section className={`plan-group ${stale ? 'plan-stale' : ''}`} aria-label={label}>
      <span className="plan-icon" title={label}>
        <BackendMark backend={backend} />
      </span>
      <div className="usage-windows">
        {windows.map((win, i) => (
          <UsageWindow key={`${win.name}-${win.model}-${i}`} window={win} />
        ))}
        {!windows.length && (
          <div className="plan-win plan-nodata">
            <div className="plan-track">
              <div className="plan-bar" aria-label="No usage reading" />
            </div>
            <span className="usage-window-label">—</span>
          </div>
        )}
      </div>
    </section>
  );
}
