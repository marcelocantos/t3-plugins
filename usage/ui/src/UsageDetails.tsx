// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import { BurnChart } from './BurnChart';
import { ProviderMark } from './companyMark';
import { humanDuration, pct, rolloverCell } from './format';
import { CLASS_EXHAUSTED, formatWindow, paceClassForBand, providerIsStale } from './pace';
import { usedPercentOf, type PlanBackend, type PoolMemberWindow } from './types';

// A pool's burn cell lists each member account's own reading of the window.
function PoolMembers({ members }: { members: PoolMemberWindow[] }) {
  return (
    <span className="usage-pool-members">
      {members.map((m, i) => {
        const paint = [paceClassForBand(m.band) || '', m.state === 'exhausted' ? CLASS_EXHAUSTED : ''].join(' ').trim();
        return (
          <span key={`${m.provider}-${i}`} className="usage-pool-member" title={m.label}>
            <span className="usage-pool-badge">{m.badge || m.label}</span>{' '}
            <span className={`plan-avail ${paint}`}>{pct(m.used_percent)}</span>
          </span>
        );
      })}
    </span>
  );
}

// The provider's name, as the meter serves it.
export function providerLabel(backend: PlanBackend, fallback = 'Provider'): string {
  return backend.label || fallback;
}

export function BackendMark({ backend }: { backend: PlanBackend }) {
  return (
    <ProviderMark
      company={backend.company}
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
                const paint = win ? formatWindow(win).className : '';
                const readable = win && usedPercentOf(win) !== null && win.status !== 'unavailable';
                return (
                  <tr key={i} data-provider={backend.provider} className={stale ? 'usage-detail-stale' : ''}>
                    {i === 0 && (
                      <th scope="rowgroup" rowSpan={windows.length} title={label}>
                        <BackendMark backend={backend} />
                        <span className="usage-sr-only">{label}</span>
                      </th>
                    )}
                    <th scope="row">{win ? win.label || '—' : '—'}</th>
                    <td className={`plan-avail ${paint}`}>
                      {readable ? pct(usedPercentOf(win)) : '—'}
                      {stale && readable && <span className="usage-detail-state">last known</span>}
                    </td>
                    <td className="usage-detail-rollover">{win ? rolloverCell(win.resets_at, now) : '—'}</td>
                    <td className={`plan-burn ${paint}`}>
                      {win?.pool_members?.length ? (
                        <PoolMembers members={win.pool_members} />
                      ) : readable ? (
                        <BurnChart window={win} />
                      ) : (
                        <span className="usage-note">No reading</span>
                      )}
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
