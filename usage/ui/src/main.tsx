// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { providerIsStale } from './pace';
import { detailBackends, stripBackends, type PlanBackend, type PlanSnapshot } from './types';
import { UsageCharts } from './UsageCharts';
import { UsageWindow } from './UsageWindow';
import { BackendMark, providerLabel, UsageDetails } from './UsageDetails';
import './usage.css';

const REFRESH_MS = 30_000;
const FETCH_TIMEOUT_MS = 7_000;
const CLOCK_MS = 60_000;
const DETAILS_WIDTH = 620;
const DETAILS_MIN_HEIGHT = 240;
const DETAILS_MAX_HEIGHT = 820;
const DETAILS_ROW_HEIGHT = 36;
const DETAILS_NOTE_HEIGHT = 24;
const DETAILS_HEADER_HEIGHT = 64;

function Provider({ backend, disconnected, now }: { backend: PlanBackend; disconnected: boolean; now: number }) {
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
          <UsageWindow key={`${win.name}-${win.model}-${i}`} window={win} stale={stale} />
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

function App() {
  const [snapshot, setSnapshot] = useState<PlanSnapshot>();
  const [error, setError] = useState('');
  const [now, setNow] = useState(Date.now());
  const [inlineDetails, setInlineDetails] = useState(false);
  const [bridgeError, setBridgeError] = useState('');
  const bridge = useRef<MessagePort | null>(null);
  const surfaceId = useRef<string | undefined>(undefined);
  const popupOpen = useRef(false);
  const pointerInside = useRef(false);
  const supportsHover = useRef(false);
  const suppressHover = useRef(false);
  const sizeObserver = useRef<ResizeObserver | null>(null);
  const params = new URLSearchParams(location.search);
  const details = params.has('details');
  const charts = params.has('charts');

  useEffect(() => {
    function receive(event: MessageEvent) {
      if (event.source !== parent || event.data?.type !== 't3.bridge.init' || event.data.version !== 1 || !event.ports[0]) {
        return;
      }
      bridge.current?.close();
      sizeObserver.current?.disconnect();
      bridge.current = event.ports[0];
      surfaceId.current = event.data.surfaceId;
      supportsHover.current = Array.isArray(event.data.features) && event.data.features.includes('surface.hover');
      popupOpen.current = false;
      bridge.current.onmessage = ({ data }) => {
        if (data.type === 'surface.closed' && data.surfaceId === 'usage-details') {
          popupOpen.current = false;
          suppressHover.current = pointerInside.current;
        }
        if (data.type === 'error') {
          popupOpen.current = false;
          setBridgeError(data.message || 'Could not open usage details');
        }
      };
      bridge.current.start();
      const panel = document.getElementById('plan-ticker');
      if (!details && panel && Array.isArray(event.data.features) && event.data.features.includes('panel.resize')) {
        let previousHeight: number | undefined;
        const reportSize = () => {
          const height = Math.min(800, Math.max(16, Math.ceil(panel.getBoundingClientRect().height)));
          if (height !== previousHeight) {
            previousHeight = height;
            bridge.current?.postMessage({ type: 'panel.resize', height });
          }
        };
        sizeObserver.current = new ResizeObserver(reportSize);
        sizeObserver.current.observe(panel);
        reportSize();
      }
    }
    window.addEventListener('message', receive);
    const dismiss = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      if (popupOpen.current || surfaceId.current) {
        bridge.current?.postMessage({ type: 'surface.close', surfaceId: surfaceId.current || 'usage-details' });
      }
      popupOpen.current = false;
      suppressHover.current = pointerInside.current;
      setInlineDetails(false);
    };
    window.addEventListener('keydown', dismiss);
    if (parent !== window) parent.postMessage({ type: 't3.bridge.hello' }, '*');
    return () => {
      window.removeEventListener('message', receive);
      window.removeEventListener('keydown', dismiss);
      sizeObserver.current?.disconnect();
      bridge.current?.close();
    };
  }, [details]);

  useEffect(() => {
    let disposed = false;
    let timer: ReturnType<typeof setTimeout>;
    let request: AbortController;
    async function refresh() {
      request = new AbortController();
      const timeout = setTimeout(() => request.abort(), FETCH_TIMEOUT_MS);
      try {
        const response = await fetch('./api/snapshot', { signal: request.signal, cache: 'no-store', credentials: 'omit' });
        const data: PlanSnapshot = await response.json();
        if (!response.ok || data.error) throw new Error(data.error || `Usage daemon returned HTTP ${response.status}`);
        if (!data.pending && !Array.isArray(data.backends)) throw new Error('Invalid usage snapshot');
        if (!disposed) {
          setSnapshot(data);
          setError('');
          setNow(Date.now());
        }
      } catch (cause) {
        if (!disposed) {
          setError(cause instanceof Error && cause.name !== 'AbortError' ? cause.message : 'Usage daemon is unreachable; retrying');
        }
      } finally {
        clearTimeout(timeout);
        if (!disposed) timer = setTimeout(refresh, REFRESH_MS);
      }
    }
    void refresh();
    const clock = setInterval(() => setNow(Date.now()), CLOCK_MS);
    const theme = matchMedia('(prefers-color-scheme: light)');
    const applyTheme = () => {
      document.documentElement.dataset.theme = theme.matches ? 'light' : 'dark';
    };
    applyTheme();
    theme.addEventListener('change', applyTheme);
    return () => {
      disposed = true;
      request?.abort();
      clearTimeout(timer);
      clearInterval(clock);
      theme.removeEventListener('change', applyTheme);
    };
  }, []);

  // The meter leaves out any provider the owner does not use; the panel draws what it serves.
  const backends = snapshot?.backends || [];
  // The strip draws each account pool once; the details list the pool, then its accounts.
  const strip = stripBackends(snapshot);
  const detailed = detailBackends(snapshot);

  const closeDetails = () => {
    bridge.current?.postMessage({ type: 'surface.close', surfaceId: surfaceId.current || 'usage-details' });
    popupOpen.current = false;
    setInlineDetails(false);
  };

  const openDetails = (element: HTMLElement, hover = false) => {
    if (details || charts || popupOpen.current || !snapshot) return;
    if (!bridge.current) {
      setInlineDetails(true);
      return;
    }
    popupOpen.current = true;
    setBridgeError('');
    const box = element.getBoundingClientRect();
    const rows = detailed.reduce((count, backend) => count + Math.max(1, backend.windows?.length || 0), 0);
    bridge.current.postMessage({
      type: 'surface.open',
      requestId: 'usage-details',
      surfaceId: 'usage-details',
      presentation: 'popover',
      placement: 'left-start',
      hover: hover && supportsHover.current,
      anchor: { x: box.x, y: box.y, width: box.width, height: box.height },
      size: {
        width: DETAILS_WIDTH,
        height: Math.min(
          DETAILS_MAX_HEIGHT,
          Math.max(DETAILS_MIN_HEIGHT, DETAILS_HEADER_HEIGHT + rows * DETAILS_ROW_HEIGHT + detailed.length * DETAILS_NOTE_HEIGHT),
        ),
      },
      content: { kind: 'web', path: '?details=1' },
    });
  };

  if (charts) {
    return (
      <main className="usage-charts-page">
        <UsageCharts backends={backends} disconnected={!!error} now={now} />
        {error && <p className="usage-error" role="status">{error}</p>}
      </main>
    );
  }

  if (details) {
    return (
      <main className="usage-detail-page">
        <UsageDetails backends={detailed} disconnected={!!error} now={now} />
        {error && <p className="usage-error" role="status">{error}</p>}
      </main>
    );
  }

  return (
    <main
      id="plan-ticker"
      className="usage-sidebar"
      tabIndex={0}
      aria-label="Usage; hover or focus for details"
      aria-haspopup="dialog"
      onPointerEnter={(event) => {
        pointerInside.current = true;
        if (!suppressHover.current) openDetails(event.currentTarget, event.pointerType !== 'touch');
      }}
      onPointerLeave={() => {
        pointerInside.current = false;
        suppressHover.current = false;
      }}
      onFocus={(event) => openDetails(event.currentTarget)}
      onKeyDown={(event) => {
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault();
          openDetails(event.currentTarget);
        }
      }}
    >
      {error && (
        <p className="usage-error" role="status" title={error}>
          {backends.length ? 'Last known · Usage daemon unavailable' : error}
        </p>
      )}
      {bridgeError && <p className="usage-error" role="status">{bridgeError}</p>}
      {!snapshot && !error && <p className="usage-note" role="status">Reading usage…</p>}
      {snapshot?.pending && <p className="usage-note" role="status">Waiting for first usage readings…</p>}
      {snapshot && !snapshot.pending && !backends.length && <p className="usage-note">No providers reported yet.</p>}
      {strip.map((backend, i) => (
        <Provider key={`${backend.provider}-${i}`} backend={backend} disconnected={!!error} now={now} />
      ))}
      {inlineDetails && (
        <div className="usage-local-popup" role="dialog" aria-label="Usage details" onPointerLeave={closeDetails}>
          <UsageDetails backends={detailed} disconnected={!!error} now={now} />
        </div>
      )}
    </main>
  );
}

createRoot(document.getElementById('root')!).render(<App />);
