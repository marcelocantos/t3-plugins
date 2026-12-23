# Usage bar states

How every usage bar looks, on every surface. The meter decides the state and the
labels (`present.go`) and serves them with `/api/plan-usage`; a surface draws what
it is served and keeps no thresholds or name tables of its own. The served fixture
`testdata/pace-contract.json` holds one window in each state; every surface has a
test that draws it.

## Served values

| Field | Where | Meaning |
|---|---|---|
| `state` | window | `exhausted` (nothing left), `normal` (any reading with something left, 0% included) or `missing` (no usable reading) |
| `stale`, `stale_at` | provider | the reading is not current. `stale_at` is the last success plus an allowance scaled to the provider's shortest window (below), or the earliest window reset if that is sooner. One rule on every surface: stale when `stale` is true, or when `stale_at` is set and the surface's clock has reached it, or when the surface has lost the meter (a feed problem or a pending replica). `stale` already means the provider is not `available`; no surface reads `status` for it, and none has an age limit of its own |
| `used_percent`, `remaining_percent` | window | always both, when either is known |
| `pace_percent`, `pace_basis` | window | where the marker sits: the history-derived expected used percent (`profile`), or elapsed time when the meter has no usable history for the window (`elapsed`, never silent: the value is labelled) |
| `band` | window | the colour of the fill (`ok` green, `ahead` amber, `hot` red, `under` blue, `locked` purple). For an unavailable provider it is the band the last reading had when it was taken, so a stale bar keeps its colour and no surface digs it out of history. A pool is stale when any member is unavailable or past its `stale_at`, and then keeps the band of its members' readings the same way |
| `label`, `short_label`, `group` | window | the window's name, its one-character form for narrow surfaces, and the family it shares with a neighbour (`Gem` for `Gem 5h` and `Gem Wk`) |
| `label`, `company` | provider | the provider's name and the vendor whose mark is drawn |

## The four looks

| State | Fill | Outline | Marker | Number |
|---|---|---|---|---|
| normal | from the bottom (or left) up to `used_percent`, in the band's colour, never shorter than the minimum below | none | at `pace_percent` | the true `used_percent` |
| exhausted | none: the bar is empty | 1 px inset red | at `pace_percent` | 0% left; `used_percent` stays true |
| stale | the last known reading in its band colour, dimmed to half strength | none | at `pace_percent` | the last known figure, with "last known" and its age wherever the surface shows text |
| missing | none | dashed grey (hatched where the surface cannot dash) | not drawn | none (an em dash) |

### How long a reading stays current

A reading is one fetch of a provider, so the provider has one deadline, and the
meter sets it from the provider's shortest window, the one whose figures move
fastest: `stale_after = max(15 min, shortest window length / 28)`. A 5-hour session
window gets the 15 minute floor, a week gets 6 hours, a month about 27 hours. A
window with no known length counts as the floor. T3 refreshes an idle provider's
cache only while the provider is in use, so a flat 15 minutes made every idle
provider with only slow windows fade within minutes of its last use (the Codex bar,
2026-12-23). A provider is also stale from its earliest window reset on, whatever
the allowance, and whenever its status is not `available`.

A stale provider shows the stale look for each of its windows, whatever their state
(an exhausted window stays empty, with no outline). Stale differs from missing in
exactly one way a glance can catch: stale has a dimmed fill, missing has none and is
dashed. Dimmed means the fill is drawn at 50% opacity; nothing else about the bar
changes.

### While the meter starts

A restarted meter answers before it has replayed its history. Until then the
snapshot has `starting: true` and is the previous run's last one, with its own
`computed_at` and `stale_at`. The bars follow the rules above unchanged: starting is
neither stale nor missing. A surface that shows text may add that the meter is
starting and how old the figures are (the panel does). With nothing persisted the
snapshot is also `pending` with no providers, and no bars are drawn. If the replay
fails, the snapshot carries `replay_error` (the meter exits and is started again,
serving it each time); a surface that shows text should show it instead of "starting".

## A reading always shows

A window with a reading, 0% and anything under 1% included, draws its fill at a
minimum length, so a bar that has just opened is never mistaken for a bar with no
data. The minimum changes only the drawing: labels, accessible values and numbers
stay true. Missing and stale bars get no divot of their own: missing has no fill, and
stale draws the last known fill.

| Surface | Minimum fill |
|---|---|
| T3 usage panel (6 px high bars) | 3 px |
| Jevons pad (28 pt bars) | 3 pt |
| Android widget | 3 dp |

## Choices made where surfaces disagreed (2026-12-17)

- The marker is hidden on a stale reading (the pad's treatment); the panel and the
  widget used to keep drawing it. Reversed 2026-12-23 (the Overseer's choice; the
  owner can reverse it): `pace_percent` follows the clock, not the reading, so the
  marker stays meaningful on a stale bar, and the half-strength fill alone says the
  reading is old. The T3 panel, the Android widget and the Jevons pad draw it. On the
  pad the tick (the served `pace_line` read at the pad's own clock) stays on a stale
  bar and only the fill is dimmed (`draw_meter` in Jevons'
  `internal/padmod/bundle/usage.luau`).
- Exhausted keeps its marker (all three agreed).
- The green "open" outline for a window with under 1% used is withdrawn (owner:
  "just always show the little green divot").
- Stale has one look on every surface (2026-12-17, the Overseer's choice; one sentence
  from the owner changes it): the last known reading in its band colour, dimmed, with
  "last known" and its age where text is shown (the marker rule is amended above).
  This keeps the owner's earlier ruling for the widget (2026-10, a retained reading keeps its measured
  palette). The pad used to draw stale grey and the panel hatched it.
