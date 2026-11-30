// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import { BurnChart } from './BurnChart';
import { CompanyMark } from './companyMark';
import { humanDuration, pct, rolloverCell, windowLabel } from './format';
import { formatWindow, readingWindow } from './pace';
import { usedPercentOf, type PlanBackend } from './types';

export const providerNames: Record<string, string> = {
  claude: 'Claude',
  codex: 'Codex',
  grok: 'Grok',
  cursor: 'Cursor',
  antigravity: 'Antigravity',
};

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
          const stale = disconnected || !!backend.stale || backend.status !== 'available';
          const windows = backend.windows?.length ? backend.windows : [null];
          const label = providerNames[backend.provider || ''] || backend.provider || 'Provider';
          return (
            <tbody key={`${backend.provider}-${index}`} aria-label={label}>
              {windows.map((win, i) => {
                const reading = win && readingWindow(win, stale);
                const paint = reading ? formatWindow(reading, now).className : '';
                const readable = reading && usedPercentOf(reading) !== null && reading.status !== 'unavailable';
                return (
                  <tr key={i} data-provider={backend.provider} className={stale ? 'usage-detail-stale' : ''}>
                    {i === 0 && (
                      <th scope="rowgroup" rowSpan={windows.length} title={label}>
                        <CompanyMark provider={backend.provider} />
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
        const stale = disconnected || !!backend.stale || backend.status !== 'available';
        const label = providerNames[backend.provider || ''] || backend.provider || 'provider';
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
