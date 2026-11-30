// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

import { useId, useLayoutEffect, useRef, useState } from 'react';
import { burnPaths, burnStops, currentMark, currentMarkClass, paceLine, BURN_HEIGHT, BURN_WIDTH } from './burnGeom';
import type { PlanWindow } from './types';

export function BurnChart(props: { window: PlanWindow }) {
  const svgRef = useRef<SVGSVGElement>(null);
  const [pixelWidth, setPixelWidth] = useState(0);
  useLayoutEffect(() => {
    const el = svgRef.current;
    if (!el) return;
    const read = () => {
      const w = el.clientWidth;
      setPixelWidth((prev) => (prev === w ? prev : w));
    };
    read();
    if (typeof ResizeObserver === 'undefined') return;
    const ro = new ResizeObserver(read);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const width = pixelWidth > 0 ? pixelWidth : BURN_WIDTH;
  const spec = burnPaths(props.window, width);
  const mark = currentMark(props.window);
  const markClass = currentMarkClass(props.window);
  const pace = paceLine(props.window);
  const stops = spec ? burnStops(props.window, width) : [];
  const gradId = 'plan-burn-grad-' + useId().replace(/[^A-Za-z0-9_-]/g, '');
  const paint = stops.length ? `url(#${gradId})` : undefined;

  return (
    <svg
      ref={svgRef}
      className="plan-burn-svg"
      viewBox={`0 0 ${BURN_WIDTH} ${BURN_HEIGHT}`}
      preserveAspectRatio="none"
      aria-hidden="true"
    >
      {stops.length ? (
        <defs>
          <linearGradient id={gradId} gradientUnits="userSpaceOnUse" x1="0" y1="0" x2={BURN_WIDTH} y2="0">
            {stops.map((st, i) => (
              <stop key={i} offset={st.offset} className={('plan-burn-stop ' + st.className).trim()} />
            ))}
          </linearGradient>
        </defs>
      ) : null}
      <rect className="plan-burn-plot" x="0" y="0" width={BURN_WIDTH} height={BURN_HEIGHT} />
      {pace ? <path className="plan-burn-pace" d={pace} /> : null}
      {spec ? <path className="plan-burn-line" d={spec.line} style={paint ? { stroke: paint } : undefined} /> : null}
      {mark ? <path className={('plan-burn-now ' + (markClass ?? '')).trim()} d={mark} /> : null}
    </svg>
  );
}
