# usage

Standalone usage daemon and T3 Code sidebar plugin.

It continuously polls T3 Code's provider caches (`~/.t3/caches/*.json`) for every provider instance of
the Claude, Codex, Grok,
Cursor, and Antigravity, records every new reading into a local SQLite history database
(`~/.local/state/t3-usage/usage.sqlite`), and serves a pre-encoded snapshot, re-encoded when that
data changes and once a minute as pace moves with the clock:

- **T3 Code panel plugin** (`/plugins/t3` + `/plugins/t3/app/`), superseding T3's built-in Usage
  limits section (`"supersedes": ["usage"]`) with compact bars, on-pace chevrons, and hover
  burn-chart popovers. `?details` is the burn-chart table on its own; `?charts` is the full-width
  chart view (below).
- **Usage snapshot API** (`GET /api/plan-usage`), compatible with the Android usage widget over
  `jevons.canticode.com`.

**Antigravity limits come from the agy CLI.** T3 Code 0.9 stopped reading Antigravity limits
(upstream #43026: its probe called Google's internal quota APIs, which can get an account
flagged). While `~/.t3/caches/antigravity.json` carries no `usageLimits`, the daemon runs Google's
own CLI, `agy -p /usage`, every `--agy-interval` (default 5m; `0` disables) and records its rows as
the same Gem 5h / Gem Wk / 3P 5h / 3P Wk windows. If T3 publishes Antigravity limits again, the
cache wins and agy stays idle. `--agy` overrides the binary (default: `PATH`, then
`~/.local/bin/agy`).

## Provider instances

Every cache whose `driver` is `claudeAgent`, `codex`, `grok`, `cursor` or `antigravity` is an
instance to record, so a second account of a driver appears as soon as T3 writes its cache. A
driver's default instance (instance id equal to the driver) keeps the provider id its history has
always used (`claude`, `codex`, `grok`, `cursor`, `antigravity`); any other instance is stored under
its T3 `instanceId`, so renaming it in T3 does not split its history. Windows are mapped by driver.

Each served backend carries T3's presentation from the instance's latest cache: `display_name`,
`driver`, `instance_id`, `accent_color`, and `badge`, the text T3 draws on the instance's icon
(empty when T3 draws none; the meter never derives it). The panel picks the vendor mark from
`driver` and draws the badge on its corner, filled with `accent_color` when set.

## Account pools

When T3 runs two or more instances of a pooled driver (today only `claudeAgent`: the owner's two
Claude subscriptions), the snapshot also serves `pools`: one backend-shaped entry per driver, with
`provider` `pool:<driver>`, `label` such as `Claude pool`, `members` (the member backends'
provider ids, in served order) and pooled windows. A pooled window's `used_percent` and
`pace_percent` are the means of the members' served values (the accounts are the same plan, so
equal weights), and its band and pressure follow from those by the same rule as any window
(`PoolPace` in `pace.go`). It is exhausted only when every member is; `resets_at` is the earliest
member reset; `pool_members` carries each account's own used percent, band and reset. While the
pool is stale (any member unavailable or past its `stale_at`), its band and pressure are those of
the members' readings at the time they were taken, so the colour moves only when a reading does;
`pace_percent` and `gap_percent` still follow the clock. The member
backends are still served unchanged in `backends`, so consumers that ignore `pools` see no change.

The panel draws every served account on the strip and in the details, the same
list Jevons and the MX Console draw. A pool never replaces an account there.
Routing to whichever account has room, and moving threads off a hot account, are
pressgang's (`pressgang claude-pick`, `--claude-pooling`).

## Pace: one definition, computed here

The meter is the single source of truth for pace. "On pace" is the window's learned weekday burn
profile: the expected used percent at time t is the integral of the window's `weekday_shares`
over [period start, t] divided by the integral over the whole period, times 100, with UTC day
boundaries. The profile is used only when it is usable (not `fallback`, at least 3 learned
windows, 7 finite non-negative shares, positive integral over the period); otherwise expected
used is straight-line elapsed time. Session windows learn no profile, so they are straight-line,
and they never show `under` or `locked`.

`pressure` is `Pressure(used, expected)` (shrink prior k = 100) and `band` maps it: `hot` ≥ 1.0,
`ahead` ≥ 0.49, `under` ≤ −0.60, `locked` ≤ −1.50, else `ok`; an empty window is `exhausted`.
With no usable profile this is exactly the old straight-line band.

All of it lives in `pace.go`. `pace_source_test.go` fails if pace maths (logarithms, reads of the
weekday shares, weekday arithmetic, or pace/pressure/elapsed functions) appears in any other Go
file, and `ui/scripts/check-single-pace.ts` (run by `make test`) fails if the UI integrates the
profile or derives pace from elapsed time. Consumers (this panel, pressgang, the Android widget)
read served values and never recompute pace.

Each served window carries, in addition to the existing fields:

| Field | Meaning |
|---|---|
| `pace_percent` | Expected used percent at the snapshot's `computed_at` (null without a reset or known length). |
| `gap_percent` | `pace_percent` − `used_percent`; positive means behind pace. |
| `pace_basis` | `profile` or `elapsed`: which curve `pace_percent` follows. |
| `pace_line` | The expected-used curve for the whole period, `[{"at": RFC3339, "used_percent": x}]` at the period start, every UTC day boundary inside it, and the period end. The panel's dashed line draws it as given. |

`band` and `pressure` are computed at `computed_at` too (a top-level field), using the same
expected value. After a window's reset passes, it keeps the band of its last reading until a
reading opens the new period. The fields are additive; existing clients ignore them.

## Presentation: one definition, served

The meter also decides how a window and a provider are presented, in `present.go`: each
window carries `state` (`exhausted`, `normal`, `missing`), `label`, `short_label` and
`group`; each provider carries `label` and `company`; `used_percent` and
`remaining_percent` are both served whenever either is known. Surfaces draw these and keep no
name tables or thresholds. How each state looks, and the minimum fill, is in
[usage-states.md](usage-states.md). `testdata/pace-contract.json` is the served contract
the surfaces' tests draw (`UPDATE_CONTRACT=1 go test -run TestPaceContractFixture`).

## Snapshot

`GET /api/plan-usage` and the panel's `api/snapshot` write one JSON buffer. A request does not
read SQLite, build a snapshot, or encode JSON. The buffer is the same for every client. It is
replaced, atomically, when an ingested reading changes provider state or history, once at
startup when the daemon loads the database back into memory, and on the pace clock: every
`--pace-interval` (default one minute) the meter recomputes band, pressure, `pace_percent` and
`gap_percent` at the current time and re-encodes the buffer, because pace moves with the clock
even when no reading arrives. `computed_at` says when.

Band-change samples: history samples otherwise arrive about hourly, so a band that flips for 40
minutes would never reach the chart. At every ingest and every pace-clock tick, the meter
compares each window's band now with the band of that window in the provider's latest stored
sample. When they differ it records one extra `usage_history` sample: the provider's current
reading, with bands and pressure computed now and `"band_change": true`. That sample then is the
latest, so one band change yields one sample, not a stream. Band-change samples repeat the last
reading's usage, so burn-profile learning skips them, and history downsampling always keeps a
sample whose band differs from the one before it.

SQLite is the audit trail and the restart store. A restart reproduces the same snapshot from
the rows `RecordReading` already wrote.

The meter answers before that replay finishes. It keeps the served snapshot in the
`served_snapshot` table (written on a clean stop, and at least every 5 minutes for a crash), and
from the moment it listens it serves that copy with `"starting": true`; `computed_at` and
`stale_at` are the copy's own, so its age is visible. With no copy it serves an empty `pending`
snapshot, also `starting`. After the replay and one scan of T3's caches it publishes a computed
snapshot and the field goes away. If the replay fails the meter exits with the error, after
writing it to the persisted snapshot as `replay_error`: launchd starts the meter again, and each
life serves that copy, `starting` with the error on it, until a replay succeeds. The panel shows
the error. `launchd/install.sh` therefore waits for an answer without `starting` before it calls
an install good, and again before it calls a rollback good; it gives up when the meter has died
and come back with a `replay_error`. The LaunchAgent is `ProcessType` `Interactive`: at launchd's default class the 0.4 s of
work had not finished after 19 s under a heavy build load (2026-12-23).

`stale` is true only when the provider's status is not `available`. `stale_at` is a deadline:
the earlier of the last success plus an allowance and the earliest window `resets_at`. The
allowance is `max(15 min, shortest window length / 28)` over the provider's windows: 15 minutes
for a 5-hour window, 6 hours for a week, about 27 hours for a month, 15 minutes when no window
length is known (`staleAfter` in `store.go`). Clients
compare that deadline with their own clock. `age_seconds` is not served; clients derive age
from `success_at` / `fetched_at`.

Burn profiles are learned from the in-memory history samples (and legacy rows, but not
band-change samples), not by mining SQLite on a timer. A finished period is one whose reset is at or before the newest stored
sample. A period that the wall clock has passed, but that no stored sample has reached, stays
out of the profile until a reading arrives.

## Chart view

`/plugins/t3/app/?charts` (on the meter's loopback address, e.g.
`http://127.0.0.1:13707/plugins/t3/app/?charts`) shows one large burn chart per window, stacked and
filling the browser width. Each heading gives the provider, window, used percent in its band
colour, the band, served pace and gap, and the reset time. The solid line is the sampled usage,
coloured by each sample's served band; the dashed line is the served `pace_line`. Hover shows the
time and usage of the reading in force. `?details` is the compact table and the bare path is the
sidebar strip.

## Build and test

```sh
cd usage
make test
make build
```

## Migrate historical Jevons usage data

To carry over existing Sep–Nov history (so burn sparklines and learned weekday curves stay warm):

```sh
./bin/t3-usage --import-jevons-db ~/.jevons/control-replica.db --import-only
```

## Run as a LaunchAgent (macOS)

```sh
make install
```

This installs `~/Library/LaunchAgents/com.marcelocantos.t3-usage.plist`, listens on
`127.0.0.1:13707`, and advertises itself to T3 Code via
`~/.local/share/t3code/plugins/github.com+marcelocantos+t3-usage.json`.

In T3 Code, open **Settings → Plugins** and enable **Usage**.
