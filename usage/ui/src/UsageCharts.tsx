// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import { BurnChart } from './BurnChart';
import { CompanyMark } from './companyMark';
import { pct, rolloverCell, windowLabel } from './format';
import { formatWindow, providerIsStale, readingWindow } from './pace';
import { usedPercentOf, type PlanBackend } from './types';
import { providerNames } from './UsageDetails';

// Served band names as the owner reads them on a chart heading.
const bandWords: Record<string, string> = {
  ok: 'on pace',
  ahead: 'ahead of pace',
  hot: 'hot',
  under: 'behind pace',
  locked: 'far behind pace',
  exhausted: 'exhausted',
};

function signedPoints(v: number): string {
  const r = Math.round(v);
  return `${r > 0 ? '+' : ''}${r}`;
}

// The full-width chart view (?charts): one large burn chart per window, stacked.
export function UsageCharts({ backends, disconnected, now }: { backends: PlanBackend[]; disconnected: boolean; now: number }) {
  return (
    <div className="usage-charts">
      {backends.map((backend, index) => {
        const stale = providerIsStale(backend, disconnected, now);
        const label = providerNames[backend.provider || ''] || backend.provider || 'Provider';
        const windows = backend.windows || [];
        if (!windows.length) {
          return (
            <section key={`${backend.provider}-${index}`} className="usage-chart usage-detail-stale" aria-label={label}>
              <header className="usage-chart-head">
                <CompanyMark provider={backend.provider} />
                <span className="usage-chart-provider">{label}</span>
                <span className="usage-note">{backend.reason || 'No reading'}</span>
              </header>
            </section>
          );
        }
        return windows.map((win, i) => {
          const reading = readingWindow(win, stale);
          const paint = formatWindow(reading);
          const used = usedPercentOf(reading);
          const readable = used !== null && reading.status !== 'unavailable';
          const band = typeof reading.band === 'string' ? reading.band : '';
          const gap = typeof win.gap_percent === 'number' && Number.isFinite(win.gap_percent) ? win.gap_percent : null;
          const name = windowLabel(win.name || '', win.model);
          return (
            <section
              key={`${backend.provider}-${index}-${i}`}
              className={`usage-chart ${stale ? 'usage-detail-stale' : ''}`}
              aria-label={`${label} ${name}`}
            >
              <header className="usage-chart-head">
                <CompanyMark provider={backend.provider} />
                <span className="usage-chart-provider">{label}</span>
                <span className="usage-chart-window">{name}</span>
                <span className={`usage-chart-used ${paint.className}`}>{readable ? pct(used) : '—'}</span>
                {band && <span className={`usage-chart-band ${paint.className}`}>{bandWords[band] || band}</span>}
                {paint.pacePercent !== null && (
                  <span className="usage-chart-meta">
                    pace {pct(paint.pacePercent)}
                    {gap !== null && ` · gap ${signedPoints(gap)} pts`}
                  </span>
                )}
                <span className="usage-chart-meta">resets {rolloverCell(win.resets_at, now)}</span>
                {stale && <span className="usage-chart-meta">last known{backend.reason ? ` · ${backend.reason}` : ''}</span>}
              </header>
              <div className={`plan-burn usage-chart-plot ${paint.className}`}>
                {readable ? <BurnChart window={reading} /> : <span className="usage-note">No reading</span>}
              </div>
            </section>
          );
        });
      })}
    </div>
  );
}
