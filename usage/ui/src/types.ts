// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

export type PlanHistoryPoint = {
  at: string;
  remaining_percent: number;
  band?: string;
};

// One point on the meter's served expected-used curve for a window's period.
export type PacePoint = {
  at: string;
  used_percent: number;
};

export type PlanWindow = {
  band?: string | null;
  pressure?: number | null;
  provider?: string;
  name?: string;
  model?: string | null;
  remaining_percent?: number | null;
  used_percent?: number | null;
  resets_at?: string | null;
  limit_window_seconds?: number | null;
  status?: string;
  history?: PlanHistoryPoint[] | null;
  // Pace is computed by the meter, never here: pace_percent is the expected used
  // percent at the snapshot's computed_at, gap_percent is pace minus used
  // (positive = behind), and pace_line is the expected-used curve (the dashed line).
  pace_percent?: number | null;
  gap_percent?: number | null;
  pace_basis?: string | null;
  pace_line?: PacePoint[] | null;
  // Presentation is decided by the meter (usage/present.go), never here. state is
  // exhausted, normal or missing; label is the window's name, short_label its
  // one-character form, group the family it shares with a neighbour.
  state?: 'exhausted' | 'normal' | 'missing';
  label?: string;
  short_label?: string;
  group?: string;
  // Set only on a pool's window (usage/pool.go): each member account's own reading.
  pool_members?: PoolMemberWindow[] | null;
};

export type PoolMemberWindow = {
  provider?: string;
  label?: string;
  badge?: string;
  accent_color?: string;
  used_percent?: number | null;
  band?: string | null;
  resets_at?: string | null;
  state?: 'exhausted' | 'normal' | 'missing';
};

export type PlanBackend = {
  provider?: string;
  // T3 Code's provider instance, from its latest cache. badge is the text T3
  // draws on the instance's icon; empty means no badge.
  display_name?: string;
  driver?: string;
  instance_id?: string;
  accent_color?: string;
  badge?: string;
  // The provider's name and the company of its mark, both served.
  label?: string;
  company?: string;
  status?: string;
  reason?: string;
  stale?: boolean;
  plan_type?: string;
  fetched_at?: string;
  success_at?: string;
  stale_at?: string;
  attempted_at?: string;
  next_attempt_at?: string;
  windows?: PlanWindow[];
};

export type PlanSnapshot = {
  at?: string;
  computed_at?: string;
  pending?: boolean;
  error?: string;
  backends?: PlanBackend[];
  // Accounts of one driver served as one allowance; members are backend provider ids.
  pools?: PlanPool[];
};

export type PlanPool = PlanBackend & { members?: string[] };

// stripBackends puts each served pool where its first member account would be
// and drops the members from the strip. detailBackends lists each pool followed
// by its member accounts, so the details keep per-account rows.
function poolOrder(snapshot: PlanSnapshot | undefined, keepMembers: boolean): PlanBackend[] {
  const backends = snapshot?.backends || [];
  const pools = (snapshot?.pools || []).filter((p) => Array.isArray(p.members) && p.members.length > 1);
  const poolOf = new Map<string, PlanPool>();
  for (const pool of pools) for (const id of pool.members || []) poolOf.set(id, pool);
  const out: PlanBackend[] = [];
  const placed = new Set<PlanPool>();
  for (const backend of backends) {
    const pool = backend.provider ? poolOf.get(backend.provider) : undefined;
    if (!pool) {
      out.push(backend);
      continue;
    }
    if (!placed.has(pool)) {
      placed.add(pool);
      out.push(pool);
      if (keepMembers) {
        for (const id of pool.members || []) {
          const member = backends.find((b) => b.provider === id);
          if (member) out.push(member);
        }
      }
    }
  }
  return out;
}

export function stripBackends(snapshot: PlanSnapshot | undefined): PlanBackend[] {
  return poolOrder(snapshot, false);
}

export function detailBackends(snapshot: PlanSnapshot | undefined): PlanBackend[] {
  return poolOrder(snapshot, true);
}

// The meter serves used_percent whenever it knows either percentage.
export function usedPercentOf(w: { used_percent?: number | null }): number | null {
  const used = w.used_percent;
  return typeof used === 'number' && Number.isFinite(used) ? Math.min(100, Math.max(0, used)) : null;
}
