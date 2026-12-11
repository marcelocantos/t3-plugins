// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import { BurnChart } from './BurnChart';
import { ProviderMark } from './companyMark';
import { humanDuration, pct, rolloverCell, windowLabel } from './format';
import { formatWindow, providerIsStale, readingWindow } from './pace';
import { usedPercentOf, type PlanBackend } from './types';

export const providerNames: Record<string, string> = {
  claude: 'Claude',
  codex: 'Codex',
  grok: 'Grok',
  cursor: 'Cursor',
  antigravity: 'Antigravity',
};

// The provider's name as T3 shows it, falling back for a backend whose cache
// the meter has not read since it started.
export function providerLabel(backend: PlanBackend, fallback = 'Provider'): string {
  const provider = backend.provider || '';
  return backend.display_name || providerNames[provider] || provider || fallback;
}

export function BackendMark({ backend }: { backend: PlanBackend }) {
  return (
    <ProviderMark
      driver={backend.driver}
      provider={backend.provider}
      badge={backend.badge}
      accentColor={backend.accent_color}
    />
  );
}

export function UsageDetails({ backends, disconnected, now }: { backends: PlanBackend[]; disconnected: boolean; now: number }) {
  return (
    <div className="usage-details">
      <table className="plan-tip-table usage-details-table" aria-label="Provider usage details">
        <thead>
          <tr>
            <th aria-label="Provider" />
            <th scope="col">Window</th>
            <th scope="col">Usage</th>
            <th scope="col">Rollover</th>
            <th scope="col">Burn</th>
          </tr>
        </thead>
        {backends.map((backend, index) => {
          const stale = providerIsStale(backend, disconnected, now);
          const windows = backend.windows?.length ? backend.windows : [null];
          const label = providerLabel(backend);
          return (
            <tbody key={`${backend.provider}-${index}`} aria-label={label}>
              {windows.map((win, i) => {
                const reading = win && readingWindow(win, stale);
                const paint = reading ? formatWindow(reading).className : '';
                const readable = reading && usedPercentOf(reading) !== null && reading.status !== 'unavailable';
                return (
                  <tr key={i} data-provider={backend.provider} className={stale ? 'usage-detail-stale' : ''}>
                    {i === 0 && (
                      <th scope="rowgroup" rowSpan={windows.length} title={label}>
                        <BackendMark backend={backend} />
                        <span className="usage-sr-only">{label}</span>
                      </th>
                    )}
                    <th scope="row">{win ? windowLabel(win.name || '', win.model) : '—'}</th>
                    <td className={`plan-avail ${paint}`}>
                      {readable ? pct(usedPercentOf(reading)) : '—'}
                      {stale && readable && <span className="usage-detail-state">last known</span>}
                    </td>
                    <td className="usage-detail-rollover">{win ? rolloverCell(win.resets_at, now) : '—'}</td>
                    <td className={`plan-burn ${paint}`}>
                      {readable ? <BurnChart window={reading} /> : <span className="usage-note">No reading</span>}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          );
        })}
      </table>
      {backends.map((backend, index) => {
        const at = Date.parse(backend.success_at || '');
        const stale = providerIsStale(backend, disconnected, now);
        const label = providerLabel(backend, 'provider');
        return (
          <div className="usage-detail-note" key={`${backend.provider}-${index}`}>
            <span>{label}: </span>
            {stale && <span>{backend.windows?.length ? 'last known' : 'no reading'} · </span>}
            {Number.isFinite(at) && (
              <span>observed {now - at < 60_000 ? 'just now' : `${humanDuration((now - at) / 1000)} ago`}</span>
            )}
            {backend.reason && <span>{Number.isFinite(at) ? ' · ' : ''}{backend.reason}</span>}
          </div>
        );
      })}
    </div>
  );
}
