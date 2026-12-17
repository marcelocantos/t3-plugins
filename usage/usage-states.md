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
| `stale`, `stale_at` | provider | the reading is not current: the provider's status is not `available`, or the deadline has passed by the surface's own clock |
| `used_percent`, `remaining_percent` | window | always both, when either is known |
| `pace_percent`, `pace_basis` | window | where the marker sits: the history-derived expected used percent (`profile`), or elapsed time when the meter has no usable history for the window (`elapsed`, never silent: the value is labelled) |
| `band` | window | the colour of the fill (`ok` green, `ahead` amber, `hot` red, `under` blue, `locked` purple) |
| `label`, `short_label`, `group` | window | the window's name, its one-character form for narrow surfaces, and the family it shares with a neighbour (`Gem` for `Gem 5h` and `Gem Wk`) |
| `label`, `company` | provider | the provider's name and the vendor whose mark is drawn |

## The four looks

| State | Fill | Outline | Marker | Number |
|---|---|---|---|---|
| normal | from the bottom (or left) up to `used_percent`, in the band's colour, never shorter than the minimum below | none | at `pace_percent` | the true `used_percent` |
| exhausted | none: the bar is empty | 1 px inset red | at `pace_percent` | 0% left; `used_percent` stays true |
| stale | the last known reading, dimmed (the pad draws it grey, the panel hatches it, the widget keeps the band colour and says "last known") | none | not drawn | the last known figure, with its age |
| missing | none | dashed grey (hatched where the surface cannot dash) | not drawn | none (an em dash) |

A stale provider shows the stale look for each of its windows, whatever their state.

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
  widget used to keep drawing it.
- Exhausted keeps its marker (all three agreed).
- The green "open" outline for a window with under 1% used is withdrawn (owner:
  "just always show the little green divot").
- Stale keeps three treatments as built (grey, hatched, band colour with a caption). The
  owner has ruled on the widget's own before (2026-10, a retained reading keeps its
  measured palette); one treatment for all three is a one-sentence call.
